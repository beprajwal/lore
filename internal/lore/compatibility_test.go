package lore

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

func copyLegacyFixture(t *testing.T) string {
	t.Helper()
	source := filepath.Join("..", "..", "testdata", "bun-v0.1")
	dest := t.TempDir()
	err := filepath.WalkDir(source, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, e := filepath.Rel(source, name)
		if e != nil {
			return e
		}
		target := filepath.Join(dest, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		data, e := os.ReadFile(name)
		if e != nil {
			return e
		}
		return os.WriteFile(target, data, 0600)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dest
}
func TestBunKnowledgeAndQueueCompatibility(t *testing.T) {
	home := copyLegacyFixture(t)
	var expected struct {
		KnownIDs     []string `json:"knownIDs"`
		CurrentIDs   []string `json:"currentIDs"`
		PendingJobID string   `json:"pendingJobID"`
	}
	data, err := os.ReadFile(filepath.Join(home, "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &expected); err != nil {
		t.Fatal(err)
	}
	store := NewKnowledgeStore(home)
	records, err := store.List("krane")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range records {
		ids = append(ids, r.ID)
	}
	sort.Strings(ids)
	if !equalIDs(ids, expected.KnownIDs) {
		t.Fatalf("legacy IDs changed: %v", ids)
	}
	current, err := store.Context(ContextOptions{Workspace: "krane", Project: "ingestion"})
	if err != nil {
		t.Fatal(err)
	}
	ids = nil
	for _, r := range current.Records {
		ids = append(ids, r.ID)
		if r.ID == "legacy-events" && len(r.AdditionalSources) != 1 {
			t.Fatal("legacy additional evidence lost")
		}
	}
	sort.Strings(ids)
	if !equalIDs(ids, expected.CurrentIDs) {
		t.Fatalf("legacy lifecycle changed: %v", ids)
	}
	history, err := store.History("krane", "legacy-polling")
	if err != nil || len(history) != 2 {
		t.Fatalf("legacy history lost: %+v %v", history, err)
	}
	runtime, err := NewRuntime(home)
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Close()
	jobs, err := runtime.ProcessOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].ID != expected.PendingJobID || jobs[0].State != "done" {
		t.Fatalf("legacy pending job did not resume: %+v", jobs)
	}
	records, err = store.List("krane")
	if err != nil || len(records) != 4 {
		t.Fatalf("legacy records not preserved after processing: %d %v", len(records), err)
	}
	validation, err := ValidateBundle(filepath.Join(home, "krane"))
	if err != nil || len(validation.Errors) > 0 {
		t.Fatalf("legacy and Go output invalid: %+v %v", validation, err)
	}
}
func equalIDs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestBunRecordIdentityCompatibility(t *testing.T) {
	var expected struct {
		ID      string         `json:"id"`
		Request CaptureRequest `json:"request"`
		Source  ResolvedSource `json:"source"`
	}
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "bun-auto", "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &expected); err != nil {
		t.Fatal(err)
	}
	records, err := NewKnowledgeStore(t.TempDir()).Publish(expected.Request, expected.Source)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].ID != expected.ID {
		t.Fatalf("stable Bun identity changed: got %+v want %s", records, expected.ID)
	}
}
