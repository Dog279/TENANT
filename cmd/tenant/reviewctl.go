package main

import (
	"context"
	_ "embed"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"tenant/internal/agent"
	"tenant/internal/memory/archive"
	"tenant/internal/memory/working"
	"tenant/internal/model"
)

//go:embed builtinsouls/reviewer-ceo.md
var reviewerCEOSoul string

//go:embed builtinsouls/reviewer-eng.md
var reviewerEngSoul string

//go:embed builtinsouls/reviewer-design.md
var reviewerDesignSoul string

const reviewMaxPlanBytes = 25 * 1024

const reviewMaxOutputTokens = 3000

type reviewerSpec struct {
	Role  string
	Title string
	Soul  string
}

var reviewerCatalog = []reviewerSpec{
	{Role: "ceo", Title: "CEO Review", Soul: reviewerCEOSoul},
	{Role: "eng", Title: "Engineering Review", Soul: reviewerEngSoul},
	{Role: "design", Title: "Design Review", Soul: reviewerDesignSoul},
}

type reviewControl struct {
	ag *agent.Agent
	rt *TeamRuntime
}

func newReviewControl(ag *agent.Agent, rt *TeamRuntime) *reviewControl {
	return &reviewControl{ag: ag, rt: rt}
}

func (rc *reviewControl) Review(ctx context.Context, planPath string, roles []string) (string, error) {
	if rc.ag == nil {
		return "", fmt.Errorf("review: no agent wired")
	}
	planPath = strings.TrimSpace(planPath)
	if planPath == "" {
		return "", fmt.Errorf("review: plan path required")
	}
	abs, err := filepath.Abs(planPath)
	if err == nil {
		planPath = abs
	}
	raw, err := os.ReadFile(planPath)
	if err != nil {
		return "", fmt.Errorf("review: read %s: %w", planPath, err)
	}
	plan := string(raw)
	if strings.TrimSpace(plan) == "" {
		return "", fmt.Errorf("review: plan file is empty")
	}
	truncated := false
	if len(plan) > reviewMaxPlanBytes {
		plan = plan[:reviewMaxPlanBytes]
		truncated = true
	}

	specs, err := selectReviewers(roles)
	if err != nil {
		return "", err
	}

	sections := make([]reviewSection, len(specs))
	var wg sync.WaitGroup
	for i, spec := range specs {
		i, spec := i, spec
		wg.Add(1)
		go func() {
			defer wg.Done()
			body, rerr := rc.runOne(ctx, spec, plan, truncated)
			sections[i] = reviewSection{Title: spec.Title, Body: body, Err: rerr}
		}()
	}
	wg.Wait()

	report := renderReviewReport(sections, truncated, time.Now().UTC())
	if err := appendToFile(planPath, "\n\n"+report+"\n"); err != nil {
		return report, fmt.Errorf("review: wrote report to memory but failed to append to %s: %w", planPath, err)
	}
	return report, nil
}

func (rc *reviewControl) runOne(ctx context.Context, spec reviewerSpec, plan string, truncated bool) (string, error) {
	llm, soul, err := rc.resolveReviewer(ctx, spec)
	if err != nil {
		return "", err
	}
	truncNote := ""
	if truncated {
		truncNote = fmt.Sprintf("\n\n[NOTE: plan was truncated to the first %d bytes for this review]", reviewMaxPlanBytes)
	}
	user := fmt.Sprintf(`Review the following plan according to your role above.

PLAN:
%s%s

Now output your review using the exact format from your role instructions.`, plan, truncNote)
	resp, gerr := llm.Generate(ctx, model.GenerateRequest{
		Messages: []model.Message{
			{Role: "system", Content: soul},
			{Role: "user", Content: user},
		},
		MaxTokens:     reviewMaxOutputTokens,
		StopSequences: []string{"<tool_call", "<function="},
	})
	if gerr != nil {
		return "", gerr
	}
	body := strings.TrimSpace(resp.Text)
	if body == "" {
		return "", fmt.Errorf("reviewer returned empty response")
	}
	return body, nil
}

func (rc *reviewControl) resolveReviewer(ctx context.Context, spec reviewerSpec) (model.LLM, string, error) {
	profileName := "reviewer-" + spec.Role
	if rc.rt != nil {
		router, ap := rc.rt.routerForProfile(profileName)
		if ap != nil && router != nil {
			llm, _, err := router.LLMForRole(ctx, model.RolePlanner)
			if err != nil {
				return nil, "", fmt.Errorf("review %s: profile %q router error: %w", spec.Role, profileName, err)
			}
			soul := spec.Soul
			if strings.TrimSpace(ap.Soul) != "" {
				soul = ap.Soul
			}
			return llm, soul, nil
		}
	}
	llm, _, err := rc.ag.Router().LLMForRole(ctx, model.RolePlanner)
	if err != nil {
		return nil, "", fmt.Errorf("review %s: resolve planner: %w", spec.Role, err)
	}
	return llm, spec.Soul, nil
}

type reviewSection struct {
	Title string
	Body  string
	Err   error
}

func renderReviewReport(sections []reviewSection, truncated bool, at time.Time) string {
	var b strings.Builder
	b.WriteString("## GSTACK REVIEW REPORT\n")
	fmt.Fprintf(&b, "_Generated %s by tenant /review_\n", at.Format("2006-01-02 15:04 UTC"))
	if truncated {
		fmt.Fprintf(&b, "_Plan truncated to first %d bytes for reviewers._\n", reviewMaxPlanBytes)
	}
	for _, s := range sections {
		fmt.Fprintf(&b, "\n### %s\n", s.Title)
		if s.Err != nil {
			fmt.Fprintf(&b, "ERROR: %v\n", s.Err)
			continue
		}
		b.WriteString(strings.TrimSpace(s.Body))
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func selectReviewers(roles []string) ([]reviewerSpec, error) {
	if len(roles) == 0 {
		return reviewerCatalog, nil
	}
	want := map[string]bool{}
	for _, r := range roles {
		r = strings.ToLower(strings.TrimSpace(r))
		if r == "" {
			continue
		}
		want[r] = true
	}
	if len(want) == 0 {
		return reviewerCatalog, nil
	}
	out := make([]reviewerSpec, 0, len(reviewerCatalog))
	for _, s := range reviewerCatalog {
		if want[s.Role] {
			out = append(out, s)
			delete(want, s.Role)
		}
	}
	if len(want) > 0 {
		unknown := make([]string, 0, len(want))
		for k := range want {
			unknown = append(unknown, k)
		}
		return nil, fmt.Errorf("review: unknown reviewer(s): %s (known: ceo, eng, design)", strings.Join(unknown, ", "))
	}
	return out, nil
}

func appendToFile(path, text string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func cmdReview(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("review", flag.ContinueOnError)
	c := bindCommon(fs)
	reviewers := fs.String("reviewers", "", "comma-separated subset (ceo,eng,design); empty = all")
	leading := []string{}
	rest := args
	for len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		leading = append(leading, rest[0])
		rest = rest[1:]
	}
	if err := fs.Parse(rest); err != nil {
		return err
	}
	positional := append([]string{}, leading...)
	positional = append(positional, fs.Args()...)
	if len(positional) == 0 {
		return fmt.Errorf("usage: tenant review <plan.md> [--reviewers ceo,eng,design]")
	}
	planPath := positional[0]

	if err := c.resolve(); err != nil {
		return err
	}
	log := newLogger()
	router, err := buildRouter(c, log)
	if err != nil {
		return err
	}
	st, closeStores, err := openStores(c)
	if err != nil {
		return err
	}
	defer closeStores()

	ag, err := agent.New(agent.Config{
		LazyTools:  launchLazyTools(c.lc),
		AgentID:    c.agent,
		Router:     router,
		Soul:       st.soul,
		Working:    working.New(),
		Archive:    st.archive,
		Origin:     archive.OriginOperator,
		Episodic:   st.episodic,
		Semantic:   st.semantic,
		Runs:       st.runs,
		Tools:      agent.NewStaticRegistry(),
		Dispatcher: noopDispatcher{},
		Logger:     log,
	})
	if err != nil {
		return err
	}
	rc := newReviewControl(ag, nil)
	var roles []string
	if strings.TrimSpace(*reviewers) != "" {
		for _, r := range strings.Split(*reviewers, ",") {
			if r = strings.TrimSpace(r); r != "" {
				roles = append(roles, r)
			}
		}
	}
	report, err := rc.Review(ctx, planPath, roles)
	if err != nil {
		return err
	}
	fmt.Println(report)
	fmt.Printf("\n(appended to %s)\n", planPath)
	return nil
}
