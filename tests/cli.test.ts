import { afterEach, expect, test } from "bun:test";
import { mkdtemp, rm, mkdir, symlink } from "node:fs/promises";
import os from "node:os";
import path from "node:path";
const roots: string[] = [];
const cli = path.resolve(import.meta.dir, "../src/cli.ts");
async function temp() {
  const root = await mkdtemp(path.join(os.tmpdir(), "lore-cli-"));
  roots.push(root);
  return root;
}
afterEach(async () => {
  await Promise.all(
    roots.splice(0).map((root) => rm(root, { recursive: true, force: true })),
  );
});
async function run(home: string, args: string[], input?: unknown) {
  const child = Bun.spawn([process.execPath, cli, "--home", home, ...args], {
    stdin: input === undefined ? "ignore" : "pipe",
    stdout: "pipe",
    stderr: "pipe",
  });
  if (input !== undefined) {
    child.stdin!.write(JSON.stringify(input));
    child.stdin!.end();
  }
  const [stdout, stderr, code] = await Promise.all([
    new Response(child.stdout).text(),
    new Response(child.stderr).text(),
    child.exited,
  ]);
  return { stdout, stderr, code };
}
test("help and invalid arguments have deliberate exit semantics", async () => {
  const home = await temp();
  expect((await run(home, ["--help"])).code).toBe(0);
  const invalid = await run(home, ["init"]);
  expect(invalid.code).toBe(1);
  expect(invalid.stderr).toContain("--workspace");
  expect((await run(home, ["unknown"])).code).toBe(1);
});
test("structured record produces pending receipt, processing publishes, context and history are readable", async () => {
  const home = await temp();
  expect((await run(home, ["init", "--workspace", "demo"])).code).toBe(0);
  const request = {
    workspace: "demo",
    source: {
      kind: "note",
      resource: "meeting:1",
      content: "Mira accepted SQLite for the prototype.",
      retention: "original",
    },
    records: [
      {
        kind: "decision",
        title: "Storage",
        body: "Use SQLite for the prototype.",
        evidence: [{ quote: "Mira accepted SQLite for the prototype." }],
        decisionState: "accepted",
        decisionMaker: "Mira",
        acceptanceEvidence: "Mira accepted SQLite for the prototype.",
      },
    ],
  };
  const queued = await run(home, ["record", "--stdin"], request);
  expect(queued.code).toBe(0);
  const receipt = JSON.parse(queued.stdout);
  expect(receipt.state).toBe("pending");
  expect(receipt.recordIds ?? []).toEqual([]);
  const before = await run(home, ["context", "--workspace", "demo", "--json"]);
  expect(JSON.parse(before.stdout).records).toHaveLength(0);
  expect(JSON.parse(before.stdout).warnings.join(" ")).toContain("1 pending");
  const processed = await run(home, ["process"]);
  expect(processed.code).toBe(0);
  const after = await run(home, ["context", "--workspace", "demo", "--json"]);
  const records = JSON.parse(after.stdout).records;
  expect(records).toHaveLength(1);
  const history = await run(home, [
    "history",
    records[0].id,
    "--workspace",
    "demo",
    "--json",
  ]);
  expect(history.code).toBe(0);
  expect(history.stdout).toContain(records[0].id);
});
test("record requires drafts and malformed request shape is rejected", async () => {
  const home = await temp();
  const result = await run(home, ["record", "--stdin"], {
    workspace: "demo",
    source: { kind: "note", resource: "x", content: "hello" },
  });
  expect(result.code).toBe(1);
  expect(result.stderr).toContain("records");
});
test("installer writes only selected destination, native namespaces differ, and launcher runs outside repo", async () => {
  const home = await temp();
  for (const agent of ["claude", "codex", "opencode", "pi"]) {
    const dest = path.join(home, agent);
    const install = await run(home, [
      "install-agent",
      "--agent",
      agent,
      "--dest",
      dest,
    ]);
    expect(install.code).toBe(0);
    expect(
      await Bun.file(path.join(dest, "skills/lore/SKILL.md")).exists(),
    ).toBe(true);
    expect(await Bun.file(path.join(dest, "bin/lore")).exists()).toBe(true);
    if (agent === "claude")
      expect(
        await Bun.file(path.join(dest, "commands/lore/context.md")).exists(),
      ).toBe(true);
    if (agent === "opencode")
      expect(
        await Bun.file(path.join(dest, "commands/lore-context.md")).exists(),
      ).toBe(true);
    if (agent === "codex")
      expect(
        await Bun.file(path.join(dest, "commands/lore/context.md")).exists(),
      ).toBe(false);
    if (agent === "pi")
      expect(
        await Bun.file(path.join(dest, "prompts/lore-context.md")).exists(),
      ).toBe(true);
    const proc = Bun.spawn([path.join(dest, "bin/lore"), "--help"], {
      cwd: os.tmpdir(),
      stdout: "pipe",
      stderr: "pipe",
    });
    expect(await proc.exited).toBe(0);
  }
});
test("a proposed decision stays proposed and temporal uncertainty is visible in text context", async () => {
  const home = await temp();
  const input = {
    workspace: "demo",
    source: {
      kind: "note",
      resource: "meeting:proposal",
      content: "Maybe use Redis?",
    },
    records: [
      {
        kind: "decision",
        title: "Cache option",
        body: "Consider Redis.",
        decisionState: "proposed",
        evidence: [{ quote: "Maybe use Redis?" }],
      },
    ],
  };
  expect((await run(home, ["record", "--stdin"], input)).code).toBe(0);
  await run(home, ["process"]);
  const context = await run(home, ["context", "--workspace", "demo", "--json"]);
  expect(JSON.parse(context.stdout).records[0].decisionState).toBe("proposed");
  const historical = await run(home, [
    "context",
    "--workspace",
    "demo",
    "--as-of",
    "2026-01-01T00:00:00Z",
  ]);
  expect(historical.stdout).toContain("Warning:");
  expect(historical.stdout).toContain("uncertainty");
});
test("lost source access leaves a visible failed job and no invented knowledge", async () => {
  const home = await temp();
  const queued = await run(home, [
    "capture",
    path.join(home, "missing.md"),
    "--workspace",
    "demo",
  ]);
  expect(queued.code).toBe(0);
  const receipt = JSON.parse(queued.stdout);
  expect(receipt.state).toBe("pending");
  const result = await run(home, ["process"]);
  expect(result.code).toBe(0);
  const jobs = JSON.parse(result.stdout);
  expect(jobs[0].state).toBe("failed");
  expect(jobs[0].error).toBeTruthy();
  const status = await run(home, ["status"]);
  expect(JSON.parse(status.stdout).jobs).toContainEqual({
    state: "failed",
    count: 1,
  });
  expect(
    JSON.parse(
      (await run(home, ["context", "--workspace", "demo", "--json"])).stdout,
    ).records,
  ).toEqual([]);
  expect(
    JSON.parse((await run(home, ["retry", receipt.id])).stdout).state,
  ).toBe("pending");
});

test("installer rejects checkout descendants and symlink escape paths before writing", async () => {
  const home = await temp();
  const nested = await run(home, [
    "install-agent",
    "--agent",
    "claude",
    "--dest",
    path.resolve(import.meta.dir, "../nested-install"),
  ]);
  expect(nested.code).toBe(1);
  expect(nested.stderr).toContain("outside");
  const external = path.join(home, "external"),
    dest = path.join(home, "agent");
  await mkdir(external);
  await mkdir(dest);
  await symlink(external, path.join(dest, "lib"));
  const escaped = await run(home, [
    "install-agent",
    "--agent",
    "claude",
    "--dest",
    dest,
  ]);
  expect(escaped.code).toBe(1);
  expect(escaped.stderr).toContain("symlink");
  expect(await Bun.file(path.join(external, "lore/src/cli.ts")).exists()).toBe(
    false,
  );
});

test("validate command checks a generated bundle and reports invalid metadata", async () => {
  const home = await temp();
  await run(home, ["init", "--workspace", "demo"]);
  const valid = await run(home, ["validate", "--workspace", "demo"]);
  expect(valid.code).toBe(0);
  expect(JSON.parse(valid.stdout).errors).toEqual([]);
  await Bun.write(
    path.join(home, "demo", "index.md"),
    '---\nokf_version: "99"\n---\n',
  );
  const invalid = await run(home, ["validate", "--workspace", "demo"]);
  expect(invalid.code).toBe(1);
  expect(JSON.parse(invalid.stdout).errors.join(" ")).toContain("okf_version");
});
