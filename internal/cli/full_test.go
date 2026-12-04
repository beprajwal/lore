package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeAgentRouteAndEmptySync(t *testing.T) {
	h := t.TempDir()
	root := t.TempDir()
	code, out, stderr := invoke(t, h, []string{"agent", "install", "--agent", "codex", "--workspace", "demo", "--root", root, "--config", filepath.Join(t.TempDir(), "hooks.json"), "--executable", "/usr/local/bin/lore"}, "")
	if code != 0 || !json.Valid([]byte(out)) {
		t.Fatalf("agent route %d %s %s", code, out, stderr)
	}
	code, out, stderr = invoke(t, h, []string{"sync"}, "")
	if code != 0 || strings.TrimSpace(out) != "[]" {
		t.Fatalf("empty sync %d %s %s", code, out, stderr)
	}
}

func TestProviderOptionsRejectCredentialsAndSourceRetrieval(t *testing.T) {
	h := t.TempDir()
	code, _, stderr := invoke(t, h, []string{"read-slack", "--options", `{"token":"must-not-be-stored"}`}, `{"kind":"url","resource":"https://example.slack.com/archives/C123/p1700000000000000"}`)
	if code == 0 || strings.Contains(stderr, "must-not-be-stored") {
		t.Fatalf("unsafe options %d %s", code, stderr)
	}
	if code, _, stderr := invoke(t, h, []string{"doctor", "--json"}, ""); code != 0 {
		t.Fatal(stderr)
	}
	if err := os.WriteFile(filepath.Join(h, "config.json"), []byte(`{"connectors":[{"id":"bad","provider":"custom","workspace":"demo"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := invoke(t, h, []string{"sync"}, ""); code == 0 {
		t.Fatal("invalid custom connector accepted")
	}
}
