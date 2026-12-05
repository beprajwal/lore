package lore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

// ConnectorStatus reports completed discovery separately from queued publication.
type ConnectorStatus struct {
	ID          string `json:"id"`
	Provider    string `json:"provider"`
	Initialized bool   `json:"initialized"`
	Scanned     int    `json:"scanned"`
	Enqueued    int    `json:"enqueued"`
	Pending     int    `json:"pending"`
	LastScanAt  string `json:"lastScanAt,omitempty"`
	LastError   string `json:"lastError,omitempty"`
	RetryAt     string `json:"retryAt,omitempty"`
}
type connectorState struct {
	Binding string                      `json:"binding"`
	Seen    map[string]string           `json:"seen"`
	Pending map[string]DiscoveredSource `json:"pending"`
	ConnectorStatus
}
type DiscoverFunc func(context.Context) ([]DiscoveredSource, error)

func validateConnector(c ConnectorConfig) error {
	if !runtimeName.MatchString(c.ID) {
		return errors.New("invalid connector id")
	}
	if err := validateRuntimeRequest(CaptureRequest{Workspace: c.Workspace, Project: c.Project, Source: SourceInput{Kind: "url", Resource: "https://example.test"}}); err != nil {
		return err
	}
	switch c.Provider {
	case "google", "github", "slack", "granola", "linear", "agents", "custom":
	default:
		return errors.New("unsupported connector provider")
	}
	if c.MaxCaptures < 0 || c.MaxCaptures > 100 {
		return errors.New("connector maxCaptures must be between 1 and 100 when set")
	}
	if c.IntervalMs < 0 || c.IntervalMs > 86400000 {
		return errors.New("invalid connector intervalMs")
	}
	if c.Reader != nil && !runtimeArgvValid(c.Reader) {
		return errors.New("invalid connector reader argv")
	}
	if c.Discovery != nil && !runtimeArgvValid(c.Discovery) {
		return errors.New("invalid connector discovery argv")
	}
	if c.Provider == "custom" && len(c.Discovery) == 0 {
		return errors.New("custom connector requires discovery argv")
	}
	return nil
}

func connectorBinding(c ConnectorConfig) string {
	canonical := func(raw json.RawMessage) any {
		var value any
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &value)
		}
		return value
	}
	body, _ := json.Marshal(map[string]any{"provider": c.Provider, "workspace": c.Workspace, "project": c.Project, "options": canonical(c.Options), "readerOptions": canonical(c.ReaderOptions), "reader": c.Reader, "discovery": c.Discovery})
	return Hash(string(body))
}

func (r *Runtime) claimConnector(ctx context.Context, c ConnectorConfig) (connectorState, error) {
	state := connectorState{Binding: connectorBinding(c), Seen: map[string]string{}, Pending: map[string]DiscoveredSource{}, ConnectorStatus: ConnectorStatus{ID: c.ID, Provider: c.Provider}}
	err := r.immediate(ctx, func(conn *sql.Conn) error {
		var body, owner string
		var pid int
		var lease int64
		err := conn.QueryRowContext(ctx, "SELECT state,COALESCE(owner,''),COALESCE(owner_pid,0),COALESCE(lease_until,0) FROM connector_state WHERE id=?", c.ID).Scan(&body, &owner, &pid, &lease)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if owner != "" && runtimeAlive(pid) && lease > time.Now().UnixMilli() {
			return errors.New("connector scan already running")
		}
		if err == nil {
			if json.Unmarshal([]byte(body), &state) != nil || state.Binding != connectorBinding(c) || state.Seen == nil || state.Pending == nil {
				return errors.New("connector state is incompatible; use a new id when changing its scope")
			}
		}
		state.ConnectorStatus.Pending = len(state.Pending)
		serialized, err := runtimeJSON(state)
		if err != nil {
			return err
		}
		leaseUntil := time.Now().Add(time.Hour + time.Minute)
		if deadline, ok := ctx.Deadline(); ok {
			leaseUntil = deadline.Add(time.Minute)
		}
		_, err = conn.ExecContext(ctx, "INSERT INTO connector_state(id,state,owner,owner_pid,lease_until) VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET owner=excluded.owner,owner_pid=excluded.owner_pid,lease_until=excluded.lease_until", c.ID, serialized, r.owner, os.Getpid(), leaseUntil.UnixMilli())
		return err
	})
	return state, err
}
func (r *Runtime) saveConnector(ctx context.Context, state connectorState) error {
	body, err := runtimeJSON(state)
	if err != nil {
		return err
	}
	result, err := r.db.ExecContext(ctx, "UPDATE connector_state SET state=? WHERE id=? AND owner=?", body, state.ID, r.owner)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("connector scan lease was lost")
	}
	return nil
}

// SyncConnector persists metadata before enqueue and acknowledges only durable receipts.
// Replaying after a crash between enqueue and acknowledgement uses Runtime.Enqueue's deduplication.
func (r *Runtime) SyncConnector(ctx context.Context, c ConnectorConfig, discover DiscoverFunc) (status ConnectorStatus, retErr error) {
	// Tests and embedding callers can supply a discoverer directly without a command.
	validation := c
	if validation.Provider == "custom" && len(validation.Discovery) == 0 {
		validation.Discovery = []string{"embedded-discoverer"}
	}
	if err := validateConnector(validation); err != nil {
		return ConnectorStatus{}, err
	}
	state, err := r.claimConnector(ctx, c)
	if err != nil {
		return ConnectorStatus{}, err
	}
	defer func() {
		if retErr != nil {
			// Reload the last committed checkpoint. A canceled save must never
			// commit the caller's unpersisted, mutated snapshot in this defer.
			var body string
			var committed connectorState
			if err := r.db.QueryRow("SELECT state FROM connector_state WHERE id=? AND owner=?", c.ID, r.owner).Scan(&body); err == nil && json.Unmarshal([]byte(body), &committed) == nil && committed.LastError == "" {
				committed.LastError = "Connector scan failed; previous pending sources remain available"
				r.saveConnector(context.Background(), committed)
			}
		}
		r.db.Exec("UPDATE connector_state SET owner=NULL,owner_pid=NULL,lease_until=NULL WHERE id=? AND owner=?", c.ID, r.owner)
	}()
	if retry, err := time.Parse(time.RFC3339Nano, state.RetryAt); c.IntervalMs > 0 && err == nil && time.Now().Before(retry) {
		state.Enqueued = 0
		return state.ConnectorStatus, nil
	}
	if c.IntervalMs > 0 && state.LastScanAt != "" {
		last, _ := time.Parse(time.RFC3339Nano, state.LastScanAt)
		if time.Since(last) < time.Duration(c.IntervalMs)*time.Millisecond {
			state.Enqueued = 0
			return state.ConnectorStatus, nil
		}
	}
	state.Enqueued = 0
	items, err := discover(ctx)
	if ctx.Err() != nil {
		return state.ConnectorStatus, ctx.Err()
	}
	if err != nil {
		state.LastError = "Discovery failed; check provider access, rate limits, and search bounds"
		delay := time.Minute
		var limit *ProviderRateLimitError
		if errors.As(err, &limit) && limit.RetryAfter > delay {
			delay = limit.RetryAfter
		}
		state.RetryAt = time.Now().Add(delay).UTC().Format(time.RFC3339Nano)
		r.saveConnector(context.Background(), state)
		return state.ConnectorStatus, fmt.Errorf("connector %s: %s", c.ID, state.LastError)
	}
	if len(items) > 10000 {
		return state.ConnectorStatus, errors.New("discovery exceeded 10000 metadata items; narrow source scope")
	}
	snapshot := map[string]DiscoveredSource{}
	for _, item := range items {
		if strings.TrimSpace(item.Key) == "" || len(item.Key) > 2048 || item.Revision == "" || len(item.Revision) > 4096 || item.Source.Content != nil || item.Source.Kind == "note" {
			return state.ConnectorStatus, errors.New("discovery requires bounded source metadata without inline bodies")
		}
		if item.Source.Kind == "url" {
			if _, err := canonicalURL(item.Source.Resource); err != nil {
				return state.ConnectorStatus, errors.New("invalid discovered source URL")
			}
		}
		if c.Provider != "custom" && c.Provider != "agents" && item.Source.Kind != "url" {
			return state.ConnectorStatus, errors.New("hosted provider returned a non-URL source")
		}
		item.Source.Reader = append([]string(nil), c.Reader...)
		item.Source.Retention = "reference"
		item.Source.Revision = item.Revision
		if err := validateRuntimeRequest(CaptureRequest{Workspace: c.Workspace, Project: c.Project, Source: item.Source}); err != nil {
			return state.ConnectorStatus, errors.New("invalid discovered source metadata")
		}
		if existing, ok := snapshot[item.Key]; ok && existing.Revision != item.Revision {
			return state.ConnectorStatus, errors.New("discovery returned conflicting source revisions")
		}
		snapshot[item.Key] = item
	}
	if !state.Initialized && c.Baseline {
		for key, item := range snapshot {
			state.Seen[key] = item.Revision
		}
	} else {
		for key, item := range snapshot {
			if state.Seen[key] != item.Revision {
				state.Pending[key] = item
			} else {
				delete(state.Pending, key)
			}
		}
	}
	state.Initialized = true
	state.Scanned = len(snapshot)
	state.LastScanAt = runtimeNow()
	state.LastError = ""
	state.RetryAt = ""
	state.Pending = nonNilPending(state.Pending)
	state.ConnectorStatus.Pending = len(state.Pending)
	if err := r.saveConnector(ctx, state); err != nil {
		return state.ConnectorStatus, err
	}
	keys := make([]string, 0, len(state.Pending))
	for k := range state.Pending {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	limit := c.MaxCaptures
	if limit == 0 {
		limit = 5
	}
	for _, key := range keys {
		if state.Enqueued >= limit {
			break
		}
		item := state.Pending[key]
		job, err := r.Enqueue(CaptureRequest{Workspace: c.Workspace, Project: c.Project, Source: item.Source})
		if err != nil {
			state.LastError = "Source enqueue failed; pending metadata retained"
			r.saveConnector(context.Background(), state)
			return state.ConnectorStatus, errors.New(state.LastError)
		}
		if job.State == "failed" {
			state.LastError = "A discovered source has a failed capture; inspect status and retry its job"
			continue
		}
		state.Seen[key] = item.Revision
		delete(state.Pending, key)
		state.Enqueued++
		state.ConnectorStatus.Pending = len(state.Pending)
		if err := r.saveConnector(ctx, state); err != nil {
			return state.ConnectorStatus, err
		}
	}
	state.ConnectorStatus.Pending = len(state.Pending)
	if err := r.saveConnector(ctx, state); err != nil {
		return state.ConnectorStatus, err
	}
	return state.ConnectorStatus, nil
}

func nonNilPending(p map[string]DiscoveredSource) map[string]DiscoveredSource {
	if p == nil {
		return map[string]DiscoveredSource{}
	}
	return p
}

func (r *Runtime) ConnectorStatuses() ([]ConnectorStatus, error) {
	rows, err := r.db.Query("SELECT state FROM connector_state ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ConnectorStatus{}
	for rows.Next() {
		var body string
		var state connectorState
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(body), &state); err != nil {
			return nil, errors.New("invalid connector state")
		}
		state.ConnectorStatus.Pending = len(state.Pending)
		out = append(out, state.ConnectorStatus)
	}
	return out, rows.Err()
}
