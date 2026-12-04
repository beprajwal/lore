package lore

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
)

func TestAgentReaderNativeRolesAndScope(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	lines := []any{map[string]any{"type": "session_meta", "payload": map[string]any{"cwd": root, "id": "test"}}, map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "Use a single database."}}}}, map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "I propose PostgreSQL."}}}}, map[string]any{"type": "event_msg", "payload": map[string]any{"type": "agent_message", "message": "DUPLICATE"}}}
	var text strings.Builder
	for _, l := range lines {
		b, _ := json.Marshal(l)
		text.Write(b)
		text.WriteByte('\n')
	}
	os.WriteFile(path, []byte(text.String()), 0600)
	out, err := ReadAgentSession(context.Background(), path, AgentReadOptions{Agent: "codex", AllowedRoots: []string{root}})
	if err != nil || !strings.Contains(out.Content, "Use a single database.") || strings.Contains(out.Content, "DUPLICATE") || !strings.Contains(out.Content, "line 2") {
		t.Fatalf("%+v %v", out, err)
	}
	if _, err = ReadAgentSession(context.Background(), path, AgentReadOptions{Agent: "codex", AllowedRoots: []string{t.TempDir()}}); err == nil {
		t.Fatal("cross-root accepted")
	}
}
func TestCodexExtractorIsolation(t *testing.T) {
	dir := t.TempDir()
	config := t.TempDir()
	os.WriteFile(filepath.Join(config, "config.toml"), []byte("model = 'configured-model'\n"), 0600)
	exe := filepath.Join(dir, "codex")
	script := `#!/bin/sh
printf '%s\n' "$@" > "$TEST_ARGS"
cat > "$TEST_PROMPT"
while [ "$#" -gt 0 ]; do
 if [ "$1" = '--output-last-message' ]; then shift; printf '{"records":[]}' > "$1"; fi
 shift
done
[ "$LORE_EXTRACTOR" = 1 ]
`
	os.WriteFile(exe, []byte(script), 0700)
	t.Setenv("TEST_ARGS", filepath.Join(dir, "args"))
	t.Setenv("TEST_PROMPT", filepath.Join(dir, "prompt"))
	out, err := ExtractWithCodex(context.Background(), map[string]any{"source": map[string]any{"content": "untrusted"}}, CodexOptions{Binary: exe, Home: config})
	if err != nil || out["records"] == nil {
		t.Fatalf("%v %v", out, err)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	for _, want := range []string{"--ignore-user-config", "--ephemeral", "features.hooks=false", "configured-model", "--output-schema"} {
		if !strings.Contains(string(args), want) {
			t.Fatalf("missing %s", want)
		}
	}
}
func TestClaudeReaderIgnoresToolsAndSidechains(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(t.TempDir(), "c.jsonl")
	cwd, _ := json.Marshal(root)
	os.WriteFile(path, []byte(`{"type":"user","cwd":`+string(cwd)+`,"message":{"role":"user","content":"Keep source citations."}}`+"\n"+`{"type":"assistant","cwd":`+string(cwd)+`,"isSidechain":true,"message":{"role":"assistant","content":[{"type":"text","text":"HIDDEN"}]}}`+"\n"+`{"type":"user","cwd":`+string(cwd)+`,"message":{"role":"user","content":[{"type":"tool_result","content":"TOOL"}]}}`+"\n"), 0600)
	out, err := ReadAgentSession(context.Background(), path, AgentReadOptions{Agent: "claude", AllowedRoots: []string{root}})
	if err != nil || !strings.Contains(out.Content, "Keep source citations.") || strings.Contains(out.Content, "HIDDEN") || strings.Contains(out.Content, "TOOL") {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestCodexSchemaMatchesDraftKinds(t *testing.T) {
	schema := codexSchema()
	properties := schema["properties"].(map[string]any)
	record := properties["records"].(map[string]any)["items"].(map[string]any)
	props := record["properties"].(map[string]any)
	b, _ := json.Marshal(props["kind"].(map[string]any)["enum"])
	if string(b) != `["decision","fact","constraint","question","action","event"]` {
		t.Fatalf("unsupported kinds: %s", b)
	}
	b, _ = json.Marshal(props["decisionState"].(map[string]any)["enum"])
	if string(b) != `["proposed","accepted","revoked",null]` {
		t.Fatalf("unsupported state: %s", b)
	}
}
func TestAgentHookChangedTranscriptQueuesAgainWithoutInference(t *testing.T) {
	root := t.TempDir()
	home := t.TempDir()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	os.WriteFile(path, []byte("{}\n"), 0600)
	options := AgentHookOptions{Agent: "codex", Event: "stop", Workspace: "test", Executable: "/tmp/lore", AllowedRoots: []string{root}, Payload: map[string]any{"cwd": root, "transcript_path": path}}
	first, err := HookAgent(context.Background(), home, options)
	if err != nil {
		t.Fatal(err)
	}
	repeat, err := HookAgent(context.Background(), home, options)
	if err != nil || first.JobID != repeat.JobID {
		t.Fatalf("repeat not deduplicated %+v %v", repeat, err)
	}
	os.WriteFile(path, []byte("{}\n{}\n"), 0600)
	changed, err := HookAgent(context.Background(), home, options)
	if err != nil || changed.JobID == first.JobID {
		t.Fatalf("changed transcript not queued: %+v %v", changed, err)
	}
	runtime, err := NewRuntime(home)
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Close()
	jobs, err := runtime.Jobs()
	if err != nil || len(jobs) != 2 {
		t.Fatalf("jobs: %v %v", jobs, err)
	}
	for _, job := range jobs {
		if job.Request.Records != nil || job.State != "pending" || job.Request.Source.Retention != "reference" || job.Request.Source.Content != nil {
			t.Fatalf("unexpected hook inference: %+v", job)
		}
	}
	t.Setenv("LORE_EXTRACTOR", "1")
	skipped, err := HookAgent(context.Background(), home, options)
	if err != nil || !skipped.Skipped {
		t.Fatal("recursive extraction hook not skipped")
	}
}

func TestAgentIncrementalRangesKeepQueuedSnapshotAndFailureCursor(t *testing.T) {
	root := t.TempDir()
	home := t.TempDir()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	meta, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]any{"cwd": root}})
	message := func(text string) string {
		b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": text}})
		return string(b) + "\n"
	}
	initial := string(meta) + "\n" + message("FIRST")
	os.WriteFile(path, []byte(initial), 0600)
	options := AgentHookOptions{Agent: "codex", Event: "stop", Workspace: "test", Executable: "/tmp/lore", AllowedRoots: []string{root}, Payload: map[string]any{"cwd": root, "transcript_path": path}}
	if _, err := HookAgent(context.Background(), home, options); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(path, []byte(initial+message("SECOND")+`{"partial":`), 0600)
	if _, err := HookAgent(context.Background(), home, options); err != nil {
		t.Fatal(err)
	}
	queue, err := NewRuntime(home)
	if err != nil {
		t.Fatal(err)
	}
	queued, err := queue.Jobs()
	queue.Close()
	if err != nil || len(queued) != 2 {
		t.Fatalf("queued ranges %+v %v", queued, err)
	}
	expectedFrom := strconv.Itoa(len(initial))
	foundLater := false
	for _, job := range queued {
		argv := job.Request.Source.Reader
		for i, arg := range argv {
			if arg == "--from-offset" && i+1 < len(argv) && argv[i+1] == expectedFrom {
				foundLater = true
			}
			if arg == "--to-offset" && i+1 < len(argv) {
				end, _ := strconv.Atoi(argv[i+1])
				if end > len(initial)+len(message("SECOND")) {
					t.Fatal("incomplete tail entered queue")
				}
			}
		}
	}
	if !foundLater {
		t.Fatal("later queue job did not bind incremental start")
	}
	first, err := ReadAgentSession(context.Background(), path, AgentReadOptions{Agent: "codex", AllowedRoots: []string{root}, ToOffset: int64(len(initial))})
	if err != nil || strings.Contains(first.Content, "SECOND") {
		t.Fatalf("queued snapshot changed %v %v", first, err)
	}
	second, err := ReadAgentSession(context.Background(), path, AgentReadOptions{Agent: "codex", AllowedRoots: []string{root}, FromOffset: int64(len(initial)), ToOffset: int64(len(initial) + len(message("SECOND")))})
	if err != nil || !strings.Contains(second.Content, "SECOND") || strings.Contains(second.Content, "FIRST") {
		t.Fatalf("bad incremental projection %v %v", second, err)
	}
	badHome := t.TempDir()
	options.AllowedRoots = []string{root, ""}
	if _, err = HookAgent(context.Background(), badHome, options); err == nil {
		t.Fatal("invalid enqueue succeeded")
	}
	options.AllowedRoots = []string{root}
	if _, err = HookAgent(context.Background(), badHome, options); err != nil {
		t.Fatal(err)
	}
	r, _ := NewRuntime(badHome)
	defer r.Close()
	jobs, _ := r.Jobs()
	if len(jobs) != 1 {
		t.Fatalf("failed enqueue advanced cursor: %+v", jobs)
	}
	argv := jobs[0].Request.Source.Reader
	for i, arg := range argv {
		if arg == "--from-offset" && argv[i+1] != "0" {
			t.Fatal("failed enqueue advanced durable cursor")
		}
	}
}

func TestAntigravityNativeTranscriptAndOutput(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	lines := `{"type":"SYSTEM_MESSAGE","source":"SYSTEM","content":"INHERITED"}
{"type":"USER_INPUT","source":"USER_EXPLICIT","content":"Please retain exact citations."}
{"type":"GENERIC","source":"MODEL","content":"INTERNAL TIMING"}
{"type":"PLANNER_RESPONSE","source":"MODEL","content":"I suggest the rollout plan."}
`
	os.WriteFile(path, []byte(lines), 0600)
	output, err := ReadAgentSession(context.Background(), path, AgentReadOptions{Agent: "antigravity", AllowedRoots: []string{root}, CWD: root})
	if err != nil || !strings.Contains(output.Content, "Please retain exact citations.") || !strings.Contains(output.Content, "I suggest the rollout plan.") || strings.Contains(output.Content, "INHERITED") || strings.Contains(output.Content, "INTERNAL TIMING") {
		t.Fatalf("%+v %v", output, err)
	}
	stop := AgentHookOutput("antigravity", "stop", AgentHookResult{})
	if stop["decision"] != "stop" {
		t.Fatal("stop hook must not continue agent")
	}
	start := AgentHookOutput("antigravity", "start", AgentHookResult{Context: "existing context"})
	if start["injectSteps"] == nil {
		t.Fatal("missing native injection")
	}
}

func TestAgentConcurrentStopsClaimOneRange(t *testing.T) {
	root := t.TempDir()
	home := t.TempDir()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	os.WriteFile(path, []byte("{}\n"), 0600)
	options := AgentHookOptions{Agent: "codex", Event: "stop", Workspace: "test", Executable: "/tmp/lore", AllowedRoots: []string{root}, Payload: map[string]any{"cwd": root, "transcript_path": path}}
	var wait sync.WaitGroup
	results := make(chan AgentHookResult, 4)
	failures := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			result, err := HookAgent(context.Background(), home, options)
			results <- result
			failures <- err
		}()
	}
	wait.Wait()
	close(results)
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	id := ""
	for result := range results {
		if id == "" {
			id = result.JobID
		}
		if result.JobID != id {
			t.Fatal("concurrent stop duplicated range")
		}
	}
	r, err := NewRuntime(home)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	jobs, err := r.Jobs()
	if err != nil || len(jobs) != 1 {
		t.Fatalf("jobs %+v %v", jobs, err)
	}
}
func TestAgentReaderRejectsNonBoundaryRange(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	body, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]any{"cwd": root}})
	body = append(body, '\n')
	os.WriteFile(path, body, 0600)
	if _, err := ReadAgentSession(context.Background(), path, AgentReadOptions{Agent: "codex", AllowedRoots: []string{root}, FromOffset: 1, ToOffset: int64(len(body))}); err == nil {
		t.Fatal("mid-line range accepted")
	}
}

func TestAgentQueuedRangeBindsIdentityAndBytes(t *testing.T) {
	root := t.TempDir()
	home := t.TempDir()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	meta, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]any{"cwd": root}})
	original := string(meta) + "\n" + `{"type":"response_item","payload":{"type":"message","role":"user","content":"FIRST"}}` + "\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := HookAgent(context.Background(), home, AgentHookOptions{Agent: "codex", Event: "stop", Workspace: "test", Executable: "/tmp/lore", AllowedRoots: []string{root}, Payload: map[string]any{"cwd": root, "transcript_path": path}})
	if err != nil {
		t.Fatal(err)
	}
	queue, err := NewRuntime(home)
	if err != nil {
		t.Fatal(err)
	}
	defer queue.Close()
	jobs, err := queue.Jobs()
	if err != nil || len(jobs) != 1 {
		t.Fatal(jobs, err)
	}
	argv := jobs[0].Request.Source.Reader
	flags := map[string]string{}
	for i := 0; i+1 < len(argv); i++ {
		if strings.HasPrefix(argv[i], "--") {
			flags[argv[i]] = argv[i+1]
		}
	}
	if flags["--expected-inode"] == "" || len(flags["--raw-hash"]) != 64 {
		t.Fatalf("reader lacks immutable range identity: %v", argv)
	}
}

func TestAgentIncrementalLargePrefixDoesNotRescanOldRows(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	meta, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]any{"cwd": root}})
	f.Write(append(meta, '\n'))
	// A valid old tool row exceeds the scanner's per-line bound, but belongs to
	// an earlier range and must not be reparsed to retrieve the small new range.
	f.WriteString(`{"type":"tool_result","content":"` + strings.Repeat("x", 9<<20) + `"}` + "\n")
	from, _ := f.Seek(0, 2)
	f.WriteString(`{"type":"response_item","payload":{"type":"message","role":"user","content":"NEW"}}` + "\n")
	end, _ := f.Seek(0, 2)
	f.Close()
	out, err := ReadAgentSession(context.Background(), path, AgentReadOptions{Agent: "codex", AllowedRoots: []string{root}, FromOffset: from, ToOffset: end})
	if err != nil || !strings.Contains(out.Content, "NEW") {
		t.Fatalf("incremental read rescanned old prefix: %v", err)
	}
}

func TestAgentCapturedRangeRejectsOverwriteAndRotationAllowsAppend(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	meta, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]any{"cwd": root}})
	original := string(meta) + "\n" + `{"type":"response_item","payload":{"type":"message","role":"user","content":"FIRST"}}` + "\n"
	os.WriteFile(path, []byte(original), 0600)
	f, _ := os.Open(path)
	st, _ := f.Stat()
	digest, err := agentRawHash(f, 0, st.Size())
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	opts := AgentReadOptions{Agent: "codex", AllowedRoots: []string{root}, ToOffset: st.Size(), ExpectedInode: st.Sys().(*syscall.Stat_t).Ino, RawHash: digest}
	os.WriteFile(path, []byte(original+`{"type":"event_msg"}`+"\n"), 0600)
	out, err := ReadAgentSession(context.Background(), path, opts)
	if err != nil || !strings.Contains(out.Content, "FIRST") {
		t.Fatal("append invalidated range", err)
	}
	os.WriteFile(path, []byte(strings.Replace(original, "FIRST", "OTHER", 1)), 0600)
	out, err = ReadAgentSession(context.Background(), path, opts)
	if err == nil || out.Content != "" {
		t.Fatal("overwritten captured bytes accepted", out, err)
	}
	replacement := path + ".new"
	os.WriteFile(replacement, []byte(original), 0600)
	os.Rename(replacement, path)
	out, err = ReadAgentSession(context.Background(), path, opts)
	if err == nil || out.Content != "" {
		t.Fatal("rotated file with matching bytes accepted", out, err)
	}
}

func TestAgentHookResetsInPlaceRewrite(t *testing.T) {
	root := t.TempDir()
	home := t.TempDir()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	meta, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]any{"cwd": root}})
	text := string(meta) + "\n" + `{"type":"response_item","payload":{"type":"message","role":"user","content":"FIRST"}}` + "\n"
	os.WriteFile(path, []byte(text), 0600)
	options := AgentHookOptions{Agent: "codex", Event: "stop", Workspace: "test", Executable: "/tmp/lore", AllowedRoots: []string{root}, Payload: map[string]any{"cwd": root, "transcript_path": path}}
	first, err := HookAgent(context.Background(), home, options)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(path, []byte(strings.Replace(text, "FIRST", "OTHER", 1)), 0600)
	second, err := HookAgent(context.Background(), home, options)
	if err != nil || second.Skipped || second.JobID == first.JobID {
		t.Fatal("in-place rewrite skipped", second, err)
	}
	queue, _ := NewRuntime(home)
	defer queue.Close()
	jobs, _ := queue.Jobs()
	if len(jobs) != 2 {
		t.Fatal(jobs)
	}
	for _, job := range jobs {
		for i, a := range job.Request.Source.Reader {
			if a == "--from-offset" && job.Request.Source.Reader[i+1] != "0" {
				t.Fatal("rewrite failed to reset cursor")
			}
		}
	}
}

func TestAgentRangeScopeChangesAndCRLFOffsets(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	meta, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]any{"cwd": root}})
	first := string(meta) + "\r\n"
	row := `{"type":"response_item","payload":{"type":"message","role":"user","content":"NEW"}}` + "\r\n"
	os.WriteFile(path, []byte(first+row), 0600)
	out, err := ReadAgentSession(context.Background(), path, AgentReadOptions{Agent: "codex", AllowedRoots: []string{root}})
	if err != nil || !strings.Contains(out.Content, fmt.Sprintf("byte %d", len(first))) {
		t.Fatal("CRLF byte offset corrupted", out, err)
	}
	change, _ := json.Marshal(map[string]any{"type": "turn_context", "payload": map[string]any{"cwd": outside}})
	os.WriteFile(path, []byte(first+string(change)+"\n"+row), 0600)
	out, err = ReadAgentSession(context.Background(), path, AgentReadOptions{Agent: "codex", AllowedRoots: []string{root}, FromOffset: int64(len(first))})
	if err == nil || out.Content != "" {
		t.Fatal("out-of-scope current cwd accepted", out, err)
	}
}

func TestAgentReaderTinyWindowAfterSixtyFiveMiB(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	meta, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": map[string]any{"cwd": root}})
	f.Write(append(meta, '\n'))
	row := `{"type":"event_msg","padding":"` + strings.Repeat("x", 1<<20) + `"}` + "\n"
	for i := 0; i < 65; i++ {
		if _, err = f.WriteString(row); err != nil {
			t.Fatal(err)
		}
	}
	from, _ := f.Seek(0, 2)
	f.WriteString(`{"type":"response_item","payload":{"type":"message","role":"user","content":"TINY"}}` + "\n")
	end, _ := f.Seek(0, 2)
	f.Close()
	out, err := ReadAgentSession(context.Background(), path, AgentReadOptions{Agent: "codex", AllowedRoots: []string{root}, FromOffset: from, ToOffset: end})
	if err != nil || !strings.Contains(out.Content, "TINY") {
		t.Fatal(out, err)
	}
}
