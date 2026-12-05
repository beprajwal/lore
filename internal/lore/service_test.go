package lore

import (
	"strings"
	"testing"
)

func TestBuildLaunchdPlistEscapesAndLogs(t *testing.T) {
	got := BuildLaunchdPlist("/h/a&b", "/bin/lore")
	for _, want := range []string{"<string>/bin/lore</string><string>--home</string><string>/h/a&amp;b</string><string>daemon</string>", "<key>KeepAlive</key><true/>", "/h/a&amp;b/worker.log"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %s", want, got)
		}
	}
}

func TestBuildSystemdUnit(t *testing.T) {
	got := BuildSystemdUnit("/home/me/my lore", "/usr/local/bin/lore")
	for _, want := range []string{
		"[Service]\n",
		`ExecStart="/usr/local/bin/lore" "--home" "/home/me/my lore" "daemon"` + "\n",
		"Restart=on-failure\n",
		"WantedBy=default.target\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %s", want, got)
		}
	}
}

func TestBuildSystemdUnitEscapesSpecials(t *testing.T) {
	got := BuildSystemdUnit("/h/100%/$HOME/\"q\"\\x\ny", "/bin/lore")
	want := `"/h/100%%/$$HOME/\"q\"\\x\ny"`
	if !strings.Contains(got, want) {
		t.Fatalf("missing %s in %s", want, got)
	}
	if strings.Count(got, "\n") != strings.Count(BuildSystemdUnit("/h", "/bin/lore"), "\n") {
		t.Fatalf("newline leaked into unit: %q", got)
	}
}
