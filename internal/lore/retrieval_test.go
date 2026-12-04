package lore

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestContextRanksRelevantWholeTokensWithinBudget(t *testing.T) {
	store := NewKnowledgeStore(t.TempDir())
	publish := func(id, title, body string) {
		source := coreSource(id, body)
		draft := RecordDraft{ID: id, Kind: "fact", Title: title, Body: body, Evidence: []Evidence{{Quote: body}}}
		corePublish(t, store, coreRequest(draft), source)
	}
	publish("a-noise", "The unrelated service", "The service logs metadata.")
	publish("z-database", "Database rollout", "Database schema rollout requires backfill.")
	result, err := store.Context(ContextOptions{Workspace: "krane", Project: "api", Task: "Why does the database schema rollout need backfill?", Budget: 220})
	if err != nil || len(result.Records) == 0 || result.Records[0].ID != "z-database" {
		t.Fatalf("irrelevant record outranked task: %+v %v", result, err)
	}
	result, err = store.Context(ContextOptions{Workspace: "krane", Task: "data"})
	if err != nil || len(result.Records) != 0 {
		t.Fatalf("substring matched metadata/database: %+v %v", result, err)
	}
}
func TestReconciliationCandidatesKeepChangedSourceAndRankAcrossAllRecords(t *testing.T) {
	records := []KnowledgeRecord{}
	for i := 0; i < 130; i++ {
		records = append(records, KnowledgeRecord{RecordDraft: RecordDraft{ID: fmt.Sprintf("a-%03d", i), Kind: "fact", Title: "Unrelated", Body: "Telemetry logs"}, Project: "api", Source: SourceReference{Kind: "url", Resource: "https://example.test/other"}})
	}
	records = append([]KnowledgeRecord{{RecordDraft: RecordDraft{ID: "relevant-old", Kind: "decision", DecisionState: "accepted", Title: "Database", Body: "PostgreSQL schema consolidation"}, Project: "api", Source: SourceReference{Kind: "url", Resource: "https://example.test/meeting"}}}, records...)
	source := coreSource("new", "New database schema consolidation discussion.")
	selected := SelectReconciliationCandidates(records, "api", source, 10)
	if len(selected) == 0 || selected[0].ID != "relevant-old" {
		t.Fatalf("old relevant decision lost: %+v", selected)
	}
	source.Content = "The document now omits the original decision entirely."
	selected = SelectReconciliationCandidates(records, "api", source, 10)
	if len(selected) == 0 || selected[0].ID != "relevant-old" {
		t.Fatal("changed source's prior claims were not reconsidered")
	}
}
func TestContextChangedSourceNeedsReviewWithoutRetiringDecision(t *testing.T) {
	store := NewKnowledgeStore(t.TempDir())
	first := coreSource("one", "Ada: I accept PostgreSQL.")
	first.ObservedAt = "2026-06-01T00:00:00Z"
	request := coreRequest(coreDraft("database"))
	request.Author = "Mira"
	corePublish(t, store, request, first)
	newer := first
	newer.Revision = "two"
	newer.Content = "The source has been edited without an explicit replacement."
	newer.ObservedAt = "2026-07-01T00:00:00Z"
	corePublish(t, store, coreRequest(), newer)
	result, err := store.Context(ContextOptions{Workspace: "krane"})
	if err != nil || len(result.Records) != 1 || result.Records[0].DecisionState != "accepted" {
		t.Fatalf("decision silently retired %+v %v", result, err)
	}
	ref := result.Records[0].Source
	if ref.Freshness != "changed" || ref.LatestRevision != "two" || ref.Revision != "one" || ref.Author != "Mira" || !strings.Contains(result.Markdown, "NEEDS REVIEW") {
		t.Fatalf("changed evidence/author not preserved %+v %s", ref, result.Markdown)
	}
	history, err := store.History("krane", "database")
	if err != nil || len(history) != 1 || history[0].Body != "Use PostgreSQL" || history[0].Source.Revision != "one" {
		t.Fatalf("history overwritten %+v %v", history, err)
	}
}

func TestAvailabilityRefreshesSourceNavigationAndContext(t *testing.T) {
	store := NewKnowledgeStore(t.TempDir())
	source := coreSource("old", "Original evidence.")
	draft := RecordDraft{ID: "available", Kind: "fact", Title: "Claim", Body: "Original evidence.", Evidence: []Evidence{{Quote: "Original evidence."}}}
	corePublish(t, store, coreRequest(draft), source)
	if err := store.SetSourceAvailability("krane", source.Resource, "unavailable"); err != nil {
		t.Fatal(err)
	}
	navigation, err := os.ReadFile(filepath.Join(store.Home, "krane", "sources", "index.md"))
	if err != nil || !strings.Contains(string(navigation), "availability unavailable") {
		t.Fatalf("source navigation stale: %s %v", navigation, err)
	}
	result, err := store.Context(ContextOptions{Workspace: "krane"})
	if err != nil || len(result.Records) != 1 || result.Records[0].Source.Availability != "unavailable" {
		t.Fatalf("%+v %v", result, err)
	}
}
