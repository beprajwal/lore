import { createHash } from "node:crypto";
import { readFile, realpath, stat } from "node:fs/promises";
import { resolve } from "node:path";
import type { LoreConfig, ResolvedSource, SourceInput } from "./types";
export const MAX_SOURCE_BYTES = 2 * 1024 * 1024;
export const hash = (value: string) =>
  createHash("sha256").update(value).digest("hex");
async function bounded(
  stream: ReadableStream<Uint8Array> | null,
  limit: number,
): Promise<string> {
  if (!stream) return "";
  const reader = stream.getReader();
  const chunks: Uint8Array[] = [];
  let size = 0;
  try {
    while (true) {
      const part = await reader.read();
      if (part.done) break;
      size += part.value.byteLength;
      if (size > limit) throw new Error(`Output exceeds ${limit} byte limit`);
      chunks.push(part.value);
    }
  } finally {
    await reader.cancel().catch(() => {});
  }
  return Buffer.concat(chunks).toString("utf8");
}
export async function runJsonCommand(
  argv: string[],
  input: unknown,
  timeoutMs = 30000,
): Promise<unknown> {
  if (
    !Array.isArray(argv) ||
    !argv.length ||
    argv.some((x) => typeof x !== "string" || !x)
  )
    throw new Error("Reader/extractor must be a nonempty argv array");
  const child = Bun.spawn(argv, {
    stdin: "pipe",
    stdout: "pipe",
    stderr: "pipe",
  });
  let timedOut = false;
  const timer = setTimeout(
    () => {
      timedOut = true;
      child.kill("SIGKILL");
    },
    Math.max(1, timeoutMs),
  );
  try {
    child.stdin.write(JSON.stringify(input));
    child.stdin.end();
    const [out, err, code] = await Promise.all([
      bounded(child.stdout, MAX_SOURCE_BYTES),
      bounded(child.stderr, 16384),
      child.exited,
    ]);
    if (timedOut) throw new Error("Reader/extractor timed out");
    if (code !== 0)
      throw new Error(`Reader/extractor exited ${code}: ${err.slice(0, 1000)}`);
    return JSON.parse(out);
  } catch (error) {
    child.kill("SIGKILL");
    throw error;
  } finally {
    clearTimeout(timer);
  }
}
export async function resolveSource(
  input: SourceInput,
  config: LoreConfig = {},
): Promise<ResolvedSource> {
  if (
    !input ||
    !["note", "file", "url", "session"].includes(input.kind) ||
    typeof input.resource !== "string" ||
    !input.resource.trim()
  )
    throw new Error("Source kind and resource are required");
  if (input.kind !== "note" && input.retention === "original")
    throw new Error(
      "Only brain-owned notes may retain an original; external sources use reference retention",
    );
  let content = input.content,
    title = input.title,
    resource = input.resource,
    externalRevision: string | undefined = undefined;
  if (input.kind === "url") {
    const url = new URL(resource);
    if (
      !["http:", "https:"].includes(url.protocol) ||
      url.username ||
      url.password
    )
      throw new Error(
        "Source URL must use HTTP(S) without embedded credentials",
      );
    url.hash = "";
    resource = url.href;
  }
  if (input.reader) {
    const output = (await runJsonCommand(
      input.reader,
      { ...input, content: undefined },
      config.commandTimeoutMs,
    )) as any;
    if (!output || typeof output.content !== "string")
      throw new Error(
        "Source reader must return JSON {content,title?,revision?}",
      );
    content = output.content;
    title ??= output.title;
    if (output.revision !== undefined && typeof output.revision !== "string")
      throw new Error("Source reader revision must be a string");
    externalRevision = output.revision;
  } else if (input.kind === "file" || input.kind === "session") {
    resource = await realpath(resolve(input.resource));
    if (content === undefined) {
      const s = await stat(resource);
      if (!s.isFile() || s.size > MAX_SOURCE_BYTES)
        throw new Error("Source must be a file within size limit");
      content = await readFile(resource, "utf8");
    }
  } else if (input.kind === "url") {
    const url = new URL(resource);
    if (
      !["http:", "https:"].includes(url.protocol) ||
      url.username ||
      url.password
    )
      throw new Error(
        "Source URL must use HTTP(S) without embedded credentials",
      );
    url.hash = "";
    resource = url.href;
    if (content === undefined) {
      const response = await fetch(resource, {
        signal: AbortSignal.timeout(config.commandTimeoutMs ?? 30000),
      });
      if (!response.ok)
        throw new Error(`Source unavailable: HTTP ${response.status}`);
      content = await bounded(response.body, MAX_SOURCE_BYTES);
    }
  }
  if (typeof content !== "string") throw new Error("Note content is required");
  if (Buffer.byteLength(content) > MAX_SOURCE_BYTES)
    throw new Error("Source exceeds size limit");
  return {
    id: `src_${hash(`${input.kind}:${resource}`).slice(0, 24)}`,
    kind: input.kind,
    resource,
    title: title || resource,
    content,
    revision: hash(content),
    ...(externalRevision ? { providerRevision: externalRevision } : {}),
    observedAt: new Date().toISOString(),
    occurredAt: input.occurredAt,
    retention:
      input.retention ?? (input.kind === "note" ? "original" : "reference"),
  };
}
