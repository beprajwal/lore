package lore

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGitHubProcessHelper(t *testing.T) {
	if os.Getenv("LORE_GITHUB_HELPER") != "1" {
		return
	}
	var fixtures map[string]struct {
		Body json.RawMessage `json:"body"`
		Link string          `json:"link"`
		Raw  string          `json:"raw"`
	}
	b, _ := os.ReadFile(os.Getenv("LORE_GITHUB_FIXTURE"))
	json.Unmarshal(b, &fixtures)
	args := os.Args
	for len(args) > 0 && args[0] != "--" {
		args = args[1:]
	}
	args = args[1:]
	if len(args) < 2 || args[0] != "api" {
		os.Exit(3)
	}
	route := args[1]
	page := "1"
	for i, a := range args {
		if a == "--raw-field" && i+1 < len(args) && strings.HasPrefix(args[i+1], "page=") {
			page = strings.TrimPrefix(args[i+1], "page=")
		}
		if a == "--header" && i+1 < len(args) && strings.Contains(args[i+1], "raw+json") {
			route += ":raw"
		}
	}
	if page != "1" {
		route += ":" + page
	}
	if log := os.Getenv("LORE_GITHUB_CALLS"); log != "" {
		f, _ := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		fmt.Fprintln(f, string(mustGoogleJSON(args)))
		f.Close()
	}
	if _, ok := fixtures["ERROR"]; ok {
		fmt.Fprintln(os.Stderr, "Authorization Bearer ghp_private_token secret@example.test")
		os.Exit(1)
	}
	if r, ok := fixtures[route]; ok {
		fmt.Print("HTTP/2.0 200 OK\r\nContent-Type: application/json\r\n")
		if r.Link != "" {
			fmt.Printf("Link: %s\r\n", r.Link)
		}
		fmt.Print("\r\n")
		if r.Raw != "" {
			fmt.Print(r.Raw)
		} else {
			fmt.Print(string(r.Body))
		}
		os.Exit(0)
	}
	fmt.Fprintln(os.Stderr, "unexpected endpoint")
	os.Exit(1)
}
func ghResponse(body any) map[string]any { return map[string]any{"body": body} }
func githubFixture(t *testing.T, data map[string]any) GitHubOptions {
	t.Helper()
	dir := t.TempDir()
	fixture := filepath.Join(dir, "fixture.json")
	os.WriteFile(fixture, mustGoogleJSON(data), 0600)
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	bin := filepath.Join(dir, "gh")
	script := "#!/bin/sh\nexec '" + strings.ReplaceAll(exe, "'", "'\\''") + "' -test.run='^TestGitHubProcessHelper$' -- \"$@\"\n"
	os.WriteFile(bin, []byte(script), 0700)
	t.Setenv("LORE_GITHUB_HELPER", "1")
	t.Setenv("LORE_GITHUB_FIXTURE", fixture)
	return GitHubOptions{Binary: bin, Timeout: 3 * time.Second}
}
func githubPRFixtureBody() map[string]any {
	return map[string]any{"number": 7, "title": "Schema proposal", "body": "Original proposed direction", "state": "closed", "created_at": "2026-06-01T00:00:00Z", "updated_at": "2026-06-04T00:00:00Z", "merged_at": nil, "user": map[string]any{"login": "author"}, "head": map[string]any{"sha": strings.Repeat("a", 40)}}
}
func githubPRFixtures() map[string]any {
	return map[string]any{"repos/example/project/pulls/7": ghResponse(githubPRFixtureBody()), "repos/example/project/issues/7/comments": ghResponse([]any{map[string]any{"id": 11, "body": "Changed after discussion", "created_at": "2026-06-02T00:00:00Z", "updated_at": "2026-06-03T00:00:00Z", "user": map[string]any{"login": "reviewer"}}}), "repos/example/project/pulls/7/reviews": ghResponse([]any{map[string]any{"id": 12, "state": "APPROVED", "body": "Approved with explicit scope", "submitted_at": "2026-06-04T00:00:00Z", "user": map[string]any{"login": "maintainer"}}}), "repos/example/project/pulls/7/comments": ghResponse([]any{map[string]any{"id": 13, "body": "Use qualified schema", "path": "schema.sql", "line": 4, "in_reply_to_id": 9, "user": map[string]any{"login": "reviewer"}}})}
}
func TestGitHubPRIncludesConversations(t *testing.T) {
	opt := githubFixture(t, githubPRFixtures())
	out, e := ReadGitHub(context.Background(), SourceInput{Resource: "https://github.com/example/project/pull/7#discussion_r13"}, opt)
	if e != nil {
		t.Fatal(e)
	}
	for _, want := range []string{"Original proposed direction", "Changed after discussion", "Approved with explicit scope", "Use qualified schema", "reviewer", "maintainer", "#issuecomment-11", "#pullrequestreview-12", "#discussion_r13", "Merged: false"} {
		if !strings.Contains(out.Content, want) {
			t.Errorf("missing %q: %s", want, out.Content)
		}
	}
}
func TestGitHubPRPaginationComplete(t *testing.T) {
	f := githubPRFixtures()
	f["repos/example/project/issues/7/comments"] = map[string]any{"body": []any{}, "link": "<https://api.github.com/repos/example/project/issues/7/comments?page=2>; rel=\"next\""}
	f["repos/example/project/issues/7/comments:2"] = ghResponse([]any{map[string]any{"id": 14, "body": "Second page review context", "user": map[string]any{"login": "later"}}})
	opt := githubFixture(t, f)
	out, e := ReadGitHub(context.Background(), SourceInput{Resource: "https://github.com/example/project/pull/7"}, opt)
	if e != nil || !strings.Contains(out.Content, "Second page review context") {
		t.Fatal(out, e)
	}
}
func TestGitHubReaderSanitizesErrors(t *testing.T) {
	opt := githubFixture(t, map[string]any{"ERROR": ghResponse(nil)})
	_, e := ReadGitHub(context.Background(), SourceInput{Resource: "https://github.com/example/project/pull/7"}, opt)
	if e == nil || strings.Contains(e.Error(), "ghp_") || strings.Contains(e.Error(), "example.test") {
		t.Fatal(e)
	}
}
func TestGitHubPinnedBlob(t *testing.T) {
	sha := strings.Repeat("a", 40)
	opt := githubFixture(t, map[string]any{"repos/example/project/contents/adr/decision.md": ghResponse(map[string]any{"type": "file", "path": "adr/decision.md", "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte("# Accepted decision\nExact source text")), "sha": strings.Repeat("b", 40), "size": 37})})
	out, e := ReadGitHub(context.Background(), SourceInput{Resource: "https://github.com/example/project/blob/" + sha + "/adr/decision.md"}, opt)
	if e != nil || !strings.Contains(out.Content, "Exact source text") {
		t.Fatal(out, e)
	}
	if _, e = ReadGitHub(context.Background(), SourceInput{Resource: "https://github.com/example/project/blob/main/adr/decision.md"}, opt); e == nil {
		t.Fatal("mutable blob accepted as pinned source")
	}
}
func TestGitHubRejectsUnsupportedIdentities(t *testing.T) {
	for _, u := range []string{"https://github.com/example/project/issues/7", "https://github.com.evil/example/project/pull/7", "https://user:token@github.com/example/project/pull/7", "https://github.com/example/project/pull/0"} {
		if _, e := ReadGitHub(context.Background(), SourceInput{Resource: u}, GitHubOptions{}); e == nil {
			t.Fatal(u)
		}
	}
}
func ghSearchItem() map[string]any {
	return map[string]any{"number": 7, "title": "Discovery title", "html_url": "https://github.com/example/project/pull/7", "updated_at": "2026-06-04T00:00:00Z", "pull_request": map[string]any{"url": "https://api.github.com/repos/example/project/pulls/7"}}
}
func TestGitHubDiscoveryExplicitRepositoryScope(t *testing.T) {
	opt := githubFixture(t, map[string]any{"search/issues": ghResponse(map[string]any{"total_count": 1, "incomplete_results": false, "items": []any{ghSearchItem()}})})
	log := filepath.Join(t.TempDir(), "calls")
	t.Setenv("LORE_GITHUB_CALLS", log)
	got, e := DiscoverGitHub(context.Background(), GitHubDiscoveryConfig{Repositories: []string{"example/project"}, Query: "schema", After: "2026-06-01"}, opt)
	if e != nil || len(got) != 1 {
		t.Fatal(got, e)
	}
	if got[0].Source.Content != nil || got[0].Source.Retention != "reference" {
		t.Fatal(got)
	}
	b, _ := os.ReadFile(log)
	var argv []string
	if e := json.Unmarshal(bytes.TrimSpace(b), &argv); e != nil {
		t.Fatal(e)
	}
	args := strings.Join(argv, " ")
	for _, want := range []string{"--method", "GET", "--hostname", "github.com", "is:pr repo:example/project schema updated:>=2026-06-01"} {
		if !strings.Contains(args, want) {
			t.Fatal(args)
		}
	}
}
func TestGitHubDiscoveryRejectsIncompleteAndSearchCap(t *testing.T) {
	for _, body := range []any{map[string]any{"total_count": 1, "incomplete_results": true, "items": []any{ghSearchItem()}}, map[string]any{"total_count": 1001, "incomplete_results": false, "items": []any{ghSearchItem()}}} {
		t.Run(fmt.Sprint(body), func(t *testing.T) {
			opt := githubFixture(t, map[string]any{"search/issues": ghResponse(body)})
			got, e := DiscoverGitHub(context.Background(), GitHubDiscoveryConfig{Repositories: []string{"example/project"}}, opt)
			if e == nil || len(got) != 0 {
				t.Fatal(got, e)
			}
		})
	}
}
func TestGitHubDiscoveryRequiresRepositories(t *testing.T) {
	if _, e := DiscoverGitHub(context.Background(), GitHubDiscoveryConfig{Query: "schema"}, GitHubOptions{}); e == nil {
		t.Fatal("unscoped account search")
	}
}

func TestGitHubDiscoveryFailsOnIssuesAndPageCap(t *testing.T) {
	for _, body := range []any{map[string]any{"total_count": 1, "incomplete_results": false, "items": []any{map[string]any{"number": 7, "title": "Issue masquerading as PR", "html_url": "https://github.com/example/project/issues/7", "updated_at": "2026-06-04T00:00:00Z"}}}, map[string]any{"total_count": 2, "incomplete_results": false, "items": []any{ghSearchItem()}}} {
		t.Run(fmt.Sprint(body), func(t *testing.T) {
			opt := githubFixture(t, map[string]any{"search/issues": ghResponse(body)})
			got, e := DiscoverGitHub(context.Background(), GitHubDiscoveryConfig{Repositories: []string{"example/project"}, PageSize: 1, MaxPages: 1}, opt)
			if e == nil || len(got) != 0 {
				t.Fatal(got, e)
			}
		})
	}
}
func TestGitHubPinnedRawFallback(t *testing.T) {
	opt := githubFixture(t, map[string]any{"repos/example/project/contents/adr.md": ghResponse(map[string]any{"type": "file", "path": "adr.md", "encoding": "none", "sha": strings.Repeat("b", 40), "size": 19}), "repos/example/project/contents/adr.md:raw": map[string]any{"raw": "# Raw pinned source"}})
	out, e := ReadGitHub(context.Background(), SourceInput{Resource: "https://github.com/example/project/blob/" + strings.Repeat("a", 40) + "/adr.md"}, opt)
	if e != nil || !strings.Contains(out.Content, "# Raw pinned source") {
		t.Fatal(out, e)
	}
}
func TestGitHubConversationCannotFollowForeignLink(t *testing.T) {
	f := githubPRFixtures()
	f["repos/example/project/issues/7/comments"] = map[string]any{"body": []any{}, "link": "<https://private.example.test/repos/example/project/issues/7/comments?page=2>; rel=\"next\""}
	opt := githubFixture(t, f)
	if _, e := ReadGitHub(context.Background(), SourceInput{Resource: "https://github.com/example/project/pull/7"}, opt); e == nil {
		t.Fatal("foreign pagination link accepted")
	}
}
func TestGitHubConversationPageCap(t *testing.T) {
	f := githubPRFixtures()
	for page := 1; page <= 10; page++ {
		key := "repos/example/project/issues/7/comments"
		if page > 1 {
			key += fmt.Sprint(":", page)
		}
		f[key] = map[string]any{"body": []any{}, "link": fmt.Sprintf("<https://api.github.com/repos/example/project/issues/7/comments?page=%d>; rel=\"next\"", page+1)}
	}
	opt := githubFixture(t, f)
	out, e := ReadGitHub(context.Background(), SourceInput{Resource: "https://github.com/example/project/pull/7"}, opt)
	if e == nil || out.Content != "" {
		t.Fatal(out, e)
	}
}
func TestGitHubSourceSizeCap(t *testing.T) {
	f := githubPRFixtures()
	pr := githubPRFixtureBody()
	pr["body"] = strings.Repeat("x", MaxSourceBytes+1)
	f["repos/example/project/pulls/7"] = ghResponse(pr)
	opt := githubFixture(t, f)
	if _, e := ReadGitHub(context.Background(), SourceInput{Resource: "https://github.com/example/project/pull/7"}, opt); e == nil {
		t.Fatal("oversized source accepted")
	}
}

func TestGitHubPRRepositoryCaseIsInsensitive(t *testing.T) {
	f := githubPRFixtures()
	pr := githubPRFixtureBody()
	pr["html_url"] = "https://github.com/Example/Project/pull/7"
	f["repos/example/project/pulls/7"] = ghResponse(pr)
	opt := githubFixture(t, f)
	if _, e := ReadGitHub(context.Background(), SourceInput{Resource: "https://github.com/example/project/pull/7"}, opt); e != nil {
		t.Fatal(e)
	}
}
