package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"tenant/internal/docrender"
	"tenant/internal/eval"
	"tenant/internal/fsperm"
	"tenant/internal/memory/skills"
	"tenant/internal/memory/soul"
	"tenant/internal/sandbox"
	"tenant/internal/skillpkg"
)

const (
	workCopyMax     = 2 << 30
	workFilesMax    = 60
	workFileChars   = 200_000
	workAnswerBytes = 4 << 20
	workErrorLines  = 20
	workRunsKept    = 20
	workStopGrace   = 10 * time.Second
	workSkillsDir   = "skills"
	finalAnswerLine = "\n=== FINAL ANSWER ===\n"
)

var workModelFlags = []string{"backend", "vllm-endpoint", "vllm-model", "vllm-tool-format", "embed-endpoint", "embed-model", "embed-dim", "api-key", "plan-loop-ceiling"}

type workRuns struct {
	exe  string
	c    *commonFlags
	set  *skills.Store
	soul *soul.Soul
}

func workRunnerFor(c *commonFlags, lc *launchConfig, jOpts qualityOpts, soulOverride *soul.Soul) eval.WorkRunner {
	if lc == nil || !lc.Improve.WorkChecks || jOpts.gateOnly {
		return nil
	}
	return workRuns{exe: exePath(), c: c, set: jOpts.skills, soul: soulOverride}.run
}

type workBench struct{ root, work, data, stdout, stderr string }

func (r workRuns) run(ctx context.Context, t *eval.Task) (eval.WorkOutcome, error) {
	var out eval.WorkOutcome
	if err := ctx.Err(); err != nil {
		return out, err
	}
	root, err := os.MkdirTemp("", "tenant-eval-work-*")
	if err != nil {
		return out, err
	}
	defer func() { _ = os.RemoveAll(root) }()
	b := workBench{root: root, work: filepath.Join(root, "work"), data: filepath.Join(root, "data"),
		stdout: filepath.Join(root, "stdout.txt"), stderr: filepath.Join(root, "stderr.txt")}
	seeded, err := seedWork(t, b.work)
	if err != nil {
		return out, fmt.Errorf("copy the source files: %w", err)
	}
	copied, err := r.seedSkills(ctx, b.data)
	if err == nil {
		err = writeSkillFiles(b.work, copied, seeded)
	}
	if err != nil {
		return out, fmt.Errorf("copy the skills: %w", err)
	}
	runErr := r.orchestrate(ctx, b, t)
	files, left, err := deliveredFiles(b.work, t.Work.Deliver, seeded)
	out.Kept = r.keep(ctx, b, t.ID, files)
	if err := cmp.Or(runErr, err); err != nil {
		return out, err
	}
	if out.Files, err = renderDelivered(b.work, files, left); err != nil {
		return out, err
	}
	out.Response, err = finalAnswer(b.stdout)
	return out, err
}

type fileMark struct {
	size int64
	sum  [sha256.Size]byte
}

func seedWork(t *eval.Task, work string) (map[string]fileMark, error) {
	if err := fsperm.MkdirAll(work); err != nil {
		return nil, err
	}
	seeded := map[string]fileMark{}
	if src := t.WorkDir(); src != "" {
		var err error
		if seeded, err = copyRegularTree(src, work, workCopyMax); err != nil {
			return nil, err
		}
	}
	return seeded, fsperm.MkdirAll(filepath.Join(work, t.Work.Deliver))
}

func copyRegularTree(src, dst string, limit int64) (map[string]fileMark, error) {
	marks := map[string]fileMark{}
	left := limit
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		switch {
		case d.Type().IsRegular() && path != src:
			mark, err := copyFile(path, to, left)
			left -= mark.size
			marks[filepath.ToSlash(rel)] = mark
			return err
		case d.IsDir():
			return fsperm.MkdirAll(to)
		}
		return fmt.Errorf("%s is a link or a special file; only regular files and folders are copied", path)
	})
	return marks, err
}

func copyFile(from, to string, left int64) (fileMark, error) {
	in, err := os.Open(from)
	if err != nil {
		return fileMark{}, err
	}
	defer in.Close()
	if err := fsperm.MkdirAll(filepath.Dir(to)); err != nil {
		return fileMark{}, err
	}
	out, err := fsperm.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return fileMark{}, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(in, left+1))
	if err == nil && n > left {
		err = fmt.Errorf("the files are too large: %s goes over the limit in all", from)
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return fileMark{size: n, sum: [sha256.Size]byte(h.Sum(nil))}, err
}

func (r workRuns) seedSkills(ctx context.Context, data string) ([]*skills.Skill, error) {
	if err := fsperm.MkdirAll(data); err != nil {
		return nil, err
	}
	from, agentID := r.set, evalSkillAgent
	if from == nil {
		st, err := skills.OpenExisting(filepath.Join(r.c.dataDir, "skills.db"))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		defer st.Close()
		from, agentID = st, r.c.agent
	}
	live, err := trustedSkills(ctx, from, agentID)
	if err != nil {
		return nil, err
	}
	into, err := skills.Open(filepath.Join(data, "skills.db"))
	if err != nil {
		return nil, err
	}
	for _, sk := range live {
		if err == nil {
			err = copySkill(ctx, sk, r.c.agent, into)
		}
	}
	return live, errors.Join(err, into.Close())
}

func trustedSkills(ctx context.Context, st *skills.Store, agentID string) ([]*skills.Skill, error) {
	return skillRetriever{st: st, agentID: agentID}.live(ctx)
}

func writeSkillFiles(work string, list []*skills.Skill, seeded map[string]fileMark) error {
	if len(list) == 0 {
		return nil
	}
	root := filepath.Join(work, workSkillsDir)
	if _, err := os.Lstat(root); err == nil {
		return fmt.Errorf("the source files already hold %q, the folder the skills are written to", workSkillsDir)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	index := "# Skills\n\n"
	files := map[string][]byte{}
	for _, sk := range list {
		base := cmp.Or(skillpkg.Slug(sk.Name), "skill")
		name := base
		for n := 2; files[name+"/"+skillpkg.FileName] != nil; n++ {
			name = fmt.Sprintf("%s-%d", base, n)
		}
		text, err := (&skillpkg.Package{Name: name, Description: sk.Description, Body: sk.Recipe}).Render()
		if err != nil {
			return err
		}
		files[name+"/"+skillpkg.FileName] = text
		index += "- " + name + ": " + oneLineStr(sk.Description) + "\n"
	}
	files["README.md"] = []byte(index)
	for name, text := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := errors.Join(fsperm.MkdirAll(filepath.Dir(path)), fsperm.WriteFile(path, text)); err != nil {
			return err
		}
		seeded[workSkillsDir+"/"+name] = fileMark{size: int64(len(text)), sum: sha256.Sum256(text)}
	}
	return nil
}

func (r workRuns) argv(b workBench, t *eval.Task) ([]string, error) {
	cfgDir, err := filepath.Abs(r.c.cfgDir)
	if err != nil {
		return nil, err
	}
	dataDir, err := filepath.Abs(r.c.dataDir)
	if err != nil {
		return nil, err
	}
	argv := []string{r.exe, "orchestrate", "--config", cfgDir, "--data", b.data, "--log-dir", filepath.Join(b.data, "logs"), "--agent", r.c.agent}
	if r.c.fs != nil {
		r.c.fs.Visit(func(f *flag.Flag) {
			if slices.Contains(workModelFlags, f.Name) {
				argv = append(argv, "--"+f.Name+"="+f.Value.String())
			}
		})
	}
	if r.soul != nil {
		file := filepath.Join(b.root, "instructions.txt")
		if err := fsperm.WriteFile(file, []byte(instructionLines(r.soul))); err != nil {
			return nil, err
		}
		argv = append(argv, "--soul-instructions", file)
	}
	logs, err := filepath.Abs(r.c.logsRoot())
	if err != nil {
		return nil, err
	}
	closed := []string{dataDir, cfgDir, logs}
	if slices.ContainsFunc(closed, func(p string) bool { return strings.Contains(p, ",") }) {
		return nil, fmt.Errorf("a work check cannot be kept out of a folder with a comma in its path: %s", strings.Join(closed, "; "))
	}
	return append(argv, "--os", "--os-allow-exec", "--os-allow-write", "--os-write-roots", b.work, "--os-deny-roots", strings.Join(closed, ","),
		"--", strings.ReplaceAll(t.Prompt, "{work}", b.work)), nil
}

func (r workRuns) orchestrate(ctx context.Context, b workBench, t *eval.Task) error {
	argv, err := r.argv(b, t)
	if err != nil {
		return err
	}
	const create = os.O_CREATE | os.O_TRUNC | os.O_WRONLY
	stdout, err := fsperm.OpenFile(b.stdout, create)
	if err != nil {
		return err
	}
	stderr, err := fsperm.OpenFile(b.stderr, create)
	if err != nil {
		return errors.Join(err, stdout.Close())
	}
	err = runWorkProcess(ctx, argv, b.work, stdout, stderr)
	return cmp.Or(ctx.Err(), err, stdout.Close(), stderr.Close())
}

func runWorkProcess(ctx context.Context, argv []string, dir string, stdout, stderr io.Writer) error {
	p, err := sandbox.Start(context.WithoutCancel(ctx), sandbox.Host(), argv, sandbox.Policy{WorkDir: dir, Stderr: stderr})
	if err != nil {
		return err
	}
	copied := make(chan error, 1)
	go func() {
		_, err := io.Copy(stdout, p.Stdout())
		copied <- err
	}()
	select {
	case <-p.Done():
	case <-ctx.Done():
		if proc, err := os.FindProcess(p.Pid()); err == nil {
			_ = proc.Signal(os.Interrupt)
		}
	}
	if err := p.Close(workStopGrace); err != nil {
		return err
	}
	select {
	case err = <-copied:
	case <-time.After(workStopGrace):
		_ = p.Stdout().Close()
	}
	if werr := p.Wait(); werr != nil {
		return fmt.Errorf("the run failed: %w\n%s", werr, lastLines(p.Stderr(), workErrorLines))
	}
	return err
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(lines[max(len(lines)-n, 0):], "\n")
}

func finalAnswer(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.NewSectionReader(f, max(info.Size()-workAnswerBytes, 0), workAnswerBytes))
	if err != nil {
		return "", err
	}
	text := "\n" + strings.ReplaceAll(string(data), "\r\n", "\n")
	if i := strings.LastIndex(text, finalAnswerLine); i >= 0 {
		return strings.TrimSpace(text[i+len(finalAnswerLine):]), nil
	}
	return "", nil
}

type deliveredFile struct {
	name string
	size int64
}

func deliveredFiles(work, deliver string, seeded map[string]fileMark) (files []deliveredFile, left int, err error) {
	root := filepath.Join(work, deliver)
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil
		case err != nil:
			return err
		case d.IsDir() && path != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "__pycache__"):
			return filepath.SkipDir
		case !d.Type().IsRegular():
			return nil
		}
		rel, err := filepath.Rel(work, path)
		if err != nil {
			return err
		}
		f := deliveredFile{name: filepath.ToSlash(rel)}
		mark, was := seeded[f.name]
		changed, size, err := changedSince(path, mark, was)
		if f.size = size; changed {
			files = append(files, f)
		}
		return err
	})
	slices.SortFunc(files, func(a, b deliveredFile) int {
		return cmp.Or(cmp.Compare(b.size, a.size), strings.Compare(a.name, b.name))
	})
	left = max(len(files)-workFilesMax, 0)
	files = files[:len(files)-left]
	slices.SortFunc(files, func(a, b deliveredFile) int { return strings.Compare(a.name, b.name) })
	return files, left, err
}

func changedSince(path string, mark fileMark, was bool) (changed bool, size int64, err error) {
	info, err := os.Lstat(path)
	if err != nil {
		return false, 0, err
	}
	if !was || info.Size() != mark.size {
		return true, info.Size(), nil
	}
	f, err := os.Open(path)
	if err != nil {
		return false, 0, err
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, io.LimitReader(f, mark.size))
	return [sha256.Size]byte(h.Sum(nil)) != mark.sum, info.Size(), err
}

func renderDelivered(work string, files []deliveredFile, left int) ([]eval.RenderedFile, error) {
	var out []eval.RenderedFile
	for _, f := range files {
		text, note, err := docrender.Render(filepath.Join(work, filepath.FromSlash(f.name)), workFileChars)
		if err != nil {
			return nil, err
		}
		out = append(out, eval.RenderedFile{Name: f.name, Text: text, Note: note})
	}
	if left > 0 {
		last := &out[len(out)-1]
		last.Note = strings.TrimPrefix(fmt.Sprintf("%s; %d smaller files were delivered too and are not listed", last.Note, left), "; ")
	}
	return out, nil
}

func (r workRuns) keep(ctx context.Context, b workBench, id string, files []deliveredFile) string {
	return keepRun(ctx, r.c.dataDir, id, func(dir string) error { return keepWorkFiles(b, dir, files) })
}

func answerKeeper(c *commonFlags) eval.AnswerKeeper {
	return func(ctx context.Context, t *eval.Task, answer string) string {
		return keepRun(ctx, c.dataDir, t.ID, func(dir string) error {
			if err := fsperm.MkdirAll(filepath.Join(dir, "files")); err != nil {
				return err
			}
			f, err := fsperm.OpenFile(filepath.Join(dir, "files", "answer.txt"), os.O_CREATE|os.O_EXCL|os.O_WRONLY)
			if err != nil {
				return err
			}
			_, err = f.WriteString(answer)
			return errors.Join(err, f.Close())
		})
	}
}

func keepRun(ctx context.Context, dataDir, id string, write func(dir string) error) string {
	runs := filepath.Join(dataDir, "eval-artifacts", "work", id)
	dir := filepath.Join(runs, time.Now().UTC().Format("20060102T150405.000Z"))
	kept, err := filepath.Abs(dir)
	if err == nil {
		err = write(dir)
	}
	if err := errors.Join(err, pruneWorkRuns(runs)); err != nil {
		eval.NotSaved.Log(ctx, "record", "work run", "path", dir, "err", err)
		return ""
	}
	return kept
}

func keepWorkFiles(b workBench, dir string, files []deliveredFile) error {
	from := map[string]string{"stdout.txt": b.stdout, "stderr.txt": b.stderr}
	for _, f := range files {
		from["files/"+f.name] = filepath.Join(b.work, filepath.FromSlash(f.name))
	}
	var errs []error
	left := int64(workCopyMax)
	for name, path := range from {
		mark, err := copyFile(path, filepath.Join(dir, filepath.FromSlash(name)), left)
		left = max(left-mark.size, 0)
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func pruneWorkRuns(runs string) error {
	entries, err := os.ReadDir(runs)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries[:max(len(entries)-workRunsKept, 0)] {
		errs = append(errs, os.RemoveAll(filepath.Join(runs, e.Name())))
	}
	return errors.Join(errs...)
}
