package lore

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Document writes the pinned OKF 0.3 representation as readable YAML and Markdown.
func Document(metadata map[string]any, body string) (string, error) {
	var buffer bytes.Buffer
	encoder := yaml.NewEncoder(&buffer)
	encoder.SetIndent(2)
	if err := encoder.Encode(metadata); err != nil {
		return "", err
	}
	if err := encoder.Close(); err != nil {
		return "", err
	}
	return "---\n" + strings.TrimRight(buffer.String(), "\n") + "\n---\n" + body + "\n", nil
}

// Frontmatter reads YAML metadata from a knowledge document.
func Frontmatter(text string) (map[string]any, error) {
	metadata, _, err := splitFrontmatter(text)
	return metadata, err
}
func cutFrontmatter(text string) (string, string, error) {
	match := regexp.MustCompile(`(?s)^---\r?\n(.*?)\r?\n---(?:\r?\n|$)`).FindStringSubmatchIndex(text)
	if match == nil {
		return "", "", fmt.Errorf("missing or malformed OKF frontmatter")
	}
	return text[match[2]:match[3]], text[match[1]:], nil
}
func splitFrontmatter(text string) (map[string]any, string, error) {
	frontmatter, body, err := cutFrontmatter(text)
	if err != nil {
		return nil, "", err
	}
	var metadata map[string]any
	if err := yaml.Unmarshal([]byte(frontmatter), &metadata); err != nil {
		return nil, "", err
	}
	if metadata == nil {
		return nil, "", fmt.Errorf("invalid OKF frontmatter")
	}
	return metadata, body, nil
}
func coreJSONMap(value any) (map[string]any, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var result map[string]any
	err = json.Unmarshal(encoded, &result)
	return result, err
}
func recordDocument(record KnowledgeRecord) (string, error) {
	metadata, err := coreJSONMap(record)
	if err != nil {
		return "", err
	}
	delete(metadata, "body")
	contributions := append([]SourceContribution{{Source: record.Source, Evidence: record.Evidence}}, record.AdditionalSources...)
	sources := make([]any, 0, len(contributions))
	citations := make([]string, 0, len(contributions))
	sections := make([]string, 0, len(contributions))
	for _, entry := range contributions {
		key := "e-" + coreHash(entry.Source.Path)
		sources = append(sources, map[string]any{"id": key, "resource": "/" + entry.Source.Path, "title": entry.Source.Title})
		citations = append(citations, "[^"+key+"]")
		quotes := make([]string, 0, len(entry.Evidence))
		for _, e := range entry.Evidence {
			quotes = append(quotes, "> "+strings.ReplaceAll(e.Quote, "\n", "\n> "))
		}
		sections = append(sections, strings.Join(quotes, "\n\n")+fmt.Sprintf("\n\n[^%s]: [%s](/%s), revision %s", key, entry.Source.Title, entry.Source.Path, entry.Source.Revision))
	}
	status := "stable"
	if record.DecisionState == "proposed" {
		status = "draft"
	}
	if record.CorrectedBy != "" || record.DecisionState == "revoked" || record.DecisionState == "superseded" {
		status = "deprecated"
	}
	front := map[string]any{"type": strings.ToUpper(record.Kind[:1]) + record.Kind[1:], "title": record.Title, "generated": map[string]any{"by": "lore/0.1.0", "at": record.GeneratedAt}, "status": status, "sources": sources, "x-lore-record": metadata}
	if record.SupersededBy != "" {
		front["superseded_by"] = "/decisions/" + record.SupersededBy + ".md"
	}
	body := fmt.Sprintf("# %s\n\n## Summary\n\n%s\n\n## Evidence\n\nSupported by %s.\n\n%s", record.Title, record.Body, strings.Join(citations, ", "), strings.Join(sections, "\n\n"))
	return Document(front, body)
}
