package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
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

func TestSlackCommandArguments(t *testing.T) {
	// Resolve symlinks (e.g. /var -> /private/var on macOS) because the
	// credential path check rejects symlinked path components.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(home, "missing", "credentials.json")
	usage := "usage: lore slack login|status|channels|manifest"
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no subcommand", nil, usage},
		{"unknown subcommand", []string{"bogus"}, usage},
		{"positional argument", []string{"status", "extra"}, "unexpected Slack command argument"},
		{"relative credential file", []string{"status", "--credential-file", "creds.json"}, "credential-file must be an absolute path"},
		{"client-id on status", []string{"status", "--client-id", "abc"}, "client-id is only valid for login"},
		{"client-id on channels", []string{"channels", "--client-id", "abc"}, "client-id is only valid for login"},
		{"client-id on manifest", []string{"manifest", "--client-id", "abc"}, "client-id is only valid for login"},
		{"login without client-id", []string{"login", "--workspace-url", "https://x.slack.com"}, "login requires --client-id"},
		{"login without workspace-url", []string{"login", "--client-id", "abc"}, "login requires --workspace-url"},
		{"login without either", []string{"login"}, "login requires --client-id"},
		{"manifest with extra option", []string{"manifest", "--workspace-url", "https://x.slack.com"}, "manifest accepts no options"},
		{"manifest with extra argument", []string{"manifest", "extra"}, "unexpected Slack command argument"},
		{"status with workspace-url", []string{"status", "--workspace-url", "https://x.slack.com", "--credential-file", missing}, "status accepts only --credential-file"},
		{"status missing credential", []string{"status", "--credential-file", missing}, "Slack credential file does not exist"},
		{"channels missing credential", []string{"channels", "--credential-file", missing}, "Slack credential file does not exist"},
		{"unknown flag", []string{"status", "--nope"}, "flag provided but not defined"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			err := SlackCommand(context.Background(), home, tt.args, &out, &stderr)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want containing %q (stderr %q)", err, tt.want, stderr.String())
			}
			if out.Len() != 0 {
				t.Fatalf("unexpected output on error: %q", out.String())
			}
		})
	}
}

func TestSlackCommandManifestOutput(t *testing.T) {
	var out, stderr bytes.Buffer
	if err := SlackCommand(context.Background(), t.TempDir(), []string{"manifest"}, &out, &stderr); err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"display_information", "oauth_config", "settings"} {
		if _, ok := doc[key]; !ok {
			t.Fatalf("manifest missing %s: %s", key, out.String())
		}
	}
}
