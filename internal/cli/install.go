package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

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
