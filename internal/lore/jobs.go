package lore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// JobSummary intentionally omits capture bodies and extraction drafts.
type JobSummary struct {
	ID        string `json:"id"`
	State     string `json:"state"`
	Workspace string `json:"workspace"`
	Project   string `json:"project,omitempty"`
	Source    struct {
		Kind     string `json:"kind"`
		Resource string `json:"resource"`
		Title    string `json:"title,omitempty"`
	} `json:"source"`
	Attempts  int      `json:"attempts"`
	CreatedAt string   `json:"createdAt"`
	UpdatedAt string   `json:"updatedAt"`
	Error     string   `json:"error,omitempty"`
	RecordIDs []string `json:"recordIds"`
}
type JobQuery struct {
	State, After string
	Limit        int
}
type JobPage struct {
	Jobs []JobSummary `json:"jobs"`
	Next string       `json:"next,omitempty"`
}

const jobSummaryColumns = `id,state,COALESCE(json_extract(request,'$.workspace'),''),COALESCE(json_extract(request,'$.project'),''),COALESCE(json_extract(request,'$.source.kind'),''),COALESCE(json_extract(request,'$.source.resource'),''),COALESCE(json_extract(request,'$.source.title'),''),attempts,created_at,updated_at,COALESCE(error,''),COALESCE(record_ids,'[]')`

func scanJobSummary(row interface{ Scan(...any) error }) (JobSummary, error) {
	var job JobSummary
	var records string
	err := row.Scan(&job.ID, &job.State, &job.Workspace, &job.Project, &job.Source.Kind, &job.Source.Resource, &job.Source.Title, &job.Attempts, &job.CreatedAt, &job.UpdatedAt, &job.Error, &records)
	if err != nil {
		return job, err
	}
	err = json.Unmarshal([]byte(records), &job.RecordIDs)
	job.Error = jobSummaryError(job.Error)
	return job, err
}

// Stored operational errors may contain command stderr. Summaries expose only
// fixed recovery guidance, never an arbitrary reader/extractor diagnostic body.
func jobSummaryError(message string) string {
	if message == "" {
		return ""
	}
	if strings.HasPrefix(message, "extraction blocked:") {
		return "Extraction blocked: configure extractor argv in config.json or provide explicit records."
	}
	if strings.HasPrefix(message, "reader/extractor") {
		return "Reader/extractor failed; check its configuration, authentication and supported output before retrying."
	}
	return "Capture failed; check source availability, evidence validity and Lore configuration before retrying."
}
func (r *Runtime) InspectJob(ctx context.Context, id string) (JobSummary, error) {
	job, err := scanJobSummary(r.db.QueryRowContext(ctx, "SELECT "+jobSummaryColumns+" FROM capture_jobs WHERE id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return job, errors.New("unknown job id")
	}
	return job, err
}
func (r *Runtime) ListJobs(ctx context.Context, q JobQuery) (JobPage, error) {
	page := JobPage{Jobs: []JobSummary{}}
	if q.Limit == 0 {
		q.Limit = 50
	}
	if q.Limit < 1 || q.Limit > 500 {
		return page, errors.New("job limit must be between 1 and 500")
	}
	if q.State != "" && q.State != "pending" && q.State != "processing" && q.State != "done" && q.State != "failed" {
		return page, errors.New("invalid job state")
	}
	query := "SELECT " + jobSummaryColumns + " FROM capture_jobs WHERE 1=1"
	args := []any{}
	if q.State != "" {
		query += " AND state=?"
		args = append(args, q.State)
	}
	if q.After != "" {
		var cursor int64
		if err := r.db.QueryRowContext(ctx, "SELECT rowid FROM capture_jobs WHERE id=?", q.After).Scan(&cursor); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return page, errors.New("unknown job cursor")
			}
			return page, err
		}
		query += " AND rowid<?"
		args = append(args, cursor)
	}
	query += " ORDER BY rowid DESC LIMIT ?"
	args = append(args, q.Limit+1)
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		job, err := scanJobSummary(rows)
		if err != nil {
			return page, err
		}
		if len(page.Jobs) == q.Limit {
			page.Next = page.Jobs[len(page.Jobs)-1].ID
			break
		}
		page.Jobs = append(page.Jobs, job)
	}
	return page, rows.Err()
}
