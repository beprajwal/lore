package lore

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runtimeQueued(t *testing.T, r *Runtime) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, job := range runtimeJobs(t, r) {
		out[filepath.Base(job.Request.Source.Resource)]++
	}
	return out
}

func TestRuntimeDirectoryWatchReportsFileFailuresAndContinues(t *testing.T) {
	home := t.TempDir()
	inbox := t.TempDir()
	os.WriteFile(filepath.Join(inbox, "a.md"), []byte("alpha"), 0600)
	big := filepath.Join(inbox, "big.md")
	os.WriteFile(big, []byte(strings.Repeat("x", 3*1024*1024)), 0600)
	os.WriteFile(filepath.Join(inbox, "z.md"), []byte("zeta"), 0600)
	runtimeWrite(t, filepath.Join(home, "config.json"), LoreConfig{Extractor: runtimeCommand(t, "valid"), Watches: []WatchConfig{{ID: "inbox", Workspace: "demo", Source: SourceInput{Kind: "directory", Resource: inbox}}}})
	r := runtimeOpen(t, home)
	if err := r.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := runtimeQueued(t, r); len(got) != 2 || got["a.md"] != 1 || got["z.md"] != 1 {
		t.Fatalf("other files not queued: %v", got)
	}
	status, err := r.Status()
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Watches) != 1 || status.Watches[0].Availability != "unavailable" || !strings.Contains(status.Watches[0].Error, "big.md") {
		t.Fatalf("file failure not reported: %+v", status.Watches)
	}
	if err = os.WriteFile(big, []byte("small now"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = r.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := runtimeQueued(t, r); len(got) != 3 || got["big.md"] != 1 {
		t.Fatalf("recovered file not queued: %v", got)
	}
	if status, err = r.Status(); err != nil || status.Watches[0].Availability != "available" || status.Watches[0].Error != "" {
		t.Fatalf("error not cleared: %+v %v", status.Watches, err)
	}
}

func TestRuntimeDirectoryWatchRejectsFileResource(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(t.TempDir(), "plain")
	os.WriteFile(file, []byte("x"), 0600)
	runtimeWrite(t, filepath.Join(home, "config.json"), LoreConfig{Extractor: runtimeCommand(t, "valid"), Watches: []WatchConfig{{ID: "inbox", Workspace: "demo", Source: SourceInput{Kind: "directory", Resource: file}}}})
	r := runtimeOpen(t, home)
	if err := r.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	status, err := r.Status()
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Watches) != 1 || status.Watches[0].Availability != "unavailable" || !strings.Contains(status.Watches[0].Error, "must be a directory") {
		t.Fatalf("file resource not rejected: %+v", status.Watches)
	}
}

func TestRuntimeConfigRejectsDirectoryWatchWithContent(t *testing.T) {
	home := t.TempDir()
	runtimeWrite(t, filepath.Join(home, "config.json"), LoreConfig{Extractor: runtimeCommand(t, "valid"), Watches: []WatchConfig{{ID: "inbox", Workspace: "demo", Source: SourceInput{Kind: "directory", Resource: t.TempDir(), Content: runtimeText("inline")}}}})
	r := runtimeOpen(t, home)
	if _, err := r.config(); err == nil || !strings.Contains(err.Error(), "directory source cannot have content") {
		t.Fatalf("expected content rejection, got %v", err)
	}
}

func TestRuntimeDirectoryWatchDoesNotShareTitle(t *testing.T) {
	home := t.TempDir()
	inbox := t.TempDir()
	os.WriteFile(filepath.Join(inbox, "a.md"), []byte("alpha"), 0600)
	os.WriteFile(filepath.Join(inbox, "b.md"), []byte("beta"), 0600)
	runtimeWrite(t, filepath.Join(home, "config.json"), LoreConfig{Extractor: runtimeCommand(t, "valid"), Watches: []WatchConfig{{ID: "inbox", Workspace: "demo", Source: SourceInput{Kind: "directory", Resource: inbox, Title: "Shared"}}}})
	r := runtimeOpen(t, home)
	if err := r.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	jobs := runtimeJobs(t, r)
	if len(jobs) != 2 {
		t.Fatalf("expected two jobs: %d", len(jobs))
	}
	for _, job := range jobs {
		if job.Request.Source.Title != "" {
			t.Fatalf("watch title copied onto %s: %q", job.Request.Source.Resource, job.Request.Source.Title)
		}
	}
}

func TestRuntimeDirectoryWatchNeverQueuesSymlinkToOutsideFile(t *testing.T) {
	home := t.TempDir()
	inbox := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.md")
	os.WriteFile(outside, []byte("secret"), 0600)
	if err := os.Symlink(outside, filepath.Join(inbox, "link.md")); err != nil {
		t.Skip(err)
	}
	os.WriteFile(filepath.Join(inbox, "a.md"), []byte("alpha"), 0600)
	runtimeWrite(t, filepath.Join(home, "config.json"), LoreConfig{Extractor: runtimeCommand(t, "valid"), Watches: []WatchConfig{{ID: "inbox", Workspace: "demo", Source: SourceInput{Kind: "directory", Resource: inbox}}}})
	r := runtimeOpen(t, home)
	if err := r.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := runtimeQueued(t, r); len(got) != 1 || got["a.md"] != 1 {
		t.Fatalf("unexpected queue: %v", got)
	}
}
