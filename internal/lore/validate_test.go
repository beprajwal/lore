package lore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateMalformedAndExternal(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{"index.md": "---\nokf_version: \"0.3\"\n---\n", "bad.md": "---\ntype: Decision\nstatus: stable\nsuperseded_by: /missing.md\ngenerated: {by: lore/0.1.0, at: yesterday}\nsources: [{id: duplicate, resource: /one.md}, {id: duplicate, resource: /two.md}]\nx-lore-record: {id: a}\n---\nA claim.[^unknown]\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	result, err := ValidateBundle(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"superseded_by", "generated.at", "duplicate", "unknown"} {
		if !strings.Contains(strings.Join(result.Errors, "\n"), expected) {
			t.Fatalf("missing %s: %+v", expected, result)
		}
	}
}
func TestValidateUnknownExtensionsNativeDatesAndSymlinks(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{"index.md": "---\nokf_version: \"0.3\"\n---\n", "fact.md": "---\ntype: Custom Type\nx-custom: true\ngenerated: {by: lore/0.1.0, at: 2026-12-03T10:00:00Z}\nverified: {by: human:Ada, at: 2026-12-03T11:00:00Z}\nsources: [{resource: /not-written.md}, {resource: ../../outside.md}]\n---\n# Custom\n"}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	result, err := ValidateBundle(root)
	if err != nil || len(result.Errors) > 0 || result.Concepts != 1 {
		t.Fatalf("unexpected report %+v %v", result, err)
	}
	warnings := strings.Join(result.Warnings, "\n")
	for _, expected := range []string{"not-written", "not followed"} {
		if !strings.Contains(warnings, expected) {
			t.Fatal(warnings)
		}
	}
}
