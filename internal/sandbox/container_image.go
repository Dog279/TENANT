package sandbox

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"tenant/internal/procprotect"
)

const baseImageRef = "debian:trixie-slim@sha256:a72b4433de1cf7d6bae0c4cee74d0547f58601a643b3375f070c51600d63b6b2"

const imageDockerfile = "FROM " + baseImageRef + `
RUN set -eux; \
    apt-get update; \
    DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        bash coreutils ca-certificates curl git jq python3; \
    rm -rf /var/lib/apt/lists/*; \
    groupadd -g 65532 sandbox; \
    useradd -u 65532 -g 65532 -M -d /home/sandbox -s /bin/bash sandbox; \
    install -d -o 65532 -g 65532 -m 0700 /home/sandbox; \
    find / -xdev -perm /6000 -type f -exec chmod a-s {} + || true
USER 65532:65532
`

func BuildImage(ctx context.Context, cli, tag string, progress func(string)) (string, error) {
	if cli == "" {
		cli = "docker"
	}
	if tag == "" {
		tag = defaultImage
	}
	c := exec.CommandContext(ctx, cli, "build", "-t", tag, "-")
	c.Stdin = strings.NewReader(imageDockerfile)
	var out strings.Builder
	if progress != nil {
		c.Stdout = lineWriter(progress)
		c.Stderr = lineWriter(progress)
	} else {
		c.Stdout = &out
		c.Stderr = &out
	}
	if err := procprotect.Run(c); err != nil {
		return "", fmt.Errorf("build %s: %w: %s", tag, err, oneLine(out.String()))
	}
	return imageID(ctx, cli, tag)
}

func VerifyImage(ctx context.Context, cli, tag string) (id string, err error) {
	if cli == "" {
		cli = "docker"
	}
	if tag == "" {
		tag = defaultImage
	}
	if err := imagePresent(exec.CommandContext(ctx, cli, "image", "inspect", tag)); err != nil {
		return "", fmt.Errorf("image %s is not built: run `tenant sandbox image build`", tag)
	}
	return imageID(ctx, cli, tag)
}

func imageID(ctx context.Context, cli, tag string) (string, error) {
	out, err := procprotect.Output(exec.CommandContext(ctx, cli, "image", "inspect", "--format", "{{.Id}}", tag))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func BaseImageRef() string { return baseImageRef }

func DefaultImageTag() string { return defaultImage }

type lineWriter func(string)

func (w lineWriter) Write(p []byte) (int, error) {
	w(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}
