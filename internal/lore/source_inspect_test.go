package lore

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectOwnedOriginalRoundTripAndSourceOnly(t *testing.T) {
	home := t.TempDir()
	text := "Private original\n\ntrailing newlines\n\n"
	input := SourceInput{Kind: "note", Resource: "owned-note", Content: &text, Retention: "original"}
	source, err := ResolveSource(context.Background(), input, LoreConfig{})
	if err != nil {
		t.Fatal(err)
	}
	none := []RecordDraft{}
	_, err = NewKnowledgeStore(home).Publish(CaptureRequest{Workspace: "demo", Source: input, Records: &none}, source)
	if err != nil {
		t.Fatal(err)
	}
	retained, err := InspectSource(context.Background(), home, "demo", sourceReference(source).ID, false)
	if err != nil || len(retained.Sources) != 1 || retained.Content != nil {
		t.Fatalf("%+v %v", retained, err)
	}
	fetched, err := InspectSource(context.Background(), home, "demo", sourceReference(source).ID, true)
	if err != nil || fetched.Content == nil || *fetched.Content != text || fetched.MatchesRetainedRevision == nil || !*fetched.MatchesRetainedRevision {
		t.Fatalf("%+v %v", fetched, err)
	}
	if _, err = InspectSource(context.Background(), home, "../demo", source.ID, false); err == nil {
		t.Fatal("workspace traversal accepted")
	}
	if _, err = InspectSource(context.Background(), home, "demo", "../../config.json", false); err == nil {
		t.Fatal("selector traversal accepted")
	}
	if _, err = InspectSource(context.Background(), home, "demo", "https://secret:password@example.com/source", false); err == nil || strings.Contains(err.Error(), "password") {
		t.Fatal("credential URL not sanitized")
	}
}
func TestInspectMutableHostedRevisionAndNoImplicitFetch(t *testing.T) {
	calls := 0
	current := "Original hosted text."
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.Write([]byte(current)) }))
	defer server.Close()
	home := t.TempDir()
	input := SourceInput{Kind: "url", Resource: server.URL, Content: &current}
	source, err := ResolveSource(context.Background(), input, LoreConfig{})
	if err != nil {
		t.Fatal(err)
	}
	none := []RecordDraft{}
	_, err = NewKnowledgeStore(home).Publish(CaptureRequest{Workspace: "demo", Source: input, Records: &none}, source)
	if err != nil {
		t.Fatal(err)
	}
	retained, err := InspectSource(context.Background(), home, "demo", server.URL, false)
	if err != nil || len(retained.Sources) != 1 || calls != 0 {
		t.Fatalf("implicit fetch %+v %v calls %d", retained, err, calls)
	}
	current = "Updated hosted text."
	fetched, err := InspectSource(context.Background(), home, "demo", server.URL, true)
	if err != nil || fetched.Content == nil || *fetched.Content != current || fetched.MatchesRetainedRevision == nil || *fetched.MatchesRetainedRevision || fetched.RetainedRevision == fetched.FetchedRevision {
		t.Fatalf("%+v %v", fetched, err)
	}
}
func TestInspectRecordPreservesQueuedNativeReaderBounds(t *testing.T) {
	home := t.TempDir()
	original := "Use original bound range."
	source := ResolvedSource{ID: "native-source", Kind: "session", Resource: filepath.Join(t.TempDir(), "native.jsonl"), Title: "Native", Content: original, Revision: Hash(original), Retention: "reference", ObservedAt: "2026-12-04T00:00:00Z"}
	draft := RecordDraft{ID: "native-record", Kind: "fact", Title: "Bound", Body: "Use original bound range.", Evidence: []Evidence{{Quote: original}}}
	drafts := []RecordDraft{draft}
	request := CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "session", Resource: source.Resource}, Records: &drafts}
	records, err := NewKnowledgeStore(home).Publish(request, source)
	if err != nil {
		t.Fatal(err)
	}
	reader := filepath.Join(t.TempDir(), "reader")
	script := `#!/bin/sh
case "$*" in *'--from-offset 0 --to-offset 25'*) printf '{"content":"Use original bound range."}';; *) printf '{"content":"WRONG newer full file"}';; esac
`
	os.WriteFile(reader, []byte(script), 0700)
	request.Source.Reader = []string{reader, "--from-offset", "0", "--to-offset", "25"}
	runtime, err := NewRuntime(home)
	if err != nil {
		t.Fatal(err)
	}
	job, err := runtime.Enqueue(request)
	if err != nil {
		t.Fatal(err)
	}
	ids, _ := json.Marshal([]string{records[0].ID})
	if _, err = runtime.db.Exec("UPDATE capture_jobs SET record_ids=?,state='done' WHERE id=?", string(ids), job.ID); err != nil {
		t.Fatal(err)
	}
	runtime.Close()
	os.WriteFile(source.Resource, []byte("later appended native content"), 0600)
	inspection, err := InspectSource(context.Background(), home, "demo", records[0].ID, true)
	if err != nil || inspection.Content == nil || *inspection.Content != original || inspection.MatchesRetainedRevision == nil || !*inspection.MatchesRetainedRevision {
		t.Fatalf("%+v %v", inspection, err)
	}
}

func TestInspectKnownProviderUsesConfiguredNativeReader(t *testing.T) {
	home := t.TempDir()
	resource := "https://docs.google.com/document/d/fixture/edit"
	old := "Retained old excerpt."
	source, err := ResolveSource(context.Background(), SourceInput{Kind: "url", Resource: resource, Content: &old}, LoreConfig{})
	if err != nil {
		t.Fatal(err)
	}
	none := []RecordDraft{}
	if _, err = NewKnowledgeStore(home).Publish(CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "url", Resource: resource}, Records: &none}, source); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "gws")
	os.WriteFile(binary, []byte(`#!/bin/sh
printf '%s' '{"documentId":"fixture","title":"Current fixture","revisionId":"native-r2","body":{"content":[{"paragraph":{"elements":[{"textRun":{"content":"Native configured body.\n"}}]}}]}}'
`), 0700)
	access, _ := json.Marshal(ProviderAccess{Binary: binary})
	config, _ := json.Marshal(LoreConfig{Connectors: []ConnectorConfig{{ID: "google", Provider: "google", Workspace: "demo", ReaderOptions: access}}})
	os.WriteFile(filepath.Join(home, "config.json"), config, 0600)
	inspection, err := InspectSource(context.Background(), home, "demo", resource, true)
	if err != nil || inspection.Content == nil || !strings.Contains(*inspection.Content, "Native configured body.") || inspection.MatchesRetainedRevision == nil || *inspection.MatchesRetainedRevision {
		t.Fatalf("%+v %v", inspection, err)
	}
}
func TestInspectSourceMultipleRevisionsAndSupportingReferences(t *testing.T) {
	home := t.TempDir()
	store := NewKnowledgeStore(home)
	text := "Same supported claim."
	first := ResolvedSource{ID: "shared", Kind: "url", Resource: "https://example.test/document", Title: "First", Revision: Hash(text), Content: text, Retention: "reference", ObservedAt: "2026-12-03T00:00:00Z"}
	drafts := []RecordDraft{{ID: "claim", Kind: "fact", Title: "Claim", Body: text, Evidence: []Evidence{{Quote: text}}}}
	request := CaptureRequest{Workspace: "demo", Project: "data", Source: SourceInput{Kind: "url", Resource: first.Resource}, Records: &drafts}
	if _, err := store.Publish(request, first); err != nil {
		t.Fatal(err)
	}
	next := first
	next.Content = text + " Added source context."
	next.Revision = Hash(next.Content)
	next.ObservedAt = "2026-12-04T00:00:00Z"
	support := drafts[0]
	support.ID = ""
	support.Supports = []string{"claim"}
	supportDrafts := []RecordDraft{support}
	request.Records = &supportDrafts
	if _, err := store.Publish(request, next); err != nil {
		t.Fatal(err)
	}
	byRecord, err := InspectSource(context.Background(), home, "demo", "claim", false)
	if err != nil || len(byRecord.Sources) != 2 || byRecord.Sources[0].Source.Revision != first.Revision || len(byRecord.Warnings) == 0 {
		t.Fatalf("%+v %v", byRecord, err)
	}
	bySource, err := InspectSource(context.Background(), home, "demo", sourceReference(first).ID, false)
	if err != nil || len(bySource.Sources) != 2 || bySource.Sources[0].Source.Revision != next.Revision {
		t.Fatalf("%+v %v", bySource, err)
	}
}

func TestInspectPreservesExactHostedReaderAndRejectsAmbiguousAccess(t *testing.T) {
	home := t.TempDir()
	resource := "https://docs.google.com/document/d/fixture/edit"
	body := "Exact projected comment evidence."
	source, err := ResolveSource(context.Background(), SourceInput{Kind: "url", Resource: resource, Content: &body}, LoreConfig{})
	if err != nil {
		t.Fatal(err)
	}
	drafts := []RecordDraft{{ID: "hosted-reader", Kind: "fact", Title: "Comment", Body: body, Evidence: []Evidence{{Quote: body}}}}
	records, err := NewKnowledgeStore(home).Publish(CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "url", Resource: resource}, Records: &drafts}, source)
	if err != nil {
		t.Fatal(err)
	}
	reader := filepath.Join(t.TempDir(), "reader")
	os.WriteFile(reader, []byte("#!/bin/sh\nprintf '%s' '{\"content\":\"Exact projected comment evidence.\"}'\n"), 0700)
	runtime, err := NewRuntime(home)
	if err != nil {
		t.Fatal(err)
	}
	job, err := runtime.Enqueue(CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "url", Resource: resource, Reader: []string{reader}}, Records: &drafts})
	if err != nil {
		t.Fatal(err)
	}
	ids, _ := json.Marshal([]string{records[0].ID})
	runtime.db.Exec("UPDATE capture_jobs SET state='done',record_ids=? WHERE id=?", string(ids), job.ID)
	runtime.Close()
	access, _ := json.Marshal(ProviderAccess{Binary: "/wrong-account/gws"})
	config, _ := json.Marshal(LoreConfig{Connectors: []ConnectorConfig{{ID: "google", Provider: "google", Workspace: "demo", ReaderOptions: access}}})
	os.WriteFile(filepath.Join(home, "config.json"), config, 0600)
	got, err := InspectSource(context.Background(), home, "demo", "hosted-reader", true)
	if err != nil || got.Content == nil || *got.Content != body {
		t.Fatal("exact reader projection overridden", got, err)
	}
	// A source-only historical reference without a bound reader must not pick the
	// first of two different accounts merely because config order is stable.
	otherHome := t.TempDir()
	none := []RecordDraft{}
	NewKnowledgeStore(otherHome).Publish(CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "url", Resource: resource}, Records: &none}, source)
	config, _ = json.Marshal(LoreConfig{Connectors: []ConnectorConfig{{ID: "a", Provider: "google", Workspace: "demo", ReaderOptions: access}, {ID: "b", Provider: "google", Workspace: "demo", ReaderOptions: json.RawMessage(`{"binary":"/other-account/gws"}`)}}})
	os.WriteFile(filepath.Join(otherHome, "config.json"), config, 0600)
	_, err = InspectSource(context.Background(), otherHome, "demo", resource, true)
	if err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatal("ambiguous account silently selected", err)
	}
}

func TestInspectRejectsAmbiguousQueuedReadersWithoutExactRecord(t *testing.T) {
	home := t.TempDir()
	resource := "https://docs.google.com/document/d/fixture/edit"
	body := "Retained fixture."
	source, err := ResolveSource(context.Background(), SourceInput{Kind: "url", Resource: resource, Content: &body}, LoreConfig{})
	if err != nil {
		t.Fatal(err)
	}
	none := []RecordDraft{}
	if _, err = NewKnowledgeStore(home).Publish(CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "url", Resource: resource}, Records: &none}, source); err != nil {
		t.Fatal(err)
	}
	runtime, err := NewRuntime(home)
	if err != nil {
		t.Fatal(err)
	}
	for _, reader := range []string{"/account-a/reader", "/account-b/reader"} {
		job, err := runtime.Enqueue(CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "url", Resource: resource, Reader: []string{reader}}, Records: &none})
		if err != nil {
			t.Fatal(err)
		}
		runtime.db.Exec("UPDATE capture_jobs SET state='done' WHERE id=?", job.ID)
	}
	runtime.Close()
	_, err = InspectSource(context.Background(), home, "demo", resource, true)
	if err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatal("arbitrary queued account reader selected", err)
	}
}
