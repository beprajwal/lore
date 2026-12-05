package lore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
)

type InspectedSource struct {
	Source   SourceReference `json:"source"`
	Excerpts []string        `json:"excerpts"`
}
type SourceInspection struct {
	Workspace               string            `json:"workspace"`
	Selector                string            `json:"selector"`
	RecordID                string            `json:"recordId,omitempty"`
	Sources                 []InspectedSource `json:"sources"`
	SelectedSource          *SourceReference  `json:"selectedSource,omitempty"`
	Content                 *string           `json:"content,omitempty"`
	RetainedRevision        string            `json:"retainedRevision,omitempty"`
	FetchedRevision         string            `json:"fetchedRevision,omitempty"`
	MatchesRetainedRevision *bool             `json:"matchesRetainedRevision,omitempty"`
	Warnings                []string          `json:"warnings"`
}
type inspectedDocument struct {
	entry    InspectedSource
	body     string
	original bool
}

func inspectURLSelector(selector string) (string, error) {
	if strings.Contains(selector, "://") {
		u, err := url.Parse(selector)
		if err != nil || u.User != nil {
			return "", errors.New("invalid source URL or embedded credentials")
		}
		if u.Scheme == "http" || u.Scheme == "https" {
			canonical, err := canonicalURL(selector)
			if err != nil {
				return "", errors.New("invalid source URL")
			}
			return canonical, nil
		}
	}
	return selector, nil
}
func inspectDocuments(root string) (map[string]inspectedDocument, error) {
	documents := map[string]inspectedDocument{}
	for _, directory := range []string{"sources", "originals"} {
		folder, err := safeKnowledgePath(root, directory)
		if err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(folder)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if !strings.HasSuffix(entry.Name(), ".md") {
				continue
			}
			relative := directory + "/" + entry.Name()
			path, err := safeKnowledgePath(root, relative)
			if err != nil {
				return nil, err
			}
			stat, err := os.Stat(path)
			if err != nil {
				return nil, err
			}
			if !stat.Mode().IsRegular() || stat.Size() > 4<<20 {
				return nil, errors.New("invalid retained source document")
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			metadata, body, err := splitFrontmatter(string(data))
			if err != nil {
				return nil, fmt.Errorf("invalid retained source frontmatter: %s", relative)
			}
			value, ok := metadata["x-lore-source"]
			if !ok {
				continue
			}
			b, err := json.Marshal(value)
			if err != nil {
				return nil, err
			}
			var source SourceReference
			if json.Unmarshal(b, &source) != nil || source.ID == "" || !validSourceKind(source.Kind) || source.Resource == "" {
				return nil, errors.New("invalid retained source metadata")
			}
			canonical, err := inspectURLSelector(source.Resource)
			if err != nil {
				return nil, err
			}
			source.Resource = canonical
			source.Path = relative
			excerpts := []string{}
			if raw, ok := metadata["x-lore-excerpts"].([]any); ok {
				for _, v := range raw {
					quote, ok := v.(string)
					if !ok {
						return nil, errors.New("invalid retained source excerpts")
					}
					excerpts = append(excerpts, quote)
				}
			}
			documents[relative] = inspectedDocument{entry: InspectedSource{Source: source, Excerpts: excerpts}, body: body, original: metadata["type"] == "Original" && source.Retention == "original" && source.Kind == "note"}
		}
	}
	return documents, nil
}

// InspectSource exposes retained source metadata without external reads. Only an
// explicit fetch resolves a source body, without publishing or retaining a copy.
func InspectSource(ctx context.Context, home, workspace, selector string, fetch bool) (SourceInspection, error) {
	result := SourceInspection{Workspace: workspace, Sources: []InspectedSource{}, Warnings: []string{}}
	normalized, err := inspectURLSelector(selector)
	if err != nil {
		return result, err
	}
	if strings.TrimSpace(normalized) == "" {
		return result, errors.New("source selector is required")
	}
	result.Selector = normalized
	store := NewKnowledgeStore(home)
	root, err := store.root(workspace)
	if err != nil {
		return result, err
	}
	var documents map[string]inspectedDocument
	project := ""
	err = store.lockedContext(ctx, workspace, func() error {
		records, e := store.load(workspace)
		if e != nil {
			return e
		}
		documents, e = inspectDocuments(root)
		if e != nil {
			return e
		}
		for _, record := range records {
			if record.ID != normalized {
				continue
			}
			result.RecordID = record.ID
			project = record.Project
			contributions := append([]SourceContribution{{Source: record.Source, Evidence: record.Evidence}}, record.AdditionalSources...)
			for _, contribution := range contributions {
				canonical, e := inspectURLSelector(contribution.Source.Resource)
				if e != nil {
					return e
				}
				contribution.Source.Resource = canonical
				if document, ok := documents[contribution.Source.Path]; ok {
					entry := document.entry
					entry.Source = contribution.Source
					result.Sources = append(result.Sources, entry)
				} else {
					excerpts := []string{}
					for _, evidence := range contribution.Evidence {
						excerpts = append(excerpts, evidence.Quote)
					}
					result.Sources = append(result.Sources, InspectedSource{Source: contribution.Source, Excerpts: uniqueStrings(excerpts)})
					result.Warnings = append(result.Warnings, "A retained source document is missing; record metadata and evidence remain available.")
				}
			}
			return nil
		}
		for _, document := range documents {
			if document.entry.Source.ID == normalized || document.entry.Source.Resource == normalized {
				result.Sources = append(result.Sources, document.entry)
			}
		}
		sort.Slice(result.Sources, func(i, j int) bool {
			a, b := result.Sources[i].Source, result.Sources[j].Source
			if a.ObservedAt != b.ObservedAt {
				return a.ObservedAt > b.ObservedAt
			}
			return a.Path < b.Path
		})
		return nil
	})
	if err != nil {
		return result, err
	}
	if len(result.Sources) == 0 {
		return result, errors.New("no retained source matches this selector")
	}
	selected := result.Sources[0].Source
	result.SelectedSource = &selected
	if len(result.Sources) > 1 {
		if result.RecordID != "" {
			result.Warnings = append(result.Warnings, "Multiple sources support this record; --fetch retrieves only the first (main) source.")
		} else {
			result.Warnings = append(result.Warnings, "Multiple retained revisions match; --fetch retrieves only the first listed revision's source.")
		}
	}
	if !fetch {
		return result, nil
	}
	result.RetainedRevision = selected.Revision
	var content string
	if document, ok := documents[selected.Path]; ok && document.original {
		// Document adds precisely one newline after the original body. Removing only
		// that newline preserves the author's own trailing newline(s) byte for byte.
		content = strings.TrimSuffix(document.body, "\n")
	} else {
		result.Warnings = append(result.Warnings, "Fetched external content is a current read, not a reconstruction of an earlier mutable source. Native queued readers retain their original byte bounds.")
		content, err = fetchInspectedSource(ctx, store.Home, workspace, project, result.RecordID, selected, &result.Warnings)
		if err != nil {
			return result, err
		}
	}
	revision := Hash(content)
	matches := revision == selected.Revision
	result.Content = &content
	result.FetchedRevision = revision
	result.MatchesRetainedRevision = &matches
	return result, nil
}

func inspectionProvider(resource string) string {
	u, err := url.Parse(resource)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "docs.google.com", "drive.google.com", "mail.google.com":
		return "google"
	case "github.com", "www.github.com":
		return "github"
	case "linear.app", "www.linear.app":
		return "linear"
	case "notes.granola.ai", "app.granola.ai", "granola.ai", "www.granola.ai", "grano.la":
		return "granola"
	}
	if strings.HasSuffix(host, ".slack.com") {
		return "slack"
	}
	return ""
}
func inspectConnectorMatches(c ConnectorConfig, provider, workspace, project, resource string) bool {
	if c.Provider != provider || c.Workspace != workspace || (project != "" && c.Project != "" && c.Project != project) {
		return false
	}
	u, _ := url.Parse(resource)
	if provider == "linear" {
		var access struct {
			Workspace string `json:"workspace"`
		}
		if json.Unmarshal(c.ReaderOptions, &access) == nil && access.Workspace != "" {
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(parts) == 0 || parts[0] != access.Workspace {
				return false
			}
		}
	}
	if provider == "slack" {
		var options SlackDiscoveryConfig
		if json.Unmarshal(c.Options, &options) == nil && options.WorkspaceURL != "" {
			allowed, e := url.Parse(options.WorkspaceURL)
			if e != nil || !strings.EqualFold(allowed.Hostname(), u.Hostname()) {
				return false
			}
		}
	}
	if provider == "github" {
		var options GitHubDiscoveryConfig
		if json.Unmarshal(c.Options, &options) == nil && len(options.Repositories) > 0 {
			parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
			if len(parts) < 2 {
				return false
			}
			repo := parts[0] + "/" + parts[1]
			for _, candidate := range options.Repositories {
				if strings.EqualFold(candidate, repo) {
					return true
				}
			}
			return false
		}
	}
	return true
}
func fetchInspectedSource(ctx context.Context, home, workspace, project, recordID string, source SourceReference, warnings *[]string) (string, error) {
	runtime, err := NewRuntime(home)
	if err != nil {
		return "", err
	}
	defer runtime.Close()
	config, err := runtime.config()
	if err != nil {
		return "", err
	}
	input := SourceInput{Kind: source.Kind, Resource: source.Resource, Title: source.Title, Retention: "reference"}

	jobs, err := runtime.Jobs()
	if err != nil {
		return "", err
	}
	var fallback *CaptureJob
	fallbackReaders := map[string]bool{}
	for _, job := range jobs {
		resource, e := inspectURLSelector(job.Request.Source.Resource)
		if e != nil || job.Request.Workspace != workspace || resource != source.Resource || len(job.Request.Source.Reader) == 0 {
			continue
		}
		encodedReader, _ := json.Marshal(job.Request.Source.Reader)
		fallbackReaders[string(encodedReader)] = true
		if fallback == nil || job.State == "done" || fallback.State != "done" {
			copy := job
			fallback = &copy
		}
		exact := false
		for _, id := range job.RecordIDs {
			if id == recordID && recordID != "" {
				exact = true
				break
			}
		}
		if exact {
			input.Reader = append([]string{}, job.Request.Source.Reader...)
			break
		}
	}
	if len(input.Reader) == 0 && len(fallbackReaders) > 1 {
		return "", errors.New("ambiguous queued readers for this source; select a specific supporting record or capture with an explicit reader")
	}
	if len(input.Reader) == 0 && fallback != nil {
		input.Reader = append([]string{}, fallback.Request.Source.Reader...)
		*warnings = append(*warnings, "No queued reader was linked to this exact record; using the matching source's retained reader configuration.")
	}
	// Explicit queued readers preserve the original account, comments/transcript
	// projection, and native agent range guards. Never replace them by config order.
	if len(input.Reader) > 0 {
		resolved, err := ResolveSource(ctx, input, config)
		if err != nil {
			return "", err
		}
		return resolved.Content, nil
	}
	provider := inspectionProvider(source.Resource)
	if provider != "" {
		access := ProviderAccess{}
		selectedKey := ""
		for _, exactProject := range []bool{true, false} {
			for _, connector := range config.Connectors {
				if (connector.Project == project && project != "") != exactProject || !inspectConnectorMatches(connector, provider, workspace, project, source.Resource) {
					continue
				}
				candidate, err := ParseProviderAccess(connector.ReaderOptions)
				if err != nil {
					return "", err
				}
				encoded, _ := json.Marshal(candidate)
				key := string(encoded)
				if selectedKey != "" && selectedKey != key {
					return "", errors.New("ambiguous provider access configurations for this source; capture with an explicit reader to select its account and projection")
				}
				access = candidate
				selectedKey = key
			}
			if selectedKey != "" {
				break
			}
		}
		output, err := ReadProvider(ctx, provider, input, access)
		if err != nil {
			return "", err
		}
		return output.Content, nil
	}

	resolved, err := ResolveSource(ctx, input, config)
	if err != nil {
		return "", err
	}
	return resolved.Content, nil
}
