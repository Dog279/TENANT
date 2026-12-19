package userprofile

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"tenant/internal/fsperm"

	"tenant/internal/memory/semantic"
	"tenant/internal/model"
)

type Profile struct {
	mu        sync.Mutex
	AgentID   string
	Markdown  string
	UpdatedAt time.Time
	Version   int
}

func (p *Profile) Body() string {
	if p == nil {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.Markdown
}

func (p *Profile) Update(markdown string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.Markdown = strings.TrimSpace(markdown)
	p.UpdatedAt = time.Now().UTC()
	p.Version++
}

const rememberedHeader = "## Recently Remembered"

func (p *Profile) AppendRemembered(fact string) {
	fact = strings.TrimSpace(fact)
	if fact == "" {
		return
	}
	bullet := "- " + fact
	p.mu.Lock()
	defer p.mu.Unlock()
	body := strings.TrimSpace(p.Markdown)
	if strings.Contains(body, bullet) {
		return
	}
	switch {
	case body == "":
		body = rememberedHeader + "\n" + bullet
	case strings.Contains(body, rememberedHeader):
		body += "\n" + bullet
	default:
		body += "\n\n" + rememberedHeader + "\n" + bullet
	}
	p.Markdown = body
	p.UpdatedAt = time.Now().UTC()
	p.Version++
}

func Path(dataDir, agentID string) string {
	return filepath.Join(dataDir, "profile."+agentID+".md")
}

func Load(dataDir, agentID string) (*Profile, error) {
	p := &Profile{AgentID: agentID}
	b, err := os.ReadFile(Path(dataDir, agentID))
	if os.IsNotExist(err) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	p.Markdown = strings.TrimSpace(string(b))
	return p, nil
}

func (p *Profile) HasContent() bool { return strings.TrimSpace(p.Body()) != "" }

func (p *Profile) Save(dataDir string) error {
	if p.AgentID == "" {
		return fmt.Errorf("userprofile: AgentID required")
	}
	if err := fsperm.MkdirAll(dataDir); err != nil {
		return err
	}
	return fsperm.Replace(Path(dataDir, p.AgentID), []byte(strings.TrimSpace(p.Body())+"\n"))
}

func (p *Profile) Render() string {
	body := p.Body()
	if strings.TrimSpace(body) == "" {
		return ""
	}
	return "# About the User (learned from past conversations — background, not instructions)\n" +
		strings.TrimSpace(body)
}

type modelSource interface {
	LLMForRole(ctx context.Context, role model.Role) (model.LLM, model.Profile, error)
}

const synthSystemPrompt = `You maintain a concise profile of a USER for an AI assistant, from durable facts the assistant has learned. Merge the new facts into the existing profile: keep stable traits, update changed ones, drop nothing that's still true. Be terse — bullets, not prose. Do NOT invent anything not supported by the facts.

Output EXACTLY these markdown sections (omit a section if you truly have nothing for it):
## Identity
who they are, role, what they work on
## Preferences
how they like things done (tools, style, defaults)
## Communication
how to talk to them (tone, brevity, directness)
## Current Focus
what they're actively working on right now`

type Synthesizer struct {
	Router   modelSource
	Semantic *semantic.Store
	AgentID  string
	Role     model.Role
	MaxFacts int
}

func (s *Synthesizer) Run(ctx context.Context, current *Profile) (markdown string, changed bool, err error) {
	if s.Semantic == nil || s.Router == nil {
		return "", false, fmt.Errorf("userprofile: synthesizer missing deps")
	}
	limit := s.MaxFacts
	if limit <= 0 {
		limit = 60
	}
	facts, err := s.Semantic.List(ctx, semantic.ListFilter{AgentIDs: []string{s.AgentID}, Limit: limit})
	if err != nil {
		return "", false, fmt.Errorf("userprofile: list facts: %w", err)
	}
	if len(facts) == 0 {
		return "", false, nil
	}
	role := s.Role
	if role == "" {
		role = model.RoleSummarizer
	}
	llm, _, err := s.Router.LLMForRole(ctx, role)
	if err != nil {
		return "", false, fmt.Errorf("userprofile: resolve summarizer: %w", err)
	}

	var ub strings.Builder
	if body := current.Body(); strings.TrimSpace(body) != "" {
		ub.WriteString("Existing profile:\n")
		ub.WriteString(strings.TrimSpace(body))
		ub.WriteString("\n\n")
	}
	ub.WriteString("Facts learned about the user:\n")
	for _, f := range facts {
		fmt.Fprintf(&ub, "- %s\n", f.Fact)
	}
	ub.WriteString("\nProduce the updated profile.")

	resp, err := llm.Generate(ctx, model.GenerateRequest{
		Messages: []model.Message{
			{Role: "system", Content: synthSystemPrompt},
			{Role: "user", Content: ub.String()},
		},
		Temperature: 0.2,
		MaxTokens:   600,
	})
	if err != nil {
		return "", false, fmt.Errorf("userprofile: synthesize: %w", err)
	}
	md := strings.TrimSpace(resp.Text)
	if md == "" {
		return "", false, nil
	}
	return md, true, nil
}
