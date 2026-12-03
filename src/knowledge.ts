import { Database } from "bun:sqlite";
import { createHash, randomUUID } from "node:crypto";
import {
  mkdir,
  open,
  readFile,
  readdir,
  rename,
  rm,
  lstat,
} from "node:fs/promises";
import { dirname, join, resolve, relative } from "node:path";
import { document, frontmatter, recordDocument } from "./okf";
import type {
  CaptureRequest,
  ResolvedSource,
  KnowledgeRecord,
  ContextOptions,
  ContextResult,
} from "./types";
const hash = (value: string) =>
  createHash("sha256").update(value).digest("hex").slice(0, 24);
const kinds = ["decision", "fact", "constraint", "question", "action", "event"];
const directories = [
  "decisions",
  "facts",
  "constraints",
  "questions",
  "actions",
  "events",
];
const safe = (value: string, label: string) => {
  if (
    typeof value !== "string" ||
    !/^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$/.test(value)
  )
    throw new Error(`Invalid ${label}`);
  return value;
};
const canonical = (value: unknown): string =>
  JSON.stringify(value, (_key, item) =>
    item && typeof item === "object" && !Array.isArray(item)
      ? Object.fromEntries(
          Object.entries(item)
            .filter(([, v]) => v !== undefined)
            .sort(([a], [b]) => a.localeCompare(b)),
        )
      : item,
  );
export class KnowledgeValidationError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "KnowledgeValidationError";
  }
}
const semanticId = (value: string, label: string) => {
  try {
    return safe(value, label);
  } catch (error) {
    throw new KnowledgeValidationError((error as Error).message);
  }
};
interface Publication {
  files: { path: string; content: string }[];
}

/** Serialized filesystem publications with an fsynced roll-forward journal. No inference runs under this lock. */
export class KnowledgeStore {
  readonly home: string;
  constructor(home: string) {
    this.home = resolve(home);
  }
  private root(workspace: string) {
    if (workspace === "operations")
      throw new Error("Workspace operations is reserved");
    return join(this.home, safe(workspace, "workspace"));
  }
  private operations(workspace: string) {
    return join(
      this.home,
      "operations",
      "knowledge",
      safe(workspace, "workspace"),
    );
  }
  private async safePath(root: string, path: string) {
    const target = resolve(root, path),
      rel = relative(root, target);
    if (!rel || rel.startsWith("..") || rel.startsWith("/"))
      throw new Error("Unsafe publication path");
    let current = resolve(root);
    // Reject existing symbolic links anywhere inside the controlled tree.
    for (const part of rel.split("/")) {
      current = join(current, part);
      try {
        if ((await lstat(current)).isSymbolicLink())
          throw new Error("Symbolic link in knowledge path");
      } catch (e: any) {
        if (e.code !== "ENOENT") throw e;
      }
    }
    return target;
  }
  private async atomic(path: string, content: string) {
    await mkdir(dirname(path), { recursive: true });
    const temp = `${path}.${randomUUID()}.tmp`;
    const file = await open(temp, "wx", 0o600);
    try {
      await file.writeFile(content);
      await file.sync();
    } finally {
      await file.close();
    }
    await rename(temp, path);
    const directory = await open(dirname(path), "r");
    try {
      await directory.sync();
    } finally {
      await directory.close();
    }
  }
  private async apply(workspace: string, publication: Publication) {
    if (!Array.isArray(publication.files))
      throw new Error("Malformed publication journal");
    for (const file of publication.files) {
      const path = await this.safePath(this.root(workspace), file.path);
      await this.atomic(path, file.content);
    }
  }
  private async locked<T>(workspace: string, fn: () => Promise<T>): Promise<T> {
    const root = this.root(workspace),
      op = this.operations(workspace);
    await mkdir(this.home, { recursive: true, mode: 0o700 });
    await this.safePath(this.home, workspace);
    await this.safePath(this.home, relative(this.home, op));
    await mkdir(root, { recursive: true, mode: 0o700 });
    await mkdir(op, { recursive: true, mode: 0o700 });
    // SQLite owns process locks and releases them on crash; retry without blocking Bun's event loop.
    const databasePath = await this.safePath(
      this.home,
      relative(this.home, join(op, "publication-lock.sqlite")),
    );
    const database = new Database(databasePath, { create: true });
    const deadline = Date.now() + 30000;
    while (true) {
      try {
        database.exec("BEGIN IMMEDIATE");
        break;
      } catch (error: any) {
        if (error.code !== "SQLITE_BUSY" && error.errno !== 5) {
          database.close();
          throw error;
        }
        if (Date.now() > deadline) {
          database.close();
          throw new Error("Knowledge publication lock timed out");
        }
        await Bun.sleep(10);
      }
    }
    try {
      const journal = join(op, "publish.json");
      try {
        await this.apply(
          workspace,
          JSON.parse(await readFile(journal, "utf8")),
        );
        await rm(journal);
      } catch (e: any) {
        if (e.code !== "ENOENT") throw e;
      }
      return await fn();
    } finally {
      try {
        database.exec("ROLLBACK");
      } finally {
        database.close();
      }
    }
  }
  private async load(workspace: string): Promise<KnowledgeRecord[]> {
    const result: KnowledgeRecord[] = [];
    for (const dir of directories) {
      const folder = join(this.root(workspace), dir);
      let names: string[];
      try {
        names = await readdir(folder);
      } catch (e: any) {
        if (e.code === "ENOENT") continue;
        throw e;
      }
      for (const name of names.filter((n) => n.endsWith(".md")).sort()) {
        const path = await this.safePath(
          this.root(workspace),
          `${dir}/${name}`,
        );
        const text = await readFile(path, "utf8");
        const data = frontmatter(text);
        if (data["x-lore-record"]) {
          const record = data["x-lore-record"] as KnowledgeRecord;
          const start = text.indexOf("\n## Summary\n\n"),
            end = text.lastIndexOf("\n\n## Evidence\n");
          if (start >= 0 && end > start)
            record.body = text.slice(start + "\n## Summary\n\n".length, end);
          result.push(record);
        }
      }
    }
    return result;
  }
  async init(workspace: string): Promise<void> {
    await this.locked(workspace, async () => {
      const path = join(this.root(workspace), "index.md");
      try {
        await readFile(path);
      } catch (e: any) {
        if (e.code !== "ENOENT") throw e;
        await this.atomic(
          path,
          document(
            { okf_version: "0.3", title: `Lore: ${workspace}` },
            "# Knowledge\n\nSource-backed knowledge maintained by Lore.",
          ),
        );
      }
    });
  }
  async list(workspace: string): Promise<KnowledgeRecord[]> {
    return this.locked(workspace, () => this.load(workspace));
  }
  async publish(
    request: CaptureRequest,
    source: ResolvedSource,
  ): Promise<KnowledgeRecord[]> {
    this.root(request.workspace);
    if (
      request.project !== undefined &&
      (typeof request.project !== "string" ||
        !request.project.trim() ||
        request.project.length > 256)
    )
      throw new KnowledgeValidationError("Invalid project");
    const drafts = request.records ?? [];
    if (!Array.isArray(drafts))
      throw new KnowledgeValidationError("records must be an array");
    for (const d of drafts) {
      if (!d || typeof d !== "object" || Array.isArray(d))
        throw new KnowledgeValidationError("Invalid knowledge draft");
      if (
        d.decisionState !== undefined &&
        (!["proposed", "accepted", "superseded", "revoked"].includes(
          d.decisionState,
        ) ||
          d.kind !== "decision")
      )
        throw new KnowledgeValidationError("Invalid decisionState");
      for (const field of [
        "supersedes",
        "conflictsWith",
        "revokes",
        "supports",
      ] as const) {
        if (d[field] !== undefined) {
          if (!Array.isArray(d[field]))
            throw new KnowledgeValidationError(`Invalid ${field}`);
          for (const id of d[field]!) semanticId(id, field);
        }
      }
      if (
        [d.supersedes, d.revokes, d.supports].filter((ids) => ids?.length)
          .length > 1
      )
        throw new KnowledgeValidationError("Relationships cannot be mixed");
      if (d.supports && d.supports.length !== 1)
        throw new KnowledgeValidationError(
          "Support requires exactly one target",
        );
      if (
        d.revokes?.length &&
        (d.kind !== "decision" || d.decisionState !== "revoked")
      )
        throw new KnowledgeValidationError(
          "Explicit revocation requires revoked decision state",
        );
      if (
        !d.supports?.length &&
        d.kind === "decision" &&
        d.decisionState === "revoked" &&
        !d.revokes?.length
      )
        throw new KnowledgeValidationError(
          "Explicit revocation target required",
        );
      if (
        d.acceptanceEvidence !== undefined &&
        typeof d.acceptanceEvidence !== "string"
      )
        throw new KnowledgeValidationError("Invalid acceptanceEvidence");
      if (d.decisionMaker !== undefined && typeof d.decisionMaker !== "string")
        throw new KnowledgeValidationError("Invalid decisionMaker");
      if (d.effectiveAt !== undefined && typeof d.effectiveAt !== "string")
        throw new KnowledgeValidationError("Invalid effectiveAt");
      if (d.scope !== undefined && typeof d.scope !== "string")
        throw new KnowledgeValidationError("Invalid scope");
      if (
        !kinds.includes(d.kind) ||
        typeof d.title !== "string" ||
        !d.title.trim() ||
        typeof d.body !== "string" ||
        !d.body.trim()
      )
        throw new KnowledgeValidationError("Invalid knowledge draft");
      if (d.id) semanticId(d.id, "record id");
      if (
        !Array.isArray(d.evidence) ||
        !d.evidence.length ||
        d.evidence.length > 16
      )
        throw new KnowledgeValidationError(
          "Knowledge requires bounded evidence",
        );
      if (
        d.evidence.some(
          (e) =>
            !e ||
            typeof e !== "object" ||
            Array.isArray(e) ||
            typeof e.quote !== "string" ||
            !e.quote.trim() ||
            e.quote.length > 2048 ||
            (e.locator !== undefined && typeof e.locator !== "string") ||
            !source.content.includes(e.quote),
        )
      )
        throw new KnowledgeValidationError(
          "Invalid or unsupported evidence quote",
        );
      if (
        !d.supports?.length &&
        d.kind === "decision" &&
        (d.decisionState === "accepted" || d.decisionState === "revoked")
      ) {
        if (
          typeof d.acceptanceEvidence !== "string" ||
          !d.acceptanceEvidence.trim() ||
          d.acceptanceEvidence.length > 4096 ||
          !source.content.includes(d.acceptanceEvidence)
        )
          throw new KnowledgeValidationError(
            "Explicit acceptance evidence required",
          );
        if (
          typeof d.decisionMaker !== "string" ||
          !d.decisionMaker.trim() ||
          !d.acceptanceEvidence.includes(d.decisionMaker)
        )
          throw new KnowledgeValidationError(
            "decisionMaker must be attributable in acceptance evidence",
          );
      }
      if (!d.supports?.length && d.decisionState === "superseded")
        throw new KnowledgeValidationError(
          "Superseded state requires replacement publication",
        );
      if (
        d.supersedes?.length &&
        (d.kind !== "decision" || d.decisionState !== "accepted")
      )
        throw new KnowledgeValidationError(
          "Replacement requires an accepted decision",
        );
      if (d.effectiveAt && !Number.isFinite(Date.parse(d.effectiveAt)))
        throw new KnowledgeValidationError("Invalid effectiveAt");
    }
    return this.locked(request.workspace, async () => {
      const existing = await this.load(request.workspace),
        now = new Date().toISOString();
      const sourceId = `s-${hash(source.id)}`,
        sourcePath = `${source.retention === "original" ? "originals" : "sources"}/${sourceId}-${hash(source.revision)}.md`;
      const { content, ...metadata } = source;
      const reference = {
        ...metadata,
        id: sourceId,
        path: sourcePath,
        availability: "available" as const,
      };
      const records: KnowledgeRecord[] = drafts.map((d) => ({
        ...d,
        id:
          d.id ??
          `k-${hash(canonical([source.id, source.revision, request.project ?? "", d]))}`,
        path: "",
        workspace: request.workspace,
        project: request.project,
        source: reference,
        generatedAt: now,
        supersedes: d.supersedes ?? [],
        verification: "unverified",
        ...(d.kind === "decision"
          ? { decisionState: d.decisionState ?? "proposed" }
          : {}),
      }));
      for (const r of records) r.path = `${r.kind}s/${r.id}.md`;
      if (new Set(records.map((r) => r.id)).size !== records.length)
        throw new KnowledgeValidationError(
          "Duplicate record id in publication",
        );
      for (const record of records) {
        for (const id of record.conflictsWith ?? []) {
          const target = [...existing, ...records].find((r) => r.id === id);
          if (
            !target ||
            target.id === record.id ||
            target.project !== record.project
          )
            throw new KnowledgeValidationError(
              "Conflict target must exist in the same workspace/project",
            );
        }
      }
      const updates: KnowledgeRecord[] = [];
      for (let i = 0; i < records.length; i++) {
        const r = records[i];
        if (r.supports?.length) {
          const targetId = r.supports[0],
            target =
              updates.find((e) => e.id === targetId) ??
              existing.find((e) => e.id === targetId);
          if (
            !target ||
            target.kind !== r.kind ||
            target.project !== r.project ||
            target.scope !== r.scope
          )
            throw new KnowledgeValidationError(
              "Support target must match kind/project/scope",
            );
          if (target.body !== r.body)
            throw new KnowledgeValidationError(
              "Support must match the canonical claim",
            );
          if (target.decisionState !== r.decisionState)
            throw new KnowledgeValidationError(
              "Support cannot change decision state",
            );
          if (r.id !== target.id && drafts[i].id)
            throw new KnowledgeValidationError(
              "Support cannot supply a new record id",
            );
          const additionals = [...(target.additionalSources ?? [])];
          if (target.source.path !== reference.path) {
            const index = additionals.findIndex(
              (a) => a.source.path === reference.path,
            );
            if (index < 0)
              additionals.push({ source: reference, evidence: r.evidence });
            else
              additionals[index] = {
                ...additionals[index],
                evidence: [
                  ...new Map(
                    [...additionals[index].evidence, ...r.evidence].map((e) => [
                      canonical(e),
                      e,
                    ]),
                  ).values(),
                ],
              };
          } else if (
            r.evidence.some(
              (e) =>
                !target.evidence.some((old) => canonical(old) === canonical(e)),
            )
          )
            throw new KnowledgeValidationError(
              "Use a new source revision to attach changed primary evidence",
            );
          const updated = { ...target, additionalSources: additionals };
          const pending = updates.findIndex((e) => e.id === targetId);
          if (pending < 0) updates.push(updated);
          else updates[pending] = updated;
          records[i] = updated;
          continue;
        }
        const prior = existing.find((e) => e.id === r.id);
        if (prior) {
          const normalize = (v: KnowledgeRecord) =>
            canonical({
              ...v,
              source: {
                ...v.source,
                observedAt: undefined,
                availability: undefined,
              },
              generatedAt: "",
              supersededBy: undefined,
              revokedBy: undefined,
              additionalSources: undefined,
              decisionState:
                v.decisionState === "superseded" || v.revokedBy
                  ? "accepted"
                  : v.decisionState,
            });
          if (normalize(prior) !== normalize(r))
            throw new KnowledgeValidationError(
              "Record id is immutable; publish a new record",
            );
          records[i] = prior;
          continue;
        }
        for (const id of r.revokes ?? []) {
          const old =
            updates.find((e) => e.id === id) ??
            existing.find((e) => e.id === id);
          if (
            !old ||
            old.kind !== "decision" ||
            old.project !== r.project ||
            old.scope !== r.scope
          )
            throw new KnowledgeValidationError(
              "Revocation must match workspace/project/scope",
            );
          if (
            !/\b(withdraw(?:n|al)?|revok(?:e|es|ed)|no longer)\b/i.test(
              r.acceptanceEvidence ?? "",
            )
          )
            throw new KnowledgeValidationError(
              "Explicit revocation evidence required",
            );
          if (
            old.decisionState !== "accepted" ||
            old.supersededBy ||
            old.revokedBy
          )
            throw new KnowledgeValidationError(
              "Revocation target must be a current accepted decision",
            );
          const retired = {
            ...old,
            decisionState: "revoked" as const,
            revokedBy: r.id,
          };
          const pending = updates.findIndex((e) => e.id === id);
          if (pending < 0) updates.push(retired);
          else updates[pending] = retired;
        }
        for (const id of r.supersedes) {
          semanticId(id, "supersedes id");
          const old =
            updates.find((e) => e.id === id) ??
            existing.find((e) => e.id === id);
          if (
            !old ||
            old.kind !== "decision" ||
            old.project !== r.project ||
            old.scope !== r.scope
          )
            throw new KnowledgeValidationError(
              "Replacement must match workspace/project/scope",
            );
          if (
            ![r.acceptanceEvidence, ...r.evidence.map((e) => e.quote)].some(
              (q) =>
                q &&
                /\b(replac(?:e|es|ed|ement)|supersed(?:e|es|ed)|instead of|no longer|switch(?:ing)? from)\b/i.test(
                  q,
                ),
            )
          )
            throw new KnowledgeValidationError(
              "Explicit replacement evidence required in retained evidence",
            );
          if (old.supersededBy || old.decisionState !== "accepted")
            throw new KnowledgeValidationError(
              "Decision already replaced or not accepted",
            );
          const retired = {
            ...old,
            decisionState: "superseded" as const,
            supersededBy: r.id,
          };
          const pending = updates.findIndex((e) => e.id === id);
          if (pending < 0) updates.push(retired);
          else updates[pending] = retired;
        }
      }
      let previous: Record<string, any> | undefined;
      try {
        previous = frontmatter(
          await readFile(
            await this.safePath(this.root(request.workspace), sourcePath),
            "utf8",
          ),
        );
      } catch (e: any) {
        if (e.code !== "ENOENT") throw e;
      }
      if (
        previous?.["x-lore-content-hash"] &&
        previous["x-lore-content-hash"] !== hash(content)
      )
        throw new KnowledgeValidationError(
          "Source revision already observed with different content",
        );
      const excerpts = [
        ...new Set([
          ...(previous?.["x-lore-excerpts"] ?? []),
          ...drafts.flatMap((d) => [
            ...d.evidence.map((e) => e.quote),
            ...(d.acceptanceEvidence ? [d.acceptanceEvidence] : []),
          ]),
        ]),
      ];
      if (excerpts.join("\n").length > 16384)
        throw new KnowledgeValidationError(
          "Retained excerpts exceed 16384 characters",
        );
      const retained = document(
        {
          type:
            source.retention === "original" ? "Original" : "Source Reference",
          title: source.title,
          resource: source.resource,
          generated: { by: "lore/0.1.0", at: now },
          "x-lore-source": reference,
          "x-lore-content-hash": hash(content),
          "x-lore-excerpts": excerpts,
        },
        source.retention === "original"
          ? content
          : `# Retained evidence\n\n${excerpts.map((q) => `> ${q.replaceAll("\n", "\n> ")}`).join("\n\n")}`,
      );
      const files = [
        { path: sourcePath, content: retained },
        ...records
          .filter((r) => !existing.some((e) => e.id === r.id))
          .concat(updates)
          .map((r) => ({ path: r.path, content: recordDocument(r) })),
      ];
      files.push({
        path: "index.md",
        content: document(
          { okf_version: "0.3", title: `Lore: ${request.workspace}` },
          "# Knowledge\n\n" +
            existing
              .filter((e) => !updates.some((u) => u.id === e.id))
              .concat(
                updates,
                records.filter((r) => !existing.some((e) => e.id === r.id)),
              )
              .map((r) => `- [${r.title}](/${r.path}) — ${r.kind}`)
              .join("\n"),
        ),
      });
      const journal = join(this.operations(request.workspace), "publish.json");
      await this.atomic(journal, JSON.stringify({ files }));
      await this.apply(request.workspace, { files });
      await rm(journal);
      return records;
    });
  }
  async setSourceAvailability(
    workspace: string,
    resource: string,
    availability: "available" | "unavailable",
  ): Promise<void> {
    if (!["available", "unavailable"].includes(availability))
      throw new Error("Invalid source availability");
    await this.locked(workspace, async () => {
      const records = (await this.load(workspace)).filter(
        (r) =>
          r.source.resource === resource ||
          r.additionalSources?.some((a) => a.source.resource === resource),
      );
      const files = records.map((r) => ({
        path: r.path,
        content: recordDocument({
          ...r,
          source: {
            ...r.source,
            ...(r.source.resource === resource ? { availability } : {}),
          },
          additionalSources: r.additionalSources?.map((a) => ({
            ...a,
            source: {
              ...a.source,
              ...(a.source.resource === resource ? { availability } : {}),
            },
          })),
        }),
      }));
      for (const directory of ["sources", "originals"]) {
        let names: string[];
        try {
          names = await readdir(join(this.root(workspace), directory));
        } catch (e: any) {
          if (e.code === "ENOENT") continue;
          throw e;
        }
        for (const name of names.filter((n) => n.endsWith(".md"))) {
          const path = `${directory}/${name}`,
            text = await readFile(
              await this.safePath(this.root(workspace), path),
              "utf8",
            ),
            metadata = frontmatter(text);
          if (metadata["x-lore-source"]?.resource !== resource) continue;
          metadata["x-lore-source"].availability = availability;
          files.push({
            path,
            content: document(
              metadata,
              text.replace(/^---\r?\n[\s\S]*?\r?\n---\r?\n?/, ""),
            ),
          });
        }
      }
      if (!files.length) return;
      const journal = join(this.operations(workspace), "publish.json");
      await this.atomic(journal, JSON.stringify({ files }));
      await this.apply(workspace, { files });
      await rm(journal);
    });
  }
  async history(workspace: string, id: string): Promise<KnowledgeRecord[]> {
    safe(id, "record id");
    const all = await this.list(workspace),
      ids = new Set([id]);
    let changed = true;
    while (changed) {
      changed = false;
      for (const r of all) {
        if (
          ids.has(r.id) ||
          [...r.supersedes, ...(r.revokes ?? [])].some((i) => ids.has(i)) ||
          (r.supersededBy && ids.has(r.supersededBy)) ||
          (r.revokedBy && ids.has(r.revokedBy))
        ) {
          for (const i of [
            r.id,
            ...r.supersedes,
            ...(r.revokes ?? []),
            ...(r.supersededBy ? [r.supersededBy] : []),
            ...(r.revokedBy ? [r.revokedBy] : []),
          ])
            if (!ids.has(i)) {
              ids.add(i);
              changed = true;
            }
        }
      }
    }
    return all
      .filter((r) => ids.has(r.id))
      .sort(
        (a, b) =>
          a.generatedAt.localeCompare(b.generatedAt) ||
          a.id.localeCompare(b.id),
      );
  }
  async context(options: ContextOptions): Promise<ContextResult> {
    const all = await this.list(options.workspace),
      warnings: string[] = [];
    const budget = options.budget ?? 2000;
    if (!Number.isFinite(budget) || budget < 0)
      throw new Error("Invalid token budget");
    if (options.asOf && !Number.isFinite(Date.parse(options.asOf)))
      throw new Error("Invalid asOf");
    let selected = all.filter(
      (r) => !options.project || r.project === options.project,
    );
    if (options.asOf) {
      warnings.push(
        "Historical view uses explicit effective dates; records missing effective dates are excluded. Incomplete replacement history leaves temporal uncertainty. Observation time does not establish effectiveness.",
      );
      const time = Date.parse(options.asOf);
      selected = selected
        .filter((r) => r.effectiveAt && Date.parse(r.effectiveAt) <= time)
        .map((r) => {
          if (r.supersededBy || r.revokedBy) {
            const replacement = all.find(
              (x) => x.id === (r.supersededBy ?? r.revokedBy),
            );
            if (
              !replacement?.effectiveAt ||
              Date.parse(replacement.effectiveAt) > time
            )
              return {
                ...r,
                decisionState: "accepted" as const,
                supersededBy: undefined,
                revokedBy: undefined,
              };
          }
          return r;
        });
    }
    if (!options.includeHistory)
      selected = selected.filter(
        (r) =>
          r.decisionState !== "superseded" && r.decisionState !== "revoked",
      );
    if (options.task) {
      const terms = options.task.toLowerCase().split(/\W+/).filter(Boolean);
      selected = selected.filter((r) =>
        terms.some((t) =>
          `${r.title} ${r.body} ${r.scope ?? ""}`.toLowerCase().includes(t),
        ),
      );
    }
    selected.sort(
      (a, b) =>
        (a.decisionState === "proposed" ? 1 : 0) -
          (b.decisionState === "proposed" ? 1 : 0) || a.id.localeCompare(b.id),
    );
    const records: KnowledgeRecord[] = [],
      chunks: string[] = [];
    const limit = Math.floor(budget * 4);
    for (const r of selected) {
      const conflicts = [
        ...new Set([
          ...(r.conflictsWith ?? []),
          ...all
            .filter((x) => x.conflictsWith?.includes(r.id))
            .map((x) => x.id),
        ]),
      ];
      const section = `### ${r.title} [${r.id}]${r.decisionState === "proposed" ? " — PROPOSED" : ""}${conflicts.length ? ` — CONFLICT: ${conflicts.join(", ")}` : ""}\n${r.body}\nState: ${r.decisionState ?? r.kind}; verification: unverified; evidence: ${r.source?.availability ?? "unknown"}.\nCitation: [${r.source?.title ?? "source"}](/${r.source?.path ?? r.path}), revision ${r.source?.revision ?? "unknown"}; [record](/${r.path})\n${(r.additionalSources ?? []).map((a) => `Additional citation: [${a.source.title}](/${a.source.path}), revision ${a.source.revision}; evidence: ${a.source.availability}.\n${a.evidence.map((e) => `> ${e.quote}`).join("\n")}`).join("\n")}\n${(r.evidence ?? []).map((e) => `> ${e.quote}`).join("\n")}\n`;
      if (
        chunks.join("\n").length + section.length + (chunks.length ? 1 : 0) >
        limit
      )
        continue;
      records.push(r);
      chunks.push(section);
    }
    const markdown = chunks.join("\n");
    return {
      workspace: options.workspace,
      records,
      markdown,
      approximateTokens: Math.ceil(markdown.length / 4),
      omitted: selected.length - records.length,
      warnings,
    };
  }
}
