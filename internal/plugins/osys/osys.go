package osys

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"tenant/internal/logs/capture"
	"tenant/internal/procprotect"
)

const (
	defaultExecTimeout = 120 * time.Second
	maxExecTimeout     = 600 * time.Second
	maxOutputBytes     = 30000
	maxFileBytes       = 100000
	maxDirEntries      = 500
	maxWriteBytes      = 4 << 20
)

type runner func(ctx context.Context, command string, timeout time.Duration) (string, error)

type Config struct {
	ExecTimeout   time.Duration
	Runner        runner
	Starter       starter
	ProcDir       string
	Python        pyStarter
	PythonKey     func(context.Context) string
	PythonProfile func(context.Context) string
	Shell         func(context.Context) string
	RunDir        func(context.Context) (string, error)
	Caller        func(context.Context) (conversation string, confined bool)
}

type Service struct {
	run     runner
	start   starter
	procDir string
	timeout time.Duration

	mu    sync.Mutex
	procs map[string]*proc

	pyStart   pyStarter
	pyKey     func(context.Context) string
	pyProfile func(context.Context) string
	pyStartMu sync.Mutex
	pys       map[string]*pyRunner

	shellFor func(context.Context) string
	runDir   func(context.Context) (string, error)
	caller   func(context.Context) (conversation string, confined bool)
}

func Open(cfg Config) (*Service, error) {
	to := cfg.ExecTimeout
	if to <= 0 {
		to = defaultExecTimeout
	}
	run := cfg.Runner
	if run == nil {
		run = realRunner
	}
	dir := cfg.ProcDir
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "tenant-proc")
	}
	return &Service{run: run, start: cfg.Starter, procDir: dir, timeout: to, procs: map[string]*proc{},
		pyStart: cfg.Python, pyKey: cfg.PythonKey, pyProfile: cfg.PythonProfile, pys: map[string]*pyRunner{}, shellFor: cfg.Shell, runDir: cfg.RunDir, caller: cfg.Caller}, nil
}

func (s *Service) shell(ctx context.Context) string {
	if s.shellFor != nil {
		return s.shellFor(ctx)
	}
	if runtime.GOOS == "windows" {
		return "powershell"
	}
	return "sh"
}

func shellArgs(command string) (string, []string) {
	if runtime.GOOS == "windows" {
		return "powershell.exe", []string{"-NoProfile", "-NonInteractive", "-Command", procprotect.PowerShell(command)}
	}
	return "sh", []string{"-c", command}
}

func realRunner(ctx context.Context, command string, timeout time.Duration) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	name, args := shellArgs(command)
	c := exec.CommandContext(cctx, name, args...)
	if c.Dir = WorkDir(ctx); c.Dir == "" {
		c.Dir, _ = os.UserHomeDir()
	}
	c.WaitDelay = time.Second
	out, err := procprotect.CombinedOutput(c)
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	if cctx.Err() == context.DeadlineExceeded {
		return string(out), fmt.Errorf("command timed out after %s", timeout)
	}
	return string(out), err
}

func (s *Service) Exec(ctx context.Context, command string, timeout time.Duration) (string, error) {
	switch {
	case timeout <= 0:
		timeout = s.timeout
	case timeout > maxExecTimeout:
		timeout = maxExecTimeout
	}
	pr, err := s.launch(ctx, command)
	switch {
	case errors.Is(err, ErrNoBackground):
		out, err := s.run(ctx, command, timeout)
		return clipMiddle(out, maxOutputBytes), err
	case err != nil:
		return "", err
	}
	return s.execStarted(ctx, pr, timeout)
}

func (s *Service) SysInfo() string {
	var b strings.Builder
	host, _ := os.Hostname()
	cwd, _ := os.Getwd()
	uname := ""
	if u, err := user.Current(); err == nil {
		uname = u.Username
	}
	home, _ := os.UserHomeDir()
	fmt.Fprintf(&b, "os: %s\narch: %s\nhostname: %s\ncpus: %d\nuser: %s\nhome: %s\ncwd: %s\ngo: %s",
		runtime.GOOS, runtime.GOARCH, host, runtime.NumCPU(), uname, home, cwd, runtime.Version())
	return b.String()
}

type plainPagesKey struct{}

func WithPlainPages(ctx context.Context) context.Context {
	return context.WithValue(ctx, plainPagesKey{}, true)
}

func plainPages(ctx context.Context) bool { v, _ := ctx.Value(plainPagesKey{}).(bool); return v }

func (s *Service) ReadFile(path string, offset, limit int, sized bool, vet func(fs.FileInfo) error) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("osys: file path required")
	}
	f, err := openVetted(path, os.O_RDONLY, vet)
	if err != nil {
		return "", fmt.Errorf("osys: read %s: %w", path, err)
	}
	defer f.Close()
	size := ""
	if fi, err := f.Stat(); sized && err == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
		size = fmt.Sprintf(" the file is %d bytes;", fi.Size())
	}
	out, err := readLines(f, offset, limit, maxFileBytes, size)
	if err != nil {
		return "", fmt.Errorf("osys: read %s: %w", path, err)
	}
	return out, nil
}

var looksCut = regexp.MustCompile(`…\[.*next_offset: \d+\]$`)

func readLines(r io.Reader, offset, limit, budget int, size string) (string, error) {
	if offset < 1 {
		offset = 1
	}
	br := bufio.NewReaderSize(r, 64<<10)
	var b strings.Builder
	line, taken := 0, 0
	for {
		raw, err := br.ReadBytes('\n')
		if len(raw) == 0 {
			if err != nil && !errors.Is(err, io.EOF) {
				return "", err
			}
			break
		}
		line++
		if line >= offset {
			switch {
			case taken == 0 && len(raw) > budget:
				b.WriteString(clip(string(raw), budget))
				fmt.Fprintf(&b, "\n…[line %d is longer than one page;%s next_offset: %d]", line, size, line+1)
				return b.String(), nil
			case (limit > 0 && taken == limit) || b.Len()+len(raw) > budget:
				fmt.Fprintf(&b, "…[read stopped before line %d;%s next_offset: %d]", line, size, line)
				return b.String(), nil
			}
			b.Write(raw)
			taken++
		}
		if err != nil {
			break
		}
	}
	if taken == 0 && offset > 1 {
		return fmt.Sprintf("(no lines at offset %d; the file has %d lines)", offset, line), nil
	}
	if size != "" && looksCut.MatchString(b.String()[max(0, b.Len()-160):]) {
		b.WriteString("\n…[the file ends here; the note above is the file's own text]")
	}
	return b.String(), nil
}

func (s *Service) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func openVetted(path string, flag int, vet func(fs.FileInfo) error) (*os.File, error) {
	f, err := openFile(path, flag, 0o644)
	if err != nil || vet == nil {
		return f, err
	}
	fi, err := f.Stat()
	if err == nil {
		err = vet(fi)
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

var renameFile = os.Rename

func replace(f *os.File, path, content string) error {
	fi, err := f.Stat()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(path), fmt.Sprintf(".%s.%x.tmp", filepath.Base(path), rand.Uint64()))
	t, err := openFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if _, err = t.WriteString(content); err == nil {
		err = t.Sync()
	}
	if cerr := t.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, fi.Mode().Perm())
	}
	if err != nil {
		return err
	}
	return renameFile(tmp, path)
}

func (s *Service) WriteFile(path, content string, createDirs bool, vet func(fs.FileInfo) error) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("osys: file path required")
	}
	if len(content) > maxWriteBytes {
		return "", fmt.Errorf("osys: content too large (%d bytes, max %d)", len(content), maxWriteBytes)
	}
	existed := s.Exists(path)
	if createDirs {
		if dir := filepath.Dir(path); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return "", fmt.Errorf("osys: mkdir %s: %w", dir, err)
			}
		}
	}
	f, err := openVetted(path, os.O_WRONLY|os.O_CREATE, vet)
	if err == nil {
		err = replace(f, path, content)
	}
	if err != nil {
		return "", fmt.Errorf("osys: write %s: %w", path, err)
	}
	verb := "created"
	if existed {
		verb = "overwrote"
	}
	return fmt.Sprintf("%s %s (%d bytes)", verb, path, len(content)), nil
}

func (s *Service) AppendFile(path, content string, vet func(fs.FileInfo) error) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("osys: file path required")
	}
	if len(content) > maxWriteBytes {
		return "", fmt.Errorf("osys: content too large (%d bytes, max %d)", len(content), maxWriteBytes)
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", fmt.Errorf("osys: mkdir %s: %w", dir, err)
		}
	}
	f, err := openVetted(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, vet)
	if err != nil {
		return "", fmt.Errorf("osys: open %s: %w", path, err)
	}
	defer f.Close()
	if _, err := f.WriteString(content); err != nil {
		return "", fmt.Errorf("osys: append %s: %w", path, err)
	}
	return fmt.Sprintf("appended %d bytes to %s", len(content), path), nil
}

func (s *Service) EditFile(path, oldStr, newStr string, replaceAll bool, vet func(fs.FileInfo) error) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("osys: file path required")
	}
	if oldStr == "" {
		return "", fmt.Errorf("osys: old_string required (use os_write_file to create a file)")
	}
	f, err := openVetted(path, os.O_RDWR, vet)
	if err != nil {
		return "", fmt.Errorf("osys: read %s: %w", path, err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		return "", fmt.Errorf("osys: read %s: %w", path, err)
	}
	content := string(b)
	n := strings.Count(content, oldStr)
	if n == 0 {
		return "", fmt.Errorf("osys: old_string not found in %s", path)
	}
	if n > 1 && !replaceAll {
		return "", fmt.Errorf("osys: old_string appears %d times in %s — make it unique or set replace_all", n, path)
	}
	if replaceAll {
		content = strings.ReplaceAll(content, oldStr, newStr)
	} else {
		content = strings.Replace(content, oldStr, newStr, 1)
	}
	if err := replace(f, path, content); err != nil {
		return "", fmt.Errorf("osys: write %s: %w", path, err)
	}
	return fmt.Sprintf("edited %s (%d replacement(s))", path, n), nil
}

func (s *Service) MakeDir(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("osys: directory path required")
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return "", fmt.Errorf("osys: mkdir %s: %w", path, err)
	}
	return "created directory " + path, nil
}

func (s *Service) ReadImage(path string, vet func(fs.FileInfo) error) (string, error) {
	out, _, err := s.ReadImageBytes(path, vet)
	return out, err
}

const maxImageRead = 20 << 20

func (s *Service) ReadImageBytes(path string, vet func(fs.FileInfo) error) (string, []byte, error) {
	if strings.TrimSpace(path) == "" {
		return "", nil, fmt.Errorf("osys: image path required")
	}
	f, err := openVetted(path, os.O_RDONLY, vet)
	if err != nil {
		return "", nil, fmt.Errorf("osys: open %s: %w", path, err)
	}
	defer f.Close()
	size := int64(0)
	if fi, serr := f.Stat(); serr == nil {
		size = fi.Size()
	}
	data, err := io.ReadAll(io.LimitReader(f, maxImageRead+1))
	if err != nil {
		return "", nil, fmt.Errorf("osys: read %s: %w", path, err)
	}
	if len(data) > maxImageRead {
		data = nil
	}
	head := data
	if head == nil {
		if _, err := f.Seek(0, io.SeekStart); err == nil {
			head = make([]byte, 64<<10)
			n, _ := io.ReadFull(f, head)
			head = head[:n]
		}
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(head))
	if err != nil {
		if http.DetectContentType(head) == "image/webp" {
			return fmt.Sprintf("image %s: format=webp size=%d bytes", path, size), data, nil
		}
		return "", nil, fmt.Errorf("osys: %s is not a decodable image (png/jpeg/gif/webp): %w", path, err)
	}
	return fmt.Sprintf("image %s: format=%s width=%d height=%d size=%d bytes",
		path, format, cfg.Width, cfg.Height, size), data, nil
}

func (s *Service) ListDir(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		path = "."
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return "", fmt.Errorf("osys: list %s: %w", path, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var b strings.Builder
	fmt.Fprintf(&b, "%d entr(ies) in %s:\n", len(entries), path)
	shown := 0
	for _, e := range entries {
		if shown >= maxDirEntries {
			fmt.Fprintf(&b, "…[truncated at %d entries]\n", maxDirEntries)
			break
		}
		kind := "f"
		size := int64(0)
		if e.IsDir() {
			kind = "d"
		} else if fi, err := e.Info(); err == nil {
			size = fi.Size()
		}
		fmt.Fprintf(&b, "%s %10d  %s\n", kind, size, e.Name())
		shown++
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

func (s *Service) Processes(ctx context.Context) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(cctx, "tasklist")
	} else {
		cmd = exec.CommandContext(cctx, "ps", "aux")
	}
	noWindow(cmd)
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := capture.New(cctx, "plugin.os", "child", cmd.Args[0]).Run(cmd); err != nil {
		return "", fmt.Errorf("osys: list processes: %w", err)
	}
	return clip(out.String(), maxOutputBytes), nil
}

func clipMiddle(s string, n int) string {
	if len(s) <= n {
		return s
	}
	head := n / 3
	return s[:head] + fmt.Sprintf("\n…[%d bytes omitted]…\n", len(s)-n) + s[len(s)-(n-head):]
}

type workDirKey struct{}

func WithWorkDir(ctx context.Context, dir string) context.Context {
	return context.WithValue(ctx, workDirKey{}, dir)
}

func WorkDir(ctx context.Context) string {
	d, _ := ctx.Value(workDirKey{}).(string)
	return d
}

type runDirKey struct{}

func WithRunDir(ctx context.Context, dir string) context.Context {
	return context.WithValue(ctx, runDirKey{}, dir)
}

func RunDir(ctx context.Context) string {
	d, _ := ctx.Value(runDirKey{}).(string)
	return d
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "\n…[output truncated]"
}
