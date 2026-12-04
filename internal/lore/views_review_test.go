package lore

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestJobSummariesDoNotExposeCommandErrors(t *testing.T) {
	r, err := NewRuntime(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	content := "private body"
	empty := []RecordDraft{}
	job, err := r.Enqueue(CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "note", Resource: "synthetic", Content: &content}, Records: &empty})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.db.Exec("UPDATE capture_jobs SET state='failed',error=? WHERE id=?", "reader/extractor failed: exit status 1: PRIVATE_SOURCE_ON_STDERR", job.ID); err != nil {
		t.Fatal(err)
	}
	detail, err := r.InspectJob(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	page, err := r.ListJobs(context.Background(), JobQuery{State: "failed"})
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []any{detail, page} {
		body, _ := json.Marshal(value)
		if strings.Contains(string(body), "PRIVATE_SOURCE_ON_STDERR") || !strings.Contains(string(body), "failed") {
			t.Fatal(string(body))
		}
	}
}

func TestWikiIndexLabelsCorrectedExtraction(t *testing.T) {
	files, err := buildWikiFiles("demo", []KnowledgeRecord{{RecordDraft: RecordDraft{ID: "old", Kind: "decision", Title: "Old extracted claim", DecisionState: "accepted"}, CorrectedBy: "new", Path: "decisions/old.md"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if file.Path == "index.md" && !strings.Contains(file.Content, "CORRECTED EXTRACTION: new") {
			t.Fatal(file.Content)
		}
	}
}

func TestJobPageCursorPreservesFilterAcrossNewCaptures(t *testing.T) {
	r, err := NewRuntime(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	empty := []RecordDraft{}
	content := "synthetic"
	ids := []string{}
	for _, resource := range []string{"oldest", "failed", "newest"} {
		job, err := r.Enqueue(CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "note", Resource: resource, Content: &content}, Records: &empty})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, job.ID)
	}
	if _, err := r.db.Exec("UPDATE capture_jobs SET state='failed' WHERE id=?", ids[1]); err != nil {
		t.Fatal(err)
	}
	first, err := r.ListJobs(context.Background(), JobQuery{State: "pending", Limit: 1})
	if err != nil || len(first.Jobs) != 1 || first.Jobs[0].ID != ids[2] || first.Next != ids[2] {
		t.Fatal(first, err)
	}
	if _, err := r.Enqueue(CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "note", Resource: "concurrent", Content: &content}, Records: &empty}); err != nil {
		t.Fatal(err)
	}
	second, err := r.ListJobs(context.Background(), JobQuery{State: "pending", Limit: 1, After: first.Next})
	if err != nil || len(second.Jobs) != 1 || second.Jobs[0].ID != ids[0] || second.Next != "" {
		t.Fatal(second, err)
	}
}
