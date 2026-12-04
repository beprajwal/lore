package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentHookInstallPreservesSettingsAndIsIdempotent(t *testing.T) {
	for _, agent := range []string{"codex", "claude", "antigravity"} {
		t.Run(agent, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(t.TempDir(), "settings.json")
			original := `{"permissions":{"allow":["Read"]},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"existing-hook"}]}]}}`
			if agent == "antigravity" {
				original = `{"existing":{"Stop":[{"type":"command","command":"existing-hook"}]}}`
			}
			os.WriteFile(path, []byte(original), 0600)
			options := AgentHookInstallOptions{Agent: agent, ConfigPath: path, Executable: "/tmp/lore executable", Home: t.TempDir(), Workspace: "work", Roots: []string{root}}
			first, err := InstallAgentHooks(options)
			if err != nil {
				t.Fatal(err)
			}
			if first.Backup == "" {
				t.Fatal("missing backup")
			}
			b, _ := os.ReadFile(first.Backup)
			if string(b) != original {
				t.Fatal("backup changed")
			}
			if _, err = InstallAgentHooks(options); err != nil {
				t.Fatal(err)
			}
			b, _ = os.ReadFile(path)
			var config map[string]any
			if json.Unmarshal(b, &config) != nil {
				t.Fatal("invalid JSON")
			}
			if strings.Count(string(b), "LORE_AGENT_HOOK=1") != 2 || !strings.Contains(string(b), "existing-hook") {
				t.Fatalf("invalid merge: %s", b)
			}
			status, err := AgentHookStatus(agent, path)
			if err != nil || !status.Installed {
				t.Fatalf("%+v %v", status, err)
			}
		})
	}
}
func TestAgentInstallRejectsSymlinksAndMalformedConfig(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "settings.json")
	os.WriteFile(target, []byte("not json"), 0600)
	options := AgentHookInstallOptions{Agent: "claude", ConfigPath: target, Executable: "/tmp/lore", Home: dir, Workspace: "work", Roots: []string{dir}}
	if _, err := InstallAgentHooks(options); err == nil {
		t.Fatal("malformed config overwritten")
	}
	link := filepath.Join(dir, "link.json")
	os.Symlink(target, link)
	options.ConfigPath = link
	if _, err := InstallAgentHooks(options); err == nil {
		t.Fatal("symlink followed")
	}
}
