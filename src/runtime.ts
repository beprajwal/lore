import { Database } from "bun:sqlite";
import { mkdirSync, readFileSync, existsSync } from "node:fs";
import { join, resolve } from "node:path";
import { randomUUID } from "node:crypto";
import type { CaptureJob, CaptureRequest, LoreConfig } from "./types";
import { hash, resolveSource } from "./sources";
import { extractRecords } from "./extractor";
import { KnowledgeStore, KnowledgeValidationError } from "./knowledge";
type Row = {
  id: string;
  request: string;
  state: CaptureJob["state"];
  attempts: number;
  created_at: string;
  updated_at: string;
  error: string | null;
  record_ids: string | null;
  owner_pid: number | null;
  lease_until: number | null;
  revision_key: string | null;
  inferred: number;
};
const argvValid = (v: unknown) =>
  Array.isArray(v) &&
  v.length > 0 &&
  v.every((x) => typeof x === "string" && x.length > 0);
function validateRequest(request: CaptureRequest): void {
  if (
    !request ||
    typeof request !== "object" ||
    typeof request.workspace !== "string" ||
    !/^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$/.test(request.workspace) ||
    request.workspace === "operations"
  )
    throw new Error("Invalid capture workspace");
  if (
    request.project !== undefined &&
    (typeof request.project !== "string" ||
      !/^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$/.test(request.project))
  )
    throw new Error("Invalid capture project");
  const source = request.source;
  if (
    !source ||
    typeof source !== "object" ||
    !["note", "file", "url", "session"].includes(source.kind) ||
    typeof source.resource !== "string" ||
    !source.resource.trim()
  )
    throw new Error("Invalid capture source");
  for (const key of ["title", "content", "revision", "occurredAt"] as const)
    if (source[key] !== undefined && typeof source[key] !== "string")
      throw new Error(`Invalid source ${key}`);
  if (
    source.content !== undefined &&
    Buffer.byteLength(source.content) > 2 * 1024 * 1024
  )
    throw new Error("Source exceeds size limit");
  if (source.reader !== undefined && !argvValid(source.reader))
    throw new Error("Invalid source reader argv");
  if (
    source.retention !== undefined &&
    !["reference", "original"].includes(source.retention)
  )
    throw new Error("Invalid source retention");
  if (source.kind !== "note" && source.retention === "original")
    throw new Error("Only notes retain originals");
  if (request.author !== undefined && typeof request.author !== "string")
    throw new Error("Invalid author");
  if (request.records !== undefined) {
    if (!Array.isArray(request.records) || request.records.length > 1000)
      throw new Error("Invalid records");
    for (const record of request.records) {
      if (
        !record ||
        typeof record !== "object" ||
        ![
          "decision",
          "fact",
          "constraint",
          "question",
          "action",
          "event",
        ].includes(record.kind) ||
        typeof record.title !== "string" ||
        !record.title.trim() ||
        typeof record.body !== "string" ||
        !record.body.trim() ||
        !Array.isArray(record.evidence) ||
        !record.evidence.length ||
        record.evidence.length > 16 ||
        record.evidence.some(
          (e) =>
            !e ||
            typeof e.quote !== "string" ||
            !e.quote.trim() ||
            e.quote.length > 2048,
        )
      )
        throw new Error("Invalid structured record");
      for (const field of [
        "id",
        "decisionState",
        "decisionMaker",
        "acceptanceEvidence",
        "scope",
        "effectiveAt",
      ] as const)
        if (record[field] !== undefined && typeof record[field] !== "string")
          throw new Error(`Invalid record ${field}`);
      for (const field of [
        "supersedes",
        "conflictsWith",
        "revokes",
        "supports",
      ] as const)
        if (
          record[field] !== undefined &&
          (!Array.isArray(record[field]) ||
            record[field].some((id) => typeof id !== "string"))
        )
          throw new Error(`Invalid record ${field}`);
    }
  }
}
const alive = (pid: number) => {
  try {
    process.kill(pid, 0);
    return true;
  } catch (error: any) {
    return error.code === "EPERM";
  }
};
export class Runtime {
  private db: Database;
  private owner = randomUUID();
  private closed = false;
  private active = false;
  private signal?: AbortSignal;
  readonly home: string;
  constructor(home: string) {
    this.home = resolve(home);
    mkdirSync(this.home, { recursive: true, mode: 0o700 });
    this.db = new Database(join(this.home, "runtime.sqlite"));
    this.db
      .exec(`PRAGMA journal_mode=WAL; PRAGMA secure_delete=ON; PRAGMA busy_timeout=5000;
 CREATE TABLE IF NOT EXISTS capture_jobs(id TEXT PRIMARY KEY, fingerprint TEXT UNIQUE NOT NULL, request TEXT NOT NULL,state TEXT NOT NULL,attempts INTEGER NOT NULL DEFAULT 0,created_at TEXT NOT NULL,updated_at TEXT NOT NULL,error TEXT,record_ids TEXT,next_at INTEGER NOT NULL DEFAULT 0,owner TEXT,owner_pid INTEGER,lease_until INTEGER,revision_key TEXT,inferred INTEGER NOT NULL DEFAULT 0,observation_key TEXT);
 CREATE TABLE IF NOT EXISTS watch_state(id TEXT PRIMARY KEY,revision TEXT,resource TEXT,error TEXT,updated_at TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS revision_work(fingerprint TEXT PRIMARY KEY,owner TEXT,owner_pid INTEGER,records TEXT);
 CREATE TABLE IF NOT EXISTS published_revisions(fingerprint TEXT PRIMARY KEY,record_ids TEXT NOT NULL);`);
    for (const [name, definition] of [
      ["inferred", "INTEGER NOT NULL DEFAULT 0"],
      ["observation_key", "TEXT"],
    ] as const) {
      if (
        !(
          this.db.query("PRAGMA table_info(capture_jobs)").all() as {
            name: string;
          }[]
        ).some((column) => column.name === name)
      )
        this.db.exec(
          `ALTER TABLE capture_jobs ADD COLUMN ${name} ${definition}`,
        );
    }
    if (
      !(
        this.db.query("PRAGMA table_info(capture_jobs)").all() as {
          name: string;
        }[]
      ).some((c) => c.name === "revision_key")
    )
      this.db.exec("ALTER TABLE capture_jobs ADD COLUMN revision_key TEXT");
    if (
      !(
        this.db.query("PRAGMA table_info(watch_state)").all() as {
          name: string;
        }[]
      ).some((c) => c.name === "resource")
    )
      this.db.exec("ALTER TABLE watch_state ADD COLUMN resource TEXT");
  }
  private config(): LoreConfig {
    const p = join(this.home, "config.json");
    if (!existsSync(p)) return {};
    const config = JSON.parse(readFileSync(p, "utf8"));
    if (!config || typeof config !== "object" || Array.isArray(config))
      throw new Error("Invalid config.json");
    if (config.extractor !== undefined && !argvValid(config.extractor))
      throw new Error("Invalid config extractor argv");
    for (const [key, min, max] of [
      ["pollIntervalMs", 100, 86400000],
      ["commandTimeoutMs", 1, 3600000],
      ["maxAttempts", 1, 20],
    ] as const) {
      const value = config[key];
      if (
        value !== undefined &&
        (!Number.isInteger(value) || value < min || value > max)
      )
        throw new Error(`Invalid config ${key}`);
    }
    if (config.watches !== undefined) {
      if (!Array.isArray(config.watches))
        throw new Error("Invalid config watches");
      const ids = new Set<string>();
      for (const watch of config.watches) {
        if (
          !watch ||
          typeof watch.id !== "string" ||
          !watch.id.trim() ||
          ids.has(watch.id)
        )
          throw new Error("Invalid config watch id");
        ids.add(watch.id);
        try {
          validateRequest(watch);
        } catch (error) {
          throw new Error(`Invalid config watch: ${String(error)}`);
        }
      }
    }
    return config;
  }
  private job(row: Row): CaptureJob {
    return {
      id: row.id,
      request: JSON.parse(row.request),
      state: row.state,
      attempts: row.attempts,
      createdAt: row.created_at,
      updatedAt: row.updated_at,
      ...(row.error ? { error: row.error } : {}),
      ...(row.record_ids ? { recordIds: JSON.parse(row.record_ids) } : {}),
    };
  }
  enqueue(request: CaptureRequest): CaptureJob {
    validateRequest(request);
    const copy = JSON.parse(JSON.stringify(request)) as CaptureRequest;
    let revision = copy.source.revision;
    if (
      !copy.source.content &&
      (copy.source.kind === "file" ||
        (copy.source.kind === "session" && !copy.source.reader))
    ) {
      try {
        revision = hash(readFileSync(resolve(copy.source.resource), "utf8"));
      } catch {}
    }
    const observationKey = hash(
      JSON.stringify({ ...copy, source: { ...copy.source, revision } }),
    );
    const now = new Date().toISOString();
    const mutableExternal =
      copy.source.kind !== "note" &&
      (copy.source.kind === "url" || !!copy.source.reader) &&
      copy.source.content === undefined &&
      copy.source.revision === undefined;
    return this.db
      .transaction(() => {
        const previous = this.db
          .query(
            "SELECT * FROM capture_jobs WHERE observation_key=? OR fingerprint=? ORDER BY rowid DESC LIMIT 1",
          )
          .get(observationKey, observationKey) as Row | null;
        if (
          previous &&
          (!mutableExternal ||
            previous.state === "pending" ||
            previous.state === "processing" ||
            (previous.state === "failed" &&
              previous.attempts < (this.config().maxAttempts ?? 3)))
        )
          return this.job(previous);
        const fingerprint = previous
          ? `${observationKey}:${randomUUID()}`
          : observationKey;
        const id = `job_${randomUUID()}`;
        this.db
          .query(
            "INSERT INTO capture_jobs(id,fingerprint,observation_key,request,state,created_at,updated_at,inferred) VALUES(?,?,?,?,?,?,?,?)",
          )
          .run(
            id,
            fingerprint,
            observationKey,
            JSON.stringify(copy),
            "pending",
            now,
            now,
            copy.records === undefined ? 1 : 0,
          );
        return this.job(
          this.db.query("SELECT * FROM capture_jobs WHERE id=?").get(id) as Row,
        );
      })
      .immediate();
  }

  jobs(): CaptureJob[] {
    return (
      this.db
        .query("SELECT * FROM capture_jobs ORDER BY created_at,id")
        .all() as Row[]
    ).map((r) => this.job(r));
  }
  status(): object {
    this.config();
    return {
      home: this.home,
      jobs: this.db
        .query(
          "SELECT state,COUNT(*) AS count FROM capture_jobs GROUP BY state",
        )
        .all(),
      watches: this.db
        .query(
          "SELECT id,revision,error,updated_at,CASE WHEN error IS NULL THEN 'available' ELSE 'unavailable' END AS availability FROM watch_state ORDER BY id",
        )
        .all(),
    };
  }
  retry(id: string): CaptureJob {
    const row = this.db
      .query("SELECT * FROM capture_jobs WHERE id=?")
      .get(id) as Row | null;
    if (!row) throw new Error(`Unknown job: ${id}`);
    if (row.state === "processing")
      throw new Error("Cannot retry a processing job");
    if (row.state === "done") return this.job(row);
    this.db
      .query(
        "UPDATE capture_jobs SET state='pending',attempts=0,error=NULL,next_at=0,updated_at=? WHERE id=?",
      )
      .run(new Date().toISOString(), id);
    return this.job(
      this.db.query("SELECT * FROM capture_jobs WHERE id=?").get(id) as Row,
    );
  }
  private claim(maxAttempts: number): Row | null {
    return this.db
      .transaction(() => {
        const processing = this.db
          .query("SELECT * FROM capture_jobs WHERE state='processing'")
          .all() as Row[];
        for (const row of processing)
          if (!row.owner_pid || !alive(row.owner_pid))
            this.db
              .query(
                "UPDATE capture_jobs SET state=CASE WHEN attempts>=? THEN 'failed' ELSE 'pending' END,owner=NULL,owner_pid=NULL,lease_until=NULL,error='Recovered interrupted worker',next_at=0 WHERE id=?",
              )
              .run(maxAttempts, row.id);
        const row = this.db
          .query(
            "SELECT * FROM capture_jobs WHERE (state='pending' AND attempts<?) OR (state='failed' AND attempts<? AND next_at<=?) ORDER BY created_at,id LIMIT 1",
          )
          .get(maxAttempts, maxAttempts, Date.now()) as Row | null;
        if (!row) return null;
        this.db
          .query(
            "UPDATE capture_jobs SET state='processing',attempts=attempts+1,owner=?,owner_pid=?,lease_until=?,updated_at=? WHERE id=?",
          )
          .run(
            this.owner,
            process.pid,
            Date.now() + 60000,
            new Date().toISOString(),
            row.id,
          );
        return this.db
          .query("SELECT * FROM capture_jobs WHERE id=?")
          .get(row.id) as Row;
      })
      .immediate();
  }
  /** Short SQLite claims serialize inference per source revision without holding a transaction across await. */
  private async claimRevision(key: string): Promise<void> {
    while (true) {
      const claimed = this.db
        .transaction(() => {
          const row = this.db
            .query(
              "SELECT owner,owner_pid FROM revision_work WHERE fingerprint=?",
            )
            .get(key) as {
            owner: string | null;
            owner_pid: number | null;
          } | null;
          if (
            row?.owner &&
            row.owner !== this.owner &&
            row.owner_pid &&
            alive(row.owner_pid)
          )
            return false;
          this.db
            .query(
              "INSERT INTO revision_work(fingerprint,owner,owner_pid) VALUES(?,?,?) ON CONFLICT(fingerprint) DO UPDATE SET owner=excluded.owner,owner_pid=excluded.owner_pid",
            )
            .run(key, this.owner, process.pid);
          return true;
        })
        .immediate();
      if (claimed) return;
      if (this.signal?.aborted)
        throw new Error(
          "Worker interrupted while waiting for revision publication",
        );
      await Bun.sleep(10);
    }
  }
  private releaseRevision(key: string): void {
    this.db
      .query(
        "UPDATE revision_work SET owner=NULL,owner_pid=NULL WHERE fingerprint=? AND owner=?",
      )
      .run(key, this.owner);
  }
  async processOnce(): Promise<CaptureJob[]> {
    if (this.active) throw new Error("Worker is already processing");
    this.active = true;
    const completed: CaptureJob[] = [];
    try {
      const config = this.config();
      const maxAttempts = Math.max(1, Math.min(20, config.maxAttempts ?? 3));
      let row: Row | null;
      while (
        !this.closed &&
        !this.signal?.aborted &&
        (row = this.claim(maxAttempts))
      ) {
        const current = row;
        let heldRevision: string | undefined;
        const heartbeat = setInterval(() => {
          if (!this.closed)
            this.db
              .query(
                "UPDATE capture_jobs SET lease_until=? WHERE id=? AND owner=?",
              )
              .run(Date.now() + 60000, current.id, this.owner);
        }, 10000);
        try {
          const request = JSON.parse(row.request) as CaptureRequest;
          const source = await resolveSource(request.source, config);
          const revisionKey = hash(
            JSON.stringify({
              workspace: request.workspace,
              project: request.project,
              source: source.id,
              revision: source.revision,
              records: row.inferred ? undefined : request.records,
            }),
          );
          // Inferred drafts belong to the revision that produced them. A retry
          // may resolve a newer mutable source, which needs its own extraction.
          if (
            row.inferred &&
            row.revision_key &&
            row.revision_key !== revisionKey
          ) {
            delete request.records;
            this.db
              .query("UPDATE capture_jobs SET request=? WHERE id=? AND owner=?")
              .run(JSON.stringify(request), row.id, this.owner);
          }
          this.db
            .query(
              "UPDATE capture_jobs SET revision_key=? WHERE id=? AND owner=?",
            )
            .run(revisionKey, row.id, this.owner);
          await this.claimRevision(revisionKey);
          heldRevision = revisionKey;
          const prior = this.db
            .query(
              "SELECT record_ids FROM published_revisions WHERE fingerprint=?",
            )
            .get(revisionKey) as { record_ids: string } | null;
          let ids: string[];
          if (prior) ids = JSON.parse(prior.record_ids);
          else {
            const store = new KnowledgeStore(this.home);
            await store.init(request.workspace);
            const existing = (await store.list(request.workspace))
              .filter((r) => r.project === request.project)
              .slice(-100);
            const checkpoint = this.db
              .query("SELECT records FROM revision_work WHERE fingerprint=?")
              .get(revisionKey) as { records: string | null };
            const records = checkpoint.records
              ? JSON.parse(checkpoint.records)
              : await extractRecords(request, source, config, existing);
            this.db
              .query(
                "UPDATE revision_work SET records=? WHERE fingerprint=? AND owner=?",
              )
              .run(JSON.stringify(records), revisionKey, this.owner);
            request.records = records;
            this.db
              .query("UPDATE capture_jobs SET request=? WHERE id=? AND owner=?")
              .run(JSON.stringify(request), row.id, this.owner);
            const published = await store.publish(
              { ...request, records },
              source,
            );
            ids = published.map((record) => record.id);
            this.db
              .query(
                "INSERT OR IGNORE INTO published_revisions(fingerprint,record_ids) VALUES(?,?)",
              )
              .run(revisionKey, JSON.stringify(ids));
          }
          await new KnowledgeStore(this.home).setSourceAvailability(
            request.workspace,
            source.resource,
            "available",
          );
          if (source.retention !== "original") delete request.source.content;
          this.db
            .query(
              "UPDATE capture_jobs SET state='done',request=?,record_ids=?,error=NULL,owner=NULL,owner_pid=NULL,lease_until=NULL,updated_at=? WHERE id=? AND owner=?",
            )
            .run(
              JSON.stringify(request),
              JSON.stringify(ids),
              new Date().toISOString(),
              row.id,
              this.owner,
            );
        } catch (error) {
          if (error instanceof KnowledgeValidationError && row.inferred) {
            const saved = this.db
              .query("SELECT request FROM capture_jobs WHERE id=?")
              .get(row.id) as { request: string };
            const request = JSON.parse(saved.request) as CaptureRequest;
            delete request.records;
            this.db
              .query("UPDATE capture_jobs SET request=? WHERE id=? AND owner=?")
              .run(JSON.stringify(request), row.id, this.owner);
            if (heldRevision)
              this.db
                .query(
                  "UPDATE revision_work SET records=NULL WHERE fingerprint=? AND owner=?",
                )
                .run(heldRevision, this.owner);
          }
          const message =
            error instanceof Error ? error.message : String(error);
          this.db
            .query(
              "UPDATE capture_jobs SET state='failed',error=?,next_at=?,owner=NULL,owner_pid=NULL,lease_until=NULL,updated_at=? WHERE id=? AND owner=?",
            )
            .run(
              message,
              Date.now() + Math.min(60000, 1000 * 2 ** (row.attempts - 1)),
              new Date().toISOString(),
              row.id,
              this.owner,
            );
        } finally {
          clearInterval(heartbeat);
          if (heldRevision) this.releaseRevision(heldRevision);
        }
        this.db.exec("PRAGMA wal_checkpoint(TRUNCATE)");
        completed.push(
          this.job(
            this.db
              .query("SELECT * FROM capture_jobs WHERE id=?")
              .get(row.id) as Row,
          ),
        );
      }
      return completed;
    } finally {
      this.active = false;
    }
  }
  async poll(): Promise<void> {
    const config = this.config();
    for (const watch of config.watches ?? []) {
      try {
        const source = await resolveSource(watch.source, config);
        const previous = this.db
          .query("SELECT revision,resource FROM watch_state WHERE id=?")
          .get(watch.id) as { revision: string; resource: string } | null;
        if (previous?.revision !== source.revision)
          this.enqueue({
            workspace: watch.workspace,
            project: watch.project,
            source: { ...watch.source, revision: source.revision },
          });
        await new KnowledgeStore(this.home).setSourceAvailability(
          watch.workspace,
          source.resource,
          "available",
        );
        this.db
          .query(
            "INSERT INTO watch_state(id,revision,resource,error,updated_at) VALUES(?,?,?,NULL,?) ON CONFLICT(id) DO UPDATE SET revision=excluded.revision,resource=excluded.resource,error=NULL,updated_at=excluded.updated_at",
          )
          .run(
            watch.id,
            source.revision,
            source.resource,
            new Date().toISOString(),
          );
      } catch (error) {
        const prior = this.db
          .query("SELECT resource FROM watch_state WHERE id=?")
          .get(watch.id) as { resource: string } | null;
        await new KnowledgeStore(this.home).setSourceAvailability(
          watch.workspace,
          prior?.resource ?? watch.source.resource,
          "unavailable",
        );
        this.db
          .query(
            "INSERT INTO watch_state(id,error,updated_at) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET error=excluded.error,updated_at=excluded.updated_at",
          )
          .run(
            watch.id,
            error instanceof Error ? error.message : String(error),
            new Date().toISOString(),
          );
      }
    }
  }
  async run(signal: AbortSignal): Promise<void> {
    this.signal = signal;
    while (!signal.aborted && !this.closed) {
      await this.poll();
      if (signal.aborted) break;
      await this.processOnce();
      if (signal.aborted) break;
      await new Promise<void>((resolve) => {
        const done = () => {
          clearTimeout(timer);
          signal.removeEventListener("abort", done);
          resolve();
        };
        const timer = setTimeout(
          done,
          Math.max(100, this.config().pollIntervalMs ?? 5000),
        );
        signal.addEventListener("abort", done, { once: true });
        if (signal.aborted) done();
      });
    }
  }
  close(): void {
    if (this.active)
      throw new Error("Wait for processing to finish before closing runtime");
    if (!this.closed) {
      this.closed = true;
      this.db.close();
    }
  }
}
