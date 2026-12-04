// Package lore implements local source-backed knowledge and durable capture.
package lore

import (
	"encoding/json"
	"time"
)

type SourceInput struct {
	Kind       string   `json:"kind" yaml:"kind"`
	Resource   string   `json:"resource" yaml:"resource"`
	Title      string   `json:"title,omitempty" yaml:"title,omitempty"`
	Content    *string  `json:"content,omitempty" yaml:"content,omitempty"`
	Revision   string   `json:"revision,omitempty" yaml:"revision,omitempty"`
	OccurredAt string   `json:"occurredAt,omitempty" yaml:"occurredAt,omitempty"`
	Retention  string   `json:"retention,omitempty" yaml:"retention,omitempty"`
	Reader     []string `json:"reader,omitempty" yaml:"reader,omitempty"`
}
type Evidence struct {
	Quote   string `json:"quote" yaml:"quote"`
	Locator string `json:"locator,omitempty" yaml:"locator,omitempty"`
}
type RecordDraft struct {
	Corrects           []string   `json:"corrects,omitempty" yaml:"corrects,omitempty"`
	CorrectionReason   string     `json:"correctionReason,omitempty" yaml:"correctionReason,omitempty"`
	ID                 string     `json:"id,omitempty" yaml:"id,omitempty"`
	Kind               string     `json:"kind" yaml:"kind"`
	Title              string     `json:"title" yaml:"title"`
	Body               string     `json:"body" yaml:"body"`
	Evidence           []Evidence `json:"evidence" yaml:"evidence"`
	DecisionState      string     `json:"decisionState,omitempty" yaml:"decisionState,omitempty"`
	DecisionMaker      string     `json:"decisionMaker,omitempty" yaml:"decisionMaker,omitempty"`
	AcceptanceEvidence string     `json:"acceptanceEvidence,omitempty" yaml:"acceptanceEvidence,omitempty"`
	Scope              string     `json:"scope,omitempty" yaml:"scope,omitempty"`
	EffectiveAt        string     `json:"effectiveAt,omitempty" yaml:"effectiveAt,omitempty"`
	Supersedes         []string   `json:"supersedes,omitempty" yaml:"supersedes,omitempty"`
	Revokes            []string   `json:"revokes,omitempty" yaml:"revokes,omitempty"`
	Supports           []string   `json:"supports,omitempty" yaml:"supports,omitempty"`
	ConflictsWith      []string   `json:"conflictsWith,omitempty" yaml:"conflictsWith,omitempty"`
}
type CaptureRequest struct {
	Workspace string      `json:"workspace" yaml:"workspace"`
	Project   string      `json:"project,omitempty" yaml:"project,omitempty"`
	Source    SourceInput `json:"source" yaml:"source"`
	// A pointer distinguishes omitted automatic extraction from explicit source-only [].
	Records *[]RecordDraft `json:"records,omitempty" yaml:"records,omitempty"`
	Author  string         `json:"author,omitempty" yaml:"author,omitempty"`
}
type ResolvedSource struct {
	ID               string `json:"id" yaml:"id"`
	Kind             string `json:"kind" yaml:"kind"`
	Resource         string `json:"resource" yaml:"resource"`
	Title            string `json:"title" yaml:"title"`
	Revision         string `json:"revision" yaml:"revision"`
	Content          string `json:"content" yaml:"content"`
	ProviderRevision string `json:"providerRevision,omitempty" yaml:"providerRevision,omitempty"`
	ObservedAt       string `json:"observedAt" yaml:"observedAt"`
	OccurredAt       string `json:"occurredAt,omitempty" yaml:"occurredAt,omitempty"`
	Retention        string `json:"retention" yaml:"retention"`
}
type SourceReference struct {
	Author           string `json:"author,omitempty" yaml:"author,omitempty"`
	Freshness        string `json:"freshness,omitempty" yaml:"freshness,omitempty"`
	LatestRevision   string `json:"latestRevision,omitempty" yaml:"latestRevision,omitempty"`
	LatestObservedAt string `json:"latestObservedAt,omitempty" yaml:"latestObservedAt,omitempty"`
	ID               string `json:"id" yaml:"id"`
	Kind             string `json:"kind" yaml:"kind"`
	Resource         string `json:"resource" yaml:"resource"`
	Title            string `json:"title" yaml:"title"`
	Revision         string `json:"revision" yaml:"revision"`
	ProviderRevision string `json:"providerRevision,omitempty" yaml:"providerRevision,omitempty"`
	ObservedAt       string `json:"observedAt" yaml:"observedAt"`
	OccurredAt       string `json:"occurredAt,omitempty" yaml:"occurredAt,omitempty"`
	Retention        string `json:"retention" yaml:"retention"`
	Path             string `json:"path" yaml:"path"`
	Availability     string `json:"availability" yaml:"availability"`
}
type SourceContribution struct {
	Source   SourceReference `json:"source" yaml:"source"`
	Evidence []Evidence      `json:"evidence" yaml:"evidence"`
}
type KnowledgeRecord struct {
	CorrectedBy       string `json:"correctedBy,omitempty" yaml:"correctedBy,omitempty"`
	RecordDraft       `yaml:",inline"`
	Path              string               `json:"path" yaml:"path"`
	Workspace         string               `json:"workspace" yaml:"workspace"`
	Project           string               `json:"project,omitempty" yaml:"project,omitempty"`
	Source            SourceReference      `json:"source" yaml:"source"`
	GeneratedAt       string               `json:"generatedAt" yaml:"generatedAt"`
	SupersededBy      string               `json:"supersededBy,omitempty" yaml:"supersededBy,omitempty"`
	RevokedBy         string               `json:"revokedBy,omitempty" yaml:"revokedBy,omitempty"`
	AdditionalSources []SourceContribution `json:"additionalSources,omitempty" yaml:"additionalSources,omitempty"`
	Verification      string               `json:"verification" yaml:"verification"`
}
type ContextOptions struct {
	Workspace, Project, Task string
	Budget                   int
	IncludeHistory           bool
	AsOf                     string
}
type ContextResult struct {
	Workspace         string            `json:"workspace"`
	Records           []KnowledgeRecord `json:"records"`
	Markdown          string            `json:"markdown"`
	ApproximateTokens int               `json:"approximateTokens"`
	Omitted           int               `json:"omitted"`
	Warnings          []string          `json:"warnings"`
}
type WatchConfig struct {
	ID        string      `json:"id"`
	Workspace string      `json:"workspace"`
	Project   string      `json:"project,omitempty"`
	Source    SourceInput `json:"source"`
}
type LoreConfig struct {
	Extractor        []string          `json:"extractor,omitempty"`
	Watches          []WatchConfig     `json:"watches,omitempty"`
	PollIntervalMs   int               `json:"pollIntervalMs,omitempty"`
	CommandTimeoutMs int               `json:"commandTimeoutMs,omitempty"`
	MaxAttempts      int               `json:"maxAttempts,omitempty"`
	Connectors       []ConnectorConfig `json:"connectors,omitempty"`
}

// DiscoveredSource contains provider metadata only; readers resolve its body later.
type DiscoveredSource struct {
	Key      string      `json:"key"`
	Revision string      `json:"revision"`
	Source   SourceInput `json:"source"`
}

// ConnectorConfig scopes discovery to explicitly selected sources in one workspace.
type ConnectorConfig struct {
	ID            string          `json:"id"`
	Provider      string          `json:"provider"`
	Workspace     string          `json:"workspace"`
	Project       string          `json:"project,omitempty"`
	Reader        []string        `json:"reader,omitempty"`
	Discovery     []string        `json:"discovery,omitempty"`
	Options       json.RawMessage `json:"options,omitempty"`
	ReaderOptions json.RawMessage `json:"readerOptions,omitempty"`
	MaxCaptures   int             `json:"maxCaptures,omitempty"`
	Baseline      bool            `json:"baseline,omitempty"`
	IntervalMs    int             `json:"intervalMs,omitempty"`
}

func (c LoreConfig) CommandTimeout() time.Duration {
	if c.CommandTimeoutMs > 0 {
		return time.Duration(c.CommandTimeoutMs) * time.Millisecond
	}
	return 30 * time.Second
}
func (c LoreConfig) PollInterval() time.Duration {
	if c.PollIntervalMs > 0 {
		return time.Duration(c.PollIntervalMs) * time.Millisecond
	}
	return 5 * time.Second
}
func (c LoreConfig) Attempts() int {
	if c.MaxAttempts > 0 {
		return c.MaxAttempts
	}
	return 3
}

type CaptureJob struct {
	ID        string         `json:"id"`
	Request   CaptureRequest `json:"request"`
	State     string         `json:"state"`
	Attempts  int            `json:"attempts"`
	CreatedAt string         `json:"createdAt"`
	UpdatedAt string         `json:"updatedAt"`
	Error     string         `json:"error,omitempty"`
	RecordIDs []string       `json:"recordIds,omitempty"`
}
type JobCount struct {
	State string `json:"state"`
	Count int    `json:"count"`
}
type WatchStatus struct {
	ID           string `json:"id"`
	Revision     string `json:"revision,omitempty"`
	Error        string `json:"error,omitempty"`
	UpdatedAt    string `json:"updated_at"`
	Availability string `json:"availability"`
}
type RuntimeStatus struct {
	Home       string                `json:"home"`
	Jobs       []JobCount            `json:"jobs"`
	Watches    []WatchStatus         `json:"watches"`
	Connectors []ConnectorStatus     `json:"connectors,omitempty"`
	HookErrors []AgentHookDiagnostic `json:"hookErrors,omitempty"`
}
type BundleValidation struct {
	Version  string   `json:"version"`
	Concepts int      `json:"concepts"`
	Errors   []string `json:"errors"`
	Warnings []string `json:"warnings"`
}
