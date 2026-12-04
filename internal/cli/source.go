package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/beprajwal/lore/internal/lore"
)

func SourceCommand(ctx context.Context, home string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("source", flag.ContinueOnError)
	flags.SetOutput(stderr)
	workspace := flags.String("workspace", "", "Lore workspace (required)")
	fetch := flags.Bool("fetch", false, "explicitly retrieve full source content")
	asJSON := flags.Bool("json", false, "JSON output")
	// Accept options on either side of the single selector, matching the rest of
	// Lore's CLI without treating arbitrary selector text as a filesystem path.
	var options, selectors []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--workspace" {
			if i+1 >= len(args) {
				return errors.New("--workspace requires a value")
			}
			options = append(options, arg, args[i+1])
			i++
			continue
		}
		if strings.HasPrefix(arg, "--") {
			options = append(options, arg)
		} else {
			selectors = append(selectors, arg)
		}
	}
	if err := flags.Parse(options); err != nil {
		return err
	}
	if *workspace == "" || len(selectors) != 1 {
		return errors.New("usage: lore source --workspace <name> [--fetch] [--json] <record-id|source-id|resource>")
	}
	result, err := lore.InspectSource(ctx, home, *workspace, selectors[0], *fetch)
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(stdout).Encode(result)
	}
	fmt.Fprintf(stdout, "# Sources for %s\n", result.Selector)
	for _, entry := range result.Sources {
		fmt.Fprintf(stdout, "\n- %s [%s]\n  Resource: %s\n  Retained revision: %s\n  Retained document: %s\n", entry.Source.Title, entry.Source.ID, entry.Source.Resource, entry.Source.Revision, entry.Source.Path)
		for _, quote := range entry.Excerpts {
			fmt.Fprintf(stdout, "\n> %s\n", strings.ReplaceAll(quote, "\n", "\n> "))
		}
	}
	for _, warning := range result.Warnings {
		fmt.Fprintf(stdout, "\nNote: %s\n", warning)
	}
	if result.Content != nil {
		fmt.Fprintf(stdout, "\nFetched revision: %s\nMatches retained revision: %t\n\n## Fetched content\n\n%s\n", result.FetchedRevision, *result.MatchesRetainedRevision, *result.Content)
	} else {
		fmt.Fprintln(stdout, "\nRetained references and excerpts only. Use --fetch to retrieve full content.")
	}
	return nil
}
