package cli

import (
	"context"
	"errors"
	"flag"
	"github.com/beprajwal/lore/internal/lore"
	"io"
)

func JobsCommand(ctx context.Context, home string, args []string, out, stderr io.Writer) error {
	flags := flag.NewFlagSet("jobs", flag.ContinueOnError)
	flags.SetOutput(stderr)
	state := flags.String("state", "", "pending, processing, done, or failed")
	after := flags.String("after", "", "next-page cursor")
	limit := flags.Int("limit", 50, "maximum jobs (1-500)")
	// Permit a job ID before flags as well as after them.
	id := ""
	if len(args) > 0 && len(args[0]) > 0 && args[0][0] != '-' {
		id = args[0]
		args = args[1:]
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		if id != "" || flags.NArg() != 1 {
			return errors.New("usage: lore jobs [id] [--state STATE --limit N --after ID]")
		}
		id = flags.Arg(0)
	}
	r, err := lore.NewRuntime(home)
	if err != nil {
		return err
	}
	defer r.Close()
	if id != "" {
		if *state != "" || *after != "" || *limit != 50 {
			return errors.New("job detail does not accept list filters")
		}
		job, err := r.InspectJob(ctx, id)
		if err != nil {
			return err
		}
		return writeJSON(out, job)
	}
	page, err := r.ListJobs(ctx, lore.JobQuery{State: *state, After: *after, Limit: *limit})
	if err != nil {
		return err
	}
	return writeJSON(out, page)
}
