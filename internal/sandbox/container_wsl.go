package sandbox

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"unicode/utf16"
)

var probeWSL func(context.Context) (wsl, kernel string) = probeWSLOS

var desktopVersionProbe = desktopVersionOS

const (
	minWSLVersion    = "2.7.10"
	latestWSLVersion = "2.7.14"
	minWSLKernel     = "6.18.40"
)

func decodeConsoleOutput(b []byte) string {
	if len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE {
		b = b[2:]
	} else if !looksUTF16LE(b) {
		return string(b)
	}
	if len(b)%2 == 1 {
		b = b[:len(b)-1]
	}
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
	}
	return string(utf16.Decode(u))
}

func looksUTF16LE(b []byte) bool {
	if len(b) < 4 {
		return false
	}
	nulOdd, nulEven := 0, 0
	for i := 0; i+1 < len(b) && i < 256; i += 2 {
		if b[i] == 0 {
			nulEven++
		}
		if b[i+1] == 0 {
			nulOdd++
		}
	}
	n := min(len(b), 256) / 2
	return nulOdd*2 >= n && nulEven*4 < n
}

func parseWSLVersion(out string) (wsl, kernel string) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "wsl version":
			wsl = v
		case "kernel version":
			kernel = v
		}
	}
	return wsl, kernel
}

func checkWSLFloors(wsl, kernel string) gateReport {
	var g gateReport
	if cmp, ok := compareVersions(wsl, minWSLVersion); !ok {
		g.warn = append(g.warn, fmt.Sprintf("WSL version %q could not be parsed; the floor %s was not checked", wsl, minWSLVersion))
	} else if cmp < 0 {
		g.refuse = append(g.refuse, fmt.Sprintf("WSL %s is below the floor %s; run `wsl --update`", wsl, minWSLVersion))
	} else if c, _ := compareVersions(wsl, latestWSLVersion); c < 0 {
		g.warn = append(g.warn, fmt.Sprintf("WSL %s is below the latest known release %s", wsl, latestWSLVersion))
	}
	if kernel == "" {
		g.warn = append(g.warn, "wsl --version printed no kernel line; the kernel floor was not checked")
		return g
	}
	if cmp, ok := compareVersions(kernel, minWSLKernel); !ok {
		g.warn = append(g.warn, fmt.Sprintf("WSL kernel %q could not be parsed; the floor %s was not checked", kernel, minWSLKernel))
	} else if cmp < 0 {
		g.refuse = append(g.refuse, fmt.Sprintf("WSL kernel %s predates the CVE-2026-53362 fix (%s); run `wsl --update`", kernel, minWSLKernel))
	}
	return g
}

func checkRunningKernel(installed, running string) gateReport {
	var g gateReport
	if running == "" {
		g.warn = append(g.warn, "the engine reported no kernel version; the running kernel was not checked against the floor "+minWSLKernel)
		return g
	}
	cmp, ok := compareVersions(running, minWSLKernel)
	if !ok {
		g.warn = append(g.warn, fmt.Sprintf("the engine's kernel %q could not be parsed; the floor %s was not checked against it", running, minWSLKernel))
		return g
	}
	if cmp < 0 {
		g.refuse = append(g.refuse, fmt.Sprintf("the WSL kernel the engine is running (%s) predates the CVE-2026-53362 fix (%s); run `wsl --update`, then `wsl --shutdown`, and start Docker Desktop again", running, minWSLKernel))
		return g
	}
	if installed != "" {
		if c, ok := compareVersions(running, installed); ok && c < 0 {
			g.warn = append(g.warn, fmt.Sprintf("WSL has kernel %s installed but the engine is still running %s; `wsl --shutdown`, then start Docker Desktop again, to run the installed one", installed, running))
		}
	}
	return g
}

func utf16Bytes(s string) []byte {
	var b bytes.Buffer
	b.Write([]byte{0xFF, 0xFE})
	for _, u := range utf16.Encode([]rune(s)) {
		b.WriteByte(byte(u))
		b.WriteByte(byte(u >> 8))
	}
	return b.Bytes()
}
