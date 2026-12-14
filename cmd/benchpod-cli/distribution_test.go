package main

import (
	"bytes"
	"encoding/json"
	"github.com/spf13/cobra"
	"os"
	"path/filepath"
	"testing"
)

func TestCursorMerge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	original := []byte("{\"mcpServers\":{\"keep\":{}},\"untouched\":true}")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	config := map[string]any{"command": "demo"}
	if err := addCursor(path, "benchpod-managed", config); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		MCPServers map[string]any
		Untouched  bool
	}
	if json.Unmarshal(data, &doc) != nil || len(doc.MCPServers) != 2 || !doc.Untouched {
		t.Fatal("lost existing configuration")
	}
	if addCursor(path, "benchpod-managed", config) == nil {
		t.Fatal("overwrote existing entry")
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if addCursor(path, "x", config) == nil {
		t.Fatal("discarded invalid existing document")
	}
}
func TestClientDryRun(t *testing.T) {
	for _, client := range []string{"claude", "codex", "cursor"} {
		c := &cobra.Command{}
		var b bytes.Buffer
		c.SetOut(&b)
		if e := registerClient(c, client, "/cli path", "/private home", true); e != nil {
			t.Fatal(e)
		}
		if !json.Valid(b.Bytes()) || !bytes.Contains(b.Bytes(), []byte("/cli path")) {
			t.Fatal(b.String())
		}
	}
}
func TestProfileNeverEntersWizard(t *testing.T) {
	t.Setenv("BENCHPOD_DIST_HOME", t.TempDir())
	t.Setenv("BENCHPOD_DIST_KEY", "")
	for _, a := range [][]string{{"--from", "./feed"}, {"--developer", "--ai"}, {"--all", "--ssid", "network"}, {"--all"}} {
		c := newSetupCmd(&globalFlags{})
		c.SilenceUsage = true
		c.SilenceErrors = true
		c.SetArgs(a)
		if err := c.Execute(); err == nil {
			t.Fatal("missing validation", a)
		}
	}
}
