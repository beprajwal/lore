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
