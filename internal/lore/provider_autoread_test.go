package lore

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type autoreadTransport func(*http.Request) (*http.Response, error)

func (f autoreadTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func forbidProviderHTML(t *testing.T) {
	t.Helper()
	previous := http.DefaultTransport
	http.DefaultTransport = autoreadTransport(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("raw HTTP must not be called for native provider")
	})
	t.Cleanup(func() { http.DefaultTransport = previous })
}
func providerConfig(provider, binary string) LoreConfig {
	access, _ := json.Marshal(ProviderAccess{Binary: binary})
	return LoreConfig{Connectors: []ConnectorConfig{{ID: "source", Provider: provider, Workspace: "demo", ReaderOptions: access}}}
}
func TestAutoReadGoogleUsesNativeAndPreservesIdentity(t *testing.T) {
	forbidProviderHTML(t)
	options := googleFixture(t, map[string]any{"docs documents get": map[string]any{"documentId": "doc1", "title": "Native doc", "revisionId": "provider-r2", "body": map[string]any{"content": []any{googleText("Native source body.\n")}}}})
	input := SourceInput{Kind: "url", Resource: "https://docs.google.com/document/d/doc1/edit#heading=old"}
	source, err := ResolveSource(context.Background(), input, providerConfig("google", options.Binary))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(source.Content, "Native source body.") || source.Title != "Native doc" || source.ProviderRevision != "provider-r2" || source.Revision != Hash(source.Content) || source.Resource != "https://docs.google.com/document/d/doc1/edit" || source.Retention != "reference" {
		t.Fatalf("%+v", source)
	}
	if source.ID != "src_"+Hash("url:" + source.Resource)[:24] {
		t.Fatal("source identity changed")
	}
}
func TestAutoReadGitHubUsesConfiguredGh(t *testing.T) {
	forbidProviderHTML(t)
	options := githubFixture(t, githubPRFixtures())
	source, err := ResolveSource(context.Background(), SourceInput{Kind: "url", Resource: "https://github.com/example/project/pull/7"}, providerConfig("github", options.Binary))
	if err != nil || !strings.Contains(source.Content, "Original proposed direction") || !strings.Contains(source.Content, "Approved with explicit scope") {
		t.Fatalf("%+v %v", source, err)
	}
}
func TestAutoReadExplicitInputOverridesAndNativeFailureNeverFetchesHTML(t *testing.T) {
	forbidProviderHTML(t)
	resource := "https://docs.google.com/document/d/doc1/edit"
	body := "Explicit content."
	configuration := providerConfig("google", "/does-not-exist/gws")
	source, err := ResolveSource(context.Background(), SourceInput{Kind: "url", Resource: resource, Content: &body}, configuration)
	if err != nil || source.Content != body {
		t.Fatalf("explicit content not used %v %v", source, err)
	}
	reader := filepath.Join(t.TempDir(), "reader")
	os.WriteFile(reader, []byte("#!/bin/sh\nprintf '%s' '{\"content\":\"Explicit reader.\",\"revision\":\"custom-r1\"}'\n"), 0700)
	source, err = ResolveSource(context.Background(), SourceInput{Kind: "url", Resource: resource, Reader: []string{reader}}, configuration)
	if err != nil || source.Content != "Explicit reader." || source.ProviderRevision != "custom-r1" {
		t.Fatalf("explicit reader not used %+v %v", source, err)
	}
	if _, err = ResolveSource(context.Background(), SourceInput{Kind: "url", Resource: resource}, configuration); err == nil || strings.Contains(err.Error(), "raw HTTP") {
		t.Fatalf("provider failure must stay native: %v", err)
	}
	for _, resource := range []string{"https://docs.google.com/unsupported/path", "https://github.com/example/project", "https://team.slack.com/unsupported", "https://notes.granola.ai/unsupported"} {
		if _, err = ResolveSource(context.Background(), SourceInput{Kind: "url", Resource: resource}, configuration); err == nil || strings.Contains(err.Error(), "raw HTTP") {
			t.Fatalf("unsupported known host fell back to HTML: %s %v", resource, err)
		}
	}
}
func TestAutoReadAmbiguousProviderAccessRejected(t *testing.T) {
	forbidProviderHTML(t)
	first := providerConfig("google", "/account-a/gws")
	second := providerConfig("google", "/account-b/gws")
	second.Connectors[0].Workspace = "other"
	first.Connectors = append(first.Connectors, second.Connectors...)
	_, err := ResolveSource(context.Background(), SourceInput{Kind: "url", Resource: "https://docs.google.com/document/d/doc1/edit"}, first)
	if err == nil || !strings.Contains(err.Error(), "explicit reader") {
		t.Fatalf("ambiguous accounts not rejected: %v", err)
	}
}
func TestAutoReadGenericHTTPUnchanged(t *testing.T) {
	previous := http.DefaultTransport
	http.DefaultTransport = autoreadTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "example.test" {
			t.Fatalf("unexpected URL %s", r.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("Generic body.")), Header: http.Header{"Etag": []string{"etag-1"}}}, nil
	})
	defer func() { http.DefaultTransport = previous }()
	source, err := ResolveSource(context.Background(), SourceInput{Kind: "url", Resource: "https://example.test/source"}, LoreConfig{})
	if err != nil || source.Content != "Generic body." || source.ProviderRevision != "etag-1" {
		t.Fatalf("%+v %v", source, err)
	}
}

func TestAutoReadDefaultExistingCLIAndScopedConnectorSelection(t *testing.T) {
	forbidProviderHTML(t)
	options := googleFixture(t, map[string]any{"docs documents get": map[string]any{"documentId": "doc1", "title": "Default CLI", "body": map[string]any{"content": []any{googleText("Existing authenticated CLI body.\n")}}}})
	t.Setenv("LORE_GWS_BIN", options.Binary)
	result, err := ResolveSource(context.Background(), SourceInput{Kind: "url", Resource: "https://docs.google.com/document/d/doc1/edit"}, LoreConfig{})
	if err != nil || !strings.Contains(result.Content, "Existing authenticated CLI body.") {
		t.Fatalf("%+v %v", result, err)
	}
	first := providerConfig("github", "/scope-a/gh").Connectors[0]
	first.Options = json.RawMessage(`{"repositories":["example/project"]}`)
	second := providerConfig("github", "/scope-b/gh").Connectors[0]
	second.Options = json.RawMessage(`{"repositories":["other/project"]}`)
	access, err := autoProviderAccess("github", "https://github.com/example/project/pull/7", LoreConfig{Connectors: []ConnectorConfig{first, second}})
	if err != nil || access.Binary != "/scope-a/gh" {
		t.Fatalf("repository scope not respected %+v %v", access, err)
	}
	first = providerConfig("slack", "/scope-a/access").Connectors[0]
	first.Options = json.RawMessage(`{"workspaceURL":"https://team-a.slack.com"}`)
	second = providerConfig("slack", "/scope-b/access").Connectors[0]
	second.Options = json.RawMessage(`{"workspaceURL":"https://team-b.slack.com"}`)
	access, err = autoProviderAccess("slack", "https://team-a.slack.com/archives/C123/p1700000000000000", LoreConfig{Connectors: []ConnectorConfig{first, second}})
	if err != nil || access.Binary != "/scope-a/access" {
		t.Fatalf("Slack workspace not respected %+v %v", access, err)
	}
}
func TestAutoReadNativeAuthenticationFailureIsSanitized(t *testing.T) {
	forbidProviderHTML(t)
	binary := filepath.Join(t.TempDir(), "denied-gws")
	os.WriteFile(binary, []byte("#!/bin/sh\nprintf 'Authorization Bearer synthetic-private-token' >&2\nexit 1\n"), 0700)
	_, err := ResolveSource(context.Background(), SourceInput{Kind: "url", Resource: "https://docs.google.com/document/d/doc1/edit"}, providerConfig("google", binary))
	if err == nil || strings.Contains(err.Error(), "synthetic-private-token") || strings.Contains(err.Error(), "raw HTTP") {
		t.Fatalf("authentication failure not sanitized/native: %v", err)
	}
}
