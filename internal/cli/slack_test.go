package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSlackManifestIsReadOnlyUserOAuth(t *testing.T) {
	code, out, errout := invoke(t, t.TempDir(), []string{"slack", "manifest"}, "")
	if code != 0 {
		t.Fatalf("manifest: %s", errout)
	}
	var doc struct {
		OAuth struct {
			PKCE   bool `json:"pkce_enabled"`
			Scopes struct {
				User []string `json:"user"`
				Bot  []string `json:"bot"`
			} `json:"scopes"`
			Redirects []string `json:"redirect_urls"`
		} `json:"oauth_config"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if !doc.OAuth.PKCE || len(doc.OAuth.Scopes.Bot) != 0 || len(doc.OAuth.Scopes.User) != 4 || len(doc.OAuth.Redirects) != 1 || doc.OAuth.Redirects[0] != "http://localhost:8765/slack/callback" {
		t.Fatalf("unexpected OAuth manifest: %s", out)
	}
	for _, s := range doc.OAuth.Scopes.User {
		if strings.Contains(s, "write") || strings.HasPrefix(s, "im:") {
			t.Fatalf("unexpected scope %s", s)
		}
	}
}

func TestSlackLoginRequiresAppAndWorkspace(t *testing.T) {
	code, _, errout := invoke(t, t.TempDir(), []string{"slack", "login"}, "")
	if code == 0 || !strings.Contains(errout, "client-id") {
		t.Fatalf("invalid login accepted: %s", errout)
	}
}
