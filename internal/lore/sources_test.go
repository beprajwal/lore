package lore

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSourceCommandHelper(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "--" {
		return
	}
	switch os.Args[len(os.Args)-1] {
	case "reader":
		fmt.Print(`{"content":"Ada proposed queues.","revision":"native-17"}`)
	case "extractor":
		fmt.Print(`{"records":[{"kind":"decision","title":"Queues","body":"Consider queues.","decisionState":"proposed","evidence":[{"quote":"Ada proposed queues."}]}]}`)
	case "unknown":
		fmt.Print(`{"records":[{"kind":"fact","title":"Bad","body":"Bad","id":"forged","evidence":[{"quote":"Ada"}]}]}`)
	case "sleep":
		time.Sleep(time.Hour)
	}
	os.Exit(0)
}
func helperCommand(mode string) []string {
	return []string{os.Args[0], "-test.run=^TestSourceCommandHelper$", "--", mode}
}
func textPointer(value string) *string { return &value }
func TestSourcesReferenceAndOriginal(t *testing.T) {
	ctx := context.Background()
	s, err := ResolveSource(ctx, SourceInput{Kind: "note", Resource: "note:one", Content: textPointer("Ada proposed queues.")}, LoreConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if s.Retention != "original" || s.Revision != Hash(s.Content) {
		t.Fatalf("bad original %+v", s)
	}
	path := filepath.Join(t.TempDir(), "note.md")
	if err = os.WriteFile(path, []byte("Text"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err = ResolveSource(ctx, SourceInput{Kind: "file", Resource: path}, LoreConfig{})
	if err != nil || s.Retention != "reference" {
		t.Fatalf("bad file %v %+v", err, s)
	}
	if _, err = ResolveSource(ctx, SourceInput{Kind: "file", Resource: path, Retention: "original"}, LoreConfig{}); err == nil {
		t.Fatal("external originals accepted")
	}
}
func TestConfiguredReaderPreservesNativeRevision(t *testing.T) {
	s, err := ResolveSource(context.Background(), SourceInput{Kind: "url", Resource: "https://example.test/doc", Reader: helperCommand("reader")}, LoreConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if s.ProviderRevision != "native-17" || s.Revision == s.ProviderRevision {
		t.Fatalf("revision lost %+v", s)
	}
}
func TestConfiguredReaderOverridesInlineContent(t *testing.T) {
	for _, kind := range []string{"note", "file", "session"} {
		s, err := ResolveSource(context.Background(), SourceInput{Kind: kind, Resource: "provider:opaque-id", Content: textPointer("stale"), Reader: helperCommand("reader")}, LoreConfig{})
		if err != nil {
			t.Fatal(err)
		}
		if s.Content != "Ada proposed queues." || s.ProviderRevision != "native-17" || s.Resource != "provider:opaque-id" {
			t.Fatalf("reader precedence/identity lost for %s: %+v", kind, s)
		}
	}
}
func TestCanonicalURLPreservesBunIdentity(t *testing.T) {
	for input, want := range map[string]string{
		"https://EXAMPLE.test/a/../doc#part":    "https://example.test/doc",
		"https://例え.テスト/doc":                    "https://xn--r8jz45g.xn--zckzah/doc",
		"https://EXAMPLE.test:443/a/%2e%2e/doc": "https://example.test/doc",
		"https://example.test/a%2Fb/./c/..":     "https://example.test/a%2Fb/",
		"https://example.test/a//b":             "https://example.test/a//b",
		"http://[::1]:80/a/../":                 "http://[::1]/",
	} {
		got, err := canonicalURL(input)
		if err != nil || got != want {
			t.Errorf("canonicalURL(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
}
func TestHTTPSourceBoundsAndNormalization(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/large" {
			io.WriteString(w, strings.Repeat("x", 2*1024*1024+1))
			return
		}
		io.WriteString(w, "Meeting notes.")
	}))
	defer server.Close()
	s, err := ResolveSource(context.Background(), SourceInput{Kind: "url", Resource: server.URL + "/#section"}, LoreConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(s.Resource, "#") || s.Content != "Meeting notes." {
		t.Fatalf("bad source %+v", s)
	}
	if _, err = ResolveSource(context.Background(), SourceInput{Kind: "url", Resource: server.URL + "/large"}, LoreConfig{}); err == nil {
		t.Fatal("oversized source accepted")
	}
}
func TestExtractionKeepsProposalsAndRejectsForgedIdentity(t *testing.T) {
	req := CaptureRequest{Workspace: "krane", Source: SourceInput{Kind: "note", Resource: "one", Content: textPointer("Ada proposed queues.")}}
	source, err := ResolveSource(context.Background(), req.Source, LoreConfig{})
	if err != nil {
		t.Fatal(err)
	}
	records, err := ExtractRecords(context.Background(), req, source, LoreConfig{Extractor: helperCommand("extractor")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].DecisionState != "proposed" {
		t.Fatalf("bad records %+v", records)
	}
	if _, err = ExtractRecords(context.Background(), req, source, LoreConfig{Extractor: helperCommand("unknown")}, nil); err == nil {
		t.Fatal("forged model identity accepted")
	}
	empty := []RecordDraft{}
	req.Records = &empty
	records, err = ExtractRecords(context.Background(), req, source, LoreConfig{}, nil)
	if err != nil || len(records) != 0 {
		t.Fatalf("explicit source-only lost %v", err)
	}
}
func TestCommandCancellation(t *testing.T) {
	var output any
	start := time.Now()
	err := RunJSONCommand(context.Background(), helperCommand("sleep"), map[string]string{}, 30*time.Millisecond, &output)
	if err == nil || time.Since(start) > time.Second {
		t.Fatalf("command not bounded %v", err)
	}
}
func TestOllamaStructuredProtocol(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		json.NewDecoder(r.Body).Decode(&request)
		if request["model"] != "installed-model" || request["stream"] != false {
			t.Error("invalid model protocol")
		}
		json.NewEncoder(w).Encode(map[string]any{"message": map[string]string{"content": `{"records":[]}`}})
	}))
	defer server.Close()
	out, err := ExtractWithOllama(context.Background(), map[string]any{"source": map[string]any{"content": "Ada proposed queues."}}, OllamaOptions{Model: "installed-model", URL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := out["records"]; !ok {
		t.Fatal("records missing")
	}
	if _, err = ExtractWithOllama(context.Background(), map[string]any{}, OllamaOptions{}); err == nil {
		t.Fatal("implicit model accepted")
	}
}

func TestClaudeAppLinksRequireExplicitExportOrForward(t *testing.T) {
	forbidProviderHTML(t)
	for _, resource := range []string{"https://claude.ai/artifacts/example", "https://claude.ai/public/artifacts/example", "https://claude.ai/chat/example", "https://claude.ai/share/example"} {
		_, err := ResolveSource(context.Background(), SourceInput{Kind: "url", Resource: resource}, LoreConfig{})
		if err == nil || !strings.Contains(err.Error(), "export") || strings.Contains(err.Error(), "raw HTTP") {
			t.Fatalf("Claude app link fetched as website: %s %v", resource, err)
		}
	}
	text := "Exported artifact source text."
	got, err := ResolveSource(context.Background(), SourceInput{Kind: "url", Resource: "https://claude.ai/artifacts/example", Content: &text}, LoreConfig{})
	if err != nil || got.Content != text {
		t.Fatal("explicit forward rejected", got, err)
	}
}

func TestHTTPHTMLExtractsArticleAndRejectsShellsAndBinary(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/article":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, `<html><head><title>Architecture update</title><style>STYLE SECRET</style></head><body><nav>NAV SECRET</nav><article><h1>Storage proposal</h1><p>Ada proposed <b>SQLite</b> for the prototype.</p><p>See <a href="/decision">decision notes</a>.</p><script>SCRIPT SECRET</script></article><footer>FOOTER SECRET</footer></body></html>`)
		case "/shell":
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, `<html><body><div id="root"></div><script>bootstrap()</script></body></html>`)
		case "/login":
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, `<html><body><h1>Sign in</h1><form><input type="password"/><button>Continue</button></form></body></html>`)
		case "/pdf":
			w.Header().Set("Content-Type", "application/pdf")
			io.WriteString(w, "%PDF-1.7\nNot extracted text")
		case "/html-binary":
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, "%PDF-1.7\nNot extracted text")
		case "/redirect":
			http.Redirect(w, r, "https://claude.ai/artifacts/example", http.StatusFound)
		case "/binary":
			w.Header().Set("Content-Type", "text/plain")
			w.Write([]byte{'a', 0, 'b'})
		}
	}))
	defer server.Close()
	source, err := ResolveSource(context.Background(), SourceInput{Kind: "url", Resource: server.URL + "/article"}, LoreConfig{})
	if err != nil || !strings.Contains(source.Content, "Ada proposed SQLite for the prototype.") || source.Title != "Architecture update" || strings.Contains(source.Content, "SECRET") || strings.Contains(source.Content, "<html>") {
		t.Fatal(source, err)
	}
	for _, path := range []string{"/shell", "/login", "/pdf", "/binary", "/html-binary", "/redirect"} {
		if _, err := ResolveSource(context.Background(), SourceInput{Kind: "url", Resource: server.URL + path}, LoreConfig{}); err == nil {
			t.Fatal("unsupported body accepted", path)
		}
	}
	file := filepath.Join(t.TempDir(), "export.pdf")
	os.WriteFile(file, []byte("%PDF-1.7\nNot extracted text"), 0600)
	if _, err := ResolveSource(context.Background(), SourceInput{Kind: "file", Resource: file}, LoreConfig{}); err == nil {
		t.Fatal("binary file accepted as text")
	}
}
