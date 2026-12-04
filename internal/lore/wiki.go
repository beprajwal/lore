package lore

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

type WikiResult struct {
	Workspace string   `json:"workspace"`
	Records   int      `json:"records"`
	Projects  int      `json:"projects"`
	Files     []string `json:"files"`
}

func wikiProjectPath(project string) string { return "projects/p-" + coreHash(project) + ".md" }
func wikiText(s string) string {
	return strings.NewReplacer("\n", " ", "\r", " ", "[", "\\[", "]", "\\]", "|", "\\|").Replace(s)
}
func wikiRecordLink(r KnowledgeRecord) string {
	return fmt.Sprintf("[%s](/%s)", wikiText(r.Title), r.Path)
}
func wikiState(r KnowledgeRecord) string {
	state := r.Kind
	if r.DecisionState != "" {
		state = r.DecisionState
	}
	if r.CorrectedBy != "" {
		state += "; CORRECTED EXTRACTION: " + r.CorrectedBy
	}
	return state
}
func wikiCurrent(r KnowledgeRecord) bool {
	return r.CorrectedBy == "" && r.DecisionState != "superseded" && r.DecisionState != "revoked"
}

// buildWikiFiles builds disposable navigation from canonical records only. It never
// summarizes source prose or infers agreements. Called within the publication lock.
func buildWikiFiles(workspace string, records []KnowledgeRecord) ([]publicationFile, error) {
	records = append([]KnowledgeRecord{}, records...)
	sort.Slice(records, func(i, j int) bool { return records[i].ID < records[j].ID })
	groups := map[string][]KnowledgeRecord{}
	byID := map[string]KnowledgeRecord{}
	for _, r := range records {
		groups[r.Project] = append(groups[r.Project], r)
		byID[r.ID] = r
	}
	projects := []string{}
	for p := range groups {
		projects = append(projects, p)
	}
	sort.Strings(projects)
	files := []publicationFile{}
	index := "# Knowledge\n\nDerived navigation. Claims remain unverified observations with retained evidence. Use task context for bounded retrieval and records for exact citations.\n\n## Projects\n\n"
	add := func(path, title, kind, body string) error {
		meta := map[string]any{"title": title, "x-lore-view": true}
		if path == "index.md" {
			meta["okf_version"] = "0.3"
		} else {
			meta["type"] = kind
			meta["generated"] = map[string]any{"by": "lore/wiki"}
		}
		text, err := Document(meta, body)
		if err != nil {
			return err
		}
		files = append(files, publicationFile{Path: path, Content: text})
		return nil
	}
	conflicts := map[string][]string{}
	for _, r := range records {
		for _, id := range r.ConflictsWith {
			conflicts[r.ID] = append(conflicts[r.ID], id)
			conflicts[id] = append(conflicts[id], r.ID)
		}
	}
	for _, project := range projects {
		title := project
		if title == "" {
			title = "Workspace contributions"
		}
		path := wikiProjectPath(project)
		index += fmt.Sprintf("- [%s](/%s) — %d records\n", wikiText(title), path, len(groups[project]))
		body := "# " + wikiText(title) + "\n\nGenerated from canonical records; labels describe recorded evidence, not independent verification.\n"
		for _, section := range []string{"Current decisions", "Constraints and facts", "Open questions and actions", "Events", "Proposals", "History"} {
			lines := []string{}
			for _, r := range groups[project] {
				selected := "Constraints and facts"
				switch {
				case !wikiCurrent(r):
					selected = "History"
				case r.DecisionState == "proposed":
					selected = "Proposals"
				case r.Kind == "decision":
					selected = "Current decisions"
				case r.Kind == "question" || r.Kind == "action":
					selected = "Open questions and actions"
				case r.Kind == "event":
					selected = "Events"
				}
				if selected != section {
					continue
				}
				label := wikiState(r)
				changed := r.Source.Freshness == "changed"
				for _, contribution := range r.AdditionalSources {
					changed = changed || contribution.Source.Freshness == "changed"
				}
				if changed {
					label += "; NEEDS REVIEW: source changed"
				}
				if len(conflicts[r.ID]) > 0 {
					label += "; CONFLICT: " + strings.Join(uniqueStrings(conflicts[r.ID]), ", ")
				}
				lines = append(lines, fmt.Sprintf("- %s [%s] — %s; verification: %s. Citation: [%s](/%s).", wikiRecordLink(r), r.ID, label, r.Verification, wikiText(r.Source.Title), r.Source.Path))
			}
			if len(lines) > 0 {
				body += "\n## " + section + "\n\n" + strings.Join(lines, "\n") + "\n"
			}
		}
		if err := add(path, title, "Project", body); err != nil {
			return nil, err
		}
	}
	index += "\n## Records\n\n"
	for _, r := range records {
		index += "- " + wikiRecordLink(r) + " — " + wikiState(r) + "\n"
	}
	index += "\n[Relationships and source backlinks](/relations.md)\n\n[Source catalog](/sources/index.md)\n"
	relations := "# Relationships and source backlinks\n\nGenerated navigation; repeated citations do not establish independent corroboration.\n"
	sourceBacklinks := map[string][]KnowledgeRecord{}
	sourceTitles := map[string]string{}
	for _, r := range records {
		relations += "\n## " + wikiText(r.Title) + " [" + r.ID + "]\n\n" + wikiRecordLink(r) + "\n"
		for _, edge := range []struct {
			name string
			ids  []string
		}{{"Corrects extraction", r.Corrects}, {"Supersedes", r.Supersedes}, {"Revokes", r.Revokes}, {"Conflicts with", uniqueStrings(conflicts[r.ID])}} {
			for _, id := range edge.ids {
				if target, ok := byID[id]; ok {
					relations += "\n- " + edge.name + ": " + wikiRecordLink(target)
				}
			}
		}
		if r.SupersededBy != "" {
			if target, ok := byID[r.SupersededBy]; ok {
				relations += "\n- Replaced by: " + wikiRecordLink(target)
			}
		}
		if r.CorrectedBy != "" {
			if target, ok := byID[r.CorrectedBy]; ok {
				relations += "\n- Extraction corrected by: " + wikiRecordLink(target)
			}
		}
		if r.RevokedBy != "" {
			if target, ok := byID[r.RevokedBy]; ok {
				relations += "\n- Revoked by: " + wikiRecordLink(target)
			}
		}
		refs := []SourceReference{r.Source}
		for _, s := range r.AdditionalSources {
			refs = append(refs, s.Source)
		}
		seen := map[string]bool{}
		for _, s := range refs {
			if !seen[s.Path] {
				sourceBacklinks[s.Path] = append(sourceBacklinks[s.Path], r)
				sourceTitles[s.Path] = s.Title
				seen[s.Path] = true
			}
		}
		relations += "\n"
	}
	paths := []string{}
	for p := range sourceBacklinks {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	relations += "\n## Sources\n"
	for _, p := range paths {
		relations += "\n### [" + wikiText(sourceTitles[p]) + "](/" + p + ")\n\n"
		for _, r := range sourceBacklinks[p] {
			relations += "- " + wikiRecordLink(r) + "\n"
		}
	}
	if err := add("relations.md", "Relationships and source backlinks", "Reference Index", relations); err != nil {
		return nil, err
	}
	if err := add("index.md", "Lore: "+workspace, "", index); err != nil {
		return nil, err
	}
	return files, nil
}
func (s *KnowledgeStore) RebuildViews(ctx context.Context, workspace string) (WikiResult, error) {
	result := WikiResult{Workspace: workspace, Files: []string{}}
	err := s.lockedContext(ctx, workspace, func() error {
		records, err := s.load(workspace)
		if err != nil {
			return err
		}
		root, _ := s.root(workspace)
		documents, err := inspectDocuments(root)
		if err != nil {
			return err
		}
		records = recordsWithFreshness(records, documents)
		files, err := buildWikiFiles(workspace, records)
		if err != nil {
			return err
		}
		sourceFile, err := buildSourceWikiFile(documents)
		if err != nil {
			return err
		}
		files = append(files, sourceFile)
		projects := map[string]bool{}
		for _, r := range records {
			projects[r.Project] = true
		}
		result.Projects = len(projects)
		result.Records = len(records)
		for _, f := range files {
			result.Files = append(result.Files, f.Path)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return s.commit(workspace, files)
	})
	return result, err
}

// Source navigation includes source-only captures without inventing knowledge.
func buildSourceWikiFile(documents map[string]inspectedDocument) (publicationFile, error) {
	paths := []string{}
	for p := range documents {
		paths = append(paths, p)
	}
	sort.Slice(paths, func(i, j int) bool {
		a, b := documents[paths[i]].entry.Source, documents[paths[j]].entry.Source
		if a.Title != b.Title {
			return a.Title < b.Title
		}
		return paths[i] < paths[j]
	})
	body := "# Source catalog\n\nRetained references, including source-only captures. A source entry is not an accepted decision or an assertion that its full content is retained.\n\n"
	for _, p := range paths {
		s := documents[p].entry.Source
		body += fmt.Sprintf("- [%s](/%s) [%s] — revision %s; observed %s; retention %s; availability %s.\n", wikiText(s.Title), p, s.ID, s.Revision, s.ObservedAt, s.Retention, s.Availability)
	}
	text, err := Document(map[string]any{"title": "Source catalog", "x-lore-view": true, "generated": map[string]any{"by": "lore/wiki"}}, body)
	return publicationFile{Path: "sources/index.md", Content: text}, err
}
