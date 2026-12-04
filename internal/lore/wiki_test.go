package lore

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRebuildWikiProjectViewsAndBacklinks(t *testing.T) {
	home := t.TempDir()
	store := NewKnowledgeStore(home)
	content := "Avery: Accepted: use PostgreSQL."
	source, err := ResolveSource(context.Background(), SourceInput{Kind: "note", Resource: "design", Content: &content}, LoreConfig{})
	if err != nil {
		t.Fatal(err)
	}
	drafts := []RecordDraft{{ID: "db-choice", Kind: "decision", Title: "Database choice", Body: "Use PostgreSQL.", DecisionState: "accepted", DecisionMaker: "Avery", AcceptanceEvidence: content, Evidence: []Evidence{{Quote: content}}}, {ID: "open-query", Kind: "question", Title: "Backup window", Body: "When should backups run?", Evidence: []Evidence{{Quote: content}}, ConflictsWith: []string{"db-choice"}}}
	if _, err = store.Publish(CaptureRequest{Workspace: "demo", Project: "client / platform", Records: &drafts}, source); err != nil {
		t.Fatal(err)
	}
	result, err := store.RebuildViews(context.Background(), "demo")
	if err != nil {
		t.Fatal(err)
	}
	if result.Projects != 1 || result.Records != 2 {
		t.Fatal(result)
	}
	project := filepath.Join(home, "demo", wikiProjectPath("client / platform"))
	raw, err := os.ReadFile(project)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"client / platform", "Database choice", "Backup window", "CONFLICT", "Citation:"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("missing %s", want)
		}
	}
	links, err := os.ReadFile(filepath.Join(home, "demo", "relations.md"))
	if err != nil || !strings.Contains(string(links), "open-query") || !strings.Contains(string(links), "db-choice") {
		t.Fatalf("%s %v", links, err)
	}
	report, err := ValidateBundle(filepath.Join(home, "demo"))
	if err != nil || len(report.Errors) > 0 {
		t.Fatalf("%+v %v", report, err)
	}
	// Views are disposable; rebuilding must restore deleted output without changing records.
	os.Remove(project)
	if _, err = store.RebuildViews(context.Background(), "demo"); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(project); err != nil {
		t.Fatal(err)
	}
	records, err := store.List("demo")
	if err != nil || len(records) != 2 {
		t.Fatal(records, err)
	}
}

func TestWikiFlagsChangedSupportingEvidence(t *testing.T) {
	records := []KnowledgeRecord{{RecordDraft: RecordDraft{ID: "claim", Kind: "fact", Title: "Claim"}, Path: "facts/claim.md", Source: SourceReference{Freshness: "current"}, AdditionalSources: []SourceContribution{{Source: SourceReference{Freshness: "changed"}}}}}
	files, err := buildWikiFiles("demo", records)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range files {
		if strings.HasPrefix(f.Path, "projects/") {
			found = strings.Contains(f.Content, "NEEDS REVIEW")
		}
	}
	if !found {
		t.Fatal("changed supporting evidence unlabelled")
	}
}
