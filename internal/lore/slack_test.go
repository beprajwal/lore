package lore

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSlackThreadPaginationAndAttribution(t *testing.T) {
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "GET" || r.URL.Path != "/conversations.replies" || r.Header.Get("Authorization") != "Bearer secret-token" {
			t.Error("unexpected request")
		}
		if r.URL.Query().Get("channel") != "C123" || r.URL.Query().Get("ts") != "1700000000.000001" {
			t.Error(r.URL.String())
		}
		if r.URL.Query().Get("cursor") == "" {
			fmt.Fprint(w, `{"ok":true,"messages":[{"ts":"1700000000.000001","user":"U1","text":"I propose SQLite.","reply_count":1}],"has_more":true,"response_metadata":{"next_cursor":"next"}}`)
		} else {
			fmt.Fprint(w, `{"ok":true,"messages":[{"ts":"1700000001.000002","thread_ts":"1700000000.000001","user":"U2","text":"Approved for prototype."}],"has_more":false}`)
		}
	}))
	defer s.Close()
	out, e := ReadSlack(context.Background(), SourceInput{Resource: "https://example.slack.com/archives/C123/p1700000000000001"}, SlackOptions{Token: "secret-token", BaseURL: s.URL, Client: s.Client()})
	if e != nil {
		t.Fatal(e)
	}
	if calls != 2 || !strings.Contains(out.Content, "U2") || !strings.Contains(out.Content, "1700000001.000002") || !strings.Contains(out.Content, "Approved for prototype.") || out.Revision == "" {
		t.Fatal(out, calls)
	}
}
func TestSlackLimitsNeverYieldPartialThread(t *testing.T) {
	for _, mode := range []string{"cap", "loop", "incomplete", "429", "auth", "redaction", "huge"} {
		t.Run(mode, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch mode {
				case "429":
					w.Header().Set("Retry-After", "23")
					w.WriteHeader(429)
					fmt.Fprint(w, "secret-token")
				case "auth":
					fmt.Fprint(w, `{"ok":false,"error":"invalid_auth"}`)
				case "redaction":
					fmt.Fprint(w, `{"ok":false,"error":"secret-token"}`)
				case "huge":
					fmt.Fprint(w, strings.Repeat("x", MaxSourceBytes+1))
				case "incomplete":
					fmt.Fprint(w, `{"ok":true,"has_more":true,"messages":[]}`)
				default:
					fmt.Fprint(w, `{"ok":true,"has_more":true,"response_metadata":{"next_cursor":"same"},"messages":[{"ts":"1700000000.000001","text":"partial"}]}`)
				}
			}))
			defer s.Close()
			out, e := ReadSlack(context.Background(), SourceInput{Resource: "https://example.slack.com/archives/C123/p1700000000000001"}, SlackOptions{Token: "secret-token", BaseURL: s.URL, Client: s.Client(), MaxPages: 2})
			if e == nil || out.Content != "" || strings.Contains(e.Error(), "secret-token") {
				t.Fatal(out, e)
			}
			if mode == "429" {
				var rate *ProviderRateLimitError
				if !errors.As(e, &rate) || rate.RetryAfter != 23*time.Second {
					t.Fatal(e)
				}
			}
		})
	}
}
func TestSlackDiscoveryUsesMetadataWithoutReadingEveryThread(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/conversations.history":
			if r.URL.Query().Get("oldest") != "1690000000.000000" {
				t.Error("missing oldest")
			}
			fmt.Fprint(w, `{"ok":true,"messages":[{"ts":"1700000000.000001","text":"root","reply_count":1}],"has_more":false}`)
		case "/conversations.replies":
			t.Error("discovery must not fetch thread bodies")
			fmt.Fprint(w, `{"ok":true,"messages":[{"ts":"1700000000.000001","text":"root","user":"U1"},{"ts":"1700000001.000002","text":"reply","user":"U2","thread_ts":"1700000000.000001"}],"has_more":false}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer s.Close()
	sources, e := DiscoverSlack(context.Background(), SlackDiscoveryConfig{Channels: []string{"C123"}, Oldest: "1690000000.000000", WorkspaceURL: "https://example.slack.com", MaxPages: 2, Limit: 15}, SlackOptions{Token: "token", Client: s.Client(), BaseURL: s.URL})
	if e != nil || len(sources) != 1 {
		t.Fatal(sources, e)
	}
	if sources[0].Key != "slack:example.slack.com:C123:1700000000.000001" || sources[0].Revision == "" || !strings.Contains(sources[0].Source.Resource, "p1700000000000001") {
		t.Fatal(sources)
	}
}
