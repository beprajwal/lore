import { test, expect, afterEach } from "bun:test";
import { mkdtempSync, rmSync, writeFileSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { Runtime } from "../src/runtime";
import { resolveSource } from "../src/sources";
import { extractRecords } from "../src/extractor";
import { buildLaunchdPlist } from "../src/service";
const homes: string[] = [];
const home = () => {
  const p = mkdtempSync(join(tmpdir(), "lore-runtime-"));
  homes.push(p);
  return p;
};
afterEach(() => {
  for (const p of homes.splice(0)) rmSync(p, { recursive: true, force: true });
});
test("source identities are stable while revisions track content and external original copies are rejected", async () => {
  const h = home(),
    path = join(h, "a.txt");
  writeFileSync(path, "first");
  const a = await resolveSource({ kind: "file", resource: path });
  writeFileSync(path, "second");
  const b = await resolveSource({ kind: "file", resource: path });
  expect(a.id).toBe(b.id);
  expect(a.revision).not.toBe(b.revision);
  expect(a.retention).toBe("reference");
  await expect(
    resolveSource({ kind: "file", resource: path, retention: "original" }),
  ).rejects.toThrow("original");
});
test("extractor missing and forged identity output fail visibly", async () => {
  const source = await resolveSource({
    kind: "note",
    resource: "note:test",
    content: "hello",
  });
  const request = {
    workspace: "test",
    source: { kind: "note" as const, resource: "note:test", content: "hello" },
  };
  await expect(extractRecords(request, source, {})).rejects.toThrow(
    "extractor",
  );
  await expect(
    extractRecords(request, source, {
      extractor: [
        process.execPath,
        "-e",
        `console.log(JSON.stringify([{id:'forged',kind:'fact',title:'x',body:'hello',evidence:[{quote:'hello'}]}]))`,
      ],
    }),
  ).rejects.toThrow("id");
});
test("durable queue deduplicates requests, exposes failure, and survives restart", async () => {
  const h = home();
  let r = new Runtime(h);
  const req = {
    workspace: "test",
    source: { kind: "note" as const, resource: "note:test", content: "hello" },
  };
  const a = r.enqueue(req);
  expect(r.enqueue(req).id).toBe(a.id);
  r.close();
  r = new Runtime(h);
  expect(r.jobs()).toHaveLength(1);
  const jobs = await r.processOnce();
  expect(jobs[0]?.state).toBe("failed");
  expect(jobs[0]?.error).toContain("extractor");
  r.close();
});
test("explicit source-only publishing completes once across concurrent workers and erases external capture body", async () => {
  const h = home(),
    p = join(h, "external.txt");
  writeFileSync(p, "external full body");
  const a = new Runtime(h),
    b = new Runtime(h);
  a.enqueue({
    workspace: "test",
    source: { kind: "file", resource: p, content: "external full body" },
    records: [],
  });
  await Promise.all([a.processOnce(), b.processOnce()]);
  expect(a.jobs()).toHaveLength(1);
  expect(a.jobs()[0]?.state).toBe("done");
  expect(a.jobs()[0]?.request.source.content).toBeUndefined();
  a.close();
  b.close();
});
test("polling configured watches persists revision checkpoints and reports unavailable sources", async () => {
  const h = home(),
    p = join(h, "watch.txt");
  writeFileSync(p, "one");
  writeFileSync(
    join(h, "config.json"),
    JSON.stringify({
      watches: [
        { id: "w", workspace: "test", source: { kind: "file", resource: p } },
      ],
    }),
  );
  let r = new Runtime(h);
  await r.poll();
  expect(r.jobs()).toHaveLength(1);
  r.close();
  r = new Runtime(h);
  await r.poll();
  expect(r.jobs()).toHaveLength(1);
  writeFileSync(p, "two");
  await r.poll();
  expect(r.jobs()).toHaveLength(2);
  rmSync(p);
  await r.poll();
  expect(JSON.stringify(r.status())).toContain("unavailable");
  r.close();
});
test("launchd arguments escape XML", () => {
  const xml = buildLaunchdPlist("/tmp/a&b", "/tmp/c<d", "/bin/bun");
  expect(xml).toContain("a&amp;b");
  expect(xml).toContain("c&lt;d");
});
test("extractor timeout is bounded and nonexistent reconciliation targets are rejected", async () => {
  const source = await resolveSource({
    kind: "note",
    resource: "test",
    content: "Alice approved replacement",
  });
  const request = {
    workspace: "test",
    source: {
      kind: "note" as const,
      resource: "test",
      content: source.content,
    },
  };
  await expect(
    extractRecords(request, source, {
      commandTimeoutMs: 20,
      extractor: [process.execPath, "-e", "setTimeout(()=>{},10000)"],
    }),
  ).rejects.toThrow();
  await expect(
    extractRecords(
      request,
      source,
      {
        extractor: [
          process.execPath,
          "-e",
          `console.log(JSON.stringify([{kind:'decision',title:'x',body:'replacement',decisionState:'accepted',decisionMaker:'Alice',acceptanceEvidence:'Alice approved replacement',evidence:[{quote:'Alice approved replacement'}],supersedes:['missing']}]))`,
        ],
      },
      [],
    ),
  ).rejects.toThrow("unknown");
});
test("dead worker recovery preserves live claims and recovers interrupted jobs", async () => {
  const { Database } = await import("bun:sqlite");
  const h = home(),
    r = new Runtime(h);
  const first = r.enqueue({
    workspace: "test",
    source: { kind: "note", resource: "a", content: "one" },
    records: [],
  });
  const second = r.enqueue({
    workspace: "test",
    source: { kind: "note", resource: "b", content: "two" },
    records: [],
  });
  const db = new Database(join(h, "runtime.sqlite"));
  db.query(
    "UPDATE capture_jobs SET state='processing',owner_pid=?,lease_until=0 WHERE id=?",
  ).run(process.pid, first.id);
  db.query(
    "UPDATE capture_jobs SET state='processing',owner_pid=?,lease_until=0 WHERE id=?",
  ).run(2147483647, second.id);
  await r.processOnce();
  expect(r.jobs().find((j) => j.id === first.id)?.state).toBe("processing");
  expect(r.jobs().find((j) => j.id === second.id)?.state).toBe("done");
  db.close();
  r.close();
});
test("configuration and queue inputs reject invalid settings before side effects", () => {
  const h = home();
  writeFileSync(
    join(h, "config.json"),
    JSON.stringify({ pollIntervalMs: "fast", watches: "everything" }),
  );
  const r = new Runtime(h);
  expect(() =>
    r.enqueue({
      workspace: "operations",
      source: { kind: "note", resource: "a", content: "one" },
    }),
  ).toThrow();
  expect(() => r.status()).toThrow("config");
  r.close();
});
test("crash at retry limit becomes terminal failure", async () => {
  const { Database } = await import("bun:sqlite");
  const h = home();
  writeFileSync(join(h, "config.json"), JSON.stringify({ maxAttempts: 1 }));
  const r = new Runtime(h);
  const job = r.enqueue({
    workspace: "test",
    source: { kind: "note", resource: "a", content: "one" },
    records: [],
  });
  const db = new Database(join(h, "runtime.sqlite"));
  db.query(
    "UPDATE capture_jobs SET state='processing',attempts=1,owner_pid=2147483647 WHERE id=?",
  ).run(job.id);
  await r.processOnce();
  expect(r.jobs()[0]?.state).toBe("failed");
  expect(r.jobs()[0]?.attempts).toBe(1);
  db.close();
  r.close();
});
test("forwarded external bodies survive extraction failure and retry until successful publication", async () => {
  const h = home(),
    r = new Runtime(h);
  const content = "Forwarded offline evidence";
  const job = r.enqueue({
    workspace: "test",
    source: { kind: "url", resource: "http://127.0.0.1:1/offline", content },
  });
  await r.processOnce();
  expect(r.jobs()[0]?.state).toBe("failed");
  expect(r.jobs()[0]?.request.source.content).toBe(content);
  writeFileSync(
    join(h, "config.json"),
    JSON.stringify({
      extractor: [
        process.execPath,
        "-e",
        `console.log(JSON.stringify([{kind:'fact',title:'Offline fact',body:'Forwarded evidence exists',evidence:[{quote:'Forwarded offline evidence'}]}]))`,
      ],
    }),
  );
  r.retry(job.id);
  await r.processOnce();
  expect(r.jobs()[0]?.state).toBe("done");
  expect(r.jobs()[0]?.request.source.content).toBeUndefined();
  r.close();
});
test("publication rejection preserves original forwarded content after the extraction checkpoint", async () => {
  const h = home(),
    r = new Runtime(h);
  writeFileSync(
    join(h, "config.json"),
    JSON.stringify({
      extractor: [
        process.execPath,
        "-e",
        `console.log(JSON.stringify([{kind:'fact',title:'Wrong',body:'Unsupported',evidence:[{quote:'not in source'}]}]))`,
      ],
    }),
  );
  r.enqueue({
    workspace: "test",
    source: {
      kind: "url",
      resource: "http://127.0.0.1:1/offline",
      content: "original forwarded body",
    },
  });
  await r.processOnce();
  expect(r.jobs()[0]?.state).toBe("failed");
  expect(r.jobs()[0]?.request.source.content).toBe("original forwarded body");
  expect(r.jobs()[0]?.request.records).toBeUndefined();
  r.close();
});
test("explicit note reference retention is honored and successful direct recapture restores availability", async () => {
  const { KnowledgeStore } = await import("../src/knowledge");
  const h = home(),
    r = new Runtime(h),
    store = new KnowledgeStore(h);
  const source = {
    kind: "note" as const,
    resource: "note:reference",
    content: "a retained quotation and private remainder",
    retention: "reference" as const,
  };
  expect((await resolveSource(source)).retention).toBe("reference");
  const records = [
    {
      kind: "fact" as const,
      title: "Quote",
      body: "Derived fact",
      evidence: [{ quote: "a retained quotation" }],
    },
  ];
  r.enqueue({ workspace: "test", source, records });
  await r.processOnce();
  await store.setSourceAvailability("test", source.resource, "unavailable");
  expect((await store.list("test"))[0]?.source.availability).toBe(
    "unavailable",
  );
  r.enqueue({ workspace: "test", source, records, author: "recapture" });
  await r.processOnce();
  expect((await store.list("test"))[0]?.source.availability).toBe("available");
  expect(
    r.jobs().every((job) => job.request.source.content === undefined),
  ).toBe(true);
  r.close();
});
test("concurrent deliveries of a source revision share one extraction and publication", async () => {
  const { KnowledgeStore } = await import("../src/knowledge");
  const h = home();
  writeFileSync(
    join(h, "extract.ts"),
    `await Bun.stdin.text();await Bun.sleep(50);console.log(JSON.stringify([{kind:'fact',title:crypto.randomUUID(),body:'Same claim',evidence:[{quote:'Same claim'}]}]));`,
  );
  writeFileSync(
    join(h, "config.json"),
    JSON.stringify({ extractor: [process.execPath, join(h, "extract.ts")] }),
  );
  const a = new Runtime(h),
    b = new Runtime(h);
  a.enqueue({
    workspace: "test",
    source: {
      kind: "note",
      resource: "same-revision",
      content: "Same claim",
      title: "delivery one",
    },
  });
  b.enqueue({
    workspace: "test",
    source: {
      kind: "note",
      resource: "same-revision",
      content: "Same claim",
      title: "delivery two",
    },
  });
  await Promise.all([a.processOnce(), b.processOnce()]);
  expect((await new KnowledgeStore(h).list("test")).length).toBe(1);
  expect(a.jobs().every((j) => j.state === "done")).toBe(true);
  expect(a.jobs()[0]?.recordIds).toEqual(a.jobs()[1]?.recordIds);
  a.close();
  b.close();
});
test("extractor permits known revocation/support targets and rejects unknown ones", async () => {
  const source = await resolveSource({
    kind: "note",
    resource: "relations",
    content: "Alice withdrew this decision and reaffirmed the fact",
  });
  const request = {
    workspace: "test",
    source: {
      kind: "note" as const,
      resource: "relations",
      content: source.content,
    },
  };
  const existing = [
    {
      id: "known",
      kind: "fact",
      title: "Fact",
      body: "canonical full body",
      evidence: [],
    },
  ] as any;
  for (const field of ["revokes", "supports"]) {
    const draft = {
      kind: "fact",
      title: "Fact",
      body: "canonical full body",
      evidence: [{ quote: "Alice withdrew this decision" }],
      [field]: ["known"],
    };
    const command = [
      process.execPath,
      "-e",
      `console.log(${JSON.stringify(JSON.stringify([draft]))})`,
    ];
    expect(
      (
        await extractRecords(request, source, { extractor: command }, existing)
      )[0]?.[field as "supports"],
    ).toEqual(["known"]);
    draft[field] = ["unknown"];
    await expect(
      extractRecords(
        request,
        source,
        {
          extractor: [
            process.execPath,
            "-e",
            `console.log(${JSON.stringify(JSON.stringify([draft]))})`,
          ],
        },
        existing,
      ),
    ).rejects.toThrow("unknown");
  }
});
test("dead revision owner recovery reuses checkpointed drafts instead of nondeterministic extraction", async () => {
  const { Database } = await import("bun:sqlite");
  const { hash } = await import("../src/sources");
  const h = home(),
    r = new Runtime(h);
  const request = {
    workspace: "test",
    source: {
      kind: "note" as const,
      resource: "recovered-revision",
      content: "Durable claim",
    },
  };
  const job = r.enqueue(request);
  const source = await resolveSource(request.source);
  const key = hash(
    JSON.stringify({
      workspace: request.workspace,
      source: source.id,
      revision: source.revision,
    }),
  );
  const records = [
    {
      kind: "fact",
      title: "Original extraction",
      body: "Durable claim",
      evidence: [{ quote: "Durable claim" }],
    },
  ];
  const db = new Database(join(h, "runtime.sqlite"));
  db.query(
    "INSERT INTO revision_work(fingerprint,owner,owner_pid,records) VALUES(?,?,?,?)",
  ).run(key, "dead-owner", 2147483647, JSON.stringify(records));
  await r.processOnce();
  expect(r.jobs().find((j) => j.id === job.id)?.state).toBe("done");
  expect(r.jobs()[0]?.request.records?.[0]?.title).toBe("Original extraction");
  expect(
    (
      db
        .query("SELECT owner FROM revision_work WHERE fingerprint=?")
        .get(key) as { owner: null }
    ).owner,
  ).toBeNull();
  db.close();
  r.close();
});
test("repairing an inferred invalid draft allows retry to run the corrected extractor", async () => {
  const h = home(),
    r = new Runtime(h);
  const configure = (quote: string) =>
    writeFileSync(
      join(h, "config.json"),
      JSON.stringify({
        extractor: [
          process.execPath,
          "-e",
          `console.log(${JSON.stringify(JSON.stringify([{ kind: "fact", title: "Fact", body: "Retriable fact", evidence: [{ quote }] }]))})`,
        ],
      }),
    );
  configure("unsupported");
  const job = r.enqueue({
    workspace: "test",
    source: {
      kind: "url",
      resource: "http://127.0.0.1:1/offline",
      content: "actual support",
    },
  });
  await r.processOnce();
  expect(r.jobs()[0]?.state).toBe("failed");
  configure("actual support");
  r.retry(job.id);
  await r.processOnce();
  expect(r.jobs()[0]?.state).toBe("done");
  expect(r.jobs()[0]?.request.records?.[0]?.evidence[0]?.quote).toBe(
    "actual support",
  );
  r.close();
});
test("manual mutable reader recapture observes new revisions and deduplicates unchanged publications", async () => {
  const { KnowledgeStore } = await import("../src/knowledge");
  const h = home();
  writeFileSync(join(h, "body.txt"), "first claim");
  writeFileSync(
    join(h, "reader.ts"),
    `console.log(JSON.stringify({content:await Bun.file(${JSON.stringify(join(h, "body.txt"))}).text()}));`,
  );
  writeFileSync(
    join(h, "config.json"),
    JSON.stringify({
      extractor: [
        process.execPath,
        "-e",
        `const input=await Bun.stdin.json();console.log(JSON.stringify([{kind:'fact',title:input.source.content,body:input.source.content,evidence:[{quote:input.source.content}]}]));`,
      ],
    }),
  );
  const r = new Runtime(h);
  const request = {
    workspace: "test",
    source: {
      kind: "session" as const,
      resource: "reader:mutable",
      reader: [process.execPath, join(h, "reader.ts")],
    },
  };
  const first = r.enqueue(request);
  expect(r.enqueue(request).id).toBe(first.id);
  await r.processOnce();
  writeFileSync(join(h, "body.txt"), "second claim");
  const second = r.enqueue(request);
  expect(second.id).not.toBe(first.id);
  await r.processOnce();
  const third = r.enqueue(request);
  expect(third.id).not.toBe(second.id);
  await r.processOnce();
  expect((await new KnowledgeStore(h).list("test")).length).toBe(2);
  expect(r.jobs().map((j) => j.state)).toEqual(["done", "done", "done"]);
  r.close();
});
test("IO publication failures preserve inferred drafts for retry without rerunning extraction", async () => {
  const h = home(),
    r = new Runtime(h);
  writeFileSync(
    join(h, "config.json"),
    JSON.stringify({
      extractor: [
        process.execPath,
        "-e",
        `await Bun.write(${JSON.stringify(join(h, "test", "facts"))},'temporary IO obstacle');console.log(${JSON.stringify(JSON.stringify([{ kind: "fact", title: "Valid checkpoint", body: "Actual fact", evidence: [{ quote: "Actual fact" }] }]))});`,
      ],
    }),
  );
  const job = r.enqueue({
    workspace: "test",
    source: { kind: "note", resource: "io-retry", content: "Actual fact" },
  });
  await r.processOnce();
  expect(r.jobs()[0]?.state).toBe("failed");
  expect(r.jobs()[0]?.request.records?.[0]?.title).toBe("Valid checkpoint");
  rmSync(join(h, "test", "facts"));
  writeFileSync(
    join(h, "config.json"),
    JSON.stringify({ extractor: [process.execPath, "-e", "process.exit(66)"] }),
  );
  r.retry(job.id);
  await r.processOnce();
  expect(r.jobs()[0]?.state).toBe("done");
  r.close();
});
test("semantic rejection preserves explicitly supplied drafts for deliberate caller correction", async () => {
  const h = home(),
    r = new Runtime(h);
  const records = [
    {
      kind: "fact" as const,
      title: "Explicit",
      body: "A claim",
      evidence: [{ quote: "unsupported quote" }],
    },
  ];
  r.enqueue({
    workspace: "test",
    source: {
      kind: "note",
      resource: "explicit-invalid",
      content: "Actual fact",
    },
    records,
  });
  await r.processOnce();
  expect(r.jobs()[0]?.state).toBe("failed");
  expect(r.jobs()[0]?.request.records).toEqual(records);
  r.close();
});
test("retry after mutable source revision changes cannot publish B under A or return B for A", async () => {
  const { KnowledgeStore } = await import("../src/knowledge");
  const h = home();
  const body = join(h, "body");
  writeFileSync(body, "version A");
  writeFileSync(
    join(h, "reader.ts"),
    `console.log(JSON.stringify({content:await Bun.file(${JSON.stringify(body)}).text()}));`,
  );
  writeFileSync(
    join(h, "config.json"),
    JSON.stringify({
      extractor: [
        process.execPath,
        "-e",
        `console.log(JSON.stringify([{kind:'fact',title:'bad',body:'bad',evidence:[{quote:'invalid quote'}]}]))`,
      ],
    }),
  );
  const r = new Runtime(h);
  const request = {
    workspace: "test",
    source: {
      kind: "url" as const,
      resource: "https://example.test/doc",
      reader: [process.execPath, join(h, "reader.ts")],
    },
  };
  const first = r.enqueue(request);
  await r.processOnce();
  expect(r.jobs()[0]?.state).toBe("failed");
  writeFileSync(body, "version B");
  writeFileSync(
    join(h, "config.json"),
    JSON.stringify({
      extractor: [
        process.execPath,
        "-e",
        `const input=await Bun.stdin.json();console.log(JSON.stringify([{kind:'fact',title:input.source.content,body:input.source.content,evidence:[{quote:input.source.content}]}]));`,
      ],
    }),
  );
  r.retry(first.id);
  await r.processOnce();
  const bIds = r.jobs()[0]?.recordIds;
  writeFileSync(body, "version A");
  const recapture = r.enqueue(request);
  await r.processOnce();
  const aIds = r.jobs().find((j) => j.id === recapture.id)?.recordIds;
  expect(aIds).not.toEqual(bIds);
  const records = await new KnowledgeStore(h).list("test");
  expect(records.find((record) => record.id === aIds?.[0])?.body).toBe(
    "version A",
  );
  expect(records.find((record) => record.id === bIds?.[0])?.body).toBe(
    "version B",
  );
  expect(
    records.find((record) => record.id === aIds?.[0])?.source.revision,
  ).not.toBe(
    records.find((record) => record.id === bIds?.[0])?.source.revision,
  );
  r.close();
});
test("inferred IO checkpoints stay bound to their original revision when a retry observes newer content", async () => {
  const { KnowledgeStore } = await import("../src/knowledge");
  const h = home(),
    body = join(h, "body");
  writeFileSync(body, "version A");
  writeFileSync(
    join(h, "reader.ts"),
    `console.log(JSON.stringify({content:await Bun.file(${JSON.stringify(body)}).text()}));`,
  );
  const hFacts = join(h, "test", "facts");
  const extract = `const input=await Bun.stdin.json();console.log(JSON.stringify([{kind:'fact',title:input.source.content,body:input.source.content,evidence:[{quote:input.source.content}]}]));`;
  writeFileSync(
    join(h, "config.json"),
    JSON.stringify({
      extractor: [
        process.execPath,
        "-e",
        `await Bun.write(${JSON.stringify(hFacts)},'obstacle');${extract}`,
      ],
    }),
  );
  const r = new Runtime(h),
    job = r.enqueue({
      workspace: "test",
      source: {
        kind: "session",
        resource: "changed-io",
        reader: [process.execPath, join(h, "reader.ts")],
      },
    });
  await r.processOnce();
  expect(r.jobs()[0]?.state).toBe("failed");
  expect(r.jobs()[0]?.request.records?.[0]?.body).toBe("version A");
  rmSync(hFacts);
  writeFileSync(body, "version B");
  writeFileSync(
    join(h, "config.json"),
    JSON.stringify({ extractor: [process.execPath, "-e", extract] }),
  );
  r.retry(job.id);
  await r.processOnce();
  expect(r.jobs()[0]?.state).toBe("done");
  expect((await new KnowledgeStore(h).list("test"))[0]?.body).toBe("version B");
  r.close();
});
