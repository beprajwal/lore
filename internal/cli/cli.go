// Package cli provides Lore's stream-oriented command interface.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/beprajwal/lore/internal/lore"
)

// Version is injected into release binaries with -ldflags -X.
var Version = "dev"

const help = `Lore — local, source-backed knowledge

Global: --home <directory> (or LORE_HOME; default ~/lore)
version | --version                  Print the binary version

init --workspace <name>
capture <url-or-file> --workspace <name> [--project <name>]
capture --stdin                      JSON CaptureRequest
record --stdin                       JSON CaptureRequest with records
context --workspace <name> [--project <name> --task <text> --budget <tokens> --as-of <ISO> --json]
history <id> --workspace <name> [--json]
validate --workspace <name>           Check the OKF producer profile
rebuild --workspace <name>            Regenerate project wiki and backlinks
status | process | daemon [--once] | retry <id>
jobs [id] [--state STATE --limit N --after ID]  Inspect queue without source bodies
service print [--format launchd|systemd]  Print launchd plist or systemd user unit; does not install
install-agent --agent claude|codex|opencode|pi|antigravity --dest <directory>
read-harness                         JSON reader protocol on stdin
extract-ollama                       JSON extractor protocol on stdin
read-google|read-github|read-slack|read-granola|read-linear [--options JSON]
extract-codex                        Use the configured Codex CLI model
sync [--connector <id> --baseline]    Discover and queue selected source revisions
doctor [--json]                      Inspect local configuration and providers
agent install|status|hook|read        Native cx/cc/agy lifecycle integration
slack login|status|channels|manifest Direct local Slack OAuth (read-only)
source <id-or-url> --workspace <name> [--fetch --json]

New captures return pending receipts. Run process or daemon to publish.
Duplicates return the existing job's actual state.
`

var booleans = map[string]bool{"--stdin": true, "--json": true, "--once": true, "--help": true, "--version": true, "--baseline": true}
var values = map[string]bool{"--home": true, "--workspace": true, "--project": true, "--task": true, "--budget": true, "--as-of": true, "--agent": true, "--dest": true, "--options": true, "--connector": true, "--format": true}
var allowed = map[string][]string{
	"init": {"--workspace"}, "capture": {"--workspace", "--project", "--stdin"}, "record": {"--workspace", "--project", "--stdin"},
	"context": {"--workspace", "--project", "--task", "--budget", "--as-of", "--json"}, "history": {"--workspace", "--json"}, "validate": {"--workspace"}, "rebuild": {"--workspace"},
	"status": {}, "process": {}, "daemon": {"--once"}, "retry": {}, "service": {"--format"}, "install-agent": {"--agent", "--dest"}, "read-harness": {}, "extract-ollama": {},
	"read-google": {"--options"}, "read-github": {"--options"}, "read-slack": {"--options"}, "read-granola": {"--options"}, "read-linear": {"--options"}, "extract-codex": {}, "sync": {"--connector", "--baseline"}, "doctor": {"--json"},
}

func parse(args []string) (map[string]string, []string, error) {
	opts := map[string]string{}
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if booleans[a] || values[a] {
			if _, ok := opts[a]; ok {
				return nil, nil, fmt.Errorf("duplicate option: %s", a)
			}
			if values[a] {
				i++
				if i >= len(args) || strings.HasPrefix(args[i], "--") {
					return nil, nil, fmt.Errorf("missing value for %s", a)
				}
				opts[a] = args[i]
			} else {
				opts[a] = "true"
			}
		} else if strings.HasPrefix(a, "--") {
			return nil, nil, fmt.Errorf("unknown option: %s", a)
		} else {
			pos = append(pos, a)
		}
	}
	return opts, pos, nil
}
func required(opts map[string]string, key string) (string, error) {
	v := opts[key]
	if strings.TrimSpace(v) == "" {
		return "", fmt.Errorf("missing required %s", key)
	}
	return v, nil
}
func contains(items []string, target string) bool {
	for _, v := range items {
		if v == target {
			return true
		}
	}
	return false
}
func expandHome(input string) (string, error) {
	if input == "~" || strings.HasPrefix(input, "~/") {
		h, e := os.UserHomeDir()
		if e != nil {
			return "", e
		}
		input = filepath.Join(h, strings.TrimPrefix(strings.TrimPrefix(input, "~"), "/"))
	}
	return filepath.Abs(input)
}
func writeJSON(out io.Writer, value any) error {
	e := json.NewEncoder(out)
	e.SetIndent("", "  ")
	e.SetEscapeHTML(false)
	return e.Encode(value)
}
func readJSON(in io.Reader, target any) error {
	data, e := io.ReadAll(io.LimitReader(in, 4*1024*1024+1))
	if e != nil {
		return e
	}
	if len(data) > 4*1024*1024 {
		return errors.New("JSON input exceeds 4 MiB")
	}
	d := json.NewDecoder(strings.NewReader(string(data)))
	d.DisallowUnknownFields()
	if e = d.Decode(target); e != nil {
		return fmt.Errorf("stdin must contain one JSON object: %w", e)
	}
	var extra any
	if e = d.Decode(&extra); e != io.EOF {
		return errors.New("stdin must contain exactly one JSON object")
	}
	return nil
}
func dateValid(s string) bool {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02"} {
		if _, e := time.Parse(layout, s); e == nil {
			return true
		}
	}
	return false
}

var workspaceName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$`)

// Run executes one invocation. It never exits the process and does not close caller streams.
func Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if err := execute(ctx, args, stdin, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "lore: %v\n", err)
		return 1
	}
	return 0
}
func execute(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	// Agent subcommands have repeatable roots and their own native hook parser.
	index := 0
	agentHome := ""
	for index+1 < len(args) && args[index] == "--home" {
		if agentHome != "" {
			return errors.New("duplicate option: --home")
		}
		agentHome = args[index+1]
		index += 2
	}
	if index < len(args) && (args[index] == "agent" || args[index] == "source" || args[index] == "jobs" || args[index] == "slack") {
		if agentHome == "" {
			agentHome = os.Getenv("LORE_HOME")
		}
		if agentHome == "" {
			agentHome = "~/lore"
		}
		home, err := expandHome(agentHome)
		if err != nil {
			return err
		}
		if args[index] == "jobs" {
			return JobsCommand(ctx, home, args[index+1:], stdout, stderr)
		}
		if args[index] == "slack" {
			return SlackCommand(ctx, home, args[index+1:], stdout, stderr)
		}
		if args[index] == "source" {
			return SourceCommand(ctx, home, args[index+1:], stdin, stdout, stderr)
		}
		return AgentCommand(ctx, home, args[index+1:], stdin, stdout, stderr)
	}
	opts, pos, err := parse(args)
	if err != nil {
		return err
	}
	if opts["--version"] != "" || (len(pos) > 0 && pos[0] == "version") {
		for option := range opts {
			if option != "--version" && option != "--home" {
				return errors.New("version does not accept other options")
			}
		}
		if (opts["--version"] != "" && len(pos) != 0) || (opts["--version"] == "" && len(pos) != 1) {
			return errors.New("usage: lore version or lore --version")
		}
		_, err = fmt.Fprintln(stdout, "lore "+Version)
		return err
	}
	if opts["--help"] != "" || len(pos) == 0 {
		_, err = io.WriteString(stdout, help)
		return err
	}
	command := pos[0]
	pos = pos[1:]
	flags, ok := allowed[command]
	if !ok {
		return fmt.Errorf("unknown command: %s", command)
	}
	for flag := range opts {
		if flag != "--home" && !contains(flags, flag) {
			return fmt.Errorf("option %s is not supported for %s", flag, command)
		}
	}
	if contains([]string{"init", "context", "validate", "rebuild", "status", "process", "install-agent", "read-harness", "extract-ollama"}, command) && len(pos) > 0 {
		return fmt.Errorf("unexpected argument for %s: %s", command, pos[0])
	}
	if command == "daemon" && len(pos) > 0 && !(len(pos) == 1 && pos[0] == "run") {
		return errors.New("usage: lore daemon [--once]")
	}
	rawHome := opts["--home"]
	if rawHome == "" {
		rawHome = os.Getenv("LORE_HOME")
	}
	if rawHome == "" {
		rawHome = "~/lore"
	}
	home, err := expandHome(rawHome)
	if err != nil {
		return err
	}
	switch command {
	case "read-google", "read-github", "read-slack", "read-granola", "read-linear":
		var input lore.SourceInput
		if err := readJSON(stdin, &input); err != nil {
			return err
		}
		access, err := lore.ParseProviderAccess(json.RawMessage(opts["--options"]))
		if err != nil {
			return err
		}
		result, err := lore.ReadProvider(ctx, strings.TrimPrefix(command, "read-"), input, access)
		if err != nil {
			return err
		}
		return writeJSON(stdout, result)
	case "extract-codex":
		var input map[string]any
		if err := readJSON(stdin, &input); err != nil {
			return err
		}
		result, err := lore.ExtractWithCodex(ctx, input, lore.CodexOptions{Binary: os.Getenv("LORE_CODEX_BIN")})
		if err != nil {
			return err
		}
		return writeJSON(stdout, result)
	case "doctor":
		return doctor(ctx, home, stdout)
	case "install-agent":
		agent, e := required(opts, "--agent")
		if e != nil {
			return e
		}
		dest, e := required(opts, "--dest")
		if e != nil {
			return e
		}
		result, e := InstallAgent(agent, dest)
		if e != nil {
			return e
		}
		return writeJSON(stdout, result)
	case "service":
		if len(pos) != 1 || pos[0] != "print" {
			return errors.New("usage: lore service print [--format launchd|systemd]")
		}
		format := opts["--format"]
		if format == "" {
			format = "launchd"
			if runtime.GOOS == "linux" {
				format = "systemd"
			}
		}
		if format != "launchd" && format != "systemd" {
			return fmt.Errorf("unknown service format %q; usage: lore service print [--format launchd|systemd]", format)
		}
		exe, e := os.Executable()
		if e != nil {
			return e
		}
		if format == "systemd" {
			_, e = io.WriteString(stdout, lore.BuildSystemdUnit(home, exe))
		} else {
			_, e = io.WriteString(stdout, lore.BuildLaunchdPlist(home, exe))
		}
		return e
	case "read-harness":
		var input lore.SourceInput
		if e := readJSON(stdin, &input); e != nil {
			return e
		}
		result, e := lore.ReadHarnessSession(ctx, input.Resource, nil)
		if e != nil {
			return e
		}
		return writeJSON(stdout, result)
	case "extract-ollama":
		var input map[string]any
		if e := readJSON(stdin, &input); e != nil {
			return e
		}
		if input == nil {
			return errors.New("extractor input must be an object")
		}
		result, e := lore.ExtractWithOllama(ctx, input, lore.OllamaOptions{Model: os.Getenv("LORE_OLLAMA_MODEL"), URL: os.Getenv("LORE_OLLAMA_URL")})
		if e != nil {
			return e
		}
		return writeJSON(stdout, result)
	}
	if command == "rebuild" || command == "validate" || command == "init" || command == "context" || command == "history" {
		workspace, e := required(opts, "--workspace")
		if e != nil {
			return e
		}
		if !workspaceName.MatchString(workspace) || workspace == "operations" {
			return errors.New("invalid workspace")
		}
		if command == "validate" {
			report, e := lore.ValidateBundle(filepath.Join(home, workspace))
			if e != nil {
				return e
			}
			if e = writeJSON(stdout, report); e != nil {
				return e
			}
			if len(report.Errors) > 0 {
				return errors.New("bundle validation failed")
			}
			return nil
		}
		store := lore.NewKnowledgeStore(home)
		if command == "rebuild" {
			result, err := store.RebuildViews(ctx, workspace)
			if err != nil {
				return err
			}
			return writeJSON(stdout, result)
		}
		if command == "init" {
			if e := store.Init(workspace); e != nil {
				return e
			}
			return writeJSON(stdout, map[string]any{"workspace": workspace, "home": home, "initialized": true})
		}
		if command == "history" {
			if len(pos) != 1 {
				return errors.New("usage: lore history <id> --workspace <name>")
			}
			records, e := store.History(workspace, pos[0])
			if e != nil {
				return e
			}
			if records == nil {
				records = []lore.KnowledgeRecord{}
			}
			_, warnings, e := backlog(home)
			if e != nil {
				return e
			}
			for _, w := range warnings {
				fmt.Fprintf(stderr, "Warning: %s\n", w)
			}
			return writeJSON(stdout, records)
		}
		budget := 2000
		if raw, ok := opts["--budget"]; ok {
			budget, e = strconv.Atoi(raw)
			if e != nil || budget <= 0 {
				return errors.New("--budget must be a positive integer")
			}
		}
		asOf := opts["--as-of"]
		if asOf != "" && !dateValid(asOf) {
			return errors.New("--as-of must be an ISO date or timestamp")
		}
		result, e := store.Context(lore.ContextOptions{Workspace: workspace, Project: opts["--project"], Task: opts["--task"], Budget: budget, AsOf: asOf})
		if e != nil {
			return e
		}
		processing, warnings, e := backlog(home)
		if e != nil {
			return e
		}
		result.Warnings = append(result.Warnings, warnings...)
		if result.Warnings == nil {
			result.Warnings = []string{}
		}
		if result.Records == nil {
			result.Records = []lore.KnowledgeRecord{}
		}
		if opts["--json"] != "" {
			return writeJSON(stdout, struct {
				lore.ContextResult
				Processing map[string]int `json:"processing"`
			}{result, processing})
		}
		for _, w := range result.Warnings {
			fmt.Fprintf(stdout, "Warning: %s\n\n", w)
		}
		fmt.Fprintln(stdout, result.Markdown)
		if result.Omitted > 0 {
			fmt.Fprintf(stdout, "Omitted: %d records within the context budget.\n", result.Omitted)
		}
		return nil
	}
	var request *lore.CaptureRequest
	if command == "capture" || command == "record" {
		req := lore.CaptureRequest{}
		if opts["--stdin"] != "" {
			if len(pos) > 0 {
				return errors.New("use either a source argument or --stdin")
			}
			if e := readJSON(stdin, &req); e != nil {
				return e
			}
			if v := opts["--workspace"]; v != "" {
				req.Workspace = v
			}
			if v := opts["--project"]; v != "" {
				req.Project = v
			}
		} else {
			if command == "record" {
				return errors.New("record requires --stdin and records")
			}
			if len(pos) != 1 {
				return errors.New("capture requires <url-or-file> or --stdin")
			}
			workspace, e := required(opts, "--workspace")
			if e != nil {
				return e
			}
			resource := pos[0]
			kind := "file"
			if strings.HasPrefix(strings.ToLower(resource), "http://") || strings.HasPrefix(strings.ToLower(resource), "https://") {
				kind = "url"
			} else {
				resource, e = filepath.Abs(resource)
				if e != nil {
					return e
				}
			}
			req = lore.CaptureRequest{Workspace: workspace, Project: opts["--project"], Source: lore.SourceInput{Kind: kind, Resource: resource}}
		}
		if command == "record" && (req.Records == nil || len(*req.Records) == 0) {
			return errors.New("record requires nonempty records")
		}
		request = &req
	}
	if command == "retry" && len(pos) != 1 {
		return errors.New("retry requires one job id")
	}
	runtime, e := lore.NewRuntime(home)
	if e != nil {
		return e
	}
	defer runtime.Close()
	if request != nil {
		job, e := runtime.Enqueue(*request)
		if e != nil {
			return e
		}
		return writeJSON(stdout, job)
	}
	switch command {
	case "sync":
		statuses, err := runtime.Sync(ctx, opts["--connector"], opts["--baseline"] != "", true)
		if writeErr := writeJSON(stdout, statuses); writeErr != nil {
			return writeErr
		}
		return err
	case "status":
		status, e := runtime.Status()
		if e != nil {
			return e
		}
		if status.Jobs == nil {
			status.Jobs = []lore.JobCount{}
		}
		if status.Watches == nil {
			status.Watches = []lore.WatchStatus{}
		}
		return writeJSON(stdout, status)
	case "retry":
		job, e := runtime.Retry(pos[0])
		if e != nil {
			return e
		}
		return writeJSON(stdout, job)
	case "process":
		jobs, e := runtime.ProcessOnce(ctx)
		if e != nil {
			return e
		}
		if jobs == nil {
			jobs = []lore.CaptureJob{}
		}
		return writeJSON(stdout, jobs)
	case "daemon":
		if opts["--once"] != "" {
			if e := runtime.Poll(ctx); e != nil {
				return e
			}
			jobs, e := runtime.ProcessOnce(ctx)
			if e != nil {
				return e
			}
			if jobs == nil {
				jobs = []lore.CaptureJob{}
			}
			return writeJSON(stdout, jobs)
		}
		err = runtime.Run(ctx)
		if errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	}
	return fmt.Errorf("unknown command: %s", command)
}
func backlog(home string) (map[string]int, []string, error) {
	counts := map[string]int{"pending": 0, "processing": 0, "failed": 0}
	if _, e := os.Stat(filepath.Join(home, "runtime.sqlite")); os.IsNotExist(e) {
		return counts, nil, nil
	} else if e != nil {
		return nil, nil, e
	}
	runtime, e := lore.NewRuntime(home)
	if e != nil {
		return nil, nil, e
	}
	defer runtime.Close()
	status, e := runtime.Status()
	if e != nil {
		return nil, nil, e
	}
	for _, job := range status.Jobs {
		if job.State != "done" {
			counts[job.State] = job.Count
		}
	}
	warnings := lore.RuntimeWarnings(status)
	return counts, warnings, nil
}
