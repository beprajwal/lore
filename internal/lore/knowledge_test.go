package lore

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func coreSource(revision, content string) ResolvedSource {
	return ResolvedSource{ID: "meeting", Kind: "url", Resource: "https://example.test/meeting", Title: "Meeting", Revision: revision, Content: content, ObservedAt: "2026-12-03T10:00:00Z", Retention: "reference"}
}
func coreDraft(id string) RecordDraft {
	return RecordDraft{ID: id, Kind: "decision", Title: "Database", Body: "Use PostgreSQL", Evidence: []Evidence{{Quote: "I accept PostgreSQL."}}, DecisionState: "accepted", DecisionMaker: "Ada", AcceptanceEvidence: "Ada: I accept PostgreSQL."}
}
func coreRequest(drafts ...RecordDraft) CaptureRequest {
	if drafts == nil {
		drafts = []RecordDraft{}
	}
	return CaptureRequest{Workspace: "krane", Project: "api", Source: SourceInput{Kind: "url", Resource: "https://example.test/meeting"}, Records: &drafts}
}
func corePublish(t *testing.T, s *KnowledgeStore, r CaptureRequest, source ResolvedSource) []KnowledgeRecord {
	t.Helper()
	records, err := s.Publish(r, source)
	if err != nil {
		t.Fatal(err)
	}
	return records
}
func TestKnowledgePublication(t *testing.T) {
	home := t.TempDir()
	s := NewKnowledgeStore(home)
	source := coreSource("1", "Ada: I accept PostgreSQL. PRIVATE FULL SOURCE")
	r := corePublish(t, s, coreRequest(coreDraft("")), source)[0]
	again := source
	again.ObservedAt = "2026-12-04T10:00:00Z"
	if got := corePublish(t, s, coreRequest(coreDraft("")), again)[0]; got.ID != r.ID {
		t.Fatal("unstable id")
	}
	all, err := s.List("krane")
	if err != nil || len(all) != 1 {
		t.Fatalf("list %v %v", all, err)
	}
	text, err := os.ReadFile(filepath.Join(home, "krane", r.Source.Path))
	if err != nil || strings.Contains(string(text), "PRIVATE FULL SOURCE") {
		t.Fatalf("reference retained entire body: %s %v", text, err)
	}
	corePublish(t, s, coreRequest(), source)
	text, _ = os.ReadFile(filepath.Join(home, "krane", r.Source.Path))
	if !strings.Contains(string(text), "I accept PostgreSQL.") {
		t.Fatal("source-only recapture erased excerpt")
	}
	_, err = s.Publish(coreRequest(), coreSource("1", "Changed source"))
	var validation *ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("revision mismatch must be semantic: %v", err)
	}
	report, err := ValidateBundle(filepath.Join(home, "krane"))
	if err != nil || len(report.Errors) > 0 {
		t.Fatalf("invalid bundle: %+v %v", report, err)
	}
}
func TestKnowledgeEvidenceAndScope(t *testing.T) {
	s := NewKnowledgeStore(t.TempDir())
	source := coreSource("1", "Ada: I accept PostgreSQL. Replace earlier choice.")
	d := coreDraft("old")
	bad := d
	bad.Evidence = []Evidence{{Quote: "fabricated"}}
	_, err := s.Publish(coreRequest(bad), source)
	var validation *ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("unsupported quote should be semantic: %v", err)
	}
	bad = d
	bad.DecisionMaker = "Mallory"
	if _, err = s.Publish(coreRequest(bad), source); err == nil {
		t.Fatal("unattributed acceptance")
	}
	corePublish(t, s, coreRequest(d), source)
	replacement := coreDraft("new")
	replacement.Supersedes = []string{"old"}
	replacement.AcceptanceEvidence = source.Content
	r := coreRequest(replacement)
	r.Project = "other"
	if _, err = s.Publish(r, source); err == nil {
		t.Fatal("cross project replacement")
	}
	corePublish(t, s, coreRequest(replacement), source)
	all, _ := s.List("krane")
	for _, r := range all {
		if r.ID == "old" && (r.SupersededBy != "new" || r.DecisionState != "superseded") {
			t.Fatalf("lost redirect: %+v", r)
		}
	}
	history, err := s.History("krane", "old")
	if err != nil || len(history) != 2 {
		t.Fatalf("history: %v %v", history, err)
	}
	context, err := s.Context(ContextOptions{Workspace: "krane"})
	if err != nil || len(context.Records) != 1 || context.Records[0].ID != "new" {
		t.Fatalf("context: %+v %v", context, err)
	}
}
func TestKnowledgeRevocationAndSupport(t *testing.T) {
	home := t.TempDir()
	s := NewKnowledgeStore(home)
	source := coreSource("1", "Ada: I accept PostgreSQL.")
	d := coreDraft("old")
	d.EffectiveAt = "2026-01-01"
	old := corePublish(t, s, coreRequest(d), source)[0]
	copySource := coreSource("2", "The service uses PostgreSQL.")
	copySource.ID = "copied-note"
	copySource.Resource = "https://example.test/copy"
	support := coreDraft("")
	support.Supports = []string{"old"}
	support.AcceptanceEvidence = ""
	support.DecisionMaker = ""
	support.Evidence = []Evidence{{Quote: copySource.Content}}
	corePublish(t, s, coreRequest(support), copySource)
	r := corePublish(t, s, coreRequest(support), copySource)[0]
	if r.ID != "old" || len(r.AdditionalSources) != 1 || r.Source.Path != old.Source.Path || r.DecisionMaker != "Ada" {
		t.Fatalf("support changed authority or duplicated: %+v", r)
	}
	if err := s.SetSourceAvailability("krane", copySource.Resource, "unavailable"); err != nil {
		t.Fatal(err)
	}
	all, _ := s.List("krane")
	if all[0].AdditionalSources[0].Source.Availability != "unavailable" || all[0].GeneratedAt != old.GeneratedAt {
		t.Fatal("availability lost timestamp/provenance")
	}
	rev := coreDraft("withdrawal")
	rev.DecisionState = "revoked"
	rev.Revokes = []string{"old"}
	rev.EffectiveAt = "2026-12-01"
	rev.AcceptanceEvidence = "Ada: I revoke the earlier decision."
	rev.Evidence = []Evidence{{Quote: rev.AcceptanceEvidence}}
	corePublish(t, s, coreRequest(rev), coreSource("3", rev.AcceptanceEvidence))
	ctx, _ := s.Context(ContextOptions{Workspace: "krane"})
	if len(ctx.Records) != 0 {
		t.Fatal("revoked decision leaked into current context")
	}
	ctx, _ = s.Context(ContextOptions{Workspace: "krane", AsOf: "2026-06-01"})
	if len(ctx.Records) != 1 || ctx.Records[0].ID != "old" || ctx.Records[0].DecisionState != "accepted" {
		t.Fatalf("past accepted view: %+v", ctx)
	}
	history, _ := s.History("krane", "old")
	if len(history) != 2 {
		t.Fatal("revocation history missing")
	}
	text, _ := os.ReadFile(filepath.Join(home, "krane", old.Path))
	if strings.Contains(string(text), "superseded_by:") {
		t.Fatal("revocation misrepresented as supersession")
	}
	report, err := ValidateBundle(filepath.Join(home, "krane"))
	if err != nil || len(report.Errors) > 0 {
		t.Fatalf("invalid support/revocation bundle %+v %v", report, err)
	}
}
func TestKnowledgeContextAndMarkdown(t *testing.T) {
	home := t.TempDir()
	s := NewKnowledgeStore(home)
	source := coreSource("1", "Ada: I accept PostgreSQL.")
	accepted := coreDraft("accepted")
	proposal := coreDraft("proposal")
	proposal.DecisionState = "proposed"
	proposal.ConflictsWith = []string{"accepted"}
	records := corePublish(t, s, coreRequest(accepted, proposal), source)
	ctx, _ := s.Context(ContextOptions{Workspace: "krane"})
	if !strings.Contains(ctx.Markdown, "PROPOSED") || !strings.Contains(ctx.Markdown, "CONFLICT") {
		t.Fatal("hidden proposals/conflicts")
	}
	ctx, _ = s.Context(ContextOptions{Workspace: "krane", Budget: 30})
	if ctx.ApproximateTokens > 30 {
		t.Fatal("budget exceeded")
	}
	ctx, _ = s.Context(ContextOptions{Workspace: "krane", AsOf: "2020-01-01"})
	if len(ctx.Records) != 0 || len(ctx.Warnings) == 0 {
		t.Fatal("undated historical record unqualified")
	}
	ctx, _ = s.Context(ContextOptions{Workspace: "krane", Project: "other"})
	if len(ctx.Records) != 0 {
		t.Fatal("project filter")
	}
	ctx, _ = s.Context(ContextOptions{Workspace: "krane", Task: "unrelated"})
	if len(ctx.Records) != 0 {
		t.Fatal("task filter")
	}
	path := filepath.Join(home, "krane", records[0].Path)
	text, _ := os.ReadFile(path)
	text = []byte(strings.Replace(string(text), "## Summary\n\nUse PostgreSQL", "## Summary\n\nUse PostgreSQL with backups", 1))
	if err := os.WriteFile(path, text, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, _ = s.Context(ContextOptions{Workspace: "krane"})
	if !strings.Contains(ctx.Markdown, "with backups") {
		t.Fatal("visible Markdown not authoritative")
	}
}
func TestKnowledgeConcurrentAndRecovery(t *testing.T) {
	home := t.TempDir()
	s := NewKnowledgeStore(home)
	source := coreSource("1", "Ada: I accept PostgreSQL.")
	var group sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		group.Add(1)
		go func(i int) {
			defer group.Done()
			d := coreDraft(string(rune('a' + i)))
			_, err := NewKnowledgeStore(home).Publish(coreRequest(d), source)
			errs <- err
		}(i)
	}
	group.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	all, _ := s.List("krane")
	if len(all) != 8 {
		t.Fatal("concurrent update lost")
	}
	record := all[0]
	record.Body = "Recovered"
	text, err := recordDocument(record)
	if err != nil {
		t.Fatal(err)
	}
	journal, _ := json.Marshal(map[string]any{"files": []map[string]string{{"path": record.Path, "content": text}}})
	if err = os.WriteFile(filepath.Join(home, "operations", "knowledge", "krane", "publish.json"), journal, 0600); err != nil {
		t.Fatal(err)
	}
	all, err = NewKnowledgeStore(home).List("krane")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range all {
		found = found || r.Body == "Recovered"
	}
	if !found {
		t.Fatal("journal did not roll forward")
	}
	for _, workspace := range []string{"../escape", "operations"} {
		if s.Init(workspace) == nil {
			t.Fatal("unsafe workspace accepted")
		}
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(home, "symlink")); err != nil {
		t.Fatal(err)
	}
	if s.Init("symlink") == nil {
		t.Fatal("followed symbolic workspace")
	}
}
func TestKnowledgeSupportIgnoresNewAuthorityFields(t *testing.T) {
	home := t.TempDir()
	s := NewKnowledgeStore(home)
	original := coreSource("1", "Ada: I accept PostgreSQL.")
	corePublish(t, s, coreRequest(coreDraft("old")), original)
	support := coreDraft("")
	support.Supports = []string{"old"}
	support.AcceptanceEvidence = "UNSUPPORTED NEW AUTHORITY"
	source := coreSource("2", "The service uses PostgreSQL.")
	source.ID = "status"
	support.Evidence = []Evidence{{Quote: source.Content}}
	r := corePublish(t, s, coreRequest(support), source)[0]
	if r.AcceptanceEvidence != "Ada: I accept PostgreSQL." {
		t.Fatal("support mutated original authority")
	}
	text, err := os.ReadFile(filepath.Join(home, "krane", r.AdditionalSources[0].Source.Path))
	if err != nil || strings.Contains(string(text), "UNSUPPORTED NEW AUTHORITY") {
		t.Fatal("unsupported unused authority retained as source evidence")
	}
}
func TestKnowledgeOriginalBytesSurviveAvailabilityUpdate(t *testing.T) {
	home := t.TempDir()
	s := NewKnowledgeStore(home)
	source := coreSource("1", "line one\r\nline two\r\n")
	source.Retention = "original"
	source.Kind = "note"
	corePublish(t, s, coreRequest(), source)
	if err := s.SetSourceAvailability("krane", source.Resource, "unavailable"); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(filepath.Join(home, "krane", sourceReference(source).Path))
	if err != nil {
		t.Fatal(err)
	}
	_, body, err := splitFrontmatter(string(text))
	if err != nil || !strings.Contains(body, source.Content) {
		t.Fatalf("original line endings changed: %q %v", body, err)
	}
}

func TestKnowledgePublishCancellationDoesNotJournal(t *testing.T) {
	home := t.TempDir()
	store := NewKnowledgeStore(home)
	if err := store.Init("krane"); err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(filepath.Join(home, "operations", "knowledge", "krane", "publication.lock"), os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err = store.PublishContext(ctx, coreRequest(coreDraft("cancelled")), coreSource("1", "Ada: I accept PostgreSQL."))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("publication ignored deadline: %v", err)
	}
	if _, err = os.Stat(filepath.Join(home, "operations", "knowledge", "krane", "publish.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled publication journaled changes: %v", err)
	}
	syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	records, err := store.List("krane")
	if err != nil || len(records) != 0 {
		t.Fatalf("cancelled publication wrote records: %+v %v", records, err)
	}
}

// A multiline quote that starts with spaces is written as valid frontmatter, but
// re-encoding it at yaml.v3's default indent alters it or yields unparseable YAML.
// One such record must not make the whole workspace unreadable.
func TestKnowledgeLoadsIndentedMultilineQuote(t *testing.T) {
	for name, quote := range map[string]string{
		"unparseable": "  - Keep route files thin.\n  - Gate every page.\n- **Routes outside** use `requireFeatureFlag`.",
		"altered":     "    - Keep route files thin.\n    - Gate every page.\n  - **Routes outside** use `requireFeatureFlag`.",
	} {
		t.Run(name, func(t *testing.T) {
			s := NewKnowledgeStore(t.TempDir())
			draft := RecordDraft{Kind: "constraint", Title: "Preview routes", Body: "Keep route files thin", Evidence: []Evidence{{Quote: quote}}}
			want := corePublish(t, s, coreRequest(draft), coreSource("1", "Rules:\n"+quote+"\n"))[0]
			all, err := s.List("krane")
			if err != nil {
				t.Fatalf("workspace unreadable: %v", err)
			}
			if len(all) != 1 || all[0].ID != want.ID || all[0].Evidence[0].Quote != quote {
				t.Fatalf("record changed on load: %+v", all)
			}
		})
	}
}
