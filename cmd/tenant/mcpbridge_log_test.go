package main

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"tenant/internal/plugins/mcpremote"
)

func TestMCPMemoryBridgeLogsAToolListChange(t *testing.T) {
	saved := runningCommand
	runningCommand = "mcp-memory"
	t.Cleanup(func() { runningCommand = saved })
	c := &commonFlags{cfgDir: t.TempDir(), dataDir: t.TempDir()}
	release := borrowCommandLog(c)
	if commandLog == nil {
		release()
		t.Fatal("the bridge's log book did not open")
	}
	hub := commandLog
	t.Cleanup(release)

	srv := mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "1"}, nil)
	add := func(name string) {
		srv.AddTool(&mcp.Tool{Name: name, Description: name, InputSchema: json.RawMessage(`{"type":"object"}`)},
			func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return &mcp.CallToolResult{}, nil
			})
	}
	add("first")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	_, closeConn, err := mcpremote.OpenStdio(ctx, mcpremote.StdioConfig{Label: "mcp:bridged", Connect: func(ctx context.Context) (io.ReadCloser, io.WriteCloser, error) {
		clientR, serverW := io.Pipe()
		serverR, clientW := io.Pipe()
		go func() { _ = srv.Run(ctx, &mcp.IOTransport{Reader: serverR, Writer: serverW}) }()
		return clientR, clientW, nil
	}}, false, mcpremote.Policy{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeConn)
	add("second")
	root := c.logsRoot()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		_ = hub.Flush()
		if line := logLineWith(root, "changed its tools"); line != "" {
			if !strings.Contains(line, "second") {
				t.Fatalf("the change line does not name the new tool: %q", line)
			}
			return
		}
		if time.Now().After(deadline) {
			var files []string
			_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, _ error) error { files = append(files, p); return nil })
			t.Fatalf("no mcp/1002 line under %s while the bridge ran: %v %q", root, files, logLineWith(root, "Connected"))
		}
	}
}

func logLineWith(root, text string) string {
	var found string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".log") || found != "" {
			return nil
		}
		b, _ := os.ReadFile(path)
		for _, line := range strings.Split(string(b), "\n") {
			if strings.Contains(line, text) {
				found = line
			}
		}
		return nil
	})
	return found
}
