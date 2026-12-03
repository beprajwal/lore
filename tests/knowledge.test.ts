import { afterEach, expect, test } from "bun:test";
import {
  mkdtemp,
  readFile,
  readdir,
  rm,
  mkdir,
  writeFile,
} from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { KnowledgeStore } from "../src/knowledge";
import type { CaptureRequest, RecordDraft, ResolvedSource } from "../src/types";
const homes: string[] = [];
async function setup() {
  const home = await mkdtemp(join(tmpdir(), "lore-core-"));
  homes.push(home);
  return { home, store: new KnowledgeStore(home) };
}
afterEach(async () => {
  await Promise.all(
    homes.splice(0).map((h) => rm(h, { recursive: true, force: true })),
  );
});
const source = (
  revision = "1",
  content = "Ada: I accept PostgreSQL. Replace earlier choice.",
): ResolvedSource => ({
  id: "meeting",
  kind: "url",
  resource: "https://example.test/meeting",
  title: "Meeting",
  revision,
  content,
  observedAt: "2026-12-03T10:00:00Z",
  retention: "reference",
});
const draft = (extra: Partial<RecordDraft> = {}): RecordDraft => ({
  kind: "decision",
  title: "Database",
  body: "Use PostgreSQL",
  evidence: [{ quote: "I accept PostgreSQL." }],
  decisionState: "accepted",
  decisionMaker: "Ada",
  acceptanceEvidence: "Ada: I accept PostgreSQL.",
  ...extra,
});
const request = (records: RecordDraft[] = []): CaptureRequest => ({
  workspace: "krane",
  project: "api",
  source: { kind: "url", resource: "https://example.test/meeting" },
  records,
});
test("publishes cited unverified OKF and idempotently retains reference excerpts only", async () => {
  const { store, home } = await setup();
  const s = source("1", source().content + " PRIVATE FULL SOURCE");
  const [r] = await store.publish(request([draft()]), s);
  expect((await store.publish(request([draft()]), s))[0].id).toBe(r.id);
  expect(await store.list("krane")).toHaveLength(1);
  const text = await readFile(join(home, "krane", r.path), "utf8");
  expect(text).toContain("sources:");
  expect(text).toContain("x-lore-record:");
  expect(text).not.toContain("verified:");
  const retained = await readFile(join(home, "krane", r.source.path), "utf8");
  expect(retained).not.toContain("PRIVATE FULL SOURCE");
  expect(retained).toContain("I accept PostgreSQL.");
});
test("source-only captures persist and original retention keeps full body", async () => {
  const { store, home } = await setup();
  await store.publish(request(), { ...source(), retention: "original" });
  expect(await readdir(join(home, "krane", "originals"))).toHaveLength(1);
  expect(await store.list("krane")).toHaveLength(0);
});
test("rejects unsupported evidence and acceptance without attributable excerpt", async () => {
  const { store } = await setup();
  await expect(
    store.publish(
      request([draft({ evidence: [{ quote: "fabricated" }] })]),
      source(),
    ),
  ).rejects.toThrow("evidence");
  await expect(
    store.publish(
      request([draft({ acceptanceEvidence: undefined })]),
      source(),
    ),
  ).rejects.toThrow("acceptance");
  await expect(
    store.publish(request([draft({ decisionMaker: "Mallory" })]), source()),
  ).rejects.toThrow("decisionMaker");
});
test("explicit scoped replacement preserves history and redirects prior decision", async () => {
  const { store } = await setup();
  const [a] = await store.publish(request([draft({ id: "old" })]), source());
  const [b] = await store.publish(
    request([
      draft({
        id: "new",
        supersedes: [a.id],
        acceptanceEvidence: "Ada: I accept PostgreSQL. Replace earlier choice.",
      }),
    ]),
    source("2"),
  );
  const records = await store.list("krane");
  expect(records.find((r) => r.id === a.id)?.supersededBy).toBe(b.id);
  expect((await store.history("krane", a.id)).map((r) => r.id)).toEqual([
    "old",
    "new",
  ]);
  expect(
    (await store.context({ workspace: "krane" })).records.map((r) => r.id),
  ).toEqual(["new"]);
});
test("rejects cross-project replacement and implicit adoption", async () => {
  const { store } = await setup();
  await store.publish(request([draft({ id: "old" })]), source());
  await expect(
    store.publish(
      { ...request([draft({ supersedes: ["old"] })]), project: "other" },
      source("2"),
    ),
  ).rejects.toThrow("scope");
  await expect(
    store.publish(
      request([draft({ decisionState: "proposed", supersedes: ["old"] })]),
      source("3"),
    ),
  ).rejects.toThrow("accepted");
});
test("new decisions do not silently replace older decisions; proposals and conflicts are visible", async () => {
  const { store } = await setup();
  await store.publish(
    request([
      draft({ id: "a" }),
      draft({ id: "b", decisionState: "proposed", conflictsWith: ["a"] }),
    ]),
    source(),
  );
  const c = await store.context({ workspace: "krane", project: "api" });
  expect(c.markdown).toContain("CONFLICT");
  expect(c.markdown).toContain("PROPOSED");
  expect(c.records).toHaveLength(2);
  expect(
    (await store.list("krane")).find((r) => r.id === "a")?.decisionState,
  ).toBe("accepted");
});
test("filters tasks/projects, bounds context and qualifies unknown effective dates", async () => {
  const { store } = await setup();
  await store.publish(request([draft()]), source());
  expect(
    (await store.context({ workspace: "krane", project: "other" })).records,
  ).toHaveLength(0);
  expect(
    (await store.context({ workspace: "krane", task: "unrelated" })).records,
  ).toHaveLength(0);
  const c = await store.context({
    workspace: "krane",
    budget: 30,
    asOf: "2026-12-04",
  });
  expect(c.approximateTokens).toBeLessThanOrEqual(30);
  expect(c.warnings.join(" ")).toContain("effective");
});
test("serializes independent publishers and rejects traversal", async () => {
  const { store, home } = await setup();
  await Promise.all(
    Array.from({ length: 8 }, (_, i) =>
      new KnowledgeStore(home).publish(
        request([draft({ id: `r${i}` })]),
        source(String(i)),
      ),
    ),
  );
  expect(await store.list("krane")).toHaveLength(8);
  await expect(store.init("../escape")).rejects.toThrow("workspace");
  await expect(
    store.publish(request([draft({ id: "../escape" })]), source()),
  ).rejects.toThrow("id");
});
test("recovers a committed multi-file journal after restart and dead process lock", async () => {
  const { home, store } = await setup();
  await store.init("krane");
  const operations = join(home, "operations", "knowledge", "krane");
  await mkdir(operations, { recursive: true });
  await writeFile(
    join(operations, "publish.json"),
    JSON.stringify({
      files: [
        {
          path: "facts/recovered.md",
          content:
            "---\ntype: Fact\nx-lore-record: { id: recovered, workspace: krane, kind: fact, title: recovered, body: restored, evidence: [], supersedes: [], verification: unverified, path: facts/recovered.md }\n---\nrestored\n",
        },
      ],
    }),
  );
  await writeFile(
    join(operations, "lock"),
    JSON.stringify({ pid: 2147483647 }),
  );
  expect((await new KnowledgeStore(home).list("krane"))[0].id).toBe(
    "recovered",
  );
});
test("repeat source-only delivery cannot erase earlier retained evidence", async () => {
  const { store, home } = await setup();
  const [r] = await store.publish(request([draft()]), source());
  await store.publish(request(), source());
  expect(await readFile(join(home, "krane", r.source.path), "utf8")).toContain(
    "I accept PostgreSQL.",
  );
});
test("different content cannot overwrite an observed revision", async () => {
  const { store } = await setup();
  await store.publish(request(), source());
  await expect(
    store.publish(request(), source("1", "changed source body")),
  ).rejects.toThrow("revision");
});
test("historical view retains the old accepted decision before a dated replacement", async () => {
  const { store } = await setup();
  await store.publish(
    request([draft({ id: "old", effectiveAt: "2026-01-01" })]),
    source(),
  );
  await store.publish(
    request([
      draft({
        id: "new",
        supersedes: ["old"],
        effectiveAt: "2026-12-01",
        acceptanceEvidence: source().content,
      }),
    ]),
    source("2"),
  );
  expect(
    (
      await store.context({ workspace: "krane", asOf: "2026-06-01" })
    ).records.map((r) => r.id),
  ).toEqual(["old"]);
});
test("same scope replacements require explicit source evidence of replacement", async () => {
  const { store } = await setup();
  await store.publish(request([draft({ id: "old" })]), source());
  await expect(
    store.publish(
      request([draft({ id: "new", supersedes: ["old"] })]),
      source("2", "Ada: I accept PostgreSQL."),
    ),
  ).rejects.toThrow("replacement");
});
test("crash retry with a later observation time returns the original immutable record", async () => {
  const { store } = await setup();
  const [a] = await store.publish(request([draft()]), source());
  const [b] = await store.publish(request([draft()]), {
    ...source(),
    observedAt: "2026-12-04T10:00:00Z",
  });
  expect(b).toEqual(a);
});
test("semantically identical drafts have stable IDs independent of object key order", async () => {
  const { store } = await setup();
  const a = draft();
  const b = Object.fromEntries(
    Object.entries(a).reverse(),
  ) as unknown as RecordDraft;
  const [first] = await store.publish(request([a]), source());
  const [second] = await store.publish(request([b]), source());
  expect(first.id).toBe(second.id);
});
test("availability updates cited records without changing knowledge timestamps", async () => {
  const { store } = await setup();
  const [r] = await store.publish(request([draft()]), source());
  await store.setSourceAvailability("krane", source().resource, "unavailable");
  const [updated] = await store.list("krane");
  expect(updated.source.availability).toBe("unavailable");
  expect(updated.generatedAt).toBe(r.generatedAt);
  expect((await store.context({ workspace: "krane" })).markdown).toContain(
    "unavailable",
  );
  await store.setSourceAvailability("krane", source().resource, "available");
  expect((await store.list("krane"))[0].source.availability).toBe("available");
});
test("rejects reserved workspaces and malformed relationship/state metadata", async () => {
  const { store } = await setup();
  await expect(store.init("operations")).rejects.toThrow("reserved");
  for (const extra of [
    { decisionState: "invented" },
    { kind: "fact", decisionState: "accepted" },
    { conflictsWith: "old" },
    { conflictsWith: [1] },
    { supersedes: "old" },
  ])
    await expect(
      store.publish(request([draft(extra as any)]), source()),
    ).rejects.toThrow();
  await expect(
    store.publish({ ...request([draft()]), project: 123 as any }, source()),
  ).rejects.toThrow("project");
});
test("historical context excludes undated records and explains temporal uncertainty", async () => {
  const { store } = await setup();
  await store.publish(request([draft()]), source());
  const result = await store.context({
    workspace: "krane",
    asOf: "2020-01-01",
  });
  expect(result.records).toHaveLength(0);
  expect(result.warnings.join(" ")).toContain("excluded");
});
test("known knowledge is stable independently of verification while proposals are draft", async () => {
  const { store, home } = await setup();
  const records = await store.publish(
    request([
      draft({ id: "accepted" }),
      draft({ id: "proposed", decisionState: "proposed" }),
      draft({ id: "fact", kind: "fact", decisionState: undefined }),
    ]),
    source(),
  );
  for (const r of records) {
    const text = await readFile(join(home, "krane", r.path), "utf8");
    expect(text).toContain(
      `status: ${r.id === "proposed" ? "draft" : "stable"}`,
    );
  }
});
test("human edits to the visible Markdown summary drive context", async () => {
  const { store, home } = await setup();
  const [r] = await store.publish(request([draft()]), source());
  const path = join(home, "krane", r.path),
    text = await readFile(path, "utf8");
  await writeFile(
    path,
    text.replace(
      "## Summary\n\nUse PostgreSQL",
      "## Summary\n\nUse PostgreSQL with backups",
    ),
  );
  expect((await store.context({ workspace: "krane" })).markdown).toContain(
    "Use PostgreSQL with backups",
  );
  expect(text).not.toContain("body: Use PostgreSQL");
});
test("conflict links require existing workspace/project targets", async () => {
  const { store } = await setup();
  await expect(
    store.publish(request([draft({ conflictsWith: ["missing"] })]), source()),
  ).rejects.toThrow("Conflict");
  await store.publish(request([draft({ id: "known" })]), source());
  await expect(
    store.publish(
      { ...request([draft({ conflictsWith: ["known"] })]), project: "other" },
      source("2"),
    ),
  ).rejects.toThrow("Conflict");
});
test("explicit revocation retires the original, keeps linked history and restores pre-revocation context", async () => {
  const { store, home } = await setup();
  await store.publish(
    request([draft({ id: "old", effectiveAt: "2026-01-01" })]),
    source(),
  );
  const content =
    "Ada: I revoke the earlier database decision; no longer use PostgreSQL.";
  await store.publish(
    request([
      draft({
        id: "withdrawal",
        decisionState: "revoked",
        revokes: ["old"],
        effectiveAt: "2026-12-01",
        evidence: [{ quote: content }],
        acceptanceEvidence: content,
      }),
    ]),
    source("2", content),
  );
  const old = (await store.list("krane")).find((r) => r.id === "old")!;
  expect(old.decisionState).toBe("revoked");
  expect(old.revokedBy).toBe("withdrawal");
  expect((await store.context({ workspace: "krane" })).records).toHaveLength(0);
  expect((await store.history("krane", "old")).map((r) => r.id)).toEqual([
    "old",
    "withdrawal",
  ]);
  expect(
    (
      await store.context({ workspace: "krane", asOf: "2026-06-01" })
    ).records.map((r) => r.id),
  ).toEqual(["old"]);
  expect(await readFile(join(home, "krane", old.path), "utf8")).not.toContain(
    "superseded_by:",
  );
});
test("revocation requires explicit withdrawal evidence and matching applicability", async () => {
  const { store } = await setup();
  await store.publish(request([draft({ id: "old" })]), source());
  await expect(
    store.publish(
      request([draft({ decisionState: "revoked", revokes: ["old"] })]),
      source("2"),
    ),
  ).rejects.toThrow("revocation");
  const content = "Ada: I revoke the prior decision.";
  await expect(
    store.publish(
      {
        ...request([
          draft({
            decisionState: "revoked",
            revokes: ["old"],
            acceptanceEvidence: content,
            evidence: [{ quote: content }],
          }),
        ]),
        project: "other",
      },
      source("3", content),
    ),
  ).rejects.toThrow("scope");
});
test("explicit support attaches a second citation to one record idempotently without counting corroboration", async () => {
  const { store, home } = await setup();
  const [r] = await store.publish(request([draft({ id: "choice" })]), source());
  const second = {
    ...source("2"),
    id: "copied-meeting",
    resource: "https://example.test/copy",
  };
  const contribution = request([draft({ supports: [r.id] })]);
  expect((await store.publish(contribution, second))[0].id).toBe(r.id);
  await store.publish(contribution, {
    ...second,
    observedAt: "2027-01-01T00:00:00Z",
  });
  const records = await store.list("krane");
  expect(records).toHaveLength(1);
  expect(records[0].additionalSources).toHaveLength(1);
  expect(records[0].source.path).toBe(r.source.path);
  const context = await store.context({ workspace: "krane" });
  expect(context.markdown).toContain(
    records[0].additionalSources![0].source.path,
  );
  const text = await readFile(join(home, "krane", r.path), "utf8");
  expect(text).toContain(records[0].additionalSources![0].source.path);
  await store.setSourceAvailability("krane", second.resource, "unavailable");
  expect(
    (await store.list("krane"))[0].additionalSources![0].source.availability,
  ).toBe("unavailable");
});
test("support cannot accept a proposal or alter canonical claim, scope or kind", async () => {
  const { store } = await setup();
  await store.publish(
    request([draft({ id: "proposal", decisionState: "proposed" })]),
    source(),
  );
  await expect(
    store.publish(request([draft({ supports: ["proposal"] })]), source("2")),
  ).rejects.toThrow("state");
  await expect(
    store.publish(
      request([
        draft({
          supports: ["proposal"],
          decisionState: "proposed",
          body: "A different claim",
        }),
      ]),
      source("3"),
    ),
  ).rejects.toThrow("claim");
  await expect(
    store.publish(
      request([
        draft({
          supports: ["proposal"],
          decisionState: "proposed",
          scope: "other",
        }),
      ]),
      source("4"),
    ),
  ).rejects.toThrow("scope");
  await expect(
    store.publish(
      request([draft({ supports: ["proposal"], supersedes: ["proposal"] })]),
      source("5"),
    ),
  ).rejects.toThrow("mixed");
});
test("support from a new revision emits unique OKF source keys and claim footnotes", async () => {
  const { frontmatter } = await import("../src/okf");
  const { store, home } = await setup();
  await store.publish(request([draft({ id: "choice" })]), source());
  await store.publish(request([draft({ supports: ["choice"] })]), source("2"));
  const text = await readFile(
      join(home, "krane", "decisions/choice.md"),
      "utf8",
    ),
    metadata = frontmatter(text);
  expect(metadata.sources).toHaveLength(2);
  expect(new Set(metadata.sources.map((s: any) => s.id)).size).toBe(2);
  for (const s of metadata.sources) expect(text).toContain(`[^${s.id}]`);
});
test("supporting factual evidence does not need to repeat original decision acceptance", async () => {
  const { store } = await setup();
  const [original] = await store.publish(
    request([draft({ id: "accepted" })]),
    source(),
  );
  const content = "The service uses PostgreSQL";
  const support = draft({
    supports: ["accepted"],
    decisionMaker: undefined,
    acceptanceEvidence: undefined,
    evidence: [{ quote: content }],
  });
  const [result] = await store.publish(request([support]), {
    ...source("2", content),
    id: "status-report",
  });
  expect(result.id).toBe("accepted");
  expect(result.decisionState).toBe("accepted");
  expect(result.decisionMaker).toBe(original.decisionMaker);
  expect(result.acceptanceEvidence).toBe(original.acceptanceEvidence);
  expect(result.additionalSources).toHaveLength(1);
});
test("support can preserve historical evidence for a retired decision without another revocation", async () => {
  const { store } = await setup();
  await store.publish(request([draft({ id: "old" })]), source());
  const withdrawal = "Ada: I revoke the earlier choice.";
  await store.publish(
    request([
      draft({
        id: "withdrawal",
        decisionState: "revoked",
        revokes: ["old"],
        acceptanceEvidence: withdrawal,
        evidence: [{ quote: withdrawal }],
      }),
    ]),
    source("2", withdrawal),
  );
  const content = "The old database was PostgreSQL";
  const [result] = await store.publish(
    request([
      draft({
        supports: ["old"],
        decisionState: "revoked",
        decisionMaker: undefined,
        acceptanceEvidence: undefined,
        evidence: [{ quote: content }],
      }),
    ]),
    { ...source("3", content), id: "historical-report" },
  );
  expect(result.id).toBe("old");
  expect(result.decisionState).toBe("revoked");
  expect(result.revokedBy).toBe("withdrawal");
  expect(result.additionalSources).toHaveLength(1);
});
test("semantic publication failures are typed and malformed evidence never throws incidental TypeError", async () => {
  const { KnowledgeValidationError } = await import("../src/knowledge");
  const { store } = await setup();
  for (const evidence of [
    [null],
    [1],
    [{}],
    [{ quote: 12 }],
    [{ quote: "I accept PostgreSQL.", locator: 1 }],
  ]) {
    try {
      await store.publish(
        request([draft({ evidence: evidence as any })]),
        source(),
      );
      throw new Error("expected rejection");
    } catch (error) {
      expect(error).toBeInstanceOf(KnowledgeValidationError);
      expect(error).not.toBeInstanceOf(TypeError);
    }
  }
  await expect(
    store.publish(request([draft({ acceptanceEvidence: 1 as any })]), source()),
  ).rejects.toBeInstanceOf(KnowledgeValidationError);
});

test("Markdown summary preserves user headings that resemble generated evidence sections", async () => {
  const { store } = await setup();
  const body =
    "First paragraph.\n\n## Evidence\n\nA heading inside the summary.\n\nLast paragraph.";
  const [record] = await store.publish(request([draft({ body })]), source());
  const restored = (await store.list("krane")).find((r) => r.id === record.id);
  expect(restored?.body).toBe(body);
});
