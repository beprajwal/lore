#!/usr/bin/env bun
/** Read Harness through its public executable; never import its code or open its database. */
import { createHash } from "node:crypto";
import os from "node:os";
import path from "node:path";

export async function readHarnessSession(resource: string, command?: string[]) {
  const prefix = "harness://session/";
  if (
    !resource.startsWith(prefix) ||
    !/^[A-Za-z0-9_.:-]+$/.test(resource.slice(prefix.length))
  ) {
    throw new Error("Expected a harness://session/<session-id> resource");
  }
  const id = resource.slice(prefix.length);
  const argv = command ?? [
    process.env.UNIFIED_LOG_BIN ??
      path.join(
        process.env.HARNESS_HOME ?? path.join(os.homedir(), "harness"),
        "bin",
        "unified-log",
      ),
  ];
  if (!argv.length || !argv.every((x) => typeof x === "string" && x.length))
    throw new Error("Harness reader needs a nonempty command argv");
  const child = Bun.spawn([...argv, "load-session", "--session", id], {
    stdout: "pipe",
    stderr: "ignore",
    stdin: "ignore",
  });
  const timer = setTimeout(() => child.kill(), 30_000);
  try {
    const reader = child.stdout.getReader();
    const chunks: Uint8Array[] = [];
    let bytes = 0;
    while (true) {
      const result = await reader.read();
      if (result.done) break;
      bytes += result.value.byteLength;
      if (bytes > 2_000_000) {
        child.kill();
        throw new Error("Harness session exceeds the 2 MB reader limit");
      }
      chunks.push(result.value);
    }
    const status = await child.exited;
    if (status !== 0)
      throw new Error(
        `Harness session reader failed (exit ${status}); check the session ID and executable`,
      );
    const content = Buffer.concat(chunks).toString("utf8");
    if (!content.trim())
      throw new Error("Harness session reader returned no content");
    return {
      content,
      title: `Harness session ${id}`,
      revision: createHash("sha256").update(content).digest("hex"),
    };
  } finally {
    clearTimeout(timer);
  }
}

if (import.meta.main) {
  try {
    const input = JSON.parse(await Bun.stdin.text());
    if (typeof input.resource !== "string")
      throw new Error("Reader input requires resource");
    console.log(JSON.stringify(await readHarnessSession(input.resource)));
  } catch (error) {
    console.error(
      error instanceof Error ? error.message : "Harness reader failed",
    );
    process.exitCode = 1;
  }
}
