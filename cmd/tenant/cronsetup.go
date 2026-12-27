package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"tenant/internal/agent"
	croneng "tenant/internal/cron"
	"tenant/internal/datalock"
	"tenant/internal/fsperm"
	"tenant/internal/logs/catalog"
	"tenant/internal/memory/skills"
	"tenant/internal/memory/soul"
)

const (
	cronSetupDir   = "cron-setup"
	cronSetupAgent = "job:"
)

type cronSetups struct {
	cfgDir, dataDir, agentID string
	st                       *skills.Store
}

type cronSetup struct {
	Replaces     bool      `json:"replaces"`
	Instructions []string  `json:"instructions"`
	Agent        []string  `json:"agent_instructions"`
	Since        time.Time `json:"since"`
}

func newCronSetups(c *commonFlags, st *skills.Store) cronSetups {
	return cronSetups{cfgDir: c.cfgDir, dataDir: c.dataDir, agentID: c.agent, st: st}
}

func (s cronSetups) dir() string { return filepath.Join(s.dataDir, cronSetupDir) }

func (s cronSetups) path(job string) string {
	return filepath.Join(s.dir(), url.QueryEscape(job)+".json")
}

func (s cronSetups) has(job string) bool {
	_, err := os.Stat(s.path(job))
	return !errors.Is(err, fs.ErrNotExist)
}

func (s cronSetups) load(job string) (*cronSetup, error) {
	data, err := os.ReadFile(s.path(job))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	set := &cronSetup{}
	if err == nil {
		err = json.Unmarshal(data, set)
	}
	if err != nil {
		return nil, fmt.Errorf("the job's own setup cannot be used: %w", err)
	}
	return set, nil
}

func (s cronSetups) save(job string, set cronSetup) error {
	data, err := json.MarshalIndent(set, "", "  ")
	if err != nil {
		return err
	}
	if err := fsperm.MkdirAll(s.dir()); err != nil {
		return err
	}
	return atomicWrite(s.path(job), data)
}

func (s cronSetups) jobs() ([]string, error) {
	entries, err := os.ReadDir(s.dir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var out []string
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".json"); ok {
			if job, err := url.QueryUnescape(name); err == nil {
				out = append(out, job)
			}
		}
	}
	return out, err
}

func (c cronSetup) with(agent []string) []string {
	out := slices.DeleteFunc(slices.Clone(c.Instructions), func(it string) bool {
		return slices.Contains(c.Agent, it) && !slices.Contains(agent, it)
	})
	for _, it := range agent {
		if !slices.Contains(c.Agent, it) && !slices.Contains(out, it) {
			out = append(out, it)
		}
	}
	return out
}

func (c *cronSetup) list(agent []string) []string {
	if c == nil {
		return agent
	}
	return c.with(agent)
}

func (s cronSetups) skillsOf(job string, set *cronSetup) skillRetriever {
	switch {
	case set == nil:
		return skillRetriever{st: s.st, agentID: s.agentID}
	case set.Replaces:
		return skillRetriever{st: s.st, agentID: cronSetupAgent + job}
	}
	return skillRetriever{st: s.st, agentID: cronSetupAgent + job, base: s.agentID}
}

func agentSoul(cfgDir, agentID string) (*soul.Soul, error) {
	sl, err := soul.Load(cfgDir, agentID)
	if errors.Is(err, soul.ErrNotFound) {
		return soul.NewDefault(agentID), nil
	}
	return sl, err
}

func (s cronSetups) toFreeze() (have, fresh []string, err error) {
	lc, err := loadLaunchConfig(s.cfgDir)
	if err == nil {
		have, err = s.jobs()
	}
	if err != nil {
		return nil, nil, fmt.Errorf("the scheduled jobs could not be frozen: %w", err)
	}
	def := cronDefaultsFrom(lc)
	for _, j := range lc.Cron.Jobs {
		if job := croneng.JobDef(j).With(def); !job.Frozen() && !job.PersonOnly() {
			continue
		}
		set, err := s.load(j.ID)
		if err != nil {
			return nil, nil, fmt.Errorf("the scheduled job %s could not be frozen: %w", j.ID, err)
		}
		if set == nil || !set.Replaces {
			fresh = append(fresh, j.ID)
		}
	}
	return have, fresh, nil
}

func (s cronSetups) freeze(ctx context.Context, next []string) error {
	have, fresh, err := s.toFreeze()
	if err != nil || len(have)+len(fresh) == 0 {
		return err
	}
	lock, err := datalock.File(s.dir(), true)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	if have, fresh, err = s.toFreeze(); err != nil {
		return err
	}
	sl, err := agentSoul(s.cfgDir, s.agentID)
	if err != nil {
		return err
	}
	now := sl.Instructions.Items
	if next == nil {
		next = now
	} else if err := s.follow(have, now, next); err != nil {
		return err
	}
	for _, job := range fresh {
		if err := s.freezeJob(ctx, job, now, next); err != nil {
			return err
		}
	}
	return nil
}

func (s cronSetups) freezeJob(ctx context.Context, job string, now, next []string) error {
	set, err := s.load(job)
	if err != nil {
		return err
	}
	if set == nil {
		err = s.st.CopyAgent(ctx, s.agentID, cronSetupAgent+job, "")
	} else {
		err = s.st.FillAgent(ctx, s.agentID, cronSetupAgent+job)
	}
	if err != nil {
		return err
	}
	return s.save(job, cronSetup{Replaces: true, Instructions: set.list(now), Agent: next, Since: time.Now().UTC()})
}

func (s cronSetups) beforeSkill(ctx context.Context) error { return s.freeze(ctx, nil) }

func (s cronSetups) follow(jobs, now, next []string) error {
	for _, job := range jobs {
		set, err := s.load(job)
		if err != nil {
			return fmt.Errorf("job %s: %w", job, err)
		}
		if set == nil || !set.Replaces {
			continue
		}
		set.Instructions, set.Agent = set.with(now), next
		if err := s.save(job, *set); err != nil {
			return err
		}
	}
	return nil
}

func (s cronSetups) each(do func(agentID string, replaces bool) error) error {
	jobs, err := s.jobs()
	if err != nil {
		return err
	}
	var errs []error
	for _, job := range jobs {
		set, err := s.load(job)
		if err == nil && set != nil {
			err = do(cronSetupAgent+job, set.Replaces)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("job %s keeps its own skills, and this did not reach them: %w", job, err))
		}
	}
	return errors.Join(errs...)
}

func (s cronSetups) drop(ctx context.Context, job string) error {
	if !s.has(job) {
		return nil
	}
	lock, err := datalock.File(s.dir(), true)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	return s.remove(ctx, job)
}

func (s cronSetups) remove(ctx context.Context, job string) error {
	if err := os.Remove(s.path(job)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return s.st.DropAgent(ctx, cronSetupAgent+job, "")
}

func (d cronAgentDeps) ownSetup(job croneng.Job) (*soul.Soul, agent.SkillRetriever, error) {
	set, err := d.setups.load(job.ID)
	if err != nil || set == nil {
		return nil, nil, err
	}
	items := set.Instructions
	sl, err := soul.Load(d.setups.cfgDir, d.setups.agentID)
	switch {
	case err == nil:
		items = set.with(sl.Instructions.Items)
	case !errors.Is(err, soul.ErrNotFound):
		return nil, nil, err
	}
	return soulWith(d.soulLive.Load(), items), d.setups.skillsOf(job.ID, set), nil
}

func (m *cronManager) resetSetup(id, surface string) error {
	j, err := m.job(id)
	if err != nil {
		return err
	}
	if err := m.setups.drop(context.Background(), id); err != nil {
		return err
	}
	_ = catalog.ScheduledJobChanged.Audit(context.Background(), "job", j.Label(), "id", j.ID, "state", "own setup removed",
		"actor", actorOperator, "surface", surface)
	return nil
}
