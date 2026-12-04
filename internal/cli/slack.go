package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/beprajwal/lore/internal/lore"
)

const slackRedirect = "http://localhost:8765/slack/callback"

func SlackCommand(ctx context.Context, home string, args []string, out, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: lore slack login|status|channels|manifest")
	}
	command := args[0]
	flags := flag.NewFlagSet("slack "+command, flag.ContinueOnError)
	flags.SetOutput(stderr)
	file := flags.String("credential-file", filepath.Join(home, "providers", "slack", "credentials.json"), "private local credential file")
	client := flags.String("client-id", "", "Slack app client ID (login only)")
	workspace := flags.String("workspace-url", "", "https://your-workspace.slack.com")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected Slack command argument")
	}
	if !filepath.IsAbs(*file) {
		return errors.New("credential-file must be an absolute path")
	}
	if command != "login" && *client != "" {
		return errors.New("client-id is only valid for login")
	}
	if command == "manifest" {
		if len(args) != 1 {
			return errors.New("manifest accepts no options")
		}
		return writeJSON(out, map[string]any{
			"display_information": map[string]any{"name": "Lore", "description": "Personal source-backed knowledge and decision history", "background_color": "#363534"},
			"oauth_config":        map[string]any{"redirect_urls": []string{slackRedirect}, "pkce_enabled": true, "scopes": map[string]any{"user": []string{"channels:read", "channels:history", "groups:read", "groups:history"}}},
			"settings":            map[string]any{"org_deploy_enabled": false, "socket_mode_enabled": false, "token_rotation_enabled": false},
		})
	}
	switch command {
	case "login":
		if *client == "" {
			return errors.New("login requires --client-id from your Slack app's Basic Information page")
		}
		if *workspace == "" {
			return errors.New("login requires --workspace-url https://your-workspace.slack.com")
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		status, err := lore.SlackLogin(ctx, lore.SlackLoginOptions{ClientID: *client, WorkspaceURL: *workspace, CredentialFile: *file, RedirectURL: slackRedirect, OnAuthorize: func(url string) error {
			_, err := fmt.Fprintf(stderr, "Open this URL in your browser and review Lore's read-only Slack access:\n%s\nWaiting for Slack authorization (10 minute limit).\n", url)
			return err
		}})
		if err != nil {
			return err
		}
		return writeJSON(out, status)
	case "status":
		if *workspace != "" {
			return errors.New("status accepts only --credential-file")
		}
		status, err := lore.InspectSlackCredential(*file)
		if err != nil {
			return err
		}
		return writeJSON(out, status)
	case "channels":
		if *workspace == "" {
			status, err := lore.InspectSlackCredential(*file)
			if err != nil {
				return err
			}
			*workspace = status.WorkspaceURL
		}
		channels, err := lore.ListSlackChannels(ctx, *workspace, lore.SlackOptions{CredentialFile: *file})
		if err != nil {
			return err
		}
		return writeJSON(out, channels)
	default:
		return errors.New("usage: lore slack login|status|channels|manifest")
	}
}
