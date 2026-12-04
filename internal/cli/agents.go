package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/beprajwal/lore/internal/lore"
)

type agentRoots []string

func (r *agentRoots) String() string     { return fmt.Sprint([]string(*r)) }
func (r *agentRoots) Set(v string) error { *r = append(*r, v); return nil }

// AgentCommand handles arguments after `agent`. home is already resolved by Run.
func AgentCommand(ctx context.Context, home string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: lore agent hook|read|install|status --agent codex|claude|antigravity --root <repository> --workspace <name>")
	}
	command := args[0]
	flags := flag.NewFlagSet("agent "+command, flag.ContinueOnError)
	flags.SetOutput(stderr)
	agent := flags.String("agent", "", "native agent")
	workspace := flags.String("workspace", "", "Lore workspace")
	project := flags.String("project", "", "Lore project")
	event := flags.String("event", "", "start or stop")
	cwd := flags.String("cwd", "", "bound native session cwd")
	fromOffset := flags.Int64("from-offset", 0, "first native JSONL byte (inclusive)")
	expectedInode := flags.Uint64("expected-inode", 0, "captured native file inode")
	rawHash := flags.String("raw-hash", "", "SHA256 of captured raw range")
	toOffset := flags.Int64("to-offset", 0, "last completed native JSONL byte (exclusive)")
	config := flags.String("config", "", "explicit native hooks/settings JSON path")
	exe := flags.String("executable", "", "Lore binary path")
	var roots agentRoots
	flags.Var(&roots, "root", "allowed repository root (repeatable)")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected agent arguments")
	}
	switch command {
	case "read":
		var source lore.SourceInput
		decoder := json.NewDecoder(io.LimitReader(stdin, 1<<20+1))
		if err := decoder.Decode(&source); err != nil {
			return errors.New("reader requires SourceInput JSON on stdin")
		}
		result, err := lore.ReadAgentSession(ctx, source.Resource, lore.AgentReadOptions{Agent: *agent, AllowedRoots: roots, CWD: *cwd, FromOffset: *fromOffset, ToOffset: *toOffset, ExpectedInode: *expectedInode, RawHash: *rawHash})
		if err != nil {
			return err
		}
		return json.NewEncoder(stdout).Encode(result)
	case "hook":
		if os.Getenv("LORE_EXTRACTOR") == "1" {
			return json.NewEncoder(stdout).Encode(lore.AgentHookOutput(*agent, *event, lore.AgentHookResult{Skipped: true}))
		}
		options := lore.AgentHookOptions{Agent: *agent, Event: *event, Workspace: *workspace, Project: *project, Executable: *exe, AllowedRoots: roots}
		data, err := io.ReadAll(io.LimitReader(stdin, 1<<20+1))
		var payload map[string]any
		if err == nil {
			payload, err = lore.DecodeAgentHookPayload(data)
		}
		var result lore.AgentHookResult
		if err == nil {
			options.Payload = payload
			result, err = lore.HookAgent(ctx, home, options)
		} else {
			_ = lore.RecordAgentHookFailure(home, options, errors.New("invalid native hook payload"))
		}
		// Hooks are advisory: malformed/unsupported transcripts never block a user's
		// agent. Report a bounded generic diagnostic, never source or native payload.
		if err != nil {
			fmt.Fprintln(stderr, "lore: agent hook could not retrieve/enqueue context; inspect Lore status")
		}
		return json.NewEncoder(stdout).Encode(lore.AgentHookOutput(*agent, *event, result))
	case "install":
		if *exe == "" {
			var err error
			*exe, err = os.Executable()
			if err != nil {
				return err
			}
		}
		result, err := InstallAgentHooks(AgentHookInstallOptions{Agent: *agent, ConfigPath: *config, Executable: *exe, Home: home, Workspace: *workspace, Project: *project, Roots: roots})
		if err != nil {
			return err
		}
		return json.NewEncoder(stdout).Encode(result)
	case "status":
		result, configErr := AgentHookStatus(*agent, *config)
		if *agent != "codex" && *agent != "claude" && *agent != "antigravity" {
			return errors.New("unknown native agent")
		}
		diagnostics, err := agentDiagnostics(home, *agent)
		if err != nil {
			return err
		}
		configurationError := ""
		if configErr != nil {
			configurationError = "Native hook settings could not be inspected; check their JSON format, permissions and configured path."
		}
		return json.NewEncoder(stdout).Encode(struct {
			AgentHookInstallResult
			Diagnostics        []lore.AgentHookDiagnostic `json:"diagnostics"`
			ConfigurationError string                     `json:"configurationError,omitempty"`
		}{result, diagnostics, configurationError})
	default:
		return errors.New("unknown agent command")
	}
}

func agentDiagnostics(home, agent string) ([]lore.AgentHookDiagnostic, error) {
	if _, err := os.Stat(filepath.Join(home, "runtime.sqlite")); os.IsNotExist(err) {
		return []lore.AgentHookDiagnostic{}, nil
	}
	runtime, err := lore.NewRuntime(home)
	if err != nil {
		return nil, err
	}
	defer runtime.Close()
	return runtime.AgentHookDiagnostics(agent)
}
