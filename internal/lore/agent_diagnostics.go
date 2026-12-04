package lore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// AgentHookDiagnostic holds operational metadata only. Messages are selected
// from fixed labels; native payloads, paths, source text and raw errors are absent.
// A successful attempt clears the active error but retains failure metadata.
type AgentHookDiagnostic struct {
	Agent         string `json:"agent"`
	Event         string `json:"event"`
	Workspace     string `json:"workspace,omitempty"`
	Project       string `json:"project,omitempty"`
	LastAttemptAt string `json:"lastAttemptAt"`
	LastSuccessAt string `json:"lastSuccessAt,omitempty"`
	LastFailureAt string `json:"lastFailureAt,omitempty"`
	ErrorCode     string `json:"errorCode,omitempty"`
	LastError     string `json:"lastError,omitempty"`
	Failures      int    `json:"failures"`
}

func validAgentDiagnostic(options AgentHookOptions) bool {
	return (options.Agent == "codex" || options.Agent == "claude" || options.Agent == "antigravity") && (options.Event == "start" || options.Event == "stop")
}
func agentFailureLabel(options AgentHookOptions, err error) (string, string) {
	if errors.Is(err, context.DeadlineExceeded) {
		return "hook_timeout", "Hook timed out; check Lore storage and worker health, then run another agent turn."
	}
	if errors.Is(err, context.Canceled) {
		return "hook_cancelled", "Hook was interrupted; run another agent turn to retry capture or context retrieval."
	}
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "payload") {
		return "invalid_payload", "Native hook payload was invalid or oversized; check the installed agent hook format and update Lore."
	}
	if strings.Contains(message, "transcript") || strings.Contains(message, "native jsonl") || strings.Contains(message, "range") {
		return "transcript_unavailable", "Native transcript could not be captured; check its availability and supported format, then run another agent turn."
	}
	if strings.Contains(message, "workspace") || strings.Contains(message, "project") || strings.Contains(message, "root") {
		return "invalid_binding", "Hook binding is invalid; reinstall Lore hooks with the intended workspace, project and repository roots."
	}
	if options.Event == "start" {
		return "context_unavailable", "Context retrieval failed; check the Lore workspace and configuration with lore doctor."
	}
	return "capture_unavailable", "Capture could not be enqueued; check Lore configuration and storage with lore doctor, then run another agent turn."
}
func saveAgentHookDiagnostic(home string, options AgentHookOptions, failure error) error {
	if !validAgentDiagnostic(options) {
		return errors.New("invalid hook diagnostic identity")
	}
	workspace, project := options.Workspace, options.Project
	if !runtimeName.MatchString(workspace) {
		workspace = ""
	}
	if project != "" && !runtimeName.MatchString(project) {
		project = ""
	}
	r, err := NewRuntime(home)
	if err != nil {
		return err
	}
	defer r.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	code, label := "", ""
	if failure != nil {
		code, label = agentFailureLabel(options, failure)
	}
	now := runtimeNow()
	successAt, failureAt := "", ""
	failures := 0
	if failure != nil {
		failureAt = now
		failures = 1
	} else {
		successAt = now
	}
	return r.immediate(ctx, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `INSERT INTO agent_hook_diagnostics(agent,event,workspace,project,last_attempt_at,last_success_at,last_failure_at,error_code,last_error,failures) VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(agent,event,workspace,project) DO UPDATE SET last_attempt_at=excluded.last_attempt_at,last_success_at=CASE WHEN excluded.last_success_at='' THEN agent_hook_diagnostics.last_success_at ELSE excluded.last_success_at END,last_failure_at=CASE WHEN excluded.last_failure_at='' THEN agent_hook_diagnostics.last_failure_at ELSE excluded.last_failure_at END,error_code=excluded.error_code,last_error=excluded.last_error,failures=agent_hook_diagnostics.failures+excluded.failures`, options.Agent, options.Event, workspace, project, now, successAt, failureAt, code, label, failures)
		if err != nil {
			return err
		}
		// Bound diagnostic metadata across renamed/retired hook bindings. Each row
		// preserves the latest attempt and aggregate history for that binding/event.
		_, err = conn.ExecContext(ctx, "DELETE FROM agent_hook_diagnostics WHERE rowid IN (SELECT rowid FROM agent_hook_diagnostics ORDER BY last_attempt_at DESC,rowid DESC LIMIT -1 OFFSET 128)")
		return err
	})
}

// RecordAgentHookFailure records a pre-enqueue failure, including payload decode
// failures that occur before HookAgent can inspect a native event.
func RecordAgentHookFailure(home string, options AgentHookOptions, failure error) error {
	if failure == nil {
		return errors.New("hook failure is required")
	}
	if options.Agent == "" || !validAgentDiagnostic(options) {
		return errors.New("invalid hook diagnostic identity")
	}
	return saveAgentHookDiagnostic(home, options, failure)
}
func (r *Runtime) AgentHookDiagnostics(agent string) ([]AgentHookDiagnostic, error) {
	if agent != "" && agent != "codex" && agent != "claude" && agent != "antigravity" {
		return nil, errors.New("unknown native agent")
	}
	query := "SELECT agent,event,workspace,project,last_attempt_at,last_success_at,last_failure_at,error_code,last_error,failures FROM agent_hook_diagnostics"
	var args []any
	if agent != "" {
		query += " WHERE agent=?"
		args = append(args, agent)
	}
	query += " ORDER BY agent,event,workspace,project LIMIT 128"
	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AgentHookDiagnostic{}
	for rows.Next() {
		var d AgentHookDiagnostic
		if err = rows.Scan(&d.Agent, &d.Event, &d.Workspace, &d.Project, &d.LastAttemptAt, &d.LastSuccessAt, &d.LastFailureAt, &d.ErrorCode, &d.LastError, &d.Failures); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
func (r *Runtime) AgentHookErrors() ([]AgentHookDiagnostic, error) {
	rows, err := r.AgentHookDiagnostics("")
	if err != nil {
		return nil, err
	}
	out := []AgentHookDiagnostic{}
	for _, row := range rows {
		if row.LastError != "" {
			out = append(out, row)
		}
	}
	return out, nil
}

// RuntimeWarnings is shared by interactive context retrieval and native startup
// hooks. Counts never require loading queued source bodies. Hook context remains
// bounded; status/doctor retain the complete diagnostic metadata.
func RuntimeWarnings(status RuntimeStatus) []string {
	warnings := []string{}
	parts := []string{}
	counts := map[string]int{}
	for _, job := range status.Jobs {
		counts[job.State] = job.Count
	}
	for _, state := range []string{"pending", "processing", "failed"} {
		if counts[state] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[state], state))
		}
	}
	if len(parts) > 0 {
		warnings = append(warnings, "Processing backlog: "+strings.Join(parts, ", ")+". Context reflects last published knowledge; use status for details.")
	}
	for _, c := range status.Connectors {
		if c.LastError != "" {
			warnings = append(warnings, "Connector "+c.ID+": "+c.LastError+". Context reflects last published knowledge.")
		}
	}
	for _, d := range status.HookErrors {
		warnings = append(warnings, "Agent "+d.Agent+" "+d.Event+": "+d.LastError)
	}
	if len(warnings) > 20 {
		warnings = append(warnings[:20], "Additional runtime warnings omitted; inspect lore status and lore doctor for details.")
	}
	return warnings
}
