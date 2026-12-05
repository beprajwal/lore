package cli

import (
	"path/filepath"
	"testing"
)

func TestDateValid(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{"rfc3339 utc", "2026-02-03T04:05:06Z", true},
		{"rfc3339 offset", "2026-02-03T04:05:06+05:45", true},
		{"rfc3339 fractional", "2026-02-03T04:05:06.123456789Z", true},
		{"rfc3339 fractional offset", "2026-02-03T04:05:06.5-07:00", true},
		{"plain date", "2026-02-03", true},
		{"leap day", "2024-02-29", true},
		{"empty", "", false},
		{"slashes", "2026/02/03", false},
		{"dots", "2026.02.03", false},
		{"impossible date", "2026-02-30", false},
		{"non-leap leap day", "2026-02-29", false},
		{"bad month", "2026-13-01", false},
		{"trailing text", "2026-02-03 extra", false},
		{"trailing text after timestamp", "2026-02-03T04:05:06Zx", false},
		{"timestamp missing zone", "2026-02-03T04:05:06", false},
		{"space separator", "2026-02-03 04:05:06Z", false},
		{"leading space", " 2026-02-03", false},
		{"words", "yesterday", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := dateValid(tt.in); got != tt.want {
				t.Fatalf("dateValid(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestExpandHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cwd, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"tilde", "~", home},
		{"tilde slash", "~/", home},
		{"tilde path", "~/notes/a.md", filepath.Join(home, "notes", "a.md")},
		{"tilde cleaned", "~/a/../b", filepath.Join(home, "b")},
		{"other user", "~other/path", filepath.Join(cwd, "~other", "path")},
		{"tilde prefix name", "~foo", filepath.Join(cwd, "~foo")},
		{"absolute", home + "/x", filepath.Join(home, "x")},
		{"relative", "rel/dir", filepath.Join(cwd, "rel", "dir")},
		{"inner tilde", "a/~/b", filepath.Join(cwd, "a", "~", "b")},
		{"empty", "", cwd},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := expandHome(tt.in)
			if err != nil {
				t.Fatal(err)
			}
			if !filepath.IsAbs(got) {
				t.Fatalf("expandHome(%q) = %q, not absolute", tt.in, got)
			}
			if got != tt.want {
				t.Fatalf("expandHome(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
