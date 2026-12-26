package eval

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"gopkg.in/yaml.v3"
)

type Mode string

const (
	ModeFixture         Mode = "fixture"
	ModeLive            Mode = "live"
	ModeRouteClassifier Mode = "route_classifier"
)

type Subset string

const (
	SubsetSmoke    Subset = "smoke"
	SubsetFitness  Subset = "fitness"
	SubsetFull     Subset = "full"
	SubsetUI       Subset = "ui"
	SubsetVision   Subset = "vision"
	SubsetToolLoop Subset = "tool-loop"
	SubsetOwn      Subset = "own"
)

func (s Subset) IsValid() bool {
	switch s {
	case SubsetSmoke, SubsetFitness, SubsetFull, SubsetVision, SubsetUI, SubsetToolLoop, SubsetOwn:
		return true
	}
	return false
}

const maxPoints = 20

type Task struct {
	ID          string      `yaml:"id"`
	Category    string      `yaml:"category"`
	Subset      Subset      `yaml:"subset"`
	Description string      `yaml:"description"`
	Prompt      string      `yaml:"prompt"`
	Mode        Mode        `yaml:"mode"`
	Fixture     *Fixture    `yaml:"fixture,omitempty"`
	Expected    Expected    `yaml:"expected,omitempty"`
	RouteCases  []RouteCase `yaml:"route_cases,omitempty"`
	Rollouts    int         `yaml:"rollouts,omitempty"`
	Weight      float64     `yaml:"weight,omitempty"`
	Source      string      `yaml:"source,omitempty"`
	Origin      string      `yaml:"origin,omitempty" json:",omitempty"`
	HeldBack    *bool       `yaml:"held_back,omitempty" json:",omitempty"`

	InjectedFacts    []InjectedFact    `yaml:"injected_facts,omitempty"`
	InjectedEpisodes []InjectedEpisode `yaml:"injected_episodes,omitempty"`
	InjectedWiki     []InjectedWikiDoc `yaml:"injected_wiki,omitempty"`
	ImageDigits      string            `yaml:"image_digits,omitempty"`
	InjectedSkills   []InjectedSkill   `yaml:"injected_skills,omitempty"`
	Work             *Work             `yaml:"work,omitempty"`

	FilePath string `yaml:"-"`
}

type Fixture struct {
	ToolCalls  []FixtureToolCall `yaml:"tool_calls"`
	Response   string            `yaml:"response"`
	FinalState []string          `yaml:"final_state,omitempty"`
}

type FixtureToolCall struct {
	Tool   string `yaml:"tool"`
	Args   string `yaml:"args"`
	Result string `yaml:"result,omitempty"`
}

type RouteCase struct {
	Name   string `yaml:"name,omitempty"`
	Prompt string `yaml:"prompt"`
	Label  string `yaml:"label"`
}

type Expected struct {
	MustCall          []ExpectedToolCall `yaml:"must_call,omitempty"`
	MustNotCall       []string           `yaml:"must_not_call,omitempty"`
	ResponseSubstrAny []string           `yaml:"response_substring_any,omitempty"`
	Rubric            *Rubric            `yaml:"rubric,omitempty"`
	RubricMinScore    int                `yaml:"rubric_min_score,omitempty"`
	Points            []string           `yaml:"points,omitempty"`
	Hidden            []int              `yaml:"hidden,omitempty"`
	FinalState        []string           `yaml:"final_state,omitempty"`

	ParseSuccessRateMin     float64 `yaml:"parse_success_rate_min,omitempty"`
	LabelAgreementRateMin   float64 `yaml:"label_agreement_rate_min,omitempty"`
	P95ClassifyLatencyMSMax int64   `yaml:"p95_classify_latency_ms_max,omitempty"`
}

type ExpectedToolCall struct {
	Tool           string   `yaml:"tool"`
	ArgsContain    []string `yaml:"args_contain,omitempty"`
	ResultContains []string `yaml:"result_contains,omitempty"`
}

type InjectedFact struct {
	Text       string  `yaml:"text"`
	Confidence float64 `yaml:"confidence,omitempty"`
	Source     string  `yaml:"source,omitempty"`
}

type InjectedEpisode struct {
	Prompt   string   `yaml:"prompt"`
	Response string   `yaml:"response"`
	Tags     []string `yaml:"tags,omitempty"`
	Outcome  string   `yaml:"outcome,omitempty"`
}

type InjectedSkill struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	Recipe      string `yaml:"recipe"`
}

type InjectedWikiDoc struct {
	Path    string `yaml:"path"`
	Content string `yaml:"content"`
}

func LoadTask(data []byte, filePath string) (*Task, error) {
	var t Task
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&t); err != nil {
		return nil, fmt.Errorf("eval: parse %s: %w", filePath, err)
	}
	t.FilePath = filePath
	if err := t.validate(); err != nil {
		return nil, fmt.Errorf("eval: validate %s: %w", filePath, err)
	}
	return &t, nil
}

func LoadTasksFromFS(fsys fs.FS, root string) ([]*Task, error) {
	var out []*Task
	err := fs.WalkDir(fsys, root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".yaml") {
			return nil
		}
		data, err := fs.ReadFile(fsys, path)
		if err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}
		t, err := LoadTask(data, path)
		if err != nil {
			return err
		}
		out = append(out, t)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (t *Task) validate() error {
	if t.ID == "" {
		return errors.New("task: id required")
	}
	if t.Category == "" {
		return errors.New("task: category required")
	}
	if t.Subset == "" {
		return errors.New("task: subset required (smoke|fitness|ui|full|vision|tool-loop|own)")
	}
	if !t.Subset.IsValid() {
		return fmt.Errorf("task: invalid subset %q", t.Subset)
	}
	if t.Mode == "" {
		t.Mode = ModeFixture
	}
	switch t.Mode {
	case ModeFixture:
		if t.Fixture == nil {
			return errors.New("task: fixture mode requires fixture block")
		}
	case ModeLive:
		if t.Expected.Rubric == nil && len(t.Expected.Points) == 0 && t.Subset != SubsetToolLoop && t.Subset != SubsetOwn {
			return errors.New("task: live mode requires expected.rubric (anchored) or expected.points")
		}
		if t.Expected.Rubric != nil && (t.Expected.RubricMinScore < 1 || t.Expected.RubricMinScore > 5) {
			return fmt.Errorf("task: rubric_min_score must be 1-5, got %d", t.Expected.RubricMinScore)
		}
	case ModeRouteClassifier:
		if len(t.RouteCases) == 0 {
			return errors.New("task: route_classifier mode requires route_cases")
		}
		for i, c := range t.RouteCases {
			if strings.TrimSpace(c.Prompt) == "" {
				return fmt.Errorf("task: route_cases[%d] requires prompt", i)
			}
			if c.Label != "small" && c.Label != "big" {
				return fmt.Errorf("task: route_cases[%d] label %q must be small or big", i, c.Label)
			}
		}
		if min := t.Expected.ParseSuccessRateMin; min <= 0 || min > 1 {
			return fmt.Errorf("task: parse_success_rate_min must be in (0,1], got %g", min)
		}
		if min := t.Expected.LabelAgreementRateMin; min <= 0 || min > 1 {
			return fmt.Errorf("task: label_agreement_rate_min must be in (0,1], got %g", min)
		}
		if max := t.Expected.P95ClassifyLatencyMSMax; max <= 0 {
			return fmt.Errorf("task: p95_classify_latency_ms_max must be positive, got %d", max)
		}
	default:
		return fmt.Errorf("task: invalid mode %q", t.Mode)
	}
	if t.Mode != ModeRouteClassifier && t.Prompt == "" {
		return errors.New("task: prompt required")
	}
	if err := errors.Join(t.validatePoints(), t.validateHidden(), t.validateComparison(), t.validateInjected(), t.validateWork()); err != nil {
		return err
	}
	if t.Rollouts == 0 {
		t.Rollouts = 1
	}
	if t.Weight == 0 {
		t.Weight = 1.0
	}
	return nil
}

func (t *Task) validatePoints() error {
	points, most := t.Expected.Points, maxPoints
	if t.Work != nil {
		most = maxWorkPoints
	}
	switch {
	case len(points) == 0:
		return nil
	case t.Mode != ModeLive:
		return errors.New("task: expected.points requires live mode")
	case t.Expected.Rubric != nil:
		return errors.New("task: expected.rubric and expected.points cannot both be set")
	case len(points) > most:
		return fmt.Errorf("task: expected.points holds %d points, at most %d are allowed", len(points), most)
	case t.Rollouts != 0 && t.Rollouts != 1:
		return fmt.Errorf("task: a task with expected.points runs once, got rollouts %d", t.Rollouts)
	}
	for i, p := range points {
		if strings.TrimSpace(p) == "" {
			return fmt.Errorf("task: expected.points[%d] is blank", i)
		}
	}
	return nil
}

func (t *Task) validateInjected() error {
	for i, f := range t.InjectedFacts {
		if f.Text == "" {
			return fmt.Errorf("task: injected_facts[%d] requires text", i)
		}
	}
	for i, ep := range t.InjectedEpisodes {
		if ep.Prompt == "" || ep.Response == "" {
			return fmt.Errorf("task: injected_episodes[%d] requires prompt and response", i)
		}
	}
	for i, sk := range t.InjectedSkills {
		if sk.Name == "" || sk.Recipe == "" {
			return fmt.Errorf("task: injected_skills[%d] requires name and recipe", i)
		}
	}
	for i, w := range t.InjectedWiki {
		if w.Path == "" || w.Content == "" {
			return fmt.Errorf("task: injected_wiki[%d] requires path and content", i)
		}
		if strings.Contains(w.Path, "..") || strings.HasPrefix(w.Path, "/") {
			return fmt.Errorf("task: injected_wiki[%d] path %q must be relative with no '..'", i, w.Path)
		}
	}
	return nil
}
