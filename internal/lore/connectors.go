package lore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// ProviderAccess contains retrieval configuration, never credentials. Tokens stay in
// the named environment variable and OAuth stays with the configured provider CLI.
type ProviderAccess struct {
	Binary            string   `json:"binary,omitempty"`
	Command           []string `json:"command,omitempty"`
	TokenEnv          string   `json:"tokenEnv,omitempty"`
	CredentialFile    string   `json:"credentialFile,omitempty"`
	Workspace         string   `json:"workspace,omitempty"`
	OrganizationID    string   `json:"organizationID,omitempty"`
	UserID            string   `json:"userID,omitempty"`
	PageSize          int      `json:"pageSize,omitempty"`
	TimeoutMs         int      `json:"timeoutMs,omitempty"`
	MaxPages          int      `json:"maxPages,omitempty"`
	IncludeTranscript bool     `json:"includeTranscript,omitempty"`
	IncludeComments   bool     `json:"includeComments,omitempty"`
}

func decodeOptions(raw json.RawMessage, target any) error {
	if len(raw) == 0 {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(target); err != nil {
		return errors.New("invalid provider options")
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errors.New("provider options must be one object")
	}
	return nil
}

func ParseProviderAccess(raw json.RawMessage) (ProviderAccess, error) {
	var a ProviderAccess
	if err := decodeOptions(raw, &a); err != nil {
		return a, err
	}
	if a.TimeoutMs < 0 || a.TimeoutMs > 3600000 {
		return a, errors.New("invalid provider timeoutMs")
	}
	if a.Command != nil && !runtimeArgvValid(a.Command) {
		return a, errors.New("invalid provider command argv")
	}
	if a.TokenEnv != "" && os.Getenv(a.TokenEnv) == "" {
		return a, errors.New("explicit provider tokenEnv is unset")
	}
	if a.CredentialFile != "" && (!filepath.IsAbs(a.CredentialFile) || a.TokenEnv != "") {
		return a, errors.New("credentialFile must be absolute and cannot be combined with tokenEnv")
	}
	return a, nil
}
func (a ProviderAccess) timeout() time.Duration {
	if a.TimeoutMs > 0 {
		return time.Duration(a.TimeoutMs) * time.Millisecond
	}
	return 0
}

func ReadProvider(ctx context.Context, provider string, input SourceInput, a ProviderAccess) (ReaderOutput, error) {
	if a.TokenEnv != "" && os.Getenv(a.TokenEnv) == "" {
		return ReaderOutput{}, errors.New("explicit provider tokenEnv is unset")
	}
	switch provider {
	case "google":
		return GoogleReader(ctx, input, GoogleOptions{Binary: a.Binary, Timeout: a.timeout(), IncludeComments: a.IncludeComments})
	case "github":
		return ReadGitHub(ctx, input, GitHubOptions{Binary: a.Binary, Timeout: a.timeout()})
	case "linear":
		return ReadLinear(ctx, input, LinearOptions{Binary: a.Binary, Workspace: a.Workspace, OrganizationID: a.OrganizationID, UserID: a.UserID, Timeout: a.timeout(), MaxPages: a.MaxPages, PageSize: a.PageSize})
	case "slack":
		token := ""
		if a.TokenEnv != "" {
			token = os.Getenv(a.TokenEnv)
		}
		return ReadSlack(ctx, input, SlackOptions{Token: token, CredentialFile: a.CredentialFile, MaxPages: a.MaxPages})
	case "granola":
		return ReadGranola(ctx, input, GranolaOptions{Command: a.Command, Timeout: a.timeout(), MaxPages: a.MaxPages, IncludeTranscript: a.IncludeTranscript})
	default:
		return ReaderOutput{}, errors.New("unsupported provider reader")
	}
}

func connectorDiscoverer(c ConnectorConfig, timeout time.Duration) (DiscoverFunc, error) {
	a, err := ParseProviderAccess(c.ReaderOptions)
	if err != nil {
		return nil, err
	}
	if len(c.Discovery) > 0 {
		return func(ctx context.Context) ([]DiscoveredSource, error) {
			var out []DiscoveredSource
			input := map[string]any{"workspace": c.Workspace, "project": c.Project, "options": c.Options}
			if err := RunJSONCommand(ctx, c.Discovery, input, timeout, &out); err != nil {
				return nil, errors.New("configured discovery command failed")
			}
			return out, nil
		}, nil
	}
	switch c.Provider {
	case "google":
		var options GoogleDiscoveryConfig
		if err := decodeOptions(c.Options, &options); err != nil {
			return nil, err
		}
		return func(ctx context.Context) ([]DiscoveredSource, error) {
			return DiscoverGoogle(ctx, options, GoogleOptions{Binary: a.Binary, Timeout: a.timeout()})
		}, nil
	case "github":
		var options GitHubDiscoveryConfig
		if err := decodeOptions(c.Options, &options); err != nil {
			return nil, err
		}
		return func(ctx context.Context) ([]DiscoveredSource, error) {
			return DiscoverGitHub(ctx, options, GitHubOptions{Binary: a.Binary, Timeout: a.timeout()})
		}, nil
	case "linear":
		var options LinearDiscoveryConfig
		if err := decodeOptions(c.Options, &options); err != nil {
			return nil, err
		}
		return func(ctx context.Context) ([]DiscoveredSource, error) {
			return DiscoverLinear(ctx, options, LinearOptions{Binary: a.Binary, Workspace: a.Workspace, OrganizationID: a.OrganizationID, UserID: a.UserID, Timeout: a.timeout(), MaxPages: a.MaxPages, PageSize: a.PageSize})
		}, nil
	case "slack":
		var options SlackDiscoveryConfig
		if err := decodeOptions(c.Options, &options); err != nil {
			return nil, err
		}
		token := ""
		if a.TokenEnv != "" {
			token = os.Getenv(a.TokenEnv)
		}
		return func(ctx context.Context) ([]DiscoveredSource, error) {
			return DiscoverSlack(ctx, options, SlackOptions{Token: token, CredentialFile: a.CredentialFile, MaxPages: a.MaxPages})
		}, nil
	case "granola":
		var options GranolaDiscoveryConfig
		if err := decodeOptions(c.Options, &options); err != nil {
			return nil, err
		}
		return func(ctx context.Context) ([]DiscoveredSource, error) {
			return DiscoverGranola(ctx, options, GranolaOptions{Command: a.Command, Timeout: a.timeout(), MaxPages: a.MaxPages, IncludeTranscript: a.IncludeTranscript})
		}, nil
	default:
		return nil, errors.New("connector requires a discovery command")
	}
}

// Sync scans independent connectors independently, so one provider outage does not
// prevent another connector or the already-durable processing queue from working.
func (r *Runtime) Sync(ctx context.Context, onlyID string, baseline, force bool) ([]ConnectorStatus, error) {
	config, err := r.config()
	if err != nil {
		return nil, err
	}
	out := []ConnectorStatus{}
	var failures []error
	found := onlyID == ""
	for _, c := range config.Connectors {
		if onlyID != "" && c.ID != onlyID {
			continue
		}
		found = true
		var preflightErr error
		if c.IntervalMs == 0 {
			c.IntervalMs = 300000
		}
		if force {
			c.IntervalMs = 0
		}
		if baseline {
			c.Baseline = true
		}
		if len(c.Reader) == 0 {
			if c.Provider == "custom" || c.Provider == "agents" {
				preflightErr = fmt.Errorf("connector %s needs explicit reader argv", c.ID)
			} else {
				exe, err := os.Executable()
				if err != nil {
					return out, err
				}
				c.Reader = []string{exe, "read-" + c.Provider}
				if len(c.ReaderOptions) > 0 {
					var value any
					if json.Unmarshal(c.ReaderOptions, &value) != nil {
						return out, errors.New("invalid reader options")
					}
					normalized, _ := json.Marshal(value)
					c.Reader = append(c.Reader, "--options", string(normalized))
				}
			}
		}
		discover, err := connectorDiscoverer(c, config.CommandTimeout())
		if preflightErr != nil {
			err = preflightErr
		}
		if err != nil {
			failure := err
			discover = func(context.Context) ([]DiscoveredSource, error) { return nil, failure }
		}
		scanCtx, cancel := context.WithTimeout(ctx, config.CommandTimeout())
		status, err := r.SyncConnector(scanCtx, c, discover)
		cancel()
		out = append(out, status)
		if err != nil {
			failures = append(failures, err)
		}
	}
	if !found {
		return out, errors.New("unknown connector id")
	}
	return out, errors.Join(failures...)
}
