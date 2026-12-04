package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentMalformedHookDiagnosticVisibleWithoutBlocking(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	code, out, stderr := invoke(t, home, []string{"agent", "hook", "--agent", "codex", "--workspace", "demo", "--event", "stop"}, `{"PRIVATE_PAYLOAD_SECRET":`)
	if code != 0 || !strings.Contains(out, `"continue":true`) || strings.Contains(stderr, "PRIVATE_PAYLOAD_SECRET") {
		t.Fatal(code, out, stderr)
	}
	config := filepath.Join(t.TempDir(), "hooks.json")
	code, out, stderr = invoke(t, home, []string{"agent", "status", "--agent", "codex", "--config", config}, "")
	if code != 0 || !strings.Contains(out, "invalid_payload") || strings.Contains(out, "PRIVATE_PAYLOAD_SECRET") {
		t.Fatal(code, out, stderr)
	}
	code, out, stderr = invoke(t, home, []string{"doctor", "--json"}, "")
	if code != 0 || !strings.Contains(out, "invalid_payload") || strings.Contains(out, "PRIVATE_PAYLOAD_SECRET") {
		t.Fatal(code, out, stderr)
	}
	if e := os.WriteFile(filepath.Join(home, "config.json"), []byte("invalid config"), 0600); e != nil {
		t.Fatal(e)
	}
	code, out, stderr = invoke(t, home, []string{"doctor", "--json"}, "")
	if code != 0 || !strings.Contains(out, "invalid_payload") || !strings.Contains(out, "runtimeError") {
		t.Fatal("invalid runtime config hid actionable hook diagnostics", code, out, stderr)
	}
	if e := os.WriteFile(config, []byte("PRIVATE_NATIVE_CONFIG invalid"), 0600); e != nil {
		t.Fatal(e)
	}
	code, out, stderr = invoke(t, home, []string{"agent", "status", "--agent", "codex", "--config", config}, "")
	if code != 0 || !strings.Contains(out, "invalid_payload") || !strings.Contains(out, "configurationError") || strings.Contains(out, "PRIVATE_NATIVE_CONFIG") {
		t.Fatal("invalid native config hid safe diagnostics", code, out, stderr)
	}
}

func TestAgentMalformedExtractorHookSkipsWithoutState(t *testing.T) {
	t.Setenv("LORE_EXTRACTOR", "1")
	home := t.TempDir()
	code, out, stderr := invoke(t, home, []string{"agent", "hook", "--agent", "codex", "--workspace", "demo", "--event", "stop"}, "malformed")
	if code != 0 || !strings.Contains(out, `"continue":true`) || stderr != "" {
		t.Fatal(code, out, stderr)
	}
	if _, err := os.Stat(filepath.Join(home, "runtime.sqlite")); !os.IsNotExist(err) {
		t.Fatal("extractor created hook state", err)
	}
}
