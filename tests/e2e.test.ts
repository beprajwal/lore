import { expect, test } from "bun:test";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";

const cli = path.resolve(import.meta.dir, "../src/cli.ts");
async function run(home: string, args: string[], input?: unknown) {
  const proc = Bun.spawn([process.execPath, cli, "--home", home, ...args], {
    stdin: input === undefined ? "ignore" : new Blob([JSON.stringify(input)]),
    stdout: "pipe",
    stderr: "pipe",
  });
  const [out, err, code] = await Promise.all([
    new Response(proc.stdout).text(),
    new Response(proc.stderr).text(),
    proc.exited,
  ]);
  expect({ code, err }).toEqual({ code: 0, err: "" });
  return JSON.parse(out);
}

test("watched source updates reconcile through the real CLI and preserve decision history", async () => {
  const home = await mkdtemp(path.join(tmpdir(), "lore-end-to-end-"));
  try {
    const file = path.join(home, "meeting.txt");
    const extractor = path.join(home, "extractor.ts");
    await writeFile(
      extractor,
      `const input=JSON.parse(await Bun.stdin.text()); const text=input.source.content; const old=input.existingRecords?.find(r=>r.decisionState==='accepted'); console.log(JSON.stringify({records:[{kind:'decision',title:text.includes('Replace')?'Event delivery':'Polling',body:text.includes('Replace')?'Use events for ingestion.':'Use polling for ingestion.',decisionState:'accepted',decisionMaker:'Ada',acceptanceEvidence:text,evidence:[{quote:text}],scope:'ingestion',...(text.includes('Replace')&&old?{supersedes:[old.id]}:{})}]}));`,
    );
    await writeFile(
      path.join(home, "config.json"),
      JSON.stringify({
        extractor: [process.execPath, extractor],
        watches: [
          {
            id: "meetings",
            workspace: "krane",
            project: "ingestion",
            source: { kind: "file", resource: file },
          },
        ],
      }),
    );
    await writeFile(file, "Ada agreed: Use polling for ingestion.");
    await run(home, ["daemon", "--once"]);
    const before = await run(home, [
      "context",
      "--workspace",
      "krane",
      "--project",
      "ingestion",
      "--json",
    ]);
    expect(before.records).toHaveLength(1);
    const original = before.records[0];
    expect(original.decisionState).toBe("accepted");
    expect(before.markdown).toContain("Citation:");
    await writeFile(
      file,
      "Ada agreed: Replace polling with events for ingestion.",
    );
    await run(home, ["daemon", "--once"]);
    const after = await run(home, [
      "context",
      "--workspace",
      "krane",
      "--project",
      "ingestion",
      "--json",
    ]);
    expect(after.records).toHaveLength(1);
    expect(after.records[0].title).toBe("Event delivery");
    const history = await run(home, [
      "history",
      original.id,
      "--workspace",
      "krane",
      "--json",
    ]);
    expect(history).toHaveLength(2);
    expect(history.find((r: any) => r.id === original.id).decisionState).toBe(
      "superseded",
    );
    expect(
      await readFile(path.join(home, "krane", original.source.path), "utf8"),
    ).toContain("Use polling");
    await run(home, ["daemon", "--once"]);
    const repeat = await run(home, [
      "history",
      original.id,
      "--workspace",
      "krane",
      "--json",
    ]);
    expect(repeat).toHaveLength(2);
  } finally {
    await rm(home, { recursive: true, force: true });
  }
});
