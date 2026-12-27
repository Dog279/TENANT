package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tenant/internal/eval"
)

type fileNameGrader struct{ saw *string }

func (f fileNameGrader) GradeWork(_ context.Context, t *eval.Task, _ string, files []eval.RenderedFile) ([]eval.PointResult, error) {
	*f.saw = deliveredNames(eval.WorkOutcome{Files: files})
	var out []eval.PointResult
	for i, p := range t.Expected.Points {
		out = append(out, eval.PointResult{Point: p, Passed: i != 1, Why: "memo.md\nsays so"})
	}
	return out, nil
}

func TestCheckGrade(t *testing.T) {
	ctx, dataDir, saw := context.Background(), t.TempDir(), ""
	writeTestFile(t, checkFile(dataDir, checksProposed, "own-w"), "id: own-w\ncategory: own\nsubset: own\nmode: live\nprompt: Close March.\nwork: {}\nexpected:\n  points: [a, b, c]\n  hidden: [2, 3]\n")
	files := t.TempDir()
	for _, name := range []string{"memo.md", "sub/rows.csv", ".cache/x.md", "__pycache__/y.md"} {
		writeTestFile(t, filepath.Join(files, name), "text")
	}
	g := checkGrading{dataDir: dataDir, files: files, grader: func(*eval.Task) (eval.WorkGrader, error) { return fileNameGrader{&saw}, nil }}
	var out strings.Builder
	if err := g.run(ctx, &out, "own-w"); err != nil || saw != "memo.md sub/rows.csv" {
		t.Fatalf("graded %q, %v", saw, err)
	}
	if want := "PASS   1  memo.md says so\nFAIL   2  held back  memo.md says so\nPASS   3  held back  memo.md says so\npoints 2/3 (shown 1/1, held back 1/2)\n"; out.String() != want {
		t.Errorf("got\n%swant\n%s", out.String(), want)
	}

	out.Reset()
	g.json = true
	var points []eval.PointResult
	if err := g.run(ctx, &out, "own-w"); err != nil || json.Unmarshal([]byte(out.String()), &points) != nil || len(points) != 3 || points[0].Hidden || !points[2].Hidden {
		t.Errorf("json: %v\n%s", err, out.String())
	}

	for want, folder := range map[string]string{"holds no files": t.TempDir(), "is not a folder": filepath.Join(files, "memo.md"), "gone": filepath.Join(files, "gone")} {
		g.files = folder
		if err := g.run(ctx, &out, "own-w"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", folder, err, want)
		}
	}
}

func TestCheckGrade_CommandRefuses(t *testing.T) {
	dataDir, cfgDir, files := t.TempDir(), t.TempDir(), t.TempDir()
	writeOwnCheck(t, dataDir, checksOwn, "own-a")
	if err := os.WriteFile(filepath.Join(files, "memo.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		want string
		args []string
	}{
		{"is not a work check", []string{"own-a", "--files", files}},
		{"is not a work check", []string{"--files", files, "--json", "own-a"}},
		{"no check \"own-z\"", []string{"own-z", "--files", files}},
		{"usage:", []string{"own-a"}},
		{"usage:", []string{"--files", files}},
	} {
		args := append([]string{"check", "grade"}, append([]string{"--backend", "echo", "--data", dataDir, "--config", cfgDir}, tc.args...)...)
		if !strings.HasPrefix(tc.args[0], "-") {
			args = append([]string{"check", "grade"}, append(tc.args, "--backend", "echo", "--data", dataDir, "--config", cfgDir)...)
		}
		if err := cmdImprove(context.Background(), args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: %v, want %q", tc.args, err, tc.want)
		}
	}
}
