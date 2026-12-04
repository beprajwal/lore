package lore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentStartIncludesDurableBacklogAndConnectorWarnings(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	if e := NewKnowledgeStore(home).Init("demo"); e != nil {
		t.Fatal(e)
	}
	r, e := NewRuntime(home)
	if e != nil {
		t.Fatal(e)
	}
	text := "Queued note"
	empty := []RecordDraft{}
	if _, e = r.Enqueue(CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "note", Resource: "pending", Content: &text}, Records: &empty}); e != nil {
		t.Fatal(e)
	}
	_, _ = r.SyncConnector(context.Background(), ConnectorConfig{ID: "offline", Provider: "custom", Workspace: "demo", Reader: []string{"reader"}}, func(context.Context) ([]DiscoveredSource, error) { return nil, errors.New("PRIVATE_PROVIDER_BODY") })
	r.Close()
	result, e := HookAgent(context.Background(), home, AgentHookOptions{Agent: "codex", Event: "start", Workspace: "demo", AllowedRoots: []string{root}, Payload: map[string]any{"cwd": root}})
	if e != nil || !strings.Contains(result.Context, "1 pending") || !strings.Contains(result.Context, "Connector offline") || strings.Contains(result.Context, "PRIVATE_PROVIDER_BODY") {
		t.Fatal(result, e)
	}
}
func TestAgentFailurePersistsSafeDiagnosticAndSuccessClearsActiveError(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	path := filepath.Join(t.TempDir(), "synthetic-secret-missing.jsonl")
	options := AgentHookOptions{Agent: "codex", Event: "stop", Workspace: "demo", AllowedRoots: []string{root}, Payload: map[string]any{"cwd": root, "transcript_path": path}, Executable: "/tmp/lore"}
	if _, e := HookAgent(context.Background(), home, options); e == nil {
		t.Fatal("missing transcript succeeded")
	}
	r, e := NewRuntime(home)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	status, e := r.Status()
	if e != nil || len(status.HookErrors) != 1 {
		t.Fatal(status, e)
	}
	diagnostic := status.HookErrors[0]
	if diagnostic.ErrorCode != "transcript_unavailable" || diagnostic.LastError == "" || strings.Contains(diagnostic.LastError, "synthetic-secret") {
		t.Fatal(diagnostic)
	}
	meta := `{"type":"session_meta","payload":{"cwd":` + string(mustAgentJSON(root)) + `}}` + "\n"
	body := meta + `{"type":"response_item","payload":{"type":"message","role":"user","content":"A supported message."}}` + "\n"
	if e := os.WriteFile(path, []byte(body), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := HookAgent(context.Background(), home, options); e != nil {
		t.Fatal(e)
	}
	status, e = r.Status()
	if e != nil || len(status.HookErrors) != 0 {
		t.Fatal(status, e)
	}
	history, e := r.AgentHookDiagnostics("codex")
	if e != nil || len(history) != 1 || history[0].Failures != 1 || history[0].LastFailureAt == "" || history[0].LastSuccessAt == "" || history[0].LastError != "" {
		t.Fatal(history, e)
	}
	if e := RecordAgentHookFailure(home, options, errors.New("invalid native hook payload")); e != nil {
		t.Fatal(e)
	}
	unchanged, e := HookAgent(context.Background(), home, options)
	if e != nil || !unchanged.Skipped || unchanged.JobID == "" {
		t.Fatal(unchanged, e)
	}
	activeErrors, e := r.AgentHookErrors()
	if e != nil || len(activeErrors) != 0 {
		t.Fatal("valid unchanged capture did not clear prior payload failure", activeErrors, e)
	}
}
func TestAgentDiagnosticNeverPersistsRawErrorAndRemainsBounded(t *testing.T) {
	home := t.TempDir()
	options := AgentHookOptions{Agent: "claude", Event: "stop", Workspace: "demo"}
	if e := RecordAgentHookFailure(home, options, errors.New(strings.Repeat("SECRET-SOURCE-TEXT", 10000))); e != nil {
		t.Fatal(e)
	}
	r, e := NewRuntime(home)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	rows, e := r.AgentHookDiagnostics("")
	if e != nil || len(rows) != 1 || strings.Contains(rows[0].LastError, "SECRET-SOURCE-TEXT") || len(rows[0].LastError) > 512 {
		t.Fatal(rows, e)
	}
}
func TestAgentExtractorRecursionGuardDoesNotCreateDiagnostics(t *testing.T) {
	t.Setenv("LORE_EXTRACTOR", "1")
	home := t.TempDir()
	result, e := HookAgent(context.Background(), home, AgentHookOptions{Agent: "codex", Event: "stop", Workspace: "demo"})
	if e != nil || !result.Skipped {
		t.Fatal(result, e)
	}
	if _, e := os.Stat(filepath.Join(home, "runtime.sqlite")); !os.IsNotExist(e) {
		t.Fatal("recursion guard created operational state", e)
	}
}

func TestAgentDiagnosticBindingsAreBounded(t *testing.T) {
	home := t.TempDir()
	for i := 0; i < 130; i++ {
		if err := RecordAgentHookFailure(home, AgentHookOptions{Agent: "codex", Event: "stop", Workspace: fmt.Sprintf("workspace%d", i)}, errors.New("synthetic failure")); err != nil {
			t.Fatal(err)
		}
	}
	r, err := NewRuntime(home)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	rows, err := r.AgentHookDiagnostics("")
	if err != nil || len(rows) != 128 {
		t.Fatal(len(rows), err)
	}
	for _, row := range rows {
		if row.Workspace == "workspace0" || row.Workspace == "workspace1" {
			t.Fatal("oldest retired binding was retained", row)
		}
	}
}

func mustAgentJSON(value any) []byte {
	body, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return body
}
