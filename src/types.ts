/** Public contracts shared by the local CLI, worker, and knowledge store. */
export type KnowledgeKind =
  "decision" | "fact" | "constraint" | "question" | "action" | "event";
export type DecisionState = "proposed" | "accepted" | "superseded" | "revoked";
export interface SourceInput {
  kind: "note" | "file" | "url" | "session";
  resource: string;
  title?: string;
  content?: string;
  revision?: string;
  occurredAt?: string;
  retention?: "reference" | "original";
  /** An explicitly configured argv reader: JSON {content,title?,revision?} on stdout. No shell. */
  reader?: string[];
}
export interface Evidence {
  quote: string;
  locator?: string;
}
export interface RecordDraft {
  id?: string;
  kind: KnowledgeKind;
  title: string;
  body: string;
  evidence: Evidence[];
  decisionState?: DecisionState;
  decisionMaker?: string;
  acceptanceEvidence?: string;
  scope?: string;
  effectiveAt?: string;
  supersedes?: string[];
  revokes?: string[];
  supports?: string[];
  conflictsWith?: string[];
}
export interface CaptureRequest {
  workspace: string;
  project?: string;
  source: SourceInput;
  records?: RecordDraft[];
  author?: string;
}
export interface ResolvedSource {
  id: string;
  kind: SourceInput["kind"];
  resource: string;
  title: string;
  revision: string;
  content: string;
  /** Provider-native version, when a reader supplies one; revision remains the content hash. */
  providerRevision?: string;
  observedAt: string;
  occurredAt?: string;
  retention: "reference" | "original";
}
export interface SourceReference extends Omit<ResolvedSource, "content"> {
  path: string;
  availability: "available" | "unavailable";
}
export interface KnowledgeRecord extends Omit<RecordDraft, "supersedes"> {
  id: string;
  path: string;
  workspace: string;
  project?: string;
  source: SourceReference;
  generatedAt: string;
  supersedes: string[];
  supersededBy?: string;
  revokedBy?: string;
  additionalSources?: { source: SourceReference; evidence: Evidence[] }[];
  verification: "unverified";
}
export interface ContextOptions {
  workspace: string;
  project?: string;
  task?: string;
  budget?: number;
  includeHistory?: boolean;
  asOf?: string;
}
export interface ContextResult {
  workspace: string;
  records: KnowledgeRecord[];
  markdown: string;
  approximateTokens: number;
  omitted: number;
  warnings: string[];
}
export interface WatchConfig {
  id: string;
  workspace: string;
  project?: string;
  source: SourceInput;
}
export interface LoreConfig {
  extractor?: string[];
  watches?: WatchConfig[];
  pollIntervalMs?: number;
  commandTimeoutMs?: number;
  maxAttempts?: number;
}
export interface CaptureJob {
  id: string;
  request: CaptureRequest;
  state: "pending" | "processing" | "done" | "failed";
  attempts: number;
  createdAt: string;
  updatedAt: string;
  error?: string;
  recordIds?: string[];
}
