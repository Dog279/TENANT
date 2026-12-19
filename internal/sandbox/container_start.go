package sandbox

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

func (b *containerBackend) Start(ctx context.Context, argv []string, pol Policy) (*Process, error) {
	if len(argv) == 0 {
		return nil, fmt.Errorf("container: empty command")
	}
	bin, err := b.resolvedBin()
	if err != nil {
		return nil, fmt.Errorf("container: %s CLI not found: %w", b.bin(), err)
	}
	spec, err := b.specFor(Command{Args: argv, Surface: "mcp"}, pol)
	if err != nil {
		return nil, err
	}
	b.settledIdentity(ctx).apply(&spec)
	base, err := buildRunArgv(spec)
	if err != nil {
		return nil, err
	}
	base = trimTrailingShell(base, spec.image)
	full := append(base, argv...)

	c := exec.Command(bin, full...)
	if pol.WorkDir != "" {
		c.Dir = ""
	}
	release := func() { _ = b.reap(spec.name) }
	return startProcess(c, pol.Stderr, nil, nil, release)
}

func trimTrailingShell(argv []string, image string) []string {
	for i, a := range argv {
		if a == image {
			return argv[:i+1]
		}
	}
	return argv
}

var _ = strings.TrimSpace
