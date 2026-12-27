package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"tenant/internal/eval"
)

type checkGrading struct {
	dataDir string
	files   string
	json    bool
	grader  func(*eval.Task) (eval.WorkGrader, error)
}

func improveCheckGrade(ctx context.Context, args []string) error {
	id := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		id, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("improve check grade", flag.ContinueOnError)
	c := bindCommon(fs)
	var g checkGrading
	var jOpts qualityOpts
	fs.StringVar(&g.files, "files", "", "the folder of delivered files to grade")
	fs.BoolVar(&g.json, "json", false, "print the graded points as JSON")
	bindQualityModel(fs, &jOpts)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if id = cmp.Or(id, fs.Arg(0)); id == "" || g.files == "" {
		return errors.New(improveCheckUsage)
	}
	if err := c.resolve(); err != nil {
		return err
	}
	g.dataDir = c.dataDir
	g.grader = func(t *eval.Task) (eval.WorkGrader, error) {
		router, err := evalRouter(c, newLogger().With("source", "eval"))
		if err != nil {
			return nil, err
		}
		return qualityGrader(ctx, router, qualityForChecks(c, []*eval.Task{t}, jOpts, c.lc))
	}
	return g.run(ctx, os.Stdout, id)
}

func (g checkGrading) run(ctx context.Context, w io.Writer, id string) error {
	t, _, err := findCheck(g.dataDir, id, checksOwn, checksProposed)
	if err != nil {
		return err
	}
	if t.Work == nil {
		return fmt.Errorf("%s is not a work check: it is graded on an answer, not on files", t.ID)
	}
	if t.ByComparison() {
		return fmt.Errorf("%s has no points to grade: it is %s", t.ID, byComparison)
	}
	files, err := filesToGrade(g.files)
	if err != nil {
		return err
	}
	grader, err := g.grader(t)
	if err != nil {
		return err
	}
	points, err := grader.GradeWork(ctx, t, "", files)
	if err != nil {
		return err
	}
	t.MarkHidden(points)
	if g.json {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(points)
	}
	for i, p := range points {
		fmt.Fprintln(w, pointLine(i+1, p))
	}
	fmt.Fprintln(w, eval.PointsSummary(points))
	return nil
}

func filesToGrade(folder string) ([]eval.RenderedFile, error) {
	root, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return nil, err
	}
	if info, err := os.Stat(root); err != nil {
		return nil, err
	} else if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", folder)
	}
	files, left, err := deliveredFiles(root, "", nil)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%s holds no files to grade", folder)
	}
	return renderDelivered(root, files, left)
}

func pointLine(n int, p eval.PointResult) string {
	verdict, held := "FAIL", ""
	if p.Passed {
		verdict = "PASS"
	}
	if p.Hidden {
		held = "held back  "
	}
	return fmt.Sprintf("%s  %2d  %s%s", verdict, n, held, cut(strings.Join(strings.Fields(p.Why), " "), 160))
}
