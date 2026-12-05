package lore

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestLinearNativeHostsNeverFallBackToHTML(t *testing.T) {
	forbidProviderHTML(t)
	for _, resource := range []string{"https://linear.app/acme/issue/ENG-7/proposal", "https://linear.app/acme/project/platform-aabbcc112233/overview", "https://linear.app/acme/settings"} {
		_, err := ResolveSource(context.Background(), SourceInput{Kind: "url", Resource: resource}, providerConfig("linear", "/not-installed/linear"))
		if err == nil || strings.Contains(err.Error(), "raw HTTP") {
			t.Fatalf("Linear URL used HTML or succeeded: %s %v", resource, err)
		}
	}
}

func TestLinearConnectorMatchesExternalWorkspace(t *testing.T) {
	c := ConnectorConfig{ID: "linear-a", Provider: "linear", Workspace: "work", ReaderOptions: json.RawMessage(`{"workspace":"acme"}`)}
	if !inspectConnectorMatches(c, "linear", "work", "", "https://linear.app/acme/issue/ENG-7/proposal") {
		t.Fatal("matching Linear workspace rejected")
	}
	if inspectConnectorMatches(c, "linear", "work", "", "https://linear.app/other/issue/ENG-7/proposal") {
		t.Fatal("another Linear workspace matched")
	}
}

func TestLinearAliasesShareResolvedSourceIdentity(t *testing.T) {
	body := "Synthetic source"
	for _, urls := range [][]string{
		{"https://linear.app/acme/issue/ENG-7/old-title", "https://linear.app/acme/issue/ENG-7/new-title", "https://linear.app/acme/issue/ENG-7"},
		{"https://linear.app/acme/project/old-name-aabbcc112233/overview", "https://linear.app/acme/project/new-name-aabbcc112233", "https://linear.app/acme/project/aabbcc112233"},
	} {
		var first ResolvedSource
		for i, raw := range urls {
			got, err := ResolveSource(context.Background(), SourceInput{Kind: "url", Resource: raw, Content: &body}, LoreConfig{})
			if err != nil {
				t.Fatal(err)
			}
			if i == 0 {
				first = got
				continue
			}
			if got.ID != first.ID || got.Resource != first.Resource {
				t.Fatalf("aliases split source identity: %s vs %s", first.Resource, got.Resource)
			}
		}
	}
}
