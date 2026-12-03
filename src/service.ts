/** Generate only: callers explicitly install/enable services outside this function. */
export function buildLaunchdPlist(
  home: string,
  cliPath: string,
  bunPath: string,
): string {
  const xml = (s: string) =>
    s
      .replaceAll("&", "&amp;")
      .replaceAll("<", "&lt;")
      .replaceAll(">", "&gt;")
      .replaceAll('"', "&quot;")
      .replaceAll("'", "&apos;");
  return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>dev.lore.worker</string>
<key>ProgramArguments</key><array>${[bunPath, cliPath, "--home", home, "daemon"].map((x) => `<string>${xml(x)}</string>`).join("")}</array>
<key>RunAtLoad</key><true/><key>KeepAlive</key><true/>
<key>StandardOutPath</key><string>${xml(home)}/worker.log</string>
<key>StandardErrorPath</key><string>${xml(home)}/worker-error.log</string>
</dict></plist>\n`;
}
