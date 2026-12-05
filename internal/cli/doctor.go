package cli

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/beprajwal/lore/internal/lore"
)

// doctor inspects local metadata only. It never prints credentials or starts an
// interactive login, provider crawl, or model invocation.
func doctor(ctx context.Context, home string, out io.Writer) error {
	r, err := lore.NewRuntime(home)
	if err != nil {
		return err
	}
	defer r.Close()
	status, statusErr := r.Status()
	diagnostics, err := r.AgentHookDiagnostics("")
	if err != nil {
		return err
	}
	binaries := map[string]bool{}
	for _, name := range []string{"gws", "gh", "codex", "claude", "agy", "npx", "linear"} {
		_, err := exec.LookPath(name)
		binaries[name] = err == nil
	}
	hooks := map[string]any{}
	for _, agent := range []string{"codex", "claude", "antigravity"} {
		s, err := AgentHookStatus(agent, "")
		if err != nil {
			hooks[agent] = map[string]any{"configured": false}
		} else {
			hooks[agent] = s
		}
	}
	result := map[string]any{"home": home, "runtime": status, "hookDiagnostics": diagnostics, "binaries": binaries, "hooks": hooks, "slackTokenAvailable": os.Getenv("LORE_SLACK_TOKEN") != "" || os.Getenv("SLACK_TOKEN") != "", "granolaAuthentication": "owned by configured OAuth/MCP bridge; not checked by doctor", "config": filepath.Join(home, "config.json")}
	result["linearAuthentication"] = "owned by configured Linear CLI; not checked by doctor"
	slackStatus, slackErr := lore.InspectSlackCredential(filepath.Join(home, "providers", "slack", "credentials.json"))
	if slackErr == nil {
		result["slackAuthentication"] = slackStatus
		if slackStatus.Connected {
			result["slackTokenAvailable"] = true
		}
	} else {
		result["slackAuthentication"] = "No valid local OAuth credentials; use lore slack status."
	}
	if statusErr != nil {
		result["runtimeError"] = "Runtime status unavailable; validate config.json. Other local diagnostics remain available."
	}
	return writeJSON(out, result)
}
