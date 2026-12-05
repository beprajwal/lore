package lore

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func slackAuthTestPath(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "credentials", "slack.json")
}
func slackAuthTestRedirect(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	return fmt.Sprintf("http://localhost:%d/slack/callback", port)
}
func slackAuthTestEndpoints(t *testing.T, handler http.Handler) {
	t.Helper()
	server := httptest.NewServer(handler)
	old := slackAuthEndpoints
	slackAuthEndpoints = slackOAuthEndpoints{Authorize: server.URL + "/authorize", Access: server.URL + "/access", AuthTest: server.URL + "/auth"}
	t.Cleanup(func() { slackAuthEndpoints = old; server.Close() })
}
func TestSlackLoginPKCEAndPrivateCredential(t *testing.T) {
	path := slackAuthTestPath(t)
	redirect := slackAuthTestRedirect(t)
	var challenge string
	var calls atomic.Int32
	slackAuthTestEndpoints(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Errorf("non POST token request")
		}
		r.ParseForm()
		if r.URL.Path == "/access" {
			calls.Add(1)
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(sum[:]) != challenge || r.Form.Get("client_secret") != "" || r.Form.Get("redirect_uri") != redirect {
				t.Errorf("PKCE or redirect mismatch")
			}
			fmt.Fprint(w, `{"ok":true,"team":{"id":"T1"},"authed_user":{"id":"U1","token_type":"user","scope":"channels:read,channels:history,groups:read,groups:history","access_token":"synthetic-user-token","refresh_token":"synthetic-refresh","expires_in":3600}}`)
		} else {
			if r.Header.Get("Authorization") != "Bearer synthetic-user-token" {
				t.Error("missing bearer")
			}
			fmt.Fprint(w, `{"ok":true,"url":"https://acme.slack.com/","team_id":"T1","user_id":"U1"}`)
		}
	}))
	status, err := SlackLogin(context.Background(), SlackLoginOptions{ClientID: "123.456", WorkspaceURL: "https://acme.slack.com", CredentialFile: path, RedirectURL: redirect, OnAuthorize: func(raw string) error {
		u, e := url.Parse(raw)
		if e != nil {
			return e
		}
		q := u.Query()
		challenge = q.Get("code_challenge")
		if q.Get("scope") != "" || q.Get("user_scope") == "" || q.Get("code_challenge_method") != "S256" || q.Get("state") == "" {
			t.Error("unsafe authorize request")
		}
		client := &http.Client{Timeout: time.Second}
		bad := redirect + "?state=wrong&code=bad"
		r, e := client.Get(bad)
		if e != nil {
			return e
		}
		r.Body.Close()
		if r.StatusCode != 400 {
			t.Error("state mismatch accepted")
		}
		response, e := client.Get(redirect + "?state=" + url.QueryEscape(q.Get("state")) + "&code=synthetic-code")
		if e == nil {
			response.Body.Close()
		}
		return e
	}})
	if err != nil || !status.Connected || status.TeamID != "T1" || !status.Refreshable || calls.Load() != 1 {
		t.Fatalf("login failed: %+v %v", status, err)
	}
	for _, name := range []string{path, filepath.Dir(path)} {
		info, e := os.Stat(name)
		if e != nil {
			t.Fatal(e)
		}
		want := os.FileMode(0600)
		if info.IsDir() {
			want = 0700
		}
		if info.Mode().Perm() != want {
			t.Errorf("not private: %s %v", name, info.Mode())
		}
	}
	token, err := SlackCredentialToken(context.Background(), path, "https://acme.slack.com")
	if err != nil || token != "synthetic-user-token" {
		t.Fatalf("credential read failed: %v", err)
	}
	public, err := InspectSlackCredential(path)
	encoded, _ := json.Marshal(public)
	if err != nil || strings.Contains(string(encoded), "synthetic") {
		t.Fatal("status leaks secrets")
	}
	if _, err := SlackCredentialToken(context.Background(), path, "https://other.slack.com"); err == nil {
		t.Fatal("wrong workspace accepted")
	}
}

func TestSlackLoginRejectsWrongWorkspaceWithoutPersisting(t *testing.T) {
	path := slackAuthTestPath(t)
	redirect := slackAuthTestRedirect(t)
	slackAuthTestEndpoints(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/access" {
			fmt.Fprint(w, `{"ok":true,"team":{"id":"T2"},"authed_user":{"id":"U1","token_type":"user","scope":"channels:read,channels:history,groups:read,groups:history","access_token":"SECRET"}}`)
		} else {
			fmt.Fprint(w, `{"ok":true,"url":"https://other.slack.com/","team_id":"T2","user_id":"U1"}`)
		}
	}))
	_, err := SlackLogin(context.Background(), SlackLoginOptions{ClientID: "123.456", WorkspaceURL: "https://acme.slack.com", CredentialFile: path, RedirectURL: redirect, OnAuthorize: func(raw string) error {
		u, _ := url.Parse(raw)
		r, e := http.Get(redirect + "?state=" + u.Query().Get("state") + "&code=code")
		if e == nil {
			r.Body.Close()
		}
		return e
	}})
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("wrong workspace not rejected safely: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("wrong workspace persisted")
	}
}

func TestSlackRefreshRotationSerializedAndPersisted(t *testing.T) {
	path := slackAuthTestPath(t)
	var refreshed atomic.Int32
	credential := slackCredential{Version: 1, ClientID: "123.456", UserID: "U1", TeamID: "T1", WorkspaceURL: "https://acme.slack.com", Scopes: []string{"channels:read"}, AccessToken: "old", RefreshToken: "refresh-old", ExpiresAt: time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)}
	if err := writeSlackCredential(path, credential); err != nil {
		t.Fatal(err)
	}
	slackAuthTestEndpoints(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/access" {
			r.ParseForm()
			if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != "refresh-old" || r.Form.Get("client_secret") != "" {
				t.Error("wrong refresh form")
			}
			refreshed.Add(1)
			fmt.Fprint(w, `{"ok":true,"token_type":"user","scope":"identify,channels:read","access_token":"new","refresh_token":"refresh-new","expires_in":3600}`)
		} else {
			if r.Header.Get("Authorization") != "Bearer new" {
				t.Error("wrong validation token")
			}
			fmt.Fprint(w, `{"ok":true,"url":"https://acme.slack.com/","team_id":"T1","user_id":"U1"}`)
		}
	}))
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			token, err := SlackCredentialToken(context.Background(), path, "https://acme.slack.com")
			if err != nil || token != "new" {
				t.Errorf("refresh failed: %v", err)
			}
		}()
	}
	wg.Wait()
	if refreshed.Load() != 1 {
		t.Fatalf("rotating token reused %d times", refreshed.Load())
	}
	saved, err := readSlackCredential(path)
	if err != nil || saved.RefreshToken != "refresh-new" || !containsSlackScope(saved.Scopes, "identify") {
		t.Fatal("rotation not durable")
	}
}

func TestSlackCredentialRejectsUnsafePathsAndScopes(t *testing.T) {
	path := slackAuthTestPath(t)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(filepath.Dir(path), "target")
	os.WriteFile(target, []byte(`{}`), 0600)
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectSlackCredential(path); err == nil {
		t.Fatal("symlink credential accepted")
	}
	for _, scope := range []string{"chat:write", "im:history", "users:read", "identify"} {
		_, err := SlackLogin(context.Background(), SlackLoginOptions{ClientID: "123.456", WorkspaceURL: "https://acme.slack.com", CredentialFile: path, Scopes: []string{scope}})
		if err == nil {
			t.Fatalf("unsafe scope %s accepted", scope)
		}
	}
	for _, redirect := range []string{"https://example.com/callback", "http://0.0.0.0:8765/slack/callback", "http://localhost:8765/slack/callback?query=1"} {
		_, err := SlackLogin(context.Background(), SlackLoginOptions{ClientID: "123.456", WorkspaceURL: "https://acme.slack.com", CredentialFile: path, RedirectURL: redirect})
		if err == nil {
			t.Fatal("unsafe redirect accepted")
		}
	}
}

func TestSlackRefreshRetainsRotationWhenIdentityCheckFails(t *testing.T) {
	path := slackAuthTestPath(t)
	old := slackCredential{Version: 1, ClientID: "123.456", TeamID: "T1", UserID: "U1", WorkspaceURL: "https://acme.slack.com", Scopes: []string{"channels:read"}, AccessToken: "old", RefreshToken: "old-refresh", ExpiresAt: time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)}
	if err := writeSlackCredential(path, old); err != nil {
		t.Fatal(err)
	}
	var refreshes, checks atomic.Int32
	slackAuthTestEndpoints(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/access" {
			refreshes.Add(1)
			fmt.Fprint(w, `{"ok":true,"token_type":"user","scope":"channels:read","access_token":"new","refresh_token":"new-refresh","expires_in":3600}`)
			return
		}
		if checks.Add(1) == 1 {
			http.Error(w, "synthetic provider failure", 503)
			return
		}
		fmt.Fprint(w, `{"ok":true,"url":"https://acme.slack.com/","team_id":"T1","user_id":"U1"}`)
	}))
	if token, err := SlackCredentialToken(context.Background(), path, "https://acme.slack.com"); err == nil || token != "" {
		t.Fatal("unverified refresh token exposed")
	}
	saved, err := readSlackCredential(path)
	if err != nil || saved.RefreshToken != "new-refresh" {
		t.Fatal("successful rotation lost after transient identity failure")
	}
	token, err := SlackCredentialToken(context.Background(), path, "https://acme.slack.com")
	if err != nil || token != "new" || refreshes.Load() != 1 || checks.Load() != 2 {
		t.Fatalf("refresh recovery failed without repeat rotation: %v", err)
	}
}

func TestSlackOAuthErrorsNeverIncludeProviderSecrets(t *testing.T) {
	slackAuthTestEndpoints(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"ok":false,"error":"SECRET_FROM_PROVIDER"}`)
	}))
	_, err := slackOAuthRequest(context.Background(), url.Values{"refresh_token": {"SECRET_SENT"}})
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("provider error leaked: %v", err)
	}
}

func TestSlackLoginCannotReassignExistingCredentialAccount(t *testing.T) {
	path := slackAuthTestPath(t)
	redirect := slackAuthTestRedirect(t)
	old := slackCredential{Version: 1, ClientID: "123.456", TeamID: "T1", UserID: "U2", WorkspaceURL: "https://acme.slack.com", Scopes: []string{"channels:read"}, AccessToken: "original-account"}
	if err := writeSlackCredential(path, old); err != nil {
		t.Fatal(err)
	}
	slackAuthTestEndpoints(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/access" {
			fmt.Fprint(w, `{"ok":true,"team":{"id":"T1"},"authed_user":{"id":"U1","token_type":"user","scope":"channels:read","access_token":"different-account"}}`)
		} else {
			fmt.Fprint(w, `{"ok":true,"url":"https://acme.slack.com/","team_id":"T1","user_id":"U1"}`)
		}
	}))
	_, err := SlackLogin(context.Background(), SlackLoginOptions{ClientID: "123.456", WorkspaceURL: "https://acme.slack.com", CredentialFile: path, RedirectURL: redirect, Scopes: []string{"channels:read"}, OnAuthorize: func(raw string) error {
		u, _ := url.Parse(raw)
		r, e := http.Get(redirect + "?state=" + u.Query().Get("state") + "&code=code")
		if e == nil {
			r.Body.Close()
		}
		return e
	}})
	if err == nil {
		t.Fatal("credential file silently rebound to another Slack user")
	}
	saved, err := readSlackCredential(path)
	if err != nil || saved.UserID != "U2" || saved.AccessToken != "original-account" {
		t.Fatal("existing account overwritten")
	}
}

func TestSlackStoredGrantAllowsOnlyImplicitIdentityAndChannelReads(t *testing.T) {
	for _, tc := range []struct {
		scopes []string
		valid  bool
	}{
		{[]string{"channels:read", "identify"}, true},
		{[]string{"identify"}, false},
		{[]string{"channels:read", "identify", "chat:write"}, false},
		{[]string{"channels:read", "identify", "im:history"}, false},
		{[]string{"channels:read", "identify", "users:read"}, false},
	} {
		path := slackAuthTestPath(t)
		credential := slackCredential{Version: 1, ClientID: "123.456", UserID: "U1", TeamID: "T1", WorkspaceURL: "https://acme.slack.com", Scopes: tc.scopes, AccessToken: "synthetic"}
		if err := writeSlackCredential(path, credential); err != nil {
			t.Fatal(err)
		}
		_, err := readSlackCredential(path)
		if (err == nil) != tc.valid {
			t.Fatalf("grant %v: valid=%v error=%v", tc.scopes, tc.valid, err)
		}
	}
}
