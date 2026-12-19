package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
)

const codesignTool = "/usr/bin/codesign"

var signsBinaries = runtime.GOOS == "darwin"

type codeSignature struct {
	Runtime bool   `json:"hardened_runtime"`
	Kind    string `json:"kind"`
}

var (
	codeFlagsRe = regexp.MustCompile(`(?m)^CodeDirectory [^\n]*\bflags=0x[0-9a-fA-F]+\(([^)\n]*)\)`)
	authorityRe = regexp.MustCompile(`(?m)^Authority=([^\r\n]+)`)
)

func parseSignature(out string, err error) codeSignature {
	m := codeFlagsRe.FindStringSubmatch(out)
	if err != nil || m == nil {
		if strings.Contains(out, "not signed at all") {
			return codeSignature{Kind: "not signed"}
		}
		why, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
		if why = strings.TrimSpace(why); why == "" && err != nil {
			why = err.Error()
		}
		if len(why) > 200 {
			why = why[:200]
		}
		return codeSignature{Kind: "its signature could not be read: " + why}
	}
	flags := strings.Split(m[1], ",")
	sig := codeSignature{Runtime: slices.Contains(flags, "runtime")}
	switch a := authorityRe.FindStringSubmatch(out); {
	case slices.Contains(flags, "linker-signed"):
		sig.Kind = "ad hoc, by the Go linker"
	case slices.Contains(flags, "adhoc"):
		sig.Kind = "ad hoc, signed on this machine"
	case a != nil && strings.TrimSpace(a[1]) != "":
		sig.Kind = strings.TrimSpace(a[1])
	default:
		sig.Kind = "signed with a certificate"
	}
	return sig
}

func readSignature(ctx context.Context, path string) codeSignature {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return parseSignature(runCmd(ctx, codesignTool, "-dvv", path))
}

func signHardened(ctx context.Context, path string) error {
	sctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if out, err := runCmd(sctx, codesignTool, "--force", "--sign", "-", "--options", "runtime", path); err != nil {
		return cmdErr("codesign --sign", out, err)
	}
	if sig := readSignature(ctx, path); !sig.Runtime {
		return fmt.Errorf("codesign ran, but the hardened-runtime flag is not on %s (%s)", path, sig.Kind)
	}
	return nil
}

func installHardened(ctx context.Context, exe string) error {
	if readSignature(ctx, exe).Runtime {
		return nil
	}
	tmp := exe + ".signing"
	if err := copyExecutable(exe, tmp); err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := signHardened(ctx, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, exe)
}

func copyExecutable(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())

	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	_, err = io.Copy(out, in)
	return err
}

func unsignedNote(exe string, why error) string {
	return fmt.Sprintf("warning: %s could not be signed with the hardened runtime (%v). It is left as it was: a debugger is kept out by PT_DENY_ATTACH at start alone (attach denied, not verified). `tenant doctor` shows it", exe, why)
}
