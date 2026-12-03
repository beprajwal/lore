package lore

import (
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func okfMapping(value any) map[string]any { mapping, _ := value.(map[string]any); return mapping }
func okfNonempty(value any) bool {
	text, ok := value.(string)
	return ok && strings.TrimSpace(text) != ""
}
func okfTimestamp(value any) (time.Time, bool) {
	if native, ok := value.(time.Time); ok {
		return native, true
	}
	text, ok := value.(string)
	if !ok {
		return time.Time{}, false
	}
	parsed, err := knowledgeDate(text)
	return parsed, err == nil
}

// ValidateBundle validates Lore's producer profile against the pinned OKF 0.3 format.
// Invalid concepts are reported together; links outside the bundle and symlinks are never read.
func ValidateBundle(root string) (BundleValidation, error) {
	base, err := filepath.Abs(root)
	if err != nil {
		return BundleValidation{}, err
	}
	result := BundleValidation{Version: "0.3", Errors: []string{}, Warnings: []string{}}
	reportError := func(file, message string) { result.Errors = append(result.Errors, file+": "+message) }
	warn := func(file, message string) { result.Warnings = append(result.Warnings, file+": "+message) }
	type reference struct{ file, target string }
	references := []reference{}
	known := map[string]bool{}
	indexPath := filepath.Join(base, "index.md")
	indexInfo, indexErr := os.Lstat(indexPath)
	if indexErr != nil || indexInfo.Mode()&os.ModeSymlink != 0 {
		reportError("index.md", "Missing or malformed Lore bundle metadata")
	} else {
		data, err := os.ReadFile(indexPath)
		if err != nil {
			reportError("index.md", "Missing or malformed Lore bundle metadata")
		} else {
			metadata, err := Frontmatter(string(data))
			if err != nil {
				reportError("index.md", "Missing or malformed Lore bundle metadata")
			} else if metadata["okf_version"] != "0.3" {
				reportError("index.md", `Lore requires okf_version: "0.3"`)
			}
		}
	}
	attribution := regexp.MustCompile(`\[\^([^\]]+)\]`)
	err = filepath.WalkDir(base, func(full string, entry fs.DirEntry, walkError error) error {
		if walkError != nil {
			return walkError
		}
		name, _ := filepath.Rel(base, full)
		name = filepath.ToSlash(name)
		if entry.Name()[0] == '.' && full != base {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			warn(name, "Symbolic link not followed")
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		known[full] = true
		if !strings.HasSuffix(entry.Name(), ".md") || entry.Name() == "index.md" || entry.Name() == "log.md" {
			return nil
		}
		raw, err := os.ReadFile(full)
		if err != nil {
			return err
		}
		text := string(raw)
		if !strings.HasPrefix(text, "---\n") && !strings.HasPrefix(text, "---\r\n") {
			warn(name, "Markdown without frontmatter skipped")
			return nil
		}
		metadata, body, err := splitFrontmatter(text)
		if err != nil {
			reportError(name, "Invalid frontmatter")
			return nil
		}
		conceptType, hasType := metadata["type"]
		if !hasType {
			warn(name, "Markdown without type skipped")
			return nil
		}
		if !okfNonempty(conceptType) {
			reportError(name, "type must be a nonempty string")
			return nil
		}
		result.Concepts++
		for _, key := range []string{"title", "description", "resource"} {
			if value, exists := metadata[key]; exists {
				if _, ok := value.(string); !ok {
					reportError(name, key+" must be a string")
				}
			}
		}
		if tags, exists := metadata["tags"]; exists {
			list, ok := tags.([]any)
			valid := ok
			for _, tag := range list {
				if _, ok := tag.(string); !ok {
					valid = false
				}
			}
			if !valid {
				reportError(name, "tags must be a string array")
			}
		}
		if status, exists := metadata["status"]; exists {
			if status != "draft" && status != "stable" && status != "deprecated" {
				warn(name, fmt.Sprintf("Unknown status %v; not current knowledge", status))
			}
		}
		if replacement, exists := metadata["superseded_by"]; exists {
			if metadata["status"] != "deprecated" {
				reportError(name, "superseded_by requires status: deprecated")
			}
			if target, ok := replacement.(string); ok {
				references = append(references, reference{full, target})
			} else {
				reportError(name, "superseded_by must be a path")
			}
		}
		generated := okfMapping(metadata["generated"])
		if _, exists := metadata["generated"]; exists {
			if !okfNonempty(generated["by"]) {
				reportError(name, "generated.by is required")
			}
			if at, exists := generated["at"]; exists {
				if _, ok := okfTimestamp(at); !ok {
					reportError(name, "generated.at must be an RFC 3339 timestamp")
				}
			}
		}
		if verified, exists := metadata["verified"]; exists {
			events, ok := verified.([]any)
			if !ok {
				events = []any{verified}
			}
			for _, event := range events {
				mapping := okfMapping(event)
				at, valid := okfTimestamp(mapping["at"])
				if !okfNonempty(mapping["by"]) || !valid {
					reportError(name, "verified events require by and at")
				} else if generatedAt, valid := okfTimestamp(generated["at"]); valid && at.Before(generatedAt) {
					warn(name, "Verification predates latest meaningful change")
				}
			}
		}
		if stale, exists := metadata["stale_after"]; exists && stale != nil && stale != "" {
			if _, valid := okfTimestamp(stale); !valid {
				reportError(name, "stale_after must be an RFC 3339 timestamp")
			}
		}
		ids := map[string]bool{}
		if sources, exists := metadata["sources"]; exists {
			list, ok := sources.([]any)
			if !ok {
				reportError(name, "sources must be an array")
			} else {
				for _, value := range list {
					source := okfMapping(value)
					if !okfNonempty(source["resource"]) {
						reportError(name, "Each source requires resource")
						continue
					}
					if id, exists := source["id"]; exists {
						if key, ok := id.(string); !ok || key == "" {
							reportError(name, "Source id must be a nonempty string")
						} else if ids[key] {
							reportError(name, "Duplicate source id "+key)
						} else {
							ids[key] = true
						}
					}
					if modified, exists := source["last_modified"]; exists {
						if _, valid := okfTimestamp(modified); !valid {
							reportError(name, "Source last_modified must be an RFC 3339 timestamp")
						}
					}
					resource := source["resource"].(string)
					if strings.HasPrefix(resource, "/") || strings.HasPrefix(resource, "./") || strings.HasPrefix(resource, "../") {
						references = append(references, reference{full, resource})
					}
				}
			}
		}
		if _, isRecord := metadata["x-lore-record"]; isRecord {
			for _, match := range attribution.FindAllStringSubmatch(body, -1) {
				if !ids[match[1]] {
					reportError(name, "Claim attribution "+match[1]+" has no matching source id")
				}
			}
		}
		return nil
	})
	if err != nil {
		reportError("bundle", err.Error())
	}
	for _, link := range references {
		name, _ := filepath.Rel(base, link.file)
		target, err := url.PathUnescape(strings.SplitN(link.target, "#", 2)[0])
		if err != nil {
			reportError(name, "Malformed path encoding")
			continue
		}
		var absolute string
		if strings.HasPrefix(target, "/") {
			absolute = filepath.Join(base, filepath.FromSlash(strings.TrimPrefix(target, "/")))
		} else {
			absolute = filepath.Join(filepath.Dir(link.file), filepath.FromSlash(target))
		}
		relative, err := filepath.Rel(base, absolute)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			warn(name, "External file reference not followed: "+link.target)
			continue
		}
		if !known[absolute] {
			warn(name, "Unresolved reference: "+link.target)
		}
	}
	return result, nil
}
