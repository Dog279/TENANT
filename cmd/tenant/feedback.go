package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"tenant/internal/memory/episodic"
)

func feedbackMark(fb string) string {
	switch fb {
	case episodic.FeedbackAck:
		return "✓"
	case episodic.FeedbackUndo:
		return "✗"
	default:
		return " "
	}
}

type feedbackControl struct {
	es      *episodic.Store
	agentID string
	session func() string
}

func (f feedbackControl) Ack() (string, error)  { return f.set(episodic.FeedbackAck) }
func (f feedbackControl) Undo() (string, error) { return f.set(episodic.FeedbackUndo) }

func (f feedbackControl) set(fb string) (string, error) {
	if f.es == nil {
		return "", fmt.Errorf("episodic store unavailable")
	}
	ctx := context.Background()
	session := ""
	if f.session != nil {
		session = f.session()
	}
	id, err := f.es.LatestID(ctx, f.agentID, session)
	if err != nil {
		return "", fmt.Errorf("no recent turn to mark: %w", err)
	}
	if err := f.es.SetUserFeedback(ctx, id, fb); err != nil {
		return "", err
	}
	return fmt.Sprintf("marked the last answer (#%d) as %s", id, fb), nil
}

func cmdFeedback(ctx context.Context, args []string, feedback string) error {
	fs := flag.NewFlagSet(feedback, flag.ContinueOnError)
	c := bindCommon(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := c.resolveDirs(); err != nil {
		return err
	}
	es, err := episodic.Open(filepath.Join(c.dataDir, "episodes.db"))
	if err != nil {
		return fmt.Errorf("open episodes db: %w", err)
	}
	defer es.Close()
	id, err := es.LatestID(ctx, c.agent, "")
	if err != nil {
		return fmt.Errorf("no recent turn to mark for agent %q: %w", c.agent, err)
	}
	if err := es.SetUserFeedback(ctx, id, feedback); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "marked episode %d as %q for agent %q\n", id, feedback, c.agent)
	return nil
}
