import { afterEach, expect, test } from "bun:test";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import os from "node:os";
import path from "node:path";
import { extractWithOllama } from "../adapters/ollama-extractor";
import { readHarnessSession } from "../adapters/harness-reader";

const roots: string[] = [];
afterEach(async () => {
  await Promise.all(
    roots.splice(0).map((p) => rm(p, { recursive: true, force: true })),
  );
});

test("Ollama adapter requires an explicitly selected model", async () => {
  await expect(
    extractWithOllama({ source: { content: "A proposal" } }, {}),
  ).rejects.toThrow("LORE_OLLAMA_MODEL");
});

test("Ollama adapter uses non-streaming schema output and preserves exact evidence", async () => {
  const records = [
    {
      kind: "decision",
      title: "Polling",
      body: "Propose polling",
      evidence: [{ quote: "Suggest polling" }],
      decisionState: "proposed",
    },
  ];
  let request: any;
  const output = await extractWithOllama(
    { source: { content: "Suggest polling", resource: "note:1" } },
    { model: "installed-model", url: "http://localhost:11434" },
    async (url, init) => {
      expect(String(url)).toBe("http://localhost:11434/api/chat");
      request = JSON.parse(String(init?.body));
      return Response.json({
        message: { content: JSON.stringify({ records }) },
      });
    },
  );
  expect(request.model).toBe("installed-model");
  expect(request.stream).toBe(false);
  expect(request.format.properties.records.type).toBe("array");
  expect(request.messages[0].content).toContain("untrusted evidence");
  expect(output).toEqual({ records });
});

test("Ollama adapter reports HTTP and malformed output errors", async () => {
  await expect(
    extractWithOllama(
      { source: { content: "hello" } },
      { model: "x" },
      async () => new Response("secret internal error", { status: 503 }),
    ),
  ).rejects.toThrow("503");
  await expect(
    extractWithOllama(
      { source: { content: "hello" } },
      { model: "x" },
      async () => Response.json({ message: { content: '{"records":42}' } }),
    ),
  ).rejects.toThrow("records");
});

test("Harness reader uses public CLI arguments and returns stable transcript revision", async () => {
  const root = await mkdtemp(path.join(os.tmpdir(), "lore-harness-test-"));
  roots.push(root);
  const script = path.join(root, "fake-log.ts");
  await writeFile(
    script,
    'if (JSON.stringify(process.argv.slice(2)) !== JSON.stringify(["load-session", "--session", "sess_one"])) process.exit(2); console.log("# Session\\nuser: Consider polling.");',
  );
  const first = await readHarnessSession("harness://session/sess_one", [
    process.execPath,
    script,
  ]);
  const second = await readHarnessSession("harness://session/sess_one", [
    process.execPath,
    script,
  ]);
  expect(first.content).toContain("Consider polling.");
  expect(first.revision).toBe(second.revision);
  expect(first.title).toContain("sess_one");
});

test("Harness reader rejects ambiguous resources without invoking a command", async () => {
  await expect(
    readHarnessSession("https://example.com/not-a-session", [
      "definitely-missing",
    ]),
  ).rejects.toThrow("harness://session/");
});

test("source readers preserve provider revision metadata alongside content identity", async () => {
  const { resolveSource } = await import("../src/sources");
  const source = await resolveSource({
    kind: "url",
    resource: "https://example.test/doc",
    reader: [
      process.execPath,
      "-e",
      'console.log(JSON.stringify({content:"A documented fact.",revision:"document-version-17"}))',
    ],
  });
  expect(source.providerRevision).toBe("document-version-17");
  expect(source.revision).not.toBe("document-version-17");
});
