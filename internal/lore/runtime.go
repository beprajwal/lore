package lore

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

// Runtime operates only Lore's runtime.sqlite. Inference and source reads never
// run inside a SQLite transaction or while holding the knowledge publication lock.
type Runtime struct {
	Home           string
	db             *sql.DB
	owner          string
	mu             sync.Mutex
	active, closed bool
}
type runtimeRow struct {
	job         CaptureJob
	pid         int
	revisionKey string
	inferred    bool
}

const runtimeColumns = "id,request,state,attempts,created_at,updated_at,COALESCE(error,''),COALESCE(record_ids,''),COALESCE(owner_pid,0),COALESCE(revision_key,''),COALESCE(inferred,0)"

type runtimeScanner interface{ Scan(...any) error }

func scanRuntimeJob(scanner runtimeScanner) (runtimeRow, error) {
	var row runtimeRow
	var request, ids string
	var inferred int
	err := scanner.Scan(&row.job.ID, &request, &row.job.State, &row.job.Attempts, &row.job.CreatedAt, &row.job.UpdatedAt, &row.job.Error, &ids, &row.pid, &row.revisionKey, &inferred)
	if err != nil {
		return row, err
	}
	if err = json.Unmarshal([]byte(request), &row.job.Request); err != nil {
		return row, fmt.Errorf("job %s: invalid stored request: %w", row.job.ID, err)
	}
	if ids != "" {
		if err = json.Unmarshal([]byte(ids), &row.job.RecordIDs); err != nil {
			return row, fmt.Errorf("job %s: invalid record IDs: %w", row.job.ID, err)
		}
	}
	row.inferred = inferred != 0
	return row, nil
}
func runtimeID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}
func runtimeHash(value []byte) string { sum := sha256.Sum256(value); return hex.EncodeToString(sum[:]) }
func runtimeJSON(value any) (string, error) {
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	encoder.SetEscapeHTML(false)
	err := encoder.Encode(value)
	return strings.TrimSuffix(body.String(), "\n"), err
}
func runtimeNow() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }
func runtimeAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func NewRuntime(home string) (*Runtime, error) {
	absolute, err := filepath.Abs(home)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(absolute, 0700); err != nil {
		return nil, err
	}
	dsn := (&url.URL{Scheme: "file", Path: filepath.Join(absolute, "runtime.sqlite")}).String() + "?_pragma=busy_timeout%285000%29&_pragma=journal_mode%28WAL%29&_pragma=secure_delete%28ON%29"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	r := &Runtime{Home: absolute, db: db, owner: runtimeID()}
	if err = r.initialize(); err != nil {
		db.Close()
		return nil, err
	}
	return r, nil
}
func (r *Runtime) initialize() error {
	err := r.immediate(context.Background(), func(conn *sql.Conn) error {
		_, err := conn.ExecContext(context.Background(), `CREATE TABLE IF NOT EXISTS capture_jobs(id TEXT PRIMARY KEY,fingerprint TEXT UNIQUE NOT NULL,request TEXT NOT NULL,state TEXT NOT NULL,attempts INTEGER NOT NULL DEFAULT 0,created_at TEXT NOT NULL,updated_at TEXT NOT NULL,error TEXT,record_ids TEXT,next_at INTEGER NOT NULL DEFAULT 0,owner TEXT,owner_pid INTEGER,lease_until INTEGER,revision_key TEXT,inferred INTEGER NOT NULL DEFAULT 0,observation_key TEXT);
 CREATE TABLE IF NOT EXISTS watch_state(id TEXT PRIMARY KEY,revision TEXT,resource TEXT,error TEXT,updated_at TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS watch_files(watch_id TEXT NOT NULL,resource TEXT NOT NULL,revision TEXT NOT NULL,PRIMARY KEY(watch_id,resource));
 CREATE TABLE IF NOT EXISTS revision_work(fingerprint TEXT PRIMARY KEY,owner TEXT,owner_pid INTEGER,records TEXT);
 CREATE TABLE IF NOT EXISTS published_revisions(fingerprint TEXT PRIMARY KEY,record_ids TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS connector_state(id TEXT PRIMARY KEY,state TEXT NOT NULL,owner TEXT,owner_pid INTEGER,lease_until INTEGER);
 CREATE TABLE IF NOT EXISTS agent_hook_diagnostics(agent TEXT NOT NULL,event TEXT NOT NULL,workspace TEXT NOT NULL,project TEXT NOT NULL,last_attempt_at TEXT NOT NULL,last_success_at TEXT NOT NULL DEFAULT '',last_failure_at TEXT NOT NULL DEFAULT '',error_code TEXT NOT NULL DEFAULT '',last_error TEXT NOT NULL DEFAULT '',failures INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(agent,event,workspace,project));`)
		if err != nil {
			return err
		}

		return nil
	})
	if err != nil {
		return err
	}
	return os.Chmod(filepath.Join(r.Home, "runtime.sqlite"), 0600)
}

// immediate holds a dedicated connection only for a short synchronous claim.
func (r *Runtime) immediate(ctx context.Context, fn func(*sql.Conn) error) error {
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err = conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()
	if err = fn(conn); err != nil {
		return err
	}
	if _, err = conn.ExecContext(ctx, "COMMIT"); err != nil {
		return err
	}
	committed = true
	return nil
}

var runtimeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$`)

func validateRuntimeRequest(req CaptureRequest) error {
	if !runtimeName.MatchString(req.Workspace) || req.Workspace == "operations" {
		return errors.New("invalid capture workspace")
	}
	if req.Project != "" && !runtimeName.MatchString(req.Project) {
		return errors.New("invalid capture project")
	}
	source := req.Source
	switch source.Kind {
	case "note", "file", "url", "session":
	default:
		return errors.New("invalid capture source kind")
	}
	if strings.TrimSpace(source.Resource) == "" {
		return errors.New("source resource is required")
	}
	if source.Content != nil && len(*source.Content) > 2*1024*1024 {
		return errors.New("source exceeds size limit")
	}
	if source.Reader != nil && !runtimeArgvValid(source.Reader) {
		return errors.New("invalid source reader argv")
	}
	if source.Retention != "" && source.Retention != "reference" && source.Retention != "original" {
		return errors.New("invalid source retention")
	}
	if source.Kind != "note" && source.Retention == "original" {
		return errors.New("only notes retain originals")
	}
	if req.Records != nil {
		if len(*req.Records) > 1000 {
			return errors.New("too many records")
		}
		for _, record := range *req.Records {
			switch record.Kind {
			case "decision", "fact", "constraint", "question", "action", "event":
			default:
				return errors.New("invalid record kind")
			}
			if strings.TrimSpace(record.Title) == "" || strings.TrimSpace(record.Body) == "" || len(record.Evidence) == 0 || len(record.Evidence) > 16 {
				return errors.New("invalid structured record")
			}
			for _, e := range record.Evidence {
				if strings.TrimSpace(e.Quote) == "" || utf8.RuneCountInString(e.Quote) > 2048 {
					return errors.New("invalid structured evidence")
				}
			}
		}
	}
	return nil
}
func runtimeArgvValid(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	for _, arg := range argv {
		if arg == "" {
			return false
		}
	}
	return true
}
func (r *Runtime) config() (LoreConfig, error) {
	var config LoreConfig
	data, err := os.ReadFile(filepath.Join(r.Home, "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return config, nil
	}
	if err != nil {
		return config, err
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(data, &fields); err != nil || fields == nil {
		return config, fmt.Errorf("invalid config.json: expected object")
	}
	if err = json.Unmarshal(data, &config); err != nil {
		return config, fmt.Errorf("invalid config.json: %w", err)
	}
	if _, ok := fields["extractor"]; ok && !runtimeArgvValid(config.Extractor) {
		return config, errors.New("invalid config extractor argv")
	}
	for _, field := range []struct {
		name            string
		value, min, max int
	}{{"pollIntervalMs", config.PollIntervalMs, 100, 86400000}, {"commandTimeoutMs", config.CommandTimeoutMs, 1, 3600000}, {"maxAttempts", config.MaxAttempts, 1, 20}} {
		if _, ok := fields[field.name]; ok && (field.value < field.min || field.value > field.max) {
			return config, fmt.Errorf("invalid config %s", field.name)
		}
	}
	if raw, ok := fields["watches"]; ok && string(raw) == "null" {
		return config, errors.New("invalid config watches")
	}
	ids := map[string]bool{}
	for _, watch := range config.Watches {
		if strings.TrimSpace(watch.ID) == "" || ids[watch.ID] {
			return config, errors.New("invalid config watch ID")
		}
		ids[watch.ID] = true
		validated := watch.Source
		if validated.Kind == "directory" {
			if validated.Content != nil {
				return config, errors.New("invalid config watch: directory source cannot have content")
			}
			validated.Kind = "file"
		}
		if err = validateRuntimeRequest(CaptureRequest{Workspace: watch.Workspace, Project: watch.Project, Source: validated}); err != nil {
			return config, fmt.Errorf("invalid config watch: %w", err)
		}
	}
	if raw, ok := fields["connectors"]; ok && string(raw) == "null" {
		return config, errors.New("invalid config connectors")
	}
	connectorIDs := map[string]bool{}
	for _, connector := range config.Connectors {
		if connectorIDs[connector.ID] {
			return config, errors.New("duplicate connector id")
		}
		connectorIDs[connector.ID] = true
		if err := validateConnector(connector); err != nil {
			return config, fmt.Errorf("invalid connector: %w", err)
		}
	}
	return config, nil
}
func (r *Runtime) Enqueue(req CaptureRequest) (CaptureJob, error) {
	if req.Records != nil && *req.Records == nil {
		empty := []RecordDraft{}
		req.Records = &empty
	}
	var result CaptureJob
	if err := validateRuntimeRequest(req); err != nil {
		return result, err
	}
	request, err := runtimeJSON(req)
	if err != nil {
		return result, err
	}
	if err = json.Unmarshal([]byte(request), &req); err != nil {
		return result, err
	}
	observation := req
	if req.Source.Content == nil && len(req.Source.Reader) == 0 && (req.Source.Kind == "file" || req.Source.Kind == "session") {
		if data, readErr := os.ReadFile(req.Source.Resource); readErr == nil {
			observation.Source.Revision = runtimeHash(data)
		}
	}
	fingerprintJSON, err := runtimeJSON(observation)
	if err != nil {
		return result, err
	}
	key := runtimeHash([]byte(fingerprintJSON))
	mutable := req.Source.Kind != "note" && (req.Source.Kind == "url" || len(req.Source.Reader) > 0) && req.Source.Content == nil && req.Source.Revision == ""
	err = r.immediate(context.Background(), func(conn *sql.Conn) error {
		previous, scanErr := scanRuntimeJob(conn.QueryRowContext(context.Background(), "SELECT "+runtimeColumns+" FROM capture_jobs WHERE observation_key=? OR fingerprint=? ORDER BY rowid DESC LIMIT 1", key, key))
		if scanErr != nil && !errors.Is(scanErr, sql.ErrNoRows) {
			return scanErr
		}
		if scanErr == nil {
			max := 3
			if mutable && previous.job.State == "failed" {
				config, configErr := r.config()
				if configErr != nil {
					return configErr
				}
				max = config.Attempts()
			}
			if !mutable || previous.job.State == "pending" || previous.job.State == "processing" || (previous.job.State == "failed" && previous.job.Attempts < max) {
				result = previous.job
				return nil
			}
		}
		fingerprint := key
		if scanErr == nil {
			fingerprint += ":" + runtimeID()
		}
		id := "job_" + runtimeID()
		now := runtimeNow()
		inferred := 0
		if req.Records == nil {
			inferred = 1
		}
		if _, err := conn.ExecContext(context.Background(), "INSERT INTO capture_jobs(id,fingerprint,observation_key,request,state,created_at,updated_at,inferred) VALUES(?,?,?,?,?,?,?,?)", id, fingerprint, key, request, "pending", now, now, inferred); err != nil {
			return err
		}
		row, err := scanRuntimeJob(conn.QueryRowContext(context.Background(), "SELECT "+runtimeColumns+" FROM capture_jobs WHERE id=?", id))
		result = row.job
		return err
	})
	return result, err
}
func (r *Runtime) Jobs() ([]CaptureJob, error) {
	rows, err := r.db.Query("SELECT " + runtimeColumns + " FROM capture_jobs ORDER BY created_at,rowid")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []CaptureJob{}
	for rows.Next() {
		row, err := scanRuntimeJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, row.job)
	}
	return jobs, rows.Err()
}
func (r *Runtime) Status() (RuntimeStatus, error) {
	result := RuntimeStatus{Home: r.Home, Jobs: []JobCount{}, Watches: []WatchStatus{}}
	if _, err := r.config(); err != nil {
		return result, err
	}
	rows, err := r.db.Query("SELECT state,COUNT(*) FROM capture_jobs GROUP BY state ORDER BY state")
	if err != nil {
		return result, err
	}
	for rows.Next() {
		var count JobCount
		if err = rows.Scan(&count.State, &count.Count); err != nil {
			rows.Close()
			return result, err
		}
		result.Jobs = append(result.Jobs, count)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return result, err
	}
	rows, err = r.db.Query("SELECT id,COALESCE(revision,''),COALESCE(error,''),updated_at,CASE WHEN error IS NULL THEN 'available' ELSE 'unavailable' END FROM watch_state ORDER BY id")
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var watch WatchStatus
		if err = rows.Scan(&watch.ID, &watch.Revision, &watch.Error, &watch.UpdatedAt, &watch.Availability); err != nil {
			return result, err
		}
		result.Watches = append(result.Watches, watch)
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	rows.Close()
	result.Connectors, err = r.ConnectorStatuses()
	if err == nil {
		result.HookErrors, err = r.AgentHookErrors()
	}
	return result, err
}
func (r *Runtime) Retry(id string) (CaptureJob, error) {
	var result CaptureJob
	err := r.immediate(context.Background(), func(conn *sql.Conn) error {
		row, err := scanRuntimeJob(conn.QueryRowContext(context.Background(), "SELECT "+runtimeColumns+" FROM capture_jobs WHERE id=?", id))
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("unknown job: %s", id)
		}
		if err != nil {
			return err
		}
		if row.job.State == "processing" {
			return errors.New("cannot retry a processing job")
		}
		if row.job.State == "done" {
			result = row.job
			return nil
		}
		if _, err = conn.ExecContext(context.Background(), "UPDATE capture_jobs SET state='pending',attempts=0,error=NULL,next_at=0,updated_at=? WHERE id=?", runtimeNow(), id); err != nil {
			return err
		}
		row, err = scanRuntimeJob(conn.QueryRowContext(context.Background(), "SELECT "+runtimeColumns+" FROM capture_jobs WHERE id=?", id))
		result = row.job
		return err
	})
	return result, err
}
func (r *Runtime) claim(ctx context.Context, max int) (*runtimeRow, error) {
	var result *runtimeRow
	err := r.immediate(ctx, func(conn *sql.Conn) error {
		rows, err := conn.QueryContext(ctx, "SELECT id,COALESCE(owner_pid,0) FROM capture_jobs WHERE state='processing'")
		if err != nil {
			return err
		}
		type owner struct {
			id  string
			pid int
		}
		owners := []owner{}
		for rows.Next() {
			var owner owner
			if err = rows.Scan(&owner.id, &owner.pid); err != nil {
				rows.Close()
				return err
			}
			owners = append(owners, owner)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, owner := range owners {
			if !runtimeAlive(owner.pid) {
				if _, err = conn.ExecContext(ctx, "UPDATE capture_jobs SET state=CASE WHEN attempts>=? THEN 'failed' ELSE 'pending' END,owner=NULL,owner_pid=NULL,lease_until=NULL,error='Recovered interrupted worker',next_at=0 WHERE id=?", max, owner.id); err != nil {
					return err
				}
			}
		}
		row, err := scanRuntimeJob(conn.QueryRowContext(ctx, "SELECT "+runtimeColumns+" FROM capture_jobs WHERE (state='pending' AND attempts<?) OR (state='failed' AND attempts<? AND next_at<=?) ORDER BY created_at,rowid LIMIT 1", max, max, time.Now().UnixMilli()))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err = conn.ExecContext(ctx, "UPDATE capture_jobs SET state='processing',attempts=attempts+1,owner=?,owner_pid=?,lease_until=?,updated_at=? WHERE id=?", r.owner, os.Getpid(), time.Now().Add(time.Minute).UnixMilli(), runtimeNow(), row.job.ID); err != nil {
			return err
		}
		row, err = scanRuntimeJob(conn.QueryRowContext(ctx, "SELECT "+runtimeColumns+" FROM capture_jobs WHERE id=?", row.job.ID))
		if err == nil {
			result = &row
		}
		return err
	})
	return result, err
}
func (r *Runtime) claimRevision(ctx context.Context, key string) error {
	for {
		claimed := false
		err := r.immediate(ctx, func(conn *sql.Conn) error {
			var owner sql.NullString
			var pid sql.NullInt64
			err := conn.QueryRowContext(ctx, "SELECT owner,owner_pid FROM revision_work WHERE fingerprint=?", key).Scan(&owner, &pid)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if owner.Valid && owner.String != "" && owner.String != r.owner && runtimeAlive(int(pid.Int64)) {
				return nil
			}
			_, err = conn.ExecContext(ctx, "INSERT INTO revision_work(fingerprint,owner,owner_pid) VALUES(?,?,?) ON CONFLICT(fingerprint) DO UPDATE SET owner=excluded.owner,owner_pid=excluded.owner_pid", key, r.owner, os.Getpid())
			claimed = err == nil
			return err
		})
		if err != nil {
			return err
		}
		if claimed {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}
func (r *Runtime) releaseRevision(key string) error {
	_, err := r.db.Exec("UPDATE revision_work SET owner=NULL,owner_pid=NULL WHERE fingerprint=? AND owner=?", key, r.owner)
	return err
}
func (r *Runtime) updateRequest(id string, request CaptureRequest) error {
	body, err := runtimeJSON(request)
	if err != nil {
		return err
	}
	_, err = r.db.Exec("UPDATE capture_jobs SET request=? WHERE id=? AND owner=?", body, id, r.owner)
	return err
}
func runtimeRevisionKey(req CaptureRequest, source ResolvedSource, inferred bool) (string, error) {
	records := req.Records
	if inferred {
		records = nil
	}
	// Keep the serialized field order stable for revision identity.
	input := struct {
		Workspace string         `json:"workspace"`
		Project   string         `json:"project,omitempty"`
		Source    string         `json:"source"`
		Revision  string         `json:"revision"`
		Records   *[]RecordDraft `json:"records,omitempty"`
	}{req.Workspace, req.Project, source.ID, source.Revision, records}
	body, err := runtimeJSON(input)
	if err != nil {
		return "", err
	}
	return runtimeHash([]byte(body)), nil
}
func (r *Runtime) processJob(ctx context.Context, row runtimeRow, config LoreConfig) (err error) {
	request := row.job.Request
	source, err := ResolveSource(ctx, request.Source, config)
	if err != nil {
		// A failed external read is the latest availability observation even
		// when it came from a queued capture rather than an explicit watch.
		// Cancellation and invalid inline content do not establish an outage.
		if ctx.Err() == nil && request.Source.Kind != "note" && (request.Source.Content == nil || len(request.Source.Reader) > 0) {
			resource := request.Source.Resource
			if request.Source.Kind == "url" {
				normalized, e := canonicalURL(resource)
				if e != nil {
					return err
				}
				resource = normalized
			}
			if (request.Source.Kind == "file" || request.Source.Kind == "session") && len(request.Source.Reader) == 0 {
				if absolute, e := filepath.Abs(resource); e == nil {
					resource = absolute
					if canonical, e := filepath.EvalSymlinks(absolute); e == nil {
						resource = canonical
					}
				}
			}
			availabilityErr := NewKnowledgeStore(r.Home).SetSourceAvailabilityContext(ctx, request.Workspace, resource, "unavailable")
			return errors.Join(err, availabilityErr)
		}
		return err
	}
	key, err := runtimeRevisionKey(request, source, row.inferred)
	if err != nil {
		return err
	}
	if row.inferred && row.revisionKey != "" && row.revisionKey != key {
		request.Records = nil
		if err = r.updateRequest(row.job.ID, request); err != nil {
			return err
		}
	}
	if _, err = r.db.Exec("UPDATE capture_jobs SET revision_key=? WHERE id=? AND owner=?", key, row.job.ID, r.owner); err != nil {
		return err
	}
	if err = r.claimRevision(ctx, key); err != nil {
		return err
	}
	defer func() {
		var semantic *ValidationError
		if err != nil && row.inferred && errors.As(err, &semantic) {
			request.Records = nil
			resetErr := r.updateRequest(row.job.ID, request)
			_, clearErr := r.db.Exec("UPDATE revision_work SET records=NULL WHERE fingerprint=? AND owner=?", key, r.owner)
			if resetErr != nil || clearErr != nil {
				err = errors.Join(err, resetErr, clearErr)
			}
		}
		err = errors.Join(err, r.releaseRevision(key))
	}()
	var prior string
	err = r.db.QueryRow("SELECT record_ids FROM published_revisions WHERE fingerprint=?", key).Scan(&prior)
	ids := []string{}
	if err == nil {
		if err = json.Unmarshal([]byte(prior), &ids); err != nil {
			return err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	} else {
		store := NewKnowledgeStore(r.Home)
		if err = store.InitContext(ctx, request.Workspace); err != nil {
			return err
		}
		existing, err := store.ListContext(ctx, request.Workspace)
		if err != nil {
			return err
		}
		relevant := SelectReconciliationCandidates(existing, request.Project, source, 100)
		var checkpoint sql.NullString
		if err = r.db.QueryRow("SELECT records FROM revision_work WHERE fingerprint=?", key).Scan(&checkpoint); err != nil {
			return err
		}
		var records []RecordDraft
		if checkpoint.Valid {
			if err = json.Unmarshal([]byte(checkpoint.String), &records); err != nil {
				return err
			}
		} else {
			records, err = ExtractRecords(ctx, request, source, config, relevant)
			if err != nil {
				return err
			}
		}
		if records == nil {
			records = []RecordDraft{}
		}
		body, err := runtimeJSON(records)
		if err != nil {
			return err
		}
		if _, err = r.db.Exec("UPDATE revision_work SET records=? WHERE fingerprint=? AND owner=?", body, key, r.owner); err != nil {
			return err
		}
		request.Records = &records
		if err = r.updateRequest(row.job.ID, request); err != nil {
			return err
		}
		published, err := store.PublishContext(ctx, request, source)
		if err != nil {
			return err
		}
		for _, record := range published {
			ids = append(ids, record.ID)
		}
		body, err = runtimeJSON(ids)
		if err != nil {
			return err
		}
		if _, err = r.db.Exec("INSERT OR IGNORE INTO published_revisions(fingerprint,record_ids) VALUES(?,?)", key, body); err != nil {
			return err
		}
	}
	if err = NewKnowledgeStore(r.Home).SetSourceAvailabilityContext(ctx, request.Workspace, source.Resource, "available"); err != nil {
		return err
	}
	if source.Retention != "original" {
		request.Source.Content = nil
	}
	body, err := runtimeJSON(request)
	if err != nil {
		return err
	}
	recordIDs, err := runtimeJSON(ids)
	if err != nil {
		return err
	}
	_, err = r.db.Exec("UPDATE capture_jobs SET state='done',request=?,record_ids=?,error=NULL,owner=NULL,owner_pid=NULL,lease_until=NULL,updated_at=? WHERE id=? AND owner=?", body, recordIDs, runtimeNow(), row.job.ID, r.owner)
	return err
}
func (r *Runtime) ProcessOnce(ctx context.Context) ([]CaptureJob, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, errors.New("runtime is closed")
	}
	if r.active {
		r.mu.Unlock()
		return nil, errors.New("worker is already processing")
	}
	r.active = true
	r.mu.Unlock()
	defer func() { r.mu.Lock(); r.active = false; r.mu.Unlock() }()
	completed := []CaptureJob{}
	config, err := r.config()
	if err != nil {
		return completed, err
	}
	for {
		if err = ctx.Err(); err != nil {
			return completed, err
		}
		row, err := r.claim(ctx, config.Attempts())
		if err != nil {
			return completed, err
		}
		if row == nil {
			return completed, nil
		}
		heartbeatDone := make(chan struct{})
		heartbeatExited := make(chan struct{})
		go func(id string) {
			defer close(heartbeatExited)
			ticker := time.NewTicker(10 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-heartbeatDone:
					return
				case <-ticker.C:
					r.db.Exec("UPDATE capture_jobs SET lease_until=? WHERE id=? AND owner=?", time.Now().Add(time.Minute).UnixMilli(), id, r.owner)
				}
			}
		}(row.job.ID)
		jobErr := r.processJob(ctx, *row, config)
		close(heartbeatDone)
		<-heartbeatExited
		if jobErr != nil {
			backoff := time.Second * time.Duration(1<<min(row.job.Attempts-1, 6))
			if backoff > time.Minute {
				backoff = time.Minute
			}
			if _, err = r.db.Exec("UPDATE capture_jobs SET state='failed',error=?,next_at=?,owner=NULL,owner_pid=NULL,lease_until=NULL,updated_at=? WHERE id=? AND owner=?", jobErr.Error(), time.Now().Add(backoff).UnixMilli(), runtimeNow(), row.job.ID, r.owner); err != nil {
				return completed, errors.Join(jobErr, err)
			}
		}
		stored, err := scanRuntimeJob(r.db.QueryRow("SELECT "+runtimeColumns+" FROM capture_jobs WHERE id=?", row.job.ID))
		if err != nil {
			return completed, err
		}
		completed = append(completed, stored.job)
		// Best-effort checkpoint removes prior transient full-body pages after scrub.
		r.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	}
}
func (r *Runtime) Poll(ctx context.Context) error {
	config, err := r.config()
	if err != nil {
		return err
	}
	// Discovery failures are visible in connector status but do not prevent
	// already-queued captures or independent watches from being processed.
	_, _ = r.Sync(ctx, "", false, false)
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, watch := range config.Watches {
		if err = ctx.Err(); err != nil {
			return err
		}
		if watch.Source.Kind == "directory" {
			if err = r.pollDirectory(ctx, config, watch); err != nil {
				return err
			}
			continue
		}
		source, sourceErr := ResolveSource(ctx, watch.Source, config)
		if sourceErr == nil {
			var previous string
			err = r.db.QueryRowContext(ctx, "SELECT COALESCE(revision,'') FROM watch_state WHERE id=?", watch.ID).Scan(&previous)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if previous != source.Revision {
				input := watch.Source
				input.Revision = source.Revision
				if _, err = r.Enqueue(CaptureRequest{Workspace: watch.Workspace, Project: watch.Project, Source: input}); err != nil {
					return err
				}
			}
			if err = NewKnowledgeStore(r.Home).SetSourceAvailabilityContext(ctx, watch.Workspace, source.Resource, "available"); err != nil {
				return err
			}
			if _, err = r.db.ExecContext(ctx, "INSERT INTO watch_state(id,revision,resource,error,updated_at) VALUES(?,?,?,NULL,?) ON CONFLICT(id) DO UPDATE SET revision=excluded.revision,resource=excluded.resource,error=NULL,updated_at=excluded.updated_at", watch.ID, source.Revision, source.Resource, runtimeNow()); err != nil {
				return err
			}
		} else {
			if err = r.recordWatchFailure(ctx, watch, sourceErr); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Runtime) recordWatchFailure(ctx context.Context, watch WatchConfig, sourceErr error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var previous sql.NullString
	err := r.db.QueryRowContext(ctx, "SELECT resource FROM watch_state WHERE id=?", watch.ID).Scan(&previous)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	resource := watch.Source.Resource
	if previous.Valid {
		resource = previous.String
	}
	if err = NewKnowledgeStore(r.Home).SetSourceAvailabilityContext(ctx, watch.Workspace, resource, "unavailable"); err != nil {
		return err
	}
	_, err = r.db.ExecContext(ctx, "INSERT INTO watch_state(id,error,updated_at) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET error=excluded.error,updated_at=excluded.updated_at", watch.ID, sourceErr.Error(), runtimeNow())
	return err
}

// maxDirectoryQueuePerPass bounds how many new file revisions one directory
// watch queues per Poll; the rest are picked up on later passes.
const maxDirectoryQueuePerPass = 100

// pollDirectory treats every regular, non-hidden file directly inside the
// watched directory as a file source, queueing each content revision once.
func (r *Runtime) pollDirectory(ctx context.Context, config LoreConfig, watch WatchConfig) error {
	dir, err := filepath.Abs(watch.Source.Resource)
	var entries []os.DirEntry
	if err == nil {
		var info os.FileInfo
		if info, err = os.Stat(dir); err == nil && !info.IsDir() {
			err = errors.New("source must be a directory")
		}
	}
	if err == nil {
		entries, err = os.ReadDir(dir)
	}
	if err != nil {
		return r.recordWatchFailure(ctx, watch, err)
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return r.recordWatchFailure(ctx, watch, err)
	}
	var failures []string
	var prevErr sql.NullString
	if err = r.db.QueryRowContext(ctx, "SELECT error FROM watch_state WHERE id=?", watch.ID).Scan(&prevErr); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	hadError := prevErr.Valid
	queued := 0
	for _, entry := range entries {
		if err = ctx.Err(); err != nil {
			return err
		}
		if strings.HasPrefix(entry.Name(), ".") || !entry.Type().IsRegular() {
			continue
		}
		input := watch.Source
		input.Kind = "file"
		input.Title = "" // each file gets its own default title
		input.Resource = filepath.Join(dir, entry.Name())
		// The entry may have been swapped since ReadDir; only regular files are followed.
		if info, lerr := os.Lstat(input.Resource); lerr != nil || !info.Mode().IsRegular() {
			continue
		}
		source, resolveErr := ResolveSource(ctx, input, config)
		if resolveErr == nil && filepath.Dir(source.Resource) != realDir {
			resolveErr = errors.New("source resolves outside the watched directory")
		}
		if resolveErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// Unreadable, oversized or rejected file: report it, keep going, retry next pass.
			failures = append(failures, fmt.Sprintf("%s: %v", entry.Name(), resolveErr))
			if err = NewKnowledgeStore(r.Home).SetSourceAvailabilityContext(ctx, watch.Workspace, input.Resource, "unavailable"); err != nil {
				return err
			}
			continue
		}
		var previous string
		err = r.db.QueryRowContext(ctx, "SELECT revision FROM watch_files WHERE watch_id=? AND resource=?", watch.ID, source.Resource).Scan(&previous)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && previous == source.Revision {
			if hadError {
				if err = NewKnowledgeStore(r.Home).SetSourceAvailabilityContext(ctx, watch.Workspace, source.Resource, "available"); err != nil {
					return err
				}
			}
			continue
		}
		if queued >= maxDirectoryQueuePerPass {
			break
		}
		input.Revision = source.Revision
		if _, err = r.Enqueue(CaptureRequest{Workspace: watch.Workspace, Project: watch.Project, Source: input}); err != nil {
			return err
		}
		queued++
		if err = NewKnowledgeStore(r.Home).SetSourceAvailabilityContext(ctx, watch.Workspace, source.Resource, "available"); err != nil {
			return err
		}
		if _, err = r.db.ExecContext(ctx, "INSERT INTO watch_files(watch_id,resource,revision) VALUES(?,?,?) ON CONFLICT(watch_id,resource) DO UPDATE SET revision=excluded.revision", watch.ID, source.Resource, source.Revision); err != nil {
			return err
		}
	}
	var failure any // NULL clears a previous error once every file resolves
	if len(failures) > 0 {
		if len(failures) > 5 {
			failures = append(failures[:5], fmt.Sprintf("and %d more", len(failures)-5))
		}
		failure = strings.Join(failures, "; ")
	}
	_, err = r.db.ExecContext(ctx, "INSERT INTO watch_state(id,revision,resource,error,updated_at) VALUES(?,NULL,?,?,?) ON CONFLICT(id) DO UPDATE SET resource=excluded.resource,error=excluded.error,updated_at=excluded.updated_at", watch.ID, dir, failure, runtimeNow())
	return err
}
func (r *Runtime) Run(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := r.Poll(ctx); err != nil {
			return err
		}
		if _, err := r.ProcessOnce(ctx); err != nil {
			return err
		}
		config, err := r.config()
		if err != nil {
			return err
		}
		timer := time.NewTimer(config.PollInterval())
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
func (r *Runtime) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	if r.active {
		return errors.New("wait for processing to finish before closing runtime")
	}
	r.closed = true
	return r.db.Close()
}
