import { afterEach, expect, test } from "bun:test";
import { mkdtemp, mkdir, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { KnowledgeStore } from "../src/knowledge";
import { validateBundle } from "../src/validate";
const homes: string[] = [];
afterEach(async () => {
  await Promise.all(
    homes.splice(0).map((home) => rm(home, { recursive: true, force: true })),
  );
});
async function home() {
  const h = await mkdtemp(path.join(tmpdir(), "lore-validator-"));
  homes.push(h);
  return h;
}
test("generated Lore bundle validates against the OKF 0.3 producer profile", async () => {
  const h = await home();
  const store = new KnowledgeStore(h);
  await store.init("krane");
  await store.publish(
    {
      workspace: "krane",
      source: {
        kind: "note",
        resource: "note:one",
        content: "The service uses queues.",
      },
      records: [
        {
          kind: "fact",
          title: "Queue",
          body: "The service uses queues.",
          evidence: [{ quote: "The service uses queues." }],
        },
      ],
    },
    {
      id: "one",
      kind: "note",
      resource: "note:one",
      title: "Note",
      content: "The service uses queues.",
      revision: "1",
      observedAt: new Date().toISOString(),
      retention: "original",
    },
  );
  const result = await validateBundle(path.join(h, "krane"));
  expect(result.errors).toEqual([]);
  expect(result.concepts).toBe(2);
  expect(result.version).toBe("0.3");
});
test("validator reports malformed lifecycle metadata and dangling claim attribution", async () => {
  const h = await home();
  await writeFile(
    path.join(h, "index.md"),
    '---\nokf_version: "0.3"\n---\n# Bundle\n',
  );
  await writeFile(
    path.join(h, "bad.md"),
    "---\ntype: Decision\nstatus: stable\nsuperseded_by: /missing.md\ngenerated: {by: lore/0.1.0, at: yesterday}\nsources: [{id: duplicate, resource: /one.md}, {id: duplicate, resource: /two.md}]\nx-lore-record: {id: a}\n---\nA claim.[^unknown]\n\n[^unknown]: Missing source\n",
  );
  const report = await validateBundle(h);
  expect(report.errors.join("\n")).toContain("superseded_by");
  expect(report.errors.join("\n")).toContain("generated.at");
  expect(report.errors.join("\n")).toContain("duplicate");
  expect(report.errors.join("\n")).toContain("unknown");
});
test("validator tolerates unknown extensions and flags links without following outside root", async () => {
  const h = await home();
  await writeFile(path.join(h, "index.md"), '---\nokf_version: "0.3"\n---\n');
  await writeFile(
    path.join(h, "fact.md"),
    "---\ntype: Unknown Custom Type\nx-custom: true\nsources: [{resource: /not-written.md}]\n---\n# Custom\n",
  );
  await mkdir(path.join(h, ".hidden"));
  await writeFile(path.join(h, ".hidden", "not-okf.md"), "not a concept");
  const report = await validateBundle(h);
  expect(report.errors).toEqual([]);
  expect(report.concepts).toBe(1);
  expect(report.warnings.join("\n")).toContain("not-written");
});
