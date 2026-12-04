package lore

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

type AgentHookOptions struct {
	Agent, Event, Workspace, Project, Executable string
	AllowedRoots                                 []string
	Payload                                      map[string]any
}
type AgentHookResult struct {
	Skipped bool   `json:"skipped,omitempty"`
	Context string `json:"context,omitempty"`
	JobID   string `json:"jobId,omitempty"`
}

// HookAgent performs no inference. Start retrieves existing context; stop enqueues
// a deferred native reader. Both are scoped to an explicit repository allowlist.
func HookAgent(ctx context.Context, home string, options AgentHookOptions) (result AgentHookResult, retErr error) {
	if os.Getenv("LORE_EXTRACTOR") == "1" {
		result.Skipped = true
		return result, nil
	}
	defer func() {
		if (result.Skipped && result.JobID == "") || !validAgentDiagnostic(options) {
			return
		}
		// An unchanged, verified range with an existing receipt is a successful
		// hook attempt. Scope/idle/recursion skips must not clear prior failures.
		// Failure to write diagnostics must not invalidate an already durable capture.
		_ = saveAgentHookDiagnostic(home, options, retErr)
	}()
	if options.Agent != "codex" && options.Agent != "claude" && options.Agent != "antigravity" {
		return result, errors.New("unknown agent")
	}
	p := options.Payload
	cwd := agentString(p, "cwd")
	if !agentAllowed(cwd, options.AllowedRoots) {
		result.Skipped = true
		return result, nil
	}
	if options.Event == "start" {
		context, err := NewKnowledgeStore(home).Context(ContextOptions{Workspace: options.Workspace, Project: options.Project, Budget: 1200})
		if err != nil {
			return result, err
		}
		result.Context = context.Markdown
		runtime, err := NewRuntime(home)
		if err != nil {
			result.Context += "\n\nWarning: Runtime status unavailable; context may be outdated. Inspect lore doctor."
			return result, err
		}
		status, statusErr := runtime.Status()
		runtime.Close()
		if statusErr != nil {
			result.Context += "\n\nWarning: Runtime status unavailable; context may be outdated. Inspect lore doctor."
			return result, statusErr
		}
		// A recovered start hook should not re-inject its own previous failure.
		active := status.HookErrors[:0]
		for _, diagnostic := range status.HookErrors {
			if diagnostic.Agent == options.Agent && diagnostic.Event == options.Event && diagnostic.Workspace == options.Workspace && diagnostic.Project == options.Project {
				continue
			}
			active = append(active, diagnostic)
		}
		status.HookErrors = active
		for _, warning := range RuntimeWarnings(status) {
			result.Context += "\n\nWarning: " + warning
		}
		return result, nil
	}
	if options.Event != "stop" {
		return result, errors.New("event must be start or stop")
	}
	if options.Agent == "antigravity" {
		if idle, ok := p["fullyIdle"].(bool); ok && !idle {
			result.Skipped = true
			return result, nil
		}
	}
	if agentString(p, "agent_id") != "" {
		result.Skipped = true
		return result, nil
	}
	transcript := agentString(p, "transcript_path")
	if options.Agent == "antigravity" {
		transcript = agentString(p, "transcriptPath")
	}
	if strings.HasPrefix(transcript, "~/") {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return result, err
		}
		transcript = filepath.Join(userHome, transcript[2:])
	}
	if !filepath.IsAbs(transcript) || filepath.Ext(transcript) != ".jsonl" {
		return result, errors.New("hook lacks native JSONL transcript path")
	}
	return enqueueAgentRange(ctx, home, options, cwd, transcript)
}

// AgentHookOutput uses each provider's documented non-blocking native protocol.
// No Stop handler asks the agent to continue, so extraction cannot create loops.
func AgentHookOutput(agent, event string, result AgentHookResult) map[string]any {
	if agent == "antigravity" {
		if event == "stop" {
			return map[string]any{"decision": "stop"}
		}
		if result.Context != "" {
			return map[string]any{"injectSteps": []any{map[string]any{"systemMessage": map[string]any{"systemMessage": result.Context}}}}
		}
		return map[string]any{}
	}
	if event == "start" && result.Context != "" {
		return map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "SessionStart", "additionalContext": result.Context}}
	}
	return map[string]any{"continue": true, "suppressOutput": true}
}

// DecodeAgentHookPayload rejects oversized/non-object payloads in the CLI before
// this call. Exported separately for tests and embeddings.
func DecodeAgentHookPayload(data []byte) (map[string]any, error) {
	var p map[string]any
	if len(data) > 1<<20 || json.Unmarshal(data, &p) != nil || p == nil {
		return nil, errors.New("invalid or oversized native hook payload")
	}
	return p, nil
}
