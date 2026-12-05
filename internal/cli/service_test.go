package cli

import (
	"strings"
	"testing"
)

func TestServicePrintFormats(t *testing.T) {
	h := t.TempDir()
	c, out, _ := invoke(t, h, []string{"service", "print", "--format", "systemd"}, "")
	if c != 0 || !strings.Contains(out, "[Service]") || !strings.Contains(out, "Restart=on-failure") || strings.Contains(out, "<plist") {
		t.Fatal(c, out)
	}
	c, out, _ = invoke(t, h, []string{"service", "print", "--format", "launchd"}, "")
	if c != 0 || !strings.Contains(out, "<plist") {
		t.Fatal(c, out)
	}
	if c, _, e := invoke(t, h, []string{"service", "print", "--format", "upstart"}, ""); c == 0 || !strings.Contains(e, "unknown service format") {
		t.Fatal(c, e)
	}
	if c, _, _ := invoke(t, h, []string{"status", "--format", "systemd"}, ""); c == 0 {
		t.Fatal("format must be rejected outside service")
	}
}
