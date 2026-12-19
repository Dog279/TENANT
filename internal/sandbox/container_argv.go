package sandbox

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

type mount struct {
	host string
	ctr  string
	ro   bool
}

type containerSpec struct {
	image          string
	name           string
	trace          string
	instance       string
	run            string
	work           mount
	mounts         []mount
	aliases        []mount
	network        string
	envNames       []string
	limits         Limits
	command        string
	supervisor     []string
	supervisorFile mount
	argv           []string
	user           string
	root           *mappedRoot
	idFiles        []mount
	hostExists     func(string) bool
	witness        *refusalWitness
}

const (
	defaultMaxPIDs   = 256
	defaultMemoryMB  = 1024
	defaultCPUs      = "2"
	defaultTmpfsSize = "256m"

	sandboxHome     = "/home/sandbox"
	defaultHomeSize = "64m"

	sandboxUser = "65532:65532"
	sandboxUID  = 65532
)

func runUserIDs(user string) (uid, gid string, err error) {
	if user == "" {
		user = sandboxUser
	}
	uid, gid, ok := strings.Cut(user, ":")
	if !ok {
		return "", "", fmt.Errorf("run user %q is not uid:gid", user)
	}
	for _, id := range []string{uid, gid} {
		n, perr := strconv.ParseUint(id, 10, 31)
		if perr != nil || strconv.FormatUint(n, 10) != id {
			return "", "", fmt.Errorf("run user %q is not two plain numbers", user)
		}
		if n == 0 {
			return "", "", fmt.Errorf("run user %q is root or the root group; a sandboxed command never runs as either", user)
		}
	}
	return uid, gid, nil
}

const deadlineGrace = 5 * time.Second

func buildRunArgv(s containerSpec) ([]string, error) {
	if s.image == "" {
		return nil, fmt.Errorf("no image")
	}
	if err := validImageRef(s.image); err != nil {
		return nil, err
	}
	if s.name == "" {
		return nil, fmt.Errorf("no container name")
	}
	if s.network != "none" && s.network != sandboxNetwork {
		return nil, fmt.Errorf("network %q is not none or %s", s.network, sandboxNetwork)
	}
	if s.work.host == "" || s.work.ctr == "" {
		return nil, fmt.Errorf("no work mount")
	}
	uid, gid, err := runIdentity{user: s.user, root: s.root}.ids()
	if err != nil {
		return nil, err
	}

	a := []string{"run", "--rm", "-i", "--pull", "never", "--name", s.name,
		"--label", labelSandbox + "=1"}
	if s.trace != "" {
		a = append(a, "--label", labelTrace+"="+labelValue(s.trace))
	}
	if s.instance != "" {
		a = append(a, "--label", labelInstance+"="+labelValue(s.instance))
	}
	if s.run != "" {
		a = append(a, "--label", labelRun+"="+labelValue(s.run))
	}

	a = append(a, "--read-only", "--tmpfs", "/tmp:rw,nosuid,nodev,size="+defaultTmpfsSize,
		"--tmpfs", sandboxHome+":rw,nosuid,nodev,size="+defaultHomeSize+",mode=0700,uid="+uid+",gid="+gid)

	warg, err := mountArg(s.work)
	if err != nil {
		return nil, fmt.Errorf("work mount: %w", err)
	}
	a = append(a, "--mount", warg, "-w", s.work.ctr)

	for _, m := range append(append([]mount(nil), s.mounts...), s.aliases...) {
		marg, err := mountArg(m)
		if err != nil {
			return nil, fmt.Errorf("mount %s: %w", m.host, err)
		}
		a = append(a, "--mount", marg)
	}
	if s.supervisor != nil {
		f := s.supervisorFile
		if f.host == "" || f.ctr != supervisorInContainer || !f.ro {
			return nil, fmt.Errorf("supervisor: its binary must be mounted read-only at %s", supervisorInContainer)
		}
		marg, err := mountArg(f)
		if err != nil {
			return nil, fmt.Errorf("supervisor mount: %w", err)
		}
		a = append(a, "--mount", marg)
	}
	for _, f := range s.idFiles {
		if (s.user == "" && s.root == nil) || f.host == "" || !f.ro || (f.ctr != passwdInContainer && f.ctr != groupInContainer) {
			return nil, fmt.Errorf("id files: a read-only passwd and group only, and only for a run user other than the image's")
		}
		marg, err := mountArg(f)
		if err != nil {
			return nil, fmt.Errorf("id file mount: %w", err)
		}
		a = append(a, "--mount", marg)
	}

	a = append(a, "--user", uid+":"+gid, "--cap-drop", "ALL", "--security-opt", "no-new-privileges")

	a = append(a, "--runtime", "runc")

	pids := s.limits.MaxPIDs
	if pids <= 0 {
		pids = defaultMaxPIDs
	}
	memMB := s.limits.MemoryBytes >> 20
	if memMB <= 0 {
		memMB = defaultMemoryMB
	}
	mem := strconv.FormatInt(memMB, 10) + "m"
	a = append(a, "--pids-limit", strconv.Itoa(pids),
		"--memory", mem, "--memory-swap", mem,
		"--cpus", defaultCPUs,
		"--ulimit", "core=0", "--ulimit", "nofile=1024:4096")
	if s.limits.CPU > 0 {
		secs := strconv.FormatInt(int64((s.limits.CPU+time.Second-1)/time.Second), 10)
		a = append(a, "--ulimit", "cpu="+secs+":"+secs)
	}

	a = append(a, "--network", s.network)
	if s.supervisor == nil {
		a = append(a, "--init")
	}
	a = append(a, "--log-driver", "none")

	for _, n := range s.envNames {
		if !validEnvName(n) {
			return nil, fmt.Errorf("invalid env name %q", n)
		}
		a = append(a, "-e", n)
	}
	a = append(a, "-e", "HOME="+sandboxHome, "-e", "TMPDIR=/tmp", "-e", "USER="+sandboxUserName, "-e", "LOGNAME="+sandboxUserName)

	a = append(a, s.image)
	if s.root != nil {
		a = append(a, mappedRootArgv(s.root)...)
	}
	if s.supervisor != nil {
		if len(s.supervisor) != 3 {
			return nil, fmt.Errorf("supervisor: want anchor, seconds and misses")
		}
		a = append(a, supervisorInContainer)
		a = append(a, s.supervisor...)
		if len(s.argv) > 0 {
			return append(a, s.argv...), nil
		}
	} else if len(s.argv) > 0 {
		return nil, fmt.Errorf("an argv job needs its supervisor")
	}
	if s.limits.Wall > 0 {
		secs := int64((s.limits.Wall + deadlineGrace + time.Second - 1) / time.Second)
		a = append(a, "timeout", "-s", "KILL", strconv.FormatInt(secs, 10))
	}
	a = append(a, "sh", "-c", s.command)
	return a, nil
}

func mountArg(m mount) (string, error) {
	for _, p := range []string{m.host, m.ctr} {
		if strings.ContainsAny(p, "\x00\n\r") {
			return "", fmt.Errorf("path contains a control character: %q", p)
		}
	}
	parts := []string{"type=bind", csvField("src=" + m.host), csvField("dst=" + m.ctr)}
	if m.ro {
		parts = append(parts, "readonly")
	}
	return strings.Join(parts, ","), nil
}

func csvField(s string) string {
	if strings.ContainsAny(s, ",\" ") {
		return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
	}
	return s
}

func labelValue(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		case r == '-' || r == '_' || r == '.' || r == ':':
			return r
		default:
			return '-'
		}
	}, s)
	if len(s) > 128 {
		s = s[:128]
	}
	return s
}

func validImageRef(ref string) error {
	if strings.ContainsAny(ref, " \t\n\r\"'") {
		return fmt.Errorf("image reference has whitespace or quotes: %q", ref)
	}
	if strings.HasPrefix(ref, "-") {
		return fmt.Errorf("image reference must not start with '-': %q", ref)
	}
	return nil
}

var forbiddenRunFlags = []string{
	"--privileged", "--privileged=true", "--cap-add",
	"--device", "--device-cgroup-rule", "--gpus",
	"--pid", "--pid=host", "--ipc", "--ipc=host", "--uts", "--uts=host",
	"--net", "--net=host", "--network=host", "--userns", "--userns=host",
	"--cgroupns", "--cgroupns=host", "--cgroup-parent",
	"--use-api-socket", "--oom-kill-disable", "--restart",
	"-p", "-P", "--publish", "--publish-all",
	"-v", "--volume",
	"-t", "--tty",
	"--runtime=nvidia", "--runtime=runsc",
}

var forbiddenRunSubstrings = []string{
	"unconfined",
	"label=disable",
	"docker.sock", "/var/run/docker", "/run/docker",
	"container:",
	"host.docker.internal",
	"--add-host", "--dns", "--security-opt=",
}
