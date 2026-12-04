package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	loreassets "github.com/beprajwal/lore"
)

type InstallResult struct {
	Agent       string   `json:"agent"`
	Destination string   `json:"destination"`
	Launcher    string   `json:"launcher"`
	Skill       string   `json:"skill"`
	Commands    []string `json:"commands"`
	Mapping     string   `json:"mapping"`
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
func noSymlink(target string) error {
	st, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing symlink in install destination: %s", target)
	}
	return nil
}
func guard(root, target string) error {
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("unsafe install path")
	}
	if err = noSymlink(root); err != nil {
		return err
	}
	current := root
	for _, part := range strings.Split(rel, string(os.PathSeparator)) {
		if part == "." {
			continue
		}
		current = filepath.Join(current, part)
		if err = noSymlink(current); err != nil {
			return err
		}
	}
	return nil
}
func atomicFile(target string, mode os.FileMode, write func(io.Writer) error) error {
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(target), ".lore-install-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(mode); err == nil {
		err = write(f)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

// InstallAgent stages a standalone executable and embedded assets in an explicit root.
func InstallAgent(agent, destination string) (InstallResult, error) {
	result := InstallResult{Agent: agent, Commands: []string{}}
	if agent != "claude" && agent != "codex" && agent != "opencode" && agent != "pi" && agent != "antigravity" {
		return result, fmt.Errorf("--agent must be claude, codex, opencode, pi, or antigravity")
	}
	if strings.TrimSpace(destination) == "" {
		return result, fmt.Errorf("--dest is required")
	}
	dest, err := filepath.Abs(destination)
	if err != nil {
		return result, err
	}
	result.Destination = dest
	result.Launcher = filepath.Join(dest, "bin", "lore")
	result.Skill = filepath.Join(dest, "skills", "lore", "SKILL.md")
	exe, err := os.Executable()
	if err != nil {
		return result, err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return result, err
	}
	targets := []string{result.Launcher, result.Skill}
	names := []string{"context", "remember", "capture", "history"}
	for _, name := range names {
		var native string
		switch agent {
		case "claude":
			native = filepath.Join("commands", "lore", name+".md")
		case "opencode":
			native = filepath.Join("commands", "lore-"+name+".md")
		case "pi":
			native = filepath.Join("prompts", "lore-"+name+".md")
		case "antigravity":
			native = filepath.Join("skills", "lore-"+name, "SKILL.md")
		}
		if native != "" {
			result.Commands = append(result.Commands, filepath.Join(dest, native))
		}
	}
	targets = append(targets, result.Commands...)
	for _, target := range targets {
		if err = guard(dest, target); err != nil {
			return result, err
		}
		if filepath.Clean(target) == filepath.Clean(exe) {
			return result, fmt.Errorf("refusing to overwrite the running Lore executable; stage in another destination")
		}
		if a, e := os.Stat(target); e == nil {
			if b, e := os.Stat(exe); e == nil && os.SameFile(a, b) {
				return result, fmt.Errorf("refusing to overwrite the running executable")
			}
		}
	}
	input, err := os.Open(exe)
	if err != nil {
		return result, err
	}
	defer input.Close()
	if err = atomicFile(result.Launcher, 0755, func(w io.Writer) error { _, e := io.Copy(w, input); return e }); err != nil {
		return result, err
	}
	writeAsset := func(asset, target, skillName string) error {
		data, e := loreassets.Files.ReadFile(asset)
		if e != nil {
			return e
		}
		rendered := strings.ReplaceAll(string(data), "@LORE_BIN@", shellQuote(result.Launcher))
		if skillName != "" {
			rendered = strings.Replace(rendered, "---\n", "---\nname: "+skillName+"\n", 1)
			rendered = strings.Replace(rendered, "Use the Lore skill.", "Read and follow the [shared Lore skill](../lore/SKILL.md).", 1)
			rendered = strings.Replace(rendered, "Arguments: $ARGUMENTS", "Arguments: Use the details supplied with this skill invocation or the current conversation.", 1)
		}
		return atomicFile(target, 0644, func(w io.Writer) error { _, e := io.WriteString(w, rendered); return e })
	}
	if err = writeAsset("skills/lore/SKILL.md", result.Skill, ""); err != nil {
		return result, err
	}
	for i, target := range result.Commands {
		skillName := ""
		if agent == "antigravity" {
			skillName = "lore-" + names[i]
		}
		if err = writeAsset("commands/lore/"+names[i]+".md", target, skillName); err != nil {
			return result, err
		}
	}
	switch agent {
	case "claude":
		result.Mapping = "/lore:context"
	case "codex":
		result.Mapping = "$lore skill"
	default:
		result.Mapping = "/lore-context"
	}
	return result, nil
}

// AgentHookInstallOptions explicitly binds native hooks to selected repositories.
// Installation never edits shell aliases or copies credential/configuration data.
type AgentHookInstallOptions struct {
	Agent, ConfigPath, Executable, Home, Workspace, Project string
	Roots                                                   []string
}
type AgentHookInstallResult struct {
	Agent      string `json:"agent"`
	ConfigPath string `json:"configPath"`
	Backup     string `json:"backup,omitempty"`
	Installed  bool   `json:"installed"`
	Note       string `json:"note,omitempty"`
}

const agentHookMarker = "LORE_AGENT_HOOK=1 "

func hookSystemPath(path string) string {
	// macOS's /var and /tmp are system aliases, not user-controlled config links.
	if runtime.GOOS == "darwin" {
		for _, prefix := range []string{"/var/", "/tmp/"} {
			if strings.HasPrefix(path, prefix) {
				return "/private" + path
			}
		}
	}
	return path
}
func nativeHookPath(agent, explicit string) (string, error) {
	if agent != "codex" && agent != "claude" && agent != "antigravity" {
		return "", fmt.Errorf("agent must be codex, claude, or antigravity")
	}
	if explicit != "" {
		absolute, err := filepath.Abs(explicit)
		return hookSystemPath(absolute), err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch agent {
	case "codex":
		if configured := os.Getenv("CODEX_HOME"); configured != "" {
			return hookSystemPath(filepath.Join(configured, "hooks.json")), nil
		}
		return filepath.Join(home, ".codex", "hooks.json"), nil
	case "claude":
		return filepath.Join(home, ".claude", "settings.json"), nil
	default:
		return filepath.Join(home, ".gemini", "config", "hooks.json"), nil
	}
}
func readHookConfig(path string) (map[string]any, []byte, error) {
	if err := guard(string(os.PathSeparator), path); err != nil {
		return nil, nil, err
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return map[string]any{}, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var config map[string]any
	if len(b) > 2<<20 || json.Unmarshal(b, &config) != nil || config == nil {
		return nil, nil, fmt.Errorf("native hook settings must be a JSON object; existing file left unchanged")
	}
	return config, b, nil
}
func ownsHook(item any) bool {
	m, ok := item.(map[string]any)
	if !ok {
		return false
	}
	command, _ := m["command"].(string)
	return strings.HasPrefix(command, agentHookMarker)
}
func withoutLoreGroups(value any) ([]any, error) {
	if value == nil {
		return []any{}, nil
	}
	groups, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("native event settings must be an array")
	}
	result := []any{}
	for _, item := range groups {
		group, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("native event group must be an object")
		}
		handlers, ok := group["hooks"].([]any)
		if !ok {
			return nil, fmt.Errorf("native event group hooks must be an array")
		}
		kept := []any{}
		for _, handler := range handlers {
			if !ownsHook(handler) {
				kept = append(kept, handler)
			}
		}
		if len(kept) > 0 {
			group["hooks"] = kept
			result = append(result, group)
		}
	}
	return result, nil
}
func InstallAgentHooks(options AgentHookInstallOptions) (AgentHookInstallResult, error) {
	path, err := nativeHookPath(options.Agent, options.ConfigPath)
	result := AgentHookInstallResult{Agent: options.Agent, ConfigPath: path}
	if err != nil {
		return result, err
	}
	if !workspaceName.MatchString(options.Workspace) || strings.EqualFold(options.Workspace, "operations") || (options.Project != "" && !workspaceName.MatchString(options.Project)) || len(options.Roots) == 0 || !filepath.IsAbs(options.Executable) || !filepath.IsAbs(options.Home) {
		return result, fmt.Errorf("hooks require workspace, absolute executable/home, and at least one explicit root")
	}
	for _, root := range options.Roots {
		st, e := os.Stat(root)
		if e != nil || !st.IsDir() || !filepath.IsAbs(root) {
			return result, fmt.Errorf("hook roots must be existing absolute directories")
		}
	}
	config, original, err := readHookConfig(path)
	if err != nil {
		return result, err
	}
	handlers := map[string]any{}
	for _, event := range []string{"start", "stop"} {
		argv := []string{options.Executable, "--home", options.Home, "agent", "hook", "--agent", options.Agent, "--workspace", options.Workspace, "--event", event}
		if options.Project != "" {
			argv = append(argv, "--project", options.Project)
		}
		for _, root := range options.Roots {
			argv = append(argv, "--root", root)
		}
		quoted := make([]string, len(argv))
		for i, a := range argv {
			quoted[i] = shellQuote(a)
		}
		handlers[event] = map[string]any{"type": "command", "command": agentHookMarker + strings.Join(quoted, " "), "timeout": 10}
	}
	if options.Agent == "antigravity" {
		if previous, exists := config["lore"]; exists {
			group, ok := previous.(map[string]any)
			if !ok {
				return result, fmt.Errorf("existing lore hook name is not owned by Lore")
			}
			for _, event := range []string{"SessionStart", "Stop"} {
				items, ok := group[event].([]any)
				if !ok || len(items) != 1 || !ownsHook(items[0]) {
					return result, fmt.Errorf("existing lore hook name is not owned by Lore")
				}
			}
		}
		config["lore"] = map[string]any{"SessionStart": []any{handlers["start"]}, "Stop": []any{handlers["stop"]}}
	} else {
		hooks, ok := config["hooks"].(map[string]any)
		if config["hooks"] != nil && !ok {
			return result, fmt.Errorf("native hooks settings must be an object")
		}
		if hooks == nil {
			hooks = map[string]any{}
			config["hooks"] = hooks
		}
		for _, pair := range [][2]string{{"SessionStart", "start"}, {"Stop", "stop"}} {
			groups, e := withoutLoreGroups(hooks[pair[0]])
			if e != nil {
				return result, e
			}
			hooks[pair[0]] = append(groups, map[string]any{"hooks": []any{handlers[pair[1]]}})
		}
	}
	encoded, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return result, err
	}
	encoded = append(encoded, '\n')
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return result, err
	}
	if len(original) > 0 {
		result.Backup = path + ".lore-backup-" + time.Now().UTC().Format("20060102T150405.000000000Z")
		if err = os.WriteFile(result.Backup, original, 0600); err != nil {
			return result, err
		}
	}
	if err = atomicFile(path, 0600, func(w io.Writer) error { _, err := w.Write(encoded); return err }); err != nil {
		return result, err
	}
	result.Installed = true
	result.Note = "Configured; restart the agent and inspect its hooks/trust UI. Lore does not bypass native hook trust."
	return result, nil
}
func AgentHookStatus(agent, path string) (AgentHookInstallResult, error) {
	resolved, err := nativeHookPath(agent, path)
	result := AgentHookInstallResult{Agent: agent, ConfigPath: resolved}
	if err != nil {
		return result, err
	}
	config, _, err := readHookConfig(resolved)
	if err != nil {
		return result, err
	}
	b, _ := json.Marshal(config)
	result.Installed = strings.Count(string(b), agentHookMarker) >= 2
	result.Note = "Configuration presence only; native trust/active status must be checked in the agent."
	return result, nil
}
