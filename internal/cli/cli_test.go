package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func invoke(t *testing.T, home string, args []string, input string) (int, string, string) {
	t.Helper()
	var out, err bytes.Buffer
	code := Run(context.Background(), append([]string{"--home", home}, args...), strings.NewReader(input), &out, &err)
	return code, out.String(), err.String()
}
func TestArgumentErrors(t *testing.T) {
	h := t.TempDir()
	if c, _, _ := invoke(t, h, []string{"--help"}, ""); c != 0 {
		t.Fatal(c)
	}
	for _, args := range [][]string{{"init"}, {"context", "--workspace", "demo", "--budget", "NaN"}, {"status", "--stdin"}, {"unknown"}, {"init", "--workspace", "demo", "--workspace", "other"}, {"status", "extra"}} {
		if c, _, _ := invoke(t, h, args, ""); c == 0 {
			t.Fatalf("expected error: %v", args)
		}
	}
	if _, e := os.Stat(h); e != nil {
		t.Fatal(e)
	}
}
func TestStructuredQueueAndContext(t *testing.T) {
	h := t.TempDir()
	if c, _, e := invoke(t, h, []string{"init", "--workspace", "demo"}, ""); c != 0 {
		t.Fatal(e)
	}
	input := `{"workspace":"demo","source":{"kind":"note","resource":"meeting:1","content":"Mira accepted SQLite."},"records":[{"kind":"decision","title":"Storage","body":"Use SQLite.","decisionState":"accepted","decisionMaker":"Mira","acceptanceEvidence":"Mira accepted SQLite.","evidence":[{"quote":"Mira accepted SQLite."}]}]}`
	c, out, e := invoke(t, h, []string{"record", "--stdin"}, input)
	if c != 0 {
		t.Fatal(e)
	}
	var receipt map[string]any
	json.Unmarshal([]byte(out), &receipt)
	if receipt["state"] != "pending" {
		t.Fatal(out)
	}
	c, out, e = invoke(t, h, []string{"context", "--workspace", "demo", "--json"}, "")
	if c != 0 {
		t.Fatal(e)
	}
	var before map[string]any
	json.Unmarshal([]byte(out), &before)
	if before["processing"].(map[string]any)["pending"] != float64(1) {
		t.Fatal(out)
	}
	if c, _, e = invoke(t, h, []string{"process"}, ""); c != 0 {
		t.Fatal(e)
	}
	c, out, e = invoke(t, h, []string{"context", "--workspace", "demo", "--json"}, "")
	if c != 0 {
		t.Fatal(e)
	}
	var after struct {
		Records []struct {
			ID string `json:"id"`
		}
	}
	if e := json.Unmarshal([]byte(out), &after); e != nil || len(after.Records) != 1 {
		t.Fatal(out, e)
	}
	if c, out, e = invoke(t, h, []string{"history", after.Records[0].ID, "--workspace", "demo", "--json"}, ""); c != 0 || !strings.Contains(out, after.Records[0].ID) {
		t.Fatal(out, e)
	}
	if c, out, e = invoke(t, h, []string{"validate", "--workspace", "demo"}, ""); c != 0 {
		t.Fatal(out, e)
	}
}
func TestBadStdin(t *testing.T) {
	for _, input := range []string{"not JSON", "null", "{}", `{"workspace":"demo","source":{"kind":"note","resource":"x","content":"hello"}}`, `{} {}`} {
		if c, _, e := invoke(t, t.TempDir(), []string{"record", "--stdin"}, input); c == 0 {
			t.Fatal("expected error", input, e)
		}
	}
}
func TestHelpHasNoStateSideEffects(t *testing.T) {
	home := filepath.Join(t.TempDir(), "not-created")
	if c, _, e := invoke(t, home, []string{"--help"}, ""); c != 0 {
		t.Fatal(e)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatal("help created state")
	}
}
func TestInstallerGuardsAndNativeAssets(t *testing.T) {
	for _, agent := range []string{"claude", "codex", "opencode", "pi", "antigravity"} {
		t.Run(agent, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "agent")
			result, err := InstallAgent(agent, dest)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = os.Stat(result.Launcher); err != nil {
				t.Fatal(err)
			}
			skill, err := os.ReadFile(result.Skill)
			if err != nil || strings.Contains(string(skill), "@LORE_BIN@") {
				t.Fatal(err, string(skill))
			}
			p := exec.Command(result.Launcher, "-test.run=TestBinaryHelper", "--", "--help")
			p.Env = append(os.Environ(), "LORE_TEST_BINARY=1")
			p.Dir = t.TempDir()
			if output, err := p.CombinedOutput(); err != nil {
				t.Fatal(string(output), err)
			}
			var native string
			switch agent {
			case "claude":
				native = "commands/lore/context.md"
			case "opencode":
				native = "commands/lore-context.md"
			case "pi":
				native = "prompts/lore-context.md"
			case "antigravity":
				native = "skills/lore-context/SKILL.md"
			}
			if native != "" {
				if _, e := os.Stat(filepath.Join(dest, native)); e != nil {
					t.Fatal(e)
				}
			} else if _, e := os.Stat(filepath.Join(dest, "commands/lore/context.md")); !os.IsNotExist(e) {
				t.Fatal("Codex arbitrary slash commands installed")
			}
		})
	}
	dest := t.TempDir()
	external := t.TempDir()
	if e := os.Symlink(external, filepath.Join(dest, "bin")); e != nil {
		t.Fatal(e)
	}
	if _, e := InstallAgent("claude", dest); e == nil {
		t.Fatal("followed symlink")
	}
}

func TestAntigravityCommandSkills(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "agent's config")
	result, err := InstallAgent("antigravity", dest)
	if err != nil {
		t.Fatal(err)
	}
	if result.Mapping != "/lore-context" || len(result.Commands) != 4 {
		t.Fatalf("wrong mapping: %+v", result)
	}
	for i, name := range []string{"context", "remember", "capture", "history"} {
		want := filepath.Join(dest, "skills", "lore-"+name, "SKILL.md")
		if result.Commands[i] != want {
			t.Fatalf("wrong command path: %s", result.Commands[i])
		}
		data, err := os.ReadFile(want)
		if err != nil {
			t.Fatal(err)
		}
		parts := strings.SplitN(string(data), "---\n", 3)
		if len(parts) != 3 || parts[0] != "" {
			t.Fatalf("invalid frontmatter: %s", data)
		}
		var meta map[string]string
		if err := yaml.Unmarshal([]byte(parts[1]), &meta); err != nil {
			t.Fatal(err)
		}
		if meta["name"] != "lore-"+name || meta["description"] == "" {
			t.Fatalf("invalid skill metadata: %+v", meta)
		}
		if !strings.Contains(parts[2], "../lore/SKILL.md") || !strings.Contains(parts[2], shellQuote(result.Launcher)) || strings.Contains(parts[2], "@LORE_BIN@") || strings.Contains(parts[2], "$ARGUMENTS") {
			t.Fatalf("skill not standalone/native: %s", data)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(want), "..", "lore", "SKILL.md")); err != nil {
			t.Fatal(err)
		}
	}
	remember, _ := os.ReadFile(result.Commands[1])
	if !strings.Contains(string(remember), "explicit acceptance evidence") || !strings.Contains(string(remember), "pending job") {
		t.Fatal("remember lost decision/queue rules")
	}
	if _, err := os.Stat(filepath.Join(dest, "workflows")); !os.IsNotExist(err) {
		t.Fatal("obsolete workflow assets installed")
	}

	blocked := t.TempDir()
	external := t.TempDir()
	if err := os.MkdirAll(filepath.Join(blocked, "skills"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, filepath.Join(blocked, "skills", "lore-capture")); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallAgent("antigravity", blocked); err == nil {
		t.Fatal("symlink accepted")
	}
	if _, err := os.Stat(filepath.Join(blocked, "bin", "lore")); !os.IsNotExist(err) {
		t.Fatal("wrote binary before checking command paths")
	}
}

// The copied Go test executable invokes the real CLI entrypoint in helper mode.
func TestBinaryHelper(t *testing.T) {
	if os.Getenv("LORE_TEST_BINARY") != "1" {
		return
	}
	args := os.Args
	for i, a := range args {
		if a == "--" {
			os.Exit(Run(context.Background(), args[i+1:], os.Stdin, os.Stdout, os.Stderr))
		}
	}
	os.Exit(2)
}

func TestAdapterSubcommands(t *testing.T) {
	home := t.TempDir()
	reader := filepath.Join(t.TempDir(), "unified-log")
	if err := os.WriteFile(reader, []byte("#!/bin/sh\n[ \"$1\" = load-session ] || exit 4\nprintf '# Synthetic session\\nDecision proposed.\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("UNIFIED_LOG_BIN", reader)
	code, out, errOut := invoke(t, home, []string{"read-harness"}, `{"kind":"session","resource":"harness://session/sess_example","reader":["lore","read-harness"]}`)
	if code != 0 {
		t.Fatal(errOut)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(out), &result); err != nil || !strings.Contains(result["content"].(string), "Synthetic session") {
		t.Fatal(out, err)
	}
	t.Setenv("LORE_OLLAMA_MODEL", "")
	if c, _, e := invoke(t, home, []string{"extract-ollama"}, `{"source":{"content":"hello"}}`); c == 0 || !strings.Contains(e, "LORE_OLLAMA_MODEL") {
		t.Fatal(c, e)
	}
}

func TestStandaloneBinaryRelocation(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the native executable")
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "lore")
	build := exec.Command("go", "build", "-ldflags", "-X github.com/beprajwal/lore/internal/cli.Version=1.2.3-test", "-o", binary, "./cmd/lore")
	build.Dir = root
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatal(string(output), err)
	}
	versionCheck := exec.Command(binary, "--version")
	if output, err := versionCheck.CombinedOutput(); err != nil || strings.TrimSpace(string(output)) != "lore 1.2.3-test" {
		t.Fatal(string(output), err)
	}
	unrelated := t.TempDir()
	run := exec.Command(binary, "--help")
	run.Dir = unrelated
	if output, err := run.CombinedOutput(); err != nil || !strings.Contains(string(output), "source-backed") {
		t.Fatal(string(output), err)
	}
	dest := filepath.Join(t.TempDir(), "agent")
	install := exec.Command(binary, "install-agent", "--agent", "claude", "--dest", dest)
	install.Dir = unrelated
	if output, err := install.CombinedOutput(); err != nil {
		t.Fatal(string(output), err)
	}
	antigravityDest := filepath.Join(t.TempDir(), ".agents")
	agInstall := exec.Command(binary, "install-agent", "--agent", "antigravity", "--dest", antigravityDest)
	if output, err := agInstall.CombinedOutput(); err != nil {
		t.Fatal(string(output), err)
	}
	if err := os.Remove(binary); err != nil {
		t.Fatal(err)
	}
	installed := filepath.Join(dest, "bin", "lore")
	check := exec.Command(installed, "--help")
	check.Dir = unrelated
	if output, err := check.CombinedOutput(); err != nil {
		t.Fatal(string(output), err)
	}
	agCheck := exec.Command(filepath.Join(antigravityDest, "bin", "lore"), "--version")
	if output, err := agCheck.CombinedOutput(); err != nil || strings.TrimSpace(string(output)) != "lore 1.2.3-test" {
		t.Fatal(string(output), err)
	}
	// A self-install must fail before touching the executable currently in use.
	self := exec.Command(installed, "install-agent", "--agent", "claude", "--dest", dest)
	if output, err := self.CombinedOutput(); err == nil || !strings.Contains(string(output), "running") {
		t.Fatal(string(output), err)
	}
	skill, err := os.ReadFile(filepath.Join(dest, "skills", "lore", "SKILL.md"))
	if err != nil || !strings.Contains(string(skill), installed) || strings.Contains(string(skill), "@LORE_BIN@") {
		t.Fatal(err, string(skill))
	}
}

func TestFailedCaptureLeavesBacklogVisible(t *testing.T) {
	home := t.TempDir()
	source := filepath.Join(home, "missing.md")
	c, out, e := invoke(t, home, []string{"capture", source, "--workspace", "demo"}, "")
	if c != 0 {
		t.Fatal(e)
	}
	var receipt map[string]any
	json.Unmarshal([]byte(out), &receipt)
	c, out, e = invoke(t, home, []string{"process"}, "")
	if c != 0 || !strings.Contains(out, `"state": "failed"`) {
		t.Fatal(out, e)
	}
	c, out, e = invoke(t, home, []string{"context", "--workspace", "demo", "--json"}, "")
	if c != 0 || !strings.Contains(out, "1 failed") {
		t.Fatal(out, e)
	}
	c, out, e = invoke(t, home, []string{"retry", receipt["id"].(string)}, "")
	if c != 0 || !strings.Contains(out, `"state": "pending"`) {
		t.Fatal(out, e)
	}
}

func TestDaemonRunCompatibilityAlias(t *testing.T) {
	home := t.TempDir()
	code, out, errOut := invoke(t, home, []string{"daemon", "run", "--once"}, "")
	if code != 0 || strings.TrimSpace(out) != "[]" {
		t.Fatal(code, out, errOut)
	}
	for _, args := range [][]string{{"daemon", "unknown", "--once"}, {"daemon", "run", "extra", "--once"}} {
		if code, _, _ := invoke(t, home, args, ""); code == 0 {
			t.Fatalf("accepted unexpected daemon arguments: %v", args)
		}
	}
}

func TestVersion(t *testing.T) {
	home := filepath.Join(t.TempDir(), "uncreated")
	for _, args := range [][]string{{"--version"}, {"version"}} {
		code, out, errOut := invoke(t, home, args, "")
		if code != 0 || strings.TrimSpace(out) != "lore "+Version {
			t.Fatal(code, out, errOut)
		}
	}
	for _, args := range [][]string{{"version", "extra"}, {"--version", "status"}, {"version", "--json"}} {
		if code, _, _ := invoke(t, home, args, ""); code == 0 {
			t.Fatal(args)
		}
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatal("version created state")
	}
}
