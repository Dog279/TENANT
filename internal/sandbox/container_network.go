package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"tenant/internal/procprotect"
)

const sandboxNetwork = "tenant-sbx"

const (
	iccOption   = "com.docker.network.bridge.enable_icc"
	iccTemplate = `{{index .Options "` + iccOption + `"}}`
)

const networkCheckTTL = 10 * time.Minute

const fixNetwork = "remove the network (`docker network rm " + sandboxNetwork + "`); Tenant makes it again, with traffic between its containers off, on the next command that uses the network"

func (b *containerBackend) ensureNetwork(ctx context.Context) error {
	if b.cache.networkFresh() {
		return nil
	}
	icc, found, err := b.networkICC(ctx)
	if err != nil {
		return err
	}
	if !found {
		c, done, err := b.control(ctx, "creating the sandbox network", "network", "create",
			"--driver", "bridge", "-o", iccOption+"=false", "--label", labelSandbox+"=1", sandboxNetwork)
		if err != nil {
			return unavailable(err, fixEndpoint)
		}
		out, runErr := procprotect.CombinedOutput(c)
		createErr := done(runErr)
		icc, found, err = b.networkICC(ctx)
		if err != nil {
			return err
		}
		if !found {
			return unavailable(fmt.Errorf("could not create the sandbox network %s: %v: %s", sandboxNetwork, createErr, oneLine(string(out))), fixStartEngine)
		}
	}
	if icc != "false" {
		return unavailable(fmt.Errorf("a network named %s exists, but its containers can reach each other (%s=%q): it was not made by Tenant, or was changed", sandboxNetwork, iccOption, icc), fixNetwork)
	}
	b.cache.recordNetwork()
	return nil
}

func (b *containerBackend) networkICC(ctx context.Context) (icc string, found bool, err error) {
	c, done, err := b.control(ctx, "a network check", "network", "inspect", "--format", iccTemplate, sandboxNetwork)
	if err != nil {
		return "", false, unavailable(err, fixEndpoint)
	}
	out, runErr := procprotect.Output(c)
	if err := done(runErr); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return "", false, unavailable(err, fixStuckEngine)
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", false, nil
		}
		return "", false, unavailable(err, fixInstallEngine)
	}
	return strings.TrimSpace(string(out)), true, nil
}

func (c *probeCache) networkFresh() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.networkAt.IsZero() && c.clock().Sub(c.networkAt) < networkCheckTTL
}

func (c *probeCache) recordNetwork() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.networkAt = c.clock()
}
