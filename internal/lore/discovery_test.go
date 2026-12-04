package lore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func discoveryItems(n int, revision string) []DiscoveredSource {
	out := make([]DiscoveredSource, n)
	for i := range out {
		out[i] = DiscoveredSource{Key: fmt.Sprintf("doc-%d", i), Revision: revision, Source: SourceInput{Kind: "url", Resource: fmt.Sprintf("https://example.test/docs/%d", i)}}
	}
	return out
}

func TestConnectorBaselineOverflowReplay(t *testing.T) {
	r, err := NewRuntime(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	c := ConnectorConfig{ID: "notes", Provider: "custom", Workspace: "demo", Baseline: true, MaxCaptures: 2, Reader: []string{"reader"}}
	items := discoveryItems(5, "one")
	discover := func(context.Context) ([]DiscoveredSource, error) { return items, nil }
	s, err := r.SyncConnector(context.Background(), c, discover)
	if err != nil || s.Enqueued != 0 || !s.Initialized {
		t.Fatalf("baseline %+v %v", s, err)
	}
	items = discoveryItems(5, "two")
	s, err = r.SyncConnector(context.Background(), c, discover)
	if err != nil || s.Enqueued != 2 || s.Pending != 3 {
		t.Fatalf("bounded sync %+v %v", s, err)
	}
	s, err = r.SyncConnector(context.Background(), c, discover)
	if err != nil || s.Enqueued != 2 || s.Pending != 1 {
		t.Fatalf("overflow %+v %v", s, err)
	}
	s, err = r.SyncConnector(context.Background(), c, discover)
	if err != nil || s.Enqueued != 1 || s.Pending != 0 {
		t.Fatalf("drain %+v %v", s, err)
	}
	s, err = r.SyncConnector(context.Background(), c, discover)
	if err != nil || s.Enqueued != 0 {
		t.Fatalf("replay %+v %v", s, err)
	}
	status, err := r.Status()
	if err != nil || len(status.Jobs) != 1 || status.Jobs[0].Count != 5 {
		t.Fatalf("jobs %+v %v", status, err)
	}
}

func TestConnectorFailureDoesNotAdvanceAndRejectsSourceCommands(t *testing.T) {
	r, err := NewRuntime(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	c := ConnectorConfig{ID: "notes", Provider: "custom", Workspace: "demo", Reader: []string{"trusted-reader"}, MaxCaptures: 1}
	_, err = r.SyncConnector(context.Background(), c, func(context.Context) ([]DiscoveredSource, error) { return nil, errors.New("provider secret body") })
	if err == nil {
		t.Fatal("expected failure")
	}
	items := discoveryItems(1, "one")
	items[0].Source.Reader = []string{"untrusted-source-command"}
	s, err := r.SyncConnector(context.Background(), c, func(context.Context) ([]DiscoveredSource, error) { return items, nil })
	if err != nil || s.Enqueued != 1 {
		t.Fatalf("recovery %+v %v", s, err)
	}
	jobs, err := r.Jobs()
	if err != nil || len(jobs) != 1 {
		t.Fatalf("jobs %v %v", jobs, err)
	}
	if jobs[0].Request.Source.Reader[0] != "trusted-reader" {
		t.Fatal("source-selected command was trusted")
	}
	bad := discoveryItems(1, "two")
	body := "must not be persisted in metadata"
	bad[0].Source.Content = &body
	_, err = r.SyncConnector(context.Background(), c, func(context.Context) ([]DiscoveredSource, error) { return bad, nil })
	if err == nil {
		t.Fatal("inline body accepted as discovery metadata")
	}
}

func TestConnectorScopeCannotSilentlyMove(t *testing.T) {
	r, err := NewRuntime(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	c := ConnectorConfig{ID: "notes", Provider: "custom", Workspace: "demo", Reader: []string{"reader"}}
	d := func(context.Context) ([]DiscoveredSource, error) { return discoveryItems(1, "one"), nil }
	if _, err = r.SyncConnector(context.Background(), c, d); err != nil {
		t.Fatal(err)
	}
	c.Workspace = "other"
	if _, err = r.SyncConnector(context.Background(), c, d); err == nil {
		t.Fatal("connector silently moved workspaces")
	}
}

func TestPollDiscoversAndProcessesWithoutProviderBodyCopies(t *testing.T) {
	h := t.TempDir()
	command := func(name, output string) []string {
		p := filepath.Join(h, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nprintf '%s' '"+output+"'\n"), 0700); err != nil {
			t.Fatal(err)
		}
		return []string{p}
	}
	config := LoreConfig{Extractor: command("extract", `{"records":[]}`), Connectors: []ConnectorConfig{{ID: "notes", Provider: "custom", Workspace: "demo", Discovery: command("discover", `[{"key":"one","revision":"v1","source":{"kind":"url","resource":"https://example.test/one"}}]`), Reader: command("reader", `{"content":"A source with no supported durable claim."}`)}}}
	body, _ := json.Marshal(config)
	if err := os.WriteFile(filepath.Join(h, "config.json"), body, 0600); err != nil {
		t.Fatal(err)
	}
	r, err := NewRuntime(h)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	jobs, err := r.ProcessOnce(context.Background())
	if err != nil || len(jobs) != 1 || jobs[0].State != "done" {
		t.Fatalf("daemon discovery %+v %v", jobs, err)
	}
	if jobs[0].Request.Source.Content != nil {
		t.Fatal("published external source body retained in queue")
	}
}
