package lore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

// ValidationError denotes unsupported knowledge, not an operational publication failure.
// Runtime retries may re-extract invalid model output while retaining valid drafts on IO failure.
type ValidationError struct{ Message string }

func (e *ValidationError) Error() string    { return e.Message }
func invalidKnowledge(message string) error { return &ValidationError{Message: message} }

var knowledgeID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$`)
var replacementLanguage = regexp.MustCompile(`(?i)\b(replac(e|es|ed|ement)|supersed(e|es|ed)|instead of|no longer|switch(ing)? from)\b`)
var withdrawalLanguage = regexp.MustCompile(`(?i)\b(withdraw(n|al)?|revok(e|es|ed)|no longer)\b`)
var knowledgeKinds = map[string]bool{"decision": true, "fact": true, "constraint": true, "question": true, "action": true, "event": true}
var knowledgeDirectories = []string{"decisions", "facts", "constraints", "questions", "actions", "events"}

func coreHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])[:24]
}
func knowledgeDate(value string) (time.Time, error) {
	if len(value) == 10 {
		return time.Parse("2006-01-02", value)
	}
	return time.Parse(time.RFC3339Nano, value)
}
func canonicalKnowledge(value any) string {
	var buffer strings.Builder
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return strings.TrimSuffix(buffer.String(), "\n")
}
func semanticID(id, label string) error {
	if !knowledgeID.MatchString(id) {
		return invalidKnowledge("Invalid " + label)
	}
	return nil
}
func containsID(ids []string, id string) bool {
	for _, candidate := range ids {
		if candidate == id {
			return true
		}
	}
	return false
}
func uniqueStrings(values []string) []string {
	result := []string{}
	seen := map[string]bool{}
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	return result
}

// KnowledgeStore serializes only publication and reads; model execution is outside this boundary.
// Its durable roll-forward journal completes interrupted multi-file updates.
type KnowledgeStore struct{ Home string }

func NewKnowledgeStore(home string) *KnowledgeStore {
	absolute, err := filepath.Abs(home)
	if err != nil {
		absolute = home
	}
	return &KnowledgeStore{Home: absolute}
}
func (s *KnowledgeStore) root(workspace string) (string, error) {
	if !knowledgeID.MatchString(workspace) {
		return "", fmt.Errorf("invalid workspace")
	}
	if strings.EqualFold(workspace, "operations") {
		return "", fmt.Errorf("workspace operations is reserved")
	}
	return filepath.Join(s.Home, workspace), nil
}
func (s *KnowledgeStore) operations(workspace string) string {
	return filepath.Join(s.Home, "operations", "knowledge", workspace)
}
func safeKnowledgePath(root, path string) (string, error) {
	if filepath.IsAbs(path) {
		return "", fmt.Errorf("unsafe publication path")
	}
	target := filepath.Join(root, filepath.FromSlash(path))
	relative, err := filepath.Rel(root, target)
	if err != nil {
		return "", err
	}
	if relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("unsafe publication path")
	}
	current := root
	for _, part := range strings.Split(relative, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("symbolic link in knowledge path")
		}
	}
	return target, nil
}
func atomicKnowledge(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".lore-*.tmp")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer os.Remove(temp)
	if err = file.Chmod(0600); err == nil {
		_, err = file.Write(content)
	}
	if err == nil {
		err = file.Sync()
	}
	closeError := file.Close()
	if err != nil {
		return err
	}
	if closeError != nil {
		return closeError
	}
	if err = os.Rename(temp, path); err != nil {
		return err
	}
	directory, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

type publicationFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}
type knowledgePublication struct {
	Files []publicationFile `json:"files"`
}

func (s *KnowledgeStore) apply(workspace string, publication knowledgePublication) error {
	root, err := s.root(workspace)
	if err != nil {
		return err
	}
	if publication.Files == nil {
		return fmt.Errorf("malformed publication journal")
	}
	for _, file := range publication.Files {
		path, err := safeKnowledgePath(root, file.Path)
		if err != nil {
			return err
		}
		if err = atomicKnowledge(path, []byte(file.Content)); err != nil {
			return err
		}
	}
	return nil
}
func (s *KnowledgeStore) locked(workspace string, fn func() error) error {
	return s.lockedContext(context.Background(), workspace, fn)
}
func (s *KnowledgeStore) lockedContext(ctx context.Context, workspace string, fn func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := s.root(workspace)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(s.Home, 0700); err != nil {
		return err
	}
	if _, err = safeKnowledgePath(s.Home, workspace); err != nil {
		return err
	}
	operations := s.operations(workspace)
	relative, _ := filepath.Rel(s.Home, operations)
	if _, err = safeKnowledgePath(s.Home, relative); err != nil {
		return err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return err
	}
	if err = os.MkdirAll(operations, 0700); err != nil {
		return err
	}
	lockPath, err := safeKnowledgePath(operations, "publication.lock")
	if err != nil {
		return err
	}
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("knowledge publication lock timed out")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	if err := ctx.Err(); err != nil {
		return err
	}
	journal, err := safeKnowledgePath(operations, "publish.json")
	if err != nil {
		return err
	}
	data, err := os.ReadFile(journal)
	if err == nil {
		var pending knowledgePublication
		if err = json.Unmarshal(data, &pending); err != nil {
			return err
		}
		if err = s.apply(workspace, pending); err != nil {
			return err
		}
		if err = os.Remove(journal); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn()
}
func (s *KnowledgeStore) commit(workspace string, files []publicationFile) error {
	if len(files) == 0 {
		return nil
	}
	publication := knowledgePublication{Files: files}
	encoded, err := json.Marshal(publication)
	if err != nil {
		return err
	}
	journal := filepath.Join(s.operations(workspace), "publish.json")
	if err = atomicKnowledge(journal, encoded); err != nil {
		return err
	}
	if err = s.apply(workspace, publication); err != nil {
		return err
	}
	return os.Remove(journal)
}
func (s *KnowledgeStore) load(workspace string) ([]KnowledgeRecord, error) {
	root, err := s.root(workspace)
	if err != nil {
		return nil, err
	}
	records := []KnowledgeRecord{}
	for _, directory := range knowledgeDirectories {
		path, err := safeKnowledgePath(root, directory)
		if err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if !strings.HasSuffix(entry.Name(), ".md") {
				continue
			}
			path, err := safeKnowledgePath(root, filepath.Join(directory, entry.Name()))
			if err != nil {
				return nil, err
			}
			text, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			frontmatter, body, err := cutFrontmatter(string(text))
			if err != nil {
				return nil, err
			}
			// Decode the original text: re-encoding parsed metadata can produce invalid YAML.
			var document struct {
				Record *KnowledgeRecord `yaml:"x-lore-record"`
			}
			if err = yaml.Unmarshal([]byte(frontmatter), &document); err != nil {
				return nil, fmt.Errorf("%s: %w", filepath.Join(directory, entry.Name()), err)
			}
			if document.Record == nil {
				continue
			}
			record := *document.Record
			start := strings.Index(body, "\n## Summary\n\n")
			end := strings.LastIndex(body, "\n\n## Evidence\n")
			if start >= 0 && end > start {
				record.Body = body[start+len("\n## Summary\n\n") : end]
			}
			records = append(records, record)
		}
	}
	documents, err := inspectDocuments(root)
	if err != nil {
		return nil, err
	}
	return recordsWithFreshness(records, documents), nil
}
func (s *KnowledgeStore) Init(workspace string) error {
	return s.InitContext(context.Background(), workspace)
}
func (s *KnowledgeStore) InitContext(ctx context.Context, workspace string) error {
	return s.lockedContext(ctx, workspace, func() error {
		root, _ := s.root(workspace)
		path, err := safeKnowledgePath(root, "index.md")
		if err != nil {
			return err
		}
		if _, err = os.Stat(path); err == nil {
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		text, err := Document(map[string]any{"okf_version": "0.3", "title": "Lore: " + workspace}, "# Knowledge\n\nSource-backed knowledge maintained by Lore.")
		if err != nil {
			return err
		}
		return atomicKnowledge(path, []byte(text))
	})
}
func (s *KnowledgeStore) List(workspace string) ([]KnowledgeRecord, error) {
	return s.ListContext(context.Background(), workspace)
}
func (s *KnowledgeStore) ListContext(ctx context.Context, workspace string) ([]KnowledgeRecord, error) {
	records := []KnowledgeRecord{}
	err := s.lockedContext(ctx, workspace, func() error { var err error; records, err = s.load(workspace); return err })
	return records, err
}

func validateKnowledgeDraft(d RecordDraft, source ResolvedSource) error {
	if !knowledgeKinds[d.Kind] || strings.TrimSpace(d.Title) == "" || strings.TrimSpace(d.Body) == "" {
		return invalidKnowledge("Invalid knowledge draft")
	}
	if d.ID != "" {
		if err := semanticID(d.ID, "record id"); err != nil {
			return err
		}
	}
	if d.DecisionState != "" {
		if d.Kind != "decision" || !containsID([]string{"proposed", "accepted", "superseded", "revoked"}, d.DecisionState) {
			return invalidKnowledge("Invalid decisionState")
		}
	}
	relations := [][]string{d.Supersedes, d.Revokes, d.Supports, d.Corrects}
	count := 0
	for _, ids := range append(relations, d.ConflictsWith) {
		for _, id := range ids {
			if err := semanticID(id, "relationship id"); err != nil {
				return err
			}
		}
	}
	for _, ids := range relations {
		if len(ids) > 0 {
			count++
		}
	}
	if count > 1 {
		return invalidKnowledge("Relationships cannot be mixed")
	}
	if d.Supports != nil && len(d.Supports) != 1 {
		return invalidKnowledge("Support requires exactly one target")
	}
	if len(d.Corrects) > 0 && (len(d.Corrects) != 1 || strings.TrimSpace(d.CorrectionReason) == "" || utf8.RuneCountInString(d.CorrectionReason) > 4096) {
		return invalidKnowledge("Correction requires exactly one target and a reason")
	}
	if len(d.Corrects) == 0 && d.CorrectionReason != "" {
		return invalidKnowledge("Correction reason requires a correction target")
	}
	support := len(d.Supports) > 0
	if len(d.Revokes) > 0 && (d.Kind != "decision" || d.DecisionState != "revoked") {
		return invalidKnowledge("Explicit revocation requires revoked decision state")
	}
	if !support && d.DecisionState == "revoked" && len(d.Revokes) == 0 {
		return invalidKnowledge("Explicit revocation target required")
	}
	if len(d.Evidence) == 0 || len(d.Evidence) > 16 {
		return invalidKnowledge("Knowledge requires bounded evidence")
	}
	for _, e := range d.Evidence {
		if strings.TrimSpace(e.Quote) == "" || utf8.RuneCountInString(e.Quote) > 2048 || !strings.Contains(source.Content, e.Quote) {
			return invalidKnowledge("Invalid or unsupported evidence quote")
		}
	}
	if !support && d.Kind == "decision" && (d.DecisionState == "accepted" || d.DecisionState == "revoked") {
		if strings.TrimSpace(d.AcceptanceEvidence) == "" || utf8.RuneCountInString(d.AcceptanceEvidence) > 4096 || !strings.Contains(source.Content, d.AcceptanceEvidence) {
			return invalidKnowledge("Explicit acceptance evidence required")
		}
		if strings.TrimSpace(d.DecisionMaker) == "" || !strings.Contains(d.AcceptanceEvidence, d.DecisionMaker) {
			return invalidKnowledge("decisionMaker must be attributable in acceptance evidence")
		}
	}
	if !support && d.DecisionState == "superseded" {
		return invalidKnowledge("Superseded state requires replacement publication")
	}
	if len(d.Supersedes) > 0 && (d.Kind != "decision" || d.DecisionState != "accepted") {
		return invalidKnowledge("Replacement requires an accepted decision")
	}
	if d.EffectiveAt != "" {
		if _, err := knowledgeDate(d.EffectiveAt); err != nil {
			return invalidKnowledge("Invalid effectiveAt")
		}
	}
	return nil
}
func normalizedKnowledge(record KnowledgeRecord) string {
	record.GeneratedAt = ""
	record.Source.ObservedAt = ""
	record.Source.Availability = ""
	record.Source.Freshness = ""
	record.Source.LatestRevision = ""
	record.Source.LatestObservedAt = ""
	record.AdditionalSources = nil
	if record.DecisionState == "superseded" || record.RevokedBy != "" {
		record.DecisionState = "accepted"
	}
	record.SupersededBy = ""
	record.RevokedBy = ""
	record.CorrectedBy = ""
	return canonicalKnowledge(record)
}
func lookupKnowledge(records []KnowledgeRecord, id string) (KnowledgeRecord, bool) {
	for _, r := range records {
		if r.ID == id {
			return r, true
		}
	}
	return KnowledgeRecord{}, false
}
func sourceReference(source ResolvedSource, authors ...string) SourceReference {
	author := ""
	if len(authors) > 0 {
		author = authors[0]
	}
	id := "s-" + coreHash(source.ID)
	directory := "sources"
	if source.Retention == "original" {
		directory = "originals"
	}
	return SourceReference{Author: author, ID: id, Kind: source.Kind, Resource: source.Resource, Title: source.Title, Revision: source.Revision, ProviderRevision: source.ProviderRevision, ObservedAt: source.ObservedAt, OccurredAt: source.OccurredAt, Retention: source.Retention, Path: directory + "/" + id + "-" + coreHash(source.Revision) + ".md", Availability: "available"}
}
func (s *KnowledgeStore) Publish(request CaptureRequest, source ResolvedSource) ([]KnowledgeRecord, error) {
	return s.PublishContext(context.Background(), request, source)
}

// PublishContext honors cancellation before claiming the publication lock and
// before journaling. Once journaled, publication completes to retain atomic recovery.
func (s *KnowledgeStore) PublishContext(ctx context.Context, request CaptureRequest, source ResolvedSource) ([]KnowledgeRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := s.root(request.Workspace); err != nil {
		return nil, err
	}
	if len(request.Project) > 256 || request.Project != "" && strings.TrimSpace(request.Project) == "" {
		return nil, invalidKnowledge("Invalid project")
	}
	drafts := []RecordDraft{}
	if request.Records != nil {
		drafts = *request.Records
	}
	if utf8.RuneCountInString(request.Author) > 512 {
		return nil, invalidKnowledge("Author attribution exceeds 512 characters")
	}
	for _, d := range drafts {
		if len(d.Corrects) > 0 && strings.TrimSpace(request.Author) == "" {
			return nil, invalidKnowledge("Manual correction requires an attributed author")
		}
		if err := validateKnowledgeDraft(d, source); err != nil {
			return nil, err
		}
	}
	published := []KnowledgeRecord{}
	err := s.lockedContext(ctx, request.Workspace, func() error {
		existing, err := s.load(request.Workspace)
		if err != nil {
			return err
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		reference := sourceReference(source, request.Author)
		root, _ := s.root(request.Workspace)
		sourcePath, err := safeKnowledgePath(root, reference.Path)
		if err != nil {
			return err
		}
		previous := map[string]any{}
		prior, err := os.ReadFile(sourcePath)
		if err == nil {
			previous, err = Frontmatter(string(prior))
			if err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if priorHash, ok := previous["x-lore-content-hash"].(string); ok && priorHash != coreHash(source.Content) {
			return invalidKnowledge("Source revision already observed with different content")
		}
		if value, ok := previous["x-lore-source"]; ok {
			encoded, err := json.Marshal(value)
			if err != nil {
				return err
			}
			var retained SourceReference
			if err := json.Unmarshal(encoded, &retained); err != nil {
				return err
			}
			if retained.Author != "" {
				if reference.Author != "" && reference.Author != retained.Author {
					return invalidKnowledge("Source revision author is immutable; retain its original attribution")
				}
				reference.Author = retained.Author
			}
		}

		records := make([]KnowledgeRecord, 0, len(drafts))
		seen := map[string]bool{}
		for _, d := range drafts {
			if d.ID == "" {
				raw, err := coreJSONMap(d)
				if err != nil {
					return err
				}
				d.ID = "k-" + coreHash(canonicalKnowledge([]any{source.ID, source.Revision, request.Project, raw}))
			}
			if seen[d.ID] {
				return invalidKnowledge("Duplicate record id in publication")
			}
			seen[d.ID] = true
			if d.Kind == "decision" && d.DecisionState == "" {
				d.DecisionState = "proposed"
			}
			records = append(records, KnowledgeRecord{RecordDraft: d, Path: d.Kind + "s/" + d.ID + ".md", Workspace: request.Workspace, Project: request.Project, Source: reference, GeneratedAt: now, Verification: "unverified"})
		}
		for _, r := range records {
			for _, id := range r.ConflictsWith {
				target, ok := lookupKnowledge(append(append([]KnowledgeRecord{}, existing...), records...), id)
				if !ok || target.ID == r.ID || target.Project != r.Project {
					return invalidKnowledge("Conflict target must exist in the same workspace/project")
				}
			}
		}
		updates := map[string]KnowledgeRecord{}
		current := func(id string) (KnowledgeRecord, bool) {
			if r, ok := updates[id]; ok {
				return r, true
			}
			return lookupKnowledge(existing, id)
		}
		for index, r := range records {
			if len(r.Supports) > 0 {
				target, ok := current(r.Supports[0])
				if !ok || target.Kind != r.Kind || target.Project != r.Project || target.Scope != r.Scope {
					return invalidKnowledge("Support target must match kind/project/scope")
				}
				if target.Body != r.Body {
					return invalidKnowledge("Support must match the canonical claim")
				}
				if target.DecisionState != r.DecisionState {
					return invalidKnowledge("Support cannot change decision state")
				}
				if drafts[index].ID != "" && r.ID != target.ID {
					return invalidKnowledge("Support cannot supply a new record id")
				}
				target.AdditionalSources = append([]SourceContribution{}, target.AdditionalSources...)
				if target.Source.Path != reference.Path {
					found := -1
					for i, a := range target.AdditionalSources {
						if a.Source.Path == reference.Path {
							found = i
							break
						}
					}
					if found < 0 {
						target.AdditionalSources = append(target.AdditionalSources, SourceContribution{Source: reference, Evidence: r.Evidence})
					} else {
						evidence := append([]Evidence{}, target.AdditionalSources[found].Evidence...)
						for _, item := range r.Evidence {
							seen := false
							for _, old := range evidence {
								if old == item {
									seen = true
									break
								}
							}
							if !seen {
								evidence = append(evidence, item)
							}
						}
						target.AdditionalSources[found].Evidence = evidence
					}
				} else {
					for _, e := range r.Evidence {
						found := false
						for _, old := range target.Evidence {
							if old == e {
								found = true
								break
							}
						}
						if !found {
							return invalidKnowledge("Use a new source revision to attach changed primary evidence")
						}
					}
				}
				updates[target.ID] = target
				records[index] = target
				continue
			}
			if prior, ok := lookupKnowledge(existing, r.ID); ok {
				if normalizedKnowledge(prior) != normalizedKnowledge(r) {
					return invalidKnowledge("Record id is immutable; publish a new record")
				}
				records[index] = prior
				continue
			}
			if len(r.Corrects) > 0 {
				old, ok := current(r.Corrects[0])
				if !ok || old.ID == r.ID || old.Kind != r.Kind || old.Project != r.Project || old.Scope != r.Scope {
					return invalidKnowledge("Correction must match an existing record's kind/project/scope")
				}
				if old.CorrectedBy != "" {
					return invalidKnowledge("Correct the latest correction rather than branching an older record")
				}
				if old.Kind == "decision" && (old.DecisionState == "superseded" || old.DecisionState == "revoked" || old.SupersededBy != "" || old.RevokedBy != "") {
					return invalidKnowledge("Correction cannot revive a retired decision; correct its current successor")
				}
				old.CorrectedBy = r.ID
				updates[old.ID] = old
			}
			for _, id := range r.Revokes {
				old, ok := current(id)
				if !ok || old.Kind != "decision" || old.Project != r.Project || old.Scope != r.Scope {
					return invalidKnowledge("Revocation must match workspace/project/scope")
				}
				if !withdrawalLanguage.MatchString(r.AcceptanceEvidence) {
					return invalidKnowledge("Explicit revocation evidence required")
				}
				if old.DecisionState != "accepted" || old.SupersededBy != "" || old.RevokedBy != "" || old.CorrectedBy != "" {
					return invalidKnowledge("Revocation target must be a current accepted decision")
				}
				old.DecisionState = "revoked"
				old.RevokedBy = r.ID
				updates[id] = old
			}
			for _, id := range r.Supersedes {
				old, ok := current(id)
				if !ok || old.Kind != "decision" || old.Project != r.Project || old.Scope != r.Scope {
					return invalidKnowledge("Replacement must match workspace/project/scope")
				}
				replacement := replacementLanguage.MatchString(r.AcceptanceEvidence)
				for _, e := range r.Evidence {
					replacement = replacement || replacementLanguage.MatchString(e.Quote)
				}
				if !replacement {
					return invalidKnowledge("Explicit replacement evidence required in retained evidence")
				}
				if old.DecisionState != "accepted" || old.SupersededBy != "" || old.CorrectedBy != "" {
					return invalidKnowledge("Decision already replaced or not accepted")
				}
				old.DecisionState = "superseded"
				old.SupersededBy = r.ID
				updates[id] = old
			}
		}
		excerpts := []string{}
		if previousExcerpts, ok := previous["x-lore-excerpts"].([]any); ok {
			for _, quote := range previousExcerpts {
				if text, ok := quote.(string); ok {
					excerpts = append(excerpts, text)
				}
			}
		}
		for _, d := range drafts {
			for _, e := range d.Evidence {
				excerpts = append(excerpts, e.Quote)
			}
			if len(d.Supports) == 0 && d.AcceptanceEvidence != "" {
				excerpts = append(excerpts, d.AcceptanceEvidence)
			}
		}
		excerpts = uniqueStrings(excerpts)
		if utf8.RuneCountInString(strings.Join(excerpts, "\n")) > 16384 {
			return invalidKnowledge("Retained excerpts exceed 16384 characters")
		}
		sourceType := "Source Reference"
		retainedBody := "# Retained evidence\n\n"
		quotes := []string{}
		for _, q := range excerpts {
			quotes = append(quotes, "> "+strings.ReplaceAll(q, "\n", "\n> "))
		}
		retainedBody += strings.Join(quotes, "\n\n")
		if source.Retention == "original" {
			sourceType = "Original"
			retainedBody = source.Content
		}
		retained, err := Document(map[string]any{"type": sourceType, "title": source.Title, "resource": source.Resource, "generated": map[string]any{"by": "lore/0.1.0", "at": now}, "x-lore-source": reference, "x-lore-content-hash": coreHash(source.Content), "x-lore-excerpts": excerpts}, retainedBody)
		if err != nil {
			return err
		}
		files := []publicationFile{{Path: reference.Path, Content: retained}}
		final := append([]KnowledgeRecord{}, existing...)
		for _, r := range records {
			if _, ok := lookupKnowledge(existing, r.ID); !ok {
				final = append(final, r)
				text, err := s.recordFile(request.Workspace, r)
				if err != nil {
					return err
				}
				files = append(files, publicationFile{Path: r.Path, Content: text})
			}
		}
		updateIDs := []string{}
		for id := range updates {
			updateIDs = append(updateIDs, id)
		}
		sort.Strings(updateIDs)
		for _, id := range updateIDs {
			r := updates[id]
			for i, old := range final {
				if old.ID == id {
					final[i] = r
				}
			}
			text, err := s.recordFile(request.Workspace, r)
			if err != nil {
				return err
			}
			files = append(files, publicationFile{Path: r.Path, Content: text})
		}
		documents, err := inspectDocuments(root)
		if err != nil {
			return err
		}
		documents[reference.Path] = inspectedDocument{entry: InspectedSource{Source: reference, Excerpts: excerpts}, body: source.Content, original: source.Retention == "original"}
		viewRecords := recordsWithFreshness(append([]KnowledgeRecord{}, final...), documents)
		viewFiles, err := buildWikiFiles(request.Workspace, viewRecords)
		if err != nil {
			return err
		}
		files = append(files, viewFiles...)
		sourceView, err := buildSourceWikiFile(documents)
		if err != nil {
			return err
		}
		files = append(files, sourceView)

		if err = ctx.Err(); err != nil {
			return err
		}
		if err = s.commit(request.Workspace, files); err != nil {
			return err
		}
		published = records
		return nil
	})
	return published, err
}

// recordFile preserves unknown producer extensions when rewriting an existing concept.
func (s *KnowledgeStore) recordFile(workspace string, r KnowledgeRecord) (string, error) {
	fresh, err := recordDocument(r)
	if err != nil {
		return "", err
	}
	root, _ := s.root(workspace)
	path, err := safeKnowledgePath(root, r.Path)
	if err != nil {
		return "", err
	}
	old, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return fresh, nil
	}
	if err != nil {
		return "", err
	}
	oldMetadata, _, err := splitFrontmatter(string(old))
	if err != nil {
		return "", err
	}
	metadata, body, err := splitFrontmatter(fresh)
	if err != nil {
		return "", err
	}
	for key, value := range oldMetadata {
		if _, exists := metadata[key]; !exists && key != "superseded_by" {
			metadata[key] = value
		}
	}
	if prior, ok := oldMetadata["x-lore-record"].(map[string]any); ok {
		current := metadata["x-lore-record"].(map[string]any)
		for key, value := range prior {
			if _, exists := current[key]; !exists && strings.HasPrefix(key, "x-") {
				current[key] = value
			}
		}
	}
	return Document(metadata, body)
}
func (s *KnowledgeStore) SetSourceAvailability(workspace, resource, availability string) error {
	return s.SetSourceAvailabilityContext(context.Background(), workspace, resource, availability)
}
func (s *KnowledgeStore) SetSourceAvailabilityContext(ctx context.Context, workspace, resource, availability string) error {
	if availability != "available" && availability != "unavailable" {
		return fmt.Errorf("invalid source availability")
	}
	return s.lockedContext(ctx, workspace, func() error {
		root, _ := s.root(workspace)
		records, err := s.load(workspace)
		if err != nil {
			return err
		}
		files := []publicationFile{}
		for index, record := range records {
			changed := false
			if record.Source.Resource == resource {
				record.Source.Availability = availability
				changed = true
			}
			for i := range record.AdditionalSources {
				if record.AdditionalSources[i].Source.Resource == resource {
					record.AdditionalSources[i].Source.Availability = availability
					changed = true
				}
			}
			if changed {
				records[index] = record
				text, err := s.recordFile(workspace, record)
				if err != nil {
					return err
				}
				files = append(files, publicationFile{Path: record.Path, Content: text})
			}
		}
		for _, directory := range []string{"sources", "originals"} {
			folder, err := safeKnowledgePath(root, directory)
			if err != nil {
				return err
			}
			entries, err := os.ReadDir(folder)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			for _, entry := range entries {
				if !strings.HasSuffix(entry.Name(), ".md") {
					continue
				}
				relative := directory + "/" + entry.Name()
				path, err := safeKnowledgePath(root, relative)
				if err != nil {
					return err
				}
				raw, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				metadata, body, err := splitFrontmatter(string(raw))
				if err != nil {
					return err
				}
				source, ok := metadata["x-lore-source"].(map[string]any)
				if !ok || source["resource"] != resource {
					continue
				}
				source["availability"] = availability
				text, err := Document(metadata, strings.TrimSuffix(body, "\n"))
				if err != nil {
					return err
				}
				files = append(files, publicationFile{Path: relative, Content: text})
			}
		}
		documents, err := inspectDocuments(root)
		if err != nil {
			return err
		}
		for path, document := range documents {
			if document.entry.Source.Resource == resource {
				document.entry.Source.Availability = availability
				documents[path] = document
			}
		}
		viewRecords := recordsWithFreshness(records, documents)
		views, err := buildWikiFiles(workspace, viewRecords)
		if err != nil {
			return err
		}
		files = append(files, views...)
		sourceView, err := buildSourceWikiFile(documents)
		if err != nil {
			return err
		}
		files = append(files, sourceView)
		if err := ctx.Err(); err != nil {
			return err
		}
		return s.commit(workspace, files)
	})
}
func (s *KnowledgeStore) History(workspace, id string) ([]KnowledgeRecord, error) {
	if !knowledgeID.MatchString(id) {
		return nil, fmt.Errorf("invalid record id")
	}
	all, err := s.List(workspace)
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{id: true}
	changed := true
	for changed {
		changed = false
		for _, r := range all {
			related := append([]string{r.ID, r.SupersededBy, r.RevokedBy, r.CorrectedBy}, r.Supersedes...)
			related = append(related, r.Revokes...)
			related = append(related, r.Corrects...)
			linked := false
			for _, id := range related {
				linked = linked || ids[id]
			}
			if linked {
				for _, id := range related {
					if id != "" && !ids[id] {
						ids[id] = true
						changed = true
					}
				}
			}
		}
	}
	result := []KnowledgeRecord{}
	for _, r := range all {
		if ids[r.ID] {
			result = append(result, r)
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].GeneratedAt == result[j].GeneratedAt {
			return result[i].ID < result[j].ID
		}
		return result[i].GeneratedAt < result[j].GeneratedAt
	})
	return result, nil
}
func (s *KnowledgeStore) Context(options ContextOptions) (ContextResult, error) {
	result := ContextResult{Workspace: options.Workspace, Records: []KnowledgeRecord{}, Warnings: []string{}}
	budget := options.Budget
	if budget == 0 {
		budget = 2000
	}
	if budget < 0 {
		return result, fmt.Errorf("invalid token budget")
	}
	var asOf time.Time
	var err error
	if options.AsOf != "" {
		asOf, err = knowledgeDate(options.AsOf)
		if err != nil {
			return result, fmt.Errorf("invalid asOf: %w", err)
		}
		result.Warnings = append(result.Warnings, "Historical view uses explicit effective dates; records missing effective dates are excluded. Incomplete replacement history leaves temporal uncertainty. Observation time does not establish effectiveness.")
	}
	all, err := s.List(options.Workspace)
	if err != nil {
		return result, err
	}
	selected := []KnowledgeRecord{}

	for _, r := range all {
		if options.Project != "" && r.Project != options.Project {
			continue
		}
		if !asOf.IsZero() {
			effective, err := knowledgeDate(r.EffectiveAt)
			if err != nil || effective.After(asOf) {
				continue
			}
			id := r.SupersededBy
			if id == "" {
				id = r.RevokedBy
			}
			if id != "" {
				replacement, found := lookupKnowledge(all, id)
				effective, err := knowledgeDate(replacement.EffectiveAt)
				if !found || err != nil || effective.After(asOf) {
					r.DecisionState = "accepted"
					r.SupersededBy = ""
					r.RevokedBy = ""
				}
			}
		}
		if !options.IncludeHistory && (r.CorrectedBy != "" || r.DecisionState == "superseded" || r.DecisionState == "revoked") {
			continue
		}

		selected = append(selected, r)
	}
	selected = RankKnowledge(selected, options.Task)

	chunks := []string{}
	used := 0
	changedReturned := 0
	limit := budget * 4
	for _, r := range selected {
		conflicts := append([]string{}, r.ConflictsWith...)
		for _, other := range all {
			if containsID(other.ConflictsWith, r.ID) {
				conflicts = append(conflicts, other.ID)
			}
		}
		conflicts = uniqueStrings(conflicts)
		label := ""
		if len(r.Corrects) > 0 {
			label += " — CORRECTION of " + strings.Join(r.Corrects, ", ")
		}
		changed := r.Source.Freshness == "changed"
		for _, a := range r.AdditionalSources {
			changed = changed || a.Source.Freshness == "changed"
		}
		if changed {
			label += " — NEEDS REVIEW: source changed"
		}

		if r.DecisionState == "proposed" {
			label += " — PROPOSED"
		}
		if len(conflicts) > 0 {
			label += " — CONFLICT: " + strings.Join(conflicts, ", ")
		}
		state := r.DecisionState
		if state == "" {
			state = r.Kind
		}
		section := fmt.Sprintf("### %s [%s]%s\n%s\nState: %s; verification: unverified; evidence: %s.\nCitation: [%s](/%s), revision %s; [record](/%s)\n", r.Title, r.ID, label, r.Body, state, r.Source.Availability, r.Source.Title, r.Source.Path, r.Source.Revision, r.Path)
		section += "Source freshness: " + r.Source.Freshness + " (relative to retained observations, not a live check).\n"
		if r.Source.Freshness == "changed" && r.Source.LatestRevision != "" {
			section += "Latest observed revision: " + r.Source.LatestRevision + ", at " + r.Source.LatestObservedAt + ".\n"
		}
		if r.CorrectionReason != "" {
			section += "Correction reason: " + r.CorrectionReason + ".\n"
		}
		if r.Source.Author != "" {
			section += "Contribution author: " + r.Source.Author + ".\n"
		}
		for _, a := range r.AdditionalSources {
			section += fmt.Sprintf("Additional citation: [%s](/%s), revision %s; evidence: %s; freshness: %s.\n", a.Source.Title, a.Source.Path, a.Source.Revision, a.Source.Availability, a.Source.Freshness)
			for _, e := range a.Evidence {
				section += "> " + strings.ReplaceAll(e.Quote, "\n", "\n> ") + "\n"
			}
		}
		for _, e := range r.Evidence {
			section += "> " + strings.ReplaceAll(e.Quote, "\n", "\n> ") + "\n"
		}
		size := utf8.RuneCountInString(section)
		separator := 0
		if len(chunks) > 0 {
			separator = 1
		}
		if used+size+separator > limit {
			continue
		}
		used += size + separator
		chunks = append(chunks, section)
		result.Records = append(result.Records, r)
		if changed {
			changedReturned++
		}
	}
	if changedReturned > 0 {
		result.Warnings = append(result.Warnings, fmt.Sprintf("%d returned records cite changed source revisions and need review; this does not revoke or replace their claims. Freshness reflects retained observations, not a live check.", changedReturned))
	}
	result.Markdown = strings.Join(chunks, "\n")
	result.ApproximateTokens = (used + 3) / 4
	result.Omitted = len(selected) - len(result.Records)
	return result, nil
}
