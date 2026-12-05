package lore

import (
	"fmt"
	"html"
	"path/filepath"
	"strings"
)

// BuildLaunchdPlist returns service configuration without installing or starting it.
func BuildLaunchdPlist(home, executable string) string {
	arguments := []string{executable, "--home", home, "daemon"}
	var values strings.Builder
	for _, argument := range arguments {
		fmt.Fprintf(&values, "<string>%s</string>", html.EscapeString(argument))
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>dev.lore.worker</string>
<key>ProgramArguments</key><array>%s</array>
<key>RunAtLoad</key><true/><key>KeepAlive</key><true/>
<key>StandardOutPath</key><string>%s</string>
<key>StandardErrorPath</key><string>%s</string>
</dict></plist>
`, values.String(), html.EscapeString(filepath.Join(home, "worker.log")), html.EscapeString(filepath.Join(home, "worker-error.log")))
}

// systemdQuote quotes one ExecStart word. Inside double quotes systemd still
// expands %specifiers and $VARIABLES, so those are doubled.
func systemdQuote(argument string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range argument {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		case '\r':
			b.WriteString(`\r`)
		case '%':
			b.WriteString("%%")
		case '$':
			b.WriteString("$$")
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// BuildSystemdUnit returns a systemd user unit without installing or starting it.
func BuildSystemdUnit(home, executable string) string {
	arguments := []string{executable, "--home", home, "daemon"}
	quoted := make([]string, len(arguments))
	for i, argument := range arguments {
		quoted[i] = systemdQuote(argument)
	}
	return fmt.Sprintf(`[Unit]
Description=Lore worker

[Service]
ExecStart=%s
Restart=on-failure

[Install]
WantedBy=default.target
`, strings.Join(quoted, " "))
}
