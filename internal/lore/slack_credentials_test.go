package lore

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestSlackCredentialFileProviderOption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "slack", "credentials.json")
	raw, err := json.Marshal(map[string]string{"credentialFile": path})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseProviderAccess(raw); err != nil {
		t.Fatalf("non-secret credential location rejected: %v", err)
	}
}

func TestListSlackChannelsPaginatesMetadataOnly(t *testing.T) {
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/conversations.list" || r.Header.Get("Authorization") != "Bearer synthetic-token" {
			t.Errorf("unexpected request")
		}
		if r.URL.Query().Get("types") != "public_channel,private_channel" {
			t.Errorf("unexpected channel types")
		}
		if calls == 1 {
			fmt.Fprint(w, `{"ok":true,"channels":[{"id":"C123","name":"data","is_private":false}],"response_metadata":{"next_cursor":"next"}}`)
		} else {
			fmt.Fprint(w, `{"ok":true,"channels":[{"id":"G123","name":"apps","is_private":true}],"response_metadata":{}}`)
		}
	}))
	defer s.Close()
	channels, err := ListSlackChannels(context.Background(), "https://example.slack.com", SlackOptions{Token: "synthetic-token", Client: s.Client(), BaseURL: s.URL})
	if err != nil || len(channels) != 2 || calls != 2 {
		t.Fatalf("metadata pages: %d %d %v", len(channels), calls, err)
	}
}

func TestSlackCredentialFileNeverFallsBackToEnvironment(t *testing.T) {
	t.Setenv("LORE_SLACK_TOKEN", "synthetic-environment-secret")
	_, err := ReadSlack(context.Background(), SourceInput{Resource: "https://example.slack.com/archives/C123/p1700000000000000"}, SlackOptions{CredentialFile: filepath.Join(t.TempDir(), "missing.json")})
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "credential") || strings.Contains(err.Error(), "synthetic-environment-secret") {
		t.Fatalf("expected safe credential failure, got %v", err)
	}
}

func TestSlackCredentialFileRequiresAbsolutePath(t *testing.T) {
	if _, err := ParseProviderAccess(json.RawMessage(`{"credentialFile":"relative.json"}`)); err == nil {
		t.Fatal("relative credentials accepted")
	}
}

func TestSlackCredentialFileAndExplicitTokenAreAmbiguous(t *testing.T) {
	t.Setenv("TEST_LORE_SLACK_TOKEN", "synthetic-token")
	path := filepath.Join(t.TempDir(), "credentials.json")
	raw, _ := json.Marshal(map[string]string{"credentialFile": path, "tokenEnv": "TEST_LORE_SLACK_TOKEN"})
	if _, err := ParseProviderAccess(raw); err == nil {
		t.Fatal("ambiguous credential sources accepted")
	}
}
