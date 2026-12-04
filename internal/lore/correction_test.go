package lore

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManualExtractionCorrectionPreservesHistoryAndAttribution(t *testing.T) {
	store := NewKnowledgeStore(t.TempDir())
	old := RecordDraft{ID: "wrong-date", Kind: "fact", Title: "Meeting", Body: "Meeting is Friday.", Evidence: []Evidence{{Quote: "Meeting is Friday."}}}
	corePublish(t, store, coreRequest(old), coreSource("old", "Meeting is Friday."))
	corrected := RecordDraft{ID: "right-date", Kind: "fact", Title: "Meeting corrected", Body: "Meeting is Thursday.", Evidence: []Evidence{{Quote: "Meeting is Thursday."}}, Corrects: []string{"wrong-date"}, CorrectionReason: "The extraction transcribed the wrong weekday."}
	request := coreRequest(corrected)
	request.Author = "Mira"
	corePublish(t, store, request, coreSource("corrected", "Meeting is Thursday."))
	current, err := store.Context(ContextOptions{Workspace: "krane"})
	if err != nil || len(current.Records) != 1 || current.Records[0].ID != "right-date" || !strings.Contains(current.Markdown, "CORRECTION") {
		t.Fatalf("%+v %v", current, err)
	}
	history, err := store.History("krane", "wrong-date")
	if err != nil || len(history) != 2 {
		t.Fatalf("%+v %v", history, err)
	}
	var prior KnowledgeRecord
	for _, r := range history {
		if r.ID == "wrong-date" {
			prior = r
		}
	}
	if prior.Body != "Meeting is Friday." || prior.CorrectedBy != "right-date" || prior.SupersededBy != "" {
		t.Fatalf("original changed or treated as real-world replacement: %+v", prior)
	}
	if current.Records[0].Source.Author != "Mira" {
		t.Fatal("correction author lost")
	}
}
func TestCorrectionRequiresAuthorReasonAndMatchingScope(t *testing.T) {
	for _, test := range []string{"author", "reason", "project", "scope", "kind", "mixed"} {
		t.Run(test, func(t *testing.T) {
			store := NewKnowledgeStore(t.TempDir())
			old := RecordDraft{ID: "old", Kind: "fact", Title: "Old", Body: "Original.", Scope: "api", Evidence: []Evidence{{Quote: "Original."}}}
			corePublish(t, store, coreRequest(old), coreSource("old", "Original."))
			draft := RecordDraft{ID: "new", Kind: "fact", Title: "Corrected", Body: "Corrected.", Scope: "api", Corrects: []string{"old"}, CorrectionReason: "Bad extraction.", Evidence: []Evidence{{Quote: "Corrected."}}}
			request := coreRequest(draft)
			request.Author = "Mira"
			switch test {
			case "author":
				request.Author = ""
			case "reason":
				(*request.Records)[0].CorrectionReason = ""
			case "project":
				request.Project = "other"
			case "scope":
				(*request.Records)[0].Scope = "other"
			case "kind":
				(*request.Records)[0].Kind = "question"
			case "mixed":
				(*request.Records)[0].Supports = []string{"old"}
			}
			if _, err := store.Publish(request, coreSource("new", "Corrected.")); err == nil {
				t.Fatal("invalid correction accepted")
			}
		})
	}
}

func TestCorrectionCannotBypassDecisionAcceptance(t *testing.T) {
	store := NewKnowledgeStore(t.TempDir())
	old := RecordDraft{ID: "proposal", Kind: "decision", Title: "Option", Body: "Use PostgreSQL", DecisionState: "proposed", Evidence: []Evidence{{Quote: "Ada proposed PostgreSQL."}}}
	corePublish(t, store, coreRequest(old), coreSource("proposal", "Ada proposed PostgreSQL."))
	fix := old
	fix.ID = "fixed"
	fix.Corrects = []string{"proposal"}
	fix.CorrectionReason = "Clarify the proposal."
	fix.DecisionState = "accepted"
	request := coreRequest(fix)
	request.Author = "Mira"
	if _, err := store.Publish(request, coreSource("fix", "Ada proposed PostgreSQL.")); err == nil {
		t.Fatal("editorial correction promoted a proposal without acceptance evidence")
	}
}
func TestAutomaticExtractorCannotPublishEditorialCorrections(t *testing.T) {
	dir := t.TempDir()
	command := filepath.Join(dir, "extract")
	output := `{"records":[{"kind":"fact","title":"Correction","body":"Corrected.","evidence":[{"quote":"Corrected."}],"corrects":["old"],"correctionReason":"Bad extraction"}]}`
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf '%s' '"+output+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	request := CaptureRequest{Workspace: "krane", Project: "api", Author: "Mira"}
	_, err := ExtractRecords(context.Background(), request, coreSource("new", "Corrected."), LoreConfig{Extractor: []string{command}}, []KnowledgeRecord{{RecordDraft: RecordDraft{ID: "old", Kind: "fact", Body: "Original."}, Project: "api"}})
	if err == nil || (!strings.Contains(err.Error(), "corrects") && !strings.Contains(err.Error(), "correctionReason")) {
		t.Fatalf("automatic editorial correction accepted: %v", err)
	}
}

func TestDecisionRelationsRejectRetiredEditorialTargets(t *testing.T) {
	for _, operation := range []string{"correct-superseded", "correct-revoked", "supersede-corrected", "revoke-corrected"} {
		t.Run(operation, func(t *testing.T) {
			store := NewKnowledgeStore(t.TempDir())
			corePublish(t, store, coreRequest(coreDraft("old")), coreSource("old", "Ada: I accept PostgreSQL."))
			prior := coreDraft("prior")
			prior.AcceptanceEvidence = "Ada: I accept PostgreSQL. I replace the previous decision."
			if strings.HasPrefix(operation, "correct-") {
				if operation == "correct-revoked" {
					prior.DecisionState = "revoked"
					prior.Revokes = []string{"old"}
					prior.AcceptanceEvidence = "Ada: I revoke the previous decision."
				} else {
					prior.Supersedes = []string{"old"}
				}
			} else {
				prior.Corrects = []string{"old"}
				prior.CorrectionReason = "Correct the extraction."
			}
			prior.Evidence = []Evidence{{Quote: prior.AcceptanceEvidence}}
			req := coreRequest(prior)
			req.Author = "Mira"
			corePublish(t, store, req, coreSource("prior", prior.AcceptanceEvidence))
			next := coreDraft("next")
			next.AcceptanceEvidence = "Ada: I accept PostgreSQL. I replace the previous decision."
			if strings.HasPrefix(operation, "correct-") {
				next.Corrects = []string{"old"}
				next.CorrectionReason = "Correct the extraction."
			} else if operation == "revoke-corrected" {
				next.DecisionState = "revoked"
				next.Revokes = []string{"old"}
				next.AcceptanceEvidence = "Ada: I revoke the previous decision."
			} else {
				next.Supersedes = []string{"old"}
			}
			next.Evidence = []Evidence{{Quote: next.AcceptanceEvidence}}
			req = coreRequest(next)
			req.Author = "Mira"
			if _, err := store.Publish(req, coreSource("next", next.AcceptanceEvidence)); err == nil {
				t.Fatal("relation targeting retired editorial lineage accepted")
			}
		})
	}
}

func TestSourceRevisionAuthorSurvivesRecaptureAndReplay(t *testing.T) {
	store := NewKnowledgeStore(t.TempDir())
	source := coreSource("same", "Ada: I accept PostgreSQL.")
	request := coreRequest(coreDraft("original"))
	request.Author = "Mira"
	corePublish(t, store, request, source)
	replay := coreRequest(coreDraft("original"))
	if _, err := store.Publish(replay, source); err != nil {
		t.Fatalf("unchanged replay lost attribution: %v", err)
	}
	corePublish(t, store, coreRequest(), source)
	all, err := store.List("krane")
	if err != nil || all[0].Source.Author != "Mira" {
		t.Fatalf("author erased: %+v %v", all, err)
	}
	other := coreRequest()
	other.Author = "Other"
	if _, err := store.Publish(other, source); err == nil {
		t.Fatal("source revision author silently reassigned")
	}
	inspected, err := InspectSource(context.Background(), store.Home, "krane", source.Resource, false)
	if err != nil || len(inspected.Sources) != 1 || inspected.Sources[0].Source.Author != "Mira" {
		t.Fatalf("canonical source attribution erased: %+v %v", inspected, err)
	}
}
