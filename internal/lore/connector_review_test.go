package lore_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beprajwal/lore/internal/cli"
	"github.com/beprajwal/lore/internal/lore"
)

func reviewRuntime(t *testing.T) (*lore.Runtime, string) {
	t.Helper()
	home := t.TempDir()
	r, e := lore.NewRuntime(home)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { r.Close() })
	return r, home
}
func reviewItems(n int) []lore.DiscoveredSource {
	out := make([]lore.DiscoveredSource, n)
	for i := range out {
		out[i] = lore.DiscoveredSource{Key: fmt.Sprint("source-", i), Revision: "v1", Source: lore.SourceInput{Kind: "url", Resource: fmt.Sprintf("https://example.test/review/%d", i)}}
	}
	return out
}
func reviewConfig(t *testing.T, home string, c lore.LoreConfig) {
	t.Helper()
	b, e := json.Marshal(c)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(home, "config.json"), b, 0600); e != nil {
		t.Fatal(e)
	}
}
func reviewCommand(t *testing.T, dir, name, output string, fail bool) []string {
	t.Helper()
	p := filepath.Join(dir, name)
	script := "#!/bin/sh\nprintf '%s' '" + strings.ReplaceAll(output, "'", "'\\''") + "'\n"
	if fail {
		script += "exit 1\n"
	}
	if e := os.WriteFile(p, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	return []string{p}
}

func TestConnectorReviewBindingChangesCannotDrainOldPending(t *testing.T) {
	mutations := map[string]func(*lore.ConnectorConfig){"query": func(c *lore.ConnectorConfig) { c.Options = json.RawMessage(`{"query":"new scope"}`) }, "reader": func(c *lore.ConnectorConfig) { c.Reader = []string{"new-reader"} }, "reader-options": func(c *lore.ConnectorConfig) { c.ReaderOptions = json.RawMessage(`{"binary":"other-account-reader"}`) }, "workspace": func(c *lore.ConnectorConfig) { c.Workspace = "other" }, "project": func(c *lore.ConnectorConfig) { c.Project = "new-project" }}
	for name, change := range mutations {
		t.Run(name, func(t *testing.T) {
			r, _ := reviewRuntime(t)
			c := lore.ConnectorConfig{ID: "scope", Provider: "custom", Workspace: "review", Project: "original", Reader: []string{"trusted-reader"}, Options: json.RawMessage(`{"query":"original"}`), MaxCaptures: 1}
			s, e := r.SyncConnector(context.Background(), c, func(context.Context) ([]lore.DiscoveredSource, error) { return reviewItems(2), nil })
			if e != nil || s.Pending != 1 {
				t.Fatal(s, e)
			}
			change(&c)
			called := false
			_, e = r.SyncConnector(context.Background(), c, func(context.Context) ([]lore.DiscoveredSource, error) { called = true; return nil, nil })
			if e == nil || called {
				t.Fatal("changed binding executed discovery or reused pending", called, e)
			}
			jobs, e := r.Jobs()
			if e != nil || len(jobs) != 1 {
				t.Fatal(jobs, e)
			}
			statuses, e := r.ConnectorStatuses()
			if e != nil || len(statuses) != 1 || statuses[0].Pending != 1 {
				t.Fatal(statuses, e)
			}
		})
	}
}

type reviewTransport func(*http.Request) (*http.Response, error)

func (f reviewTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestConnectorReviewExplicitMissingTokenNeverFallsBack(t *testing.T) {
	const missing = "LORE_REVIEW_EXPLICIT_TOKEN"
	t.Setenv(missing, "")
	t.Setenv("LORE_SLACK_TOKEN", "synthetic-fallback-account-token")
	if _, e := lore.ParseProviderAccess(json.RawMessage(`{"tokenEnv":"LORE_REVIEW_EXPLICIT_TOKEN"}`)); e == nil {
		t.Fatal("explicit unset token accepted during parsing")
	}
	original := http.DefaultTransport
	var calls atomic.Int32
	http.DefaultTransport = reviewTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"ok":true,"messages":[{"ts":"1700000000.000001","user":"U1","text":"Wrong fallback account"}],"has_more":false}`))}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = original })
	_, e := lore.ReadProvider(context.Background(), "slack", lore.SourceInput{Resource: "https://example.slack.com/archives/C123/p1700000000000001"}, lore.ProviderAccess{TokenEnv: missing})
	if e == nil || calls.Load() != 0 {
		t.Fatalf("explicit missing token used fallback account: calls=%d error=%v", calls.Load(), e)
	}
}

func TestConnectorReviewFailureDoesNotBlockOtherConnectorOrQueue(t *testing.T) {
	r, home := reviewRuntime(t)
	reader := reviewCommand(t, home, "reader", `{"content":"Synthetic source without a durable claim"}`, false)
	bad := lore.ConnectorConfig{ID: "a-broken", Provider: "custom", Workspace: "review", Reader: reader, Discovery: reviewCommand(t, home, "broken", "synthetic-provider-error", true)}
	good := lore.ConnectorConfig{ID: "b-working", Provider: "custom", Workspace: "review", Reader: reader, Discovery: reviewCommand(t, home, "working", `[{"key":"one","revision":"v1","source":{"kind":"url","resource":"https://example.test/one"}}]`, false)}
	reviewConfig(t, home, lore.LoreConfig{Connectors: []lore.ConnectorConfig{bad, good}, Extractor: reviewCommand(t, home, "extract", `{"records":[]}`, false)})
	text := "Existing queued note"
	records := []lore.RecordDraft{}
	if _, e := r.Enqueue(lore.CaptureRequest{Workspace: "review", Source: lore.SourceInput{Kind: "note", Resource: "local-review-note", Content: &text}, Records: &records}); e != nil {
		t.Fatal(e)
	}
	if e := r.Poll(context.Background()); e != nil {
		t.Fatal(e)
	}
	processed, e := r.ProcessOnce(context.Background())
	if e != nil || len(processed) != 2 {
		t.Fatal(processed, e)
	}
	for _, j := range processed {
		if j.State != "done" {
			t.Fatal(j)
		}
	}
	s, e := r.Status()
	if e != nil || len(s.Connectors) != 2 || s.Connectors[0].LastError == "" || s.Connectors[1].Enqueued != 1 {
		t.Fatal(s, e)
	}
}

func TestConnectorReviewRetryAfterScheduledAndManualForce(t *testing.T) {
	r, _ := reviewRuntime(t)
	c := lore.ConnectorConfig{ID: "rate-limited", Provider: "custom", Workspace: "review", Reader: []string{"reader"}, IntervalMs: 60000}
	calls := 0
	s, e := r.SyncConnector(context.Background(), c, func(context.Context) ([]lore.DiscoveredSource, error) {
		calls++
		return nil, &lore.ProviderRateLimitError{Provider: "synthetic", RetryAfter: 45 * time.Minute}
	})
	if e == nil {
		t.Fatal("rate limit not exposed")
	}
	retry, e := time.Parse(time.RFC3339Nano, s.RetryAt)
	if e != nil || time.Until(retry) < 44*time.Minute {
		t.Fatal(s, e)
	}
	success := func(context.Context) ([]lore.DiscoveredSource, error) { calls++; return nil, nil }
	s, e = r.SyncConnector(context.Background(), c, success)
	if e != nil || calls != 1 {
		t.Fatal("scheduled sync bypassed RetryAfter", s, e, calls)
	}
	c.IntervalMs = 0
	s, e = r.SyncConnector(context.Background(), c, success)
	if e != nil || calls != 2 || s.LastError != "" || s.RetryAt != "" {
		t.Fatal("manual forced sync did not recover", s, e, calls)
	}
}

func TestConnectorReviewTwoRuntimeClaimsScanMetadataOnce(t *testing.T) {
	r, home := reviewRuntime(t)
	second, e := lore.NewRuntime(home)
	if e != nil {
		t.Fatal(e)
	}
	defer second.Close()
	c := lore.ConnectorConfig{ID: "concurrent", Provider: "custom", Workspace: "review", Reader: []string{"reader"}, IntervalMs: 60000}
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	firstDone := make(chan error, 1)
	go func() {
		_, e := r.SyncConnector(context.Background(), c, func(context.Context) ([]lore.DiscoveredSource, error) {
			calls.Add(1)
			close(entered)
			<-release
			return nil, nil
		})
		firstDone <- e
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("first scan did not enter")
	}
	_, claimErr := second.SyncConnector(context.Background(), c, func(context.Context) ([]lore.DiscoveredSource, error) { calls.Add(1); return nil, nil })
	close(release)
	if e := <-firstDone; e != nil {
		t.Fatal(e)
	}
	if claimErr == nil || calls.Load() != 1 {
		t.Fatal("concurrent scan duplicated metadata work", calls.Load(), claimErr)
	}
	if _, e := second.SyncConnector(context.Background(), c, func(context.Context) ([]lore.DiscoveredSource, error) { calls.Add(1); return nil, nil }); e != nil || calls.Load() != 1 {
		t.Fatal("completed interval scan immediately repeated", calls.Load(), e)
	}
}

func TestConnectorReviewCanceledScanCannotAdvanceCursor(t *testing.T) {
	r, _ := reviewRuntime(t)
	c := lore.ConnectorConfig{ID: "cancelled", Provider: "custom", Workspace: "review", Reader: []string{"reader"}, Baseline: true}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, e := r.SyncConnector(ctx, c, func(context.Context) ([]lore.DiscoveredSource, error) { cancel(); return reviewItems(1), nil })
	if e == nil {
		t.Fatal("canceled scan reported success")
	}
	statuses, e := r.ConnectorStatuses()
	if e != nil || len(statuses) != 1 {
		t.Fatal(statuses, e)
	}
	s := statuses[0]
	if s.Initialized || s.LastScanAt != "" || s.Scanned != 0 {
		t.Fatal("canceled discovery advanced its baseline/cursor", s)
	}
}

func TestConnectorReviewPreflightFailureVisibleInStatusAndContext(t *testing.T) {
	r, home := reviewRuntime(t)
	t.Setenv("LORE_REVIEW_REQUIRED_TOKEN", "")
	reviewConfig(t, home, lore.LoreConfig{Connectors: []lore.ConnectorConfig{{ID: "missing-access", Provider: "slack", Workspace: "review", ReaderOptions: json.RawMessage(`{"tokenEnv":"LORE_REVIEW_REQUIRED_TOKEN"}`), Options: json.RawMessage(`{"channels":["C123"]}`)}}})
	if e := lore.NewKnowledgeStore(home).Init("review"); e != nil {
		t.Fatal(e)
	}
	if e := r.Poll(context.Background()); e != nil {
		t.Fatal(e)
	}
	s, e := r.Status()
	if e != nil || len(s.Connectors) != 1 || s.Connectors[0].LastError == "" {
		t.Error("provider preflight failure disappeared from runtime status", s, e)
	}
	var stdout, stderr bytes.Buffer
	code := cli.Run(context.Background(), []string{"--home", home, "context", "--workspace", "review", "--json"}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 {
		t.Fatal(code, stderr.String())
	}
	var result lore.ContextResult
	if e := json.Unmarshal(stdout.Bytes(), &result); e != nil {
		t.Fatal(e, stdout.String())
	}
	found := false
	for _, w := range result.Warnings {
		if strings.Contains(w, "missing-access") {
			found = true
		}
	}
	if !found {
		t.Fatal("context silently omitted failed connector warning", result.Warnings)
	}
}

func TestConnectorReviewEquivalentReaderOptionsDoNotChangeScope(t *testing.T) {
	r, home := reviewRuntime(t)
	binary := reviewCommand(t, home, "synthetic-gws", `{"files":[]}`, false)[0]
	options := func(reverse bool) json.RawMessage {
		if reverse {
			return json.RawMessage(fmt.Sprintf(`{"timeoutMs":1000,"binary":%q}`, binary))
		}
		return json.RawMessage(fmt.Sprintf(`{"binary":%q,"timeoutMs":1000}`, binary))
	}
	c := lore.ConnectorConfig{ID: "equivalent-options", Provider: "google", Workspace: "review", Baseline: true, Options: json.RawMessage(`{"driveQueries":["name contains 'scope'"]}`), ReaderOptions: options(false)}
	reviewConfig(t, home, lore.LoreConfig{Connectors: []lore.ConnectorConfig{c}})
	if _, e := r.Sync(context.Background(), c.ID, false, true); e != nil {
		t.Fatal(e)
	}
	c.ReaderOptions = options(true)
	reviewConfig(t, home, lore.LoreConfig{Connectors: []lore.ConnectorConfig{c}})
	if _, e := r.Sync(context.Background(), c.ID, false, true); e != nil {
		t.Fatal("equivalent reader JSON falsely changed connector binding", e)
	}
}

func TestConnectorReviewSyncSchedulerHonorsRetryAfterButManualForceBypasses(t *testing.T) {
	r, home := reviewRuntime(t)
	c := lore.ConnectorConfig{ID: "scheduled", Provider: "custom", Workspace: "review", Reader: []string{"reader"}, Discovery: reviewCommand(t, home, "scheduled-discovery", `[]`, false), IntervalMs: 60000}
	reviewConfig(t, home, lore.LoreConfig{Connectors: []lore.ConnectorConfig{c}})
	_, e := r.SyncConnector(context.Background(), c, func(context.Context) ([]lore.DiscoveredSource, error) {
		return nil, &lore.ProviderRateLimitError{Provider: "synthetic", RetryAfter: 45 * time.Minute}
	})
	if e == nil {
		t.Fatal("missing rate-limit failure")
	}
	status, e := r.Sync(context.Background(), c.ID, false, false)
	if e != nil || len(status) != 1 || status[0].RetryAt == "" || status[0].LastScanAt != "" {
		t.Fatal("scheduled Sync bypassed rate-limit delay", status, e)
	}
	status, e = r.Sync(context.Background(), c.ID, false, true)
	if e != nil || len(status) != 1 || status[0].RetryAt != "" || status[0].LastError != "" || status[0].LastScanAt == "" {
		t.Fatal("manual forced Sync did not execute configured metadata discovery", status, e)
	}
}
