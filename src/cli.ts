#!/usr/bin/env bun
import os from "node:os";
import path from "node:path";
import type { CaptureRequest } from "./types.ts";
import { installAgent, type Agent } from "./install.ts";

const help = `Lore — local, source-backed knowledge\n\nGlobal: --home <directory> (or LORE_HOME; default ~/lore)\n\ninit --workspace <name>\ncapture <url-or-file> --workspace <name> [--project <name>]\ncapture --stdin                      JSON CaptureRequest\nrecord --stdin                       JSON CaptureRequest with records\ncontext --workspace <name> [--project <name> --task <text> --budget <tokens> --as-of <ISO> --json]\nhistory <id> --workspace <name> [--json]\nvalidate --workspace <name>         Check the OKF 0.3 producer profile\nstatus | process | daemon [--once] | retry <id>\nservice print                        Print launchd plist; does not install\ninstall-agent --agent claude|codex|opencode|pi --dest <directory>\n\nCapture and record return pending receipts. Run process or daemon to publish.\n`;
const booleanFlags = new Set(["--stdin", "--json", "--once", "--help"]);
const valueFlags = new Set([
  "--home",
  "--workspace",
  "--project",
  "--task",
  "--budget",
  "--as-of",
  "--agent",
  "--dest",
]);
function parse(argv: string[]) {
  const options = new Map<string, string | true>();
  const positional: string[] = [];
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i]!;
    if (booleanFlags.has(arg)) {
      if (options.has(arg)) throw new Error(`Duplicate option: ${arg}`);
      options.set(arg, true);
    } else if (valueFlags.has(arg)) {
      const next = argv[++i];
      if (!next || next.startsWith("--"))
        throw new Error(`Missing value for ${arg}`);
      if (options.has(arg)) throw new Error(`Duplicate option: ${arg}`);
      options.set(arg, next);
    } else if (arg.startsWith("--")) throw new Error(`Unknown option: ${arg}`);
    else positional.push(arg);
  }
  return { options, positional };
}
function homePath(value: string) {
  return path.resolve(
    value === "~"
      ? os.homedir()
      : value.startsWith("~/")
        ? path.join(os.homedir(), value.slice(2))
        : value,
  );
}
async function backlogStatus(home: string) {
  const counts: Record<string, number> = {
    pending: 0,
    processing: 0,
    failed: 0,
  };
  if (!(await Bun.file(path.join(home, "runtime.sqlite")).exists()))
    return { processing: counts, warnings: [] as string[] };
  const { Runtime } = await import("./runtime.ts");
  const runtime = new Runtime(home);
  try {
    for (const job of runtime.jobs())
      if (job.state !== "done")
        counts[job.state] = (counts[job.state] ?? 0) + 1;
    const active = Object.entries(counts).filter(([, count]) => count > 0);
    return {
      processing: counts,
      warnings: active.length
        ? [
            `Processing backlog: ${active.map(([state, count]) => `${count} ${state}`).join(", ")}. Context reflects last published knowledge; use status for details.`,
          ]
        : [],
    };
  } finally {
    runtime.close();
  }
}
function json(value: unknown) {
  console.log(JSON.stringify(value, null, 2));
}
async function main() {
  const { options, positional } = parse(process.argv.slice(2));
  if (options.has("--help") || !positional.length) {
    console.log(help);
    return;
  }
  const command = positional.shift()!;
  const text = (flag: string) =>
    typeof options.get(flag) === "string"
      ? (options.get(flag) as string)
      : undefined;
  const required = (flag: string) => {
    const value = text(flag);
    if (!value?.trim()) throw new Error(`Missing required ${flag}`);
    return value;
  };
  const allowed: Record<string, string[]> = {
    init: ["--workspace"],
    capture: ["--workspace", "--project", "--stdin"],
    record: ["--workspace", "--project", "--stdin"],
    context: [
      "--workspace",
      "--project",
      "--task",
      "--budget",
      "--as-of",
      "--json",
    ],
    history: ["--workspace", "--json"],
    validate: ["--workspace"],
    status: [],
    process: [],
    daemon: ["--once"],
    retry: [],
    service: [],
    "install-agent": ["--agent", "--dest"],
  };
  if (!allowed[command]) throw new Error(`Unknown command: ${command}`);
  for (const flag of options.keys())
    if (flag !== "--home" && !allowed[command]!.includes(flag))
      throw new Error(`Option ${flag} is not supported for ${command}`);
  if (
    [
      "init",
      "context",
      "validate",
      "status",
      "process",
      "install-agent",
    ].includes(command) &&
    positional.length
  )
    throw new Error(`Unexpected argument for ${command}: ${positional[0]}`);
  if (
    command === "daemon" &&
    positional.length &&
    !(positional.length === 1 && positional[0] === "run")
  )
    throw new Error("Usage: lore daemon [--once]");
  const home = homePath(text("--home") ?? process.env.LORE_HOME ?? "~/lore");
  if (command === "install-agent") {
    json(await installAgent(required("--agent") as Agent, required("--dest")));
    return;
  }
  if (command === "service") {
    if (positional.length !== 1 || positional[0] !== "print")
      throw new Error("Usage: lore service print");
    const { buildLaunchdPlist } = await import("./service.ts");
    console.log(
      buildLaunchdPlist(home, path.resolve(Bun.main), process.execPath),
    );
    return;
  }
  if (command === "validate") {
    const workspace = required("--workspace");
    if (
      !/^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$/.test(workspace) ||
      workspace === "operations"
    )
      throw new Error("Invalid workspace");
    const { validateBundle } = await import("./validate.ts");
    const report = await validateBundle(path.join(home, workspace));
    json(report);
    if (report.errors.length) process.exitCode = 1;
    return;
  }
  if (command === "init" || command === "context" || command === "history") {
    const workspace = required("--workspace");
    const { KnowledgeStore } = await import("./knowledge.ts");
    const store = new KnowledgeStore(home);
    if (command === "init") {
      await store.init(workspace);
      json({ workspace, home, initialized: true });
      return;
    }
    if (command === "history") {
      const id = positional[0];
      if (!id || positional.length !== 1)
        throw new Error("Usage: lore history <id> --workspace <name>");
      const result = await store.history(workspace, id);
      for (const warning of (await backlogStatus(home)).warnings)
        console.error(`Warning: ${warning}`);
      if (options.has("--json")) json(result);
      else console.log(JSON.stringify(result, null, 2));
      return;
    }
    const budgetArg = text("--budget");
    const budget = budgetArg === undefined ? undefined : Number(budgetArg);
    if (budget !== undefined && (!Number.isInteger(budget) || budget < 1))
      throw new Error("--budget must be a positive integer");
    const asOf = text("--as-of");
    if (asOf && !Number.isFinite(Date.parse(asOf)))
      throw new Error("--as-of must be a valid date");
    const result = await store.context({
      workspace,
      project: text("--project"),
      task: text("--task"),
      budget,
      asOf,
    });
    const backlog = await backlogStatus(home);
    result.warnings.push(...backlog.warnings);
    if (options.has("--json"))
      json({ ...result, processing: backlog.processing });
    else
      console.log(
        [
          ...result.warnings.map((w) => `Warning: ${w}`),
          result.markdown,
          ...(result.omitted
            ? [`Omitted: ${result.omitted} records within the context budget.`]
            : []),
        ]
          .filter(Boolean)
          .join("\n\n"),
      );
    return;
  }
  if (
    !["capture", "record", "status", "process", "daemon", "retry"].includes(
      command,
    )
  )
    throw new Error(`Unknown command: ${command}`);
  let request: CaptureRequest | undefined;
  if (command === "capture" || command === "record") {
    if (options.has("--stdin")) {
      if (positional.length)
        throw new Error("Use either a source argument or --stdin");
      try {
        request = JSON.parse(await Bun.stdin.text());
      } catch {
        throw new Error("stdin must contain one JSON CaptureRequest");
      }
      if (!request || typeof request !== "object" || Array.isArray(request))
        throw new Error("stdin must contain a JSON CaptureRequest object");
      if (
        !request.workspace ||
        typeof request.workspace !== "string" ||
        !request.source ||
        typeof request.source.resource !== "string"
      )
        throw new Error(
          "CaptureRequest requires workspace and source.resource",
        );
      if (text("--workspace")) request.workspace = required("--workspace");
      if (text("--project")) request.project = text("--project");
    } else {
      if (command === "record")
        throw new Error("record requires --stdin and records");
      const resource = positional[0];
      if (!resource || positional.length !== 1)
        throw new Error("capture requires <url-or-file> or --stdin");
      request = {
        workspace: required("--workspace"),
        project: text("--project"),
        source: {
          kind: /^https?:\/\//i.test(resource) ? "url" : "file",
          resource: /^https?:\/\//i.test(resource)
            ? resource
            : path.resolve(resource),
        },
      };
    }
    if (
      command === "record" &&
      (!Array.isArray(request.records) || !request.records.length)
    )
      throw new Error("record requires non-empty records");
  }
  const { Runtime } = await import("./runtime.ts");
  const runtime = new Runtime(home);
  try {
    if (request) {
      json(runtime.enqueue(request));
      return;
    }
    if (command === "status") {
      json(runtime.status());
      return;
    }
    if (command === "retry") {
      if (positional.length !== 1) throw new Error("retry requires a job id");
      json(runtime.retry(positional[0]!));
      return;
    }
    if (command === "process") {
      json(await runtime.processOnce());
      return;
    }
    if (options.has("--once")) {
      await runtime.poll();
      json(await runtime.processOnce());
      return;
    }
    const abort = new AbortController();
    const stop = () => abort.abort();
    process.on("SIGINT", stop);
    process.on("SIGTERM", stop);
    try {
      await runtime.run(abort.signal);
    } finally {
      process.off("SIGINT", stop);
      process.off("SIGTERM", stop);
    }
  } finally {
    runtime.close();
  }
}
main().catch((error) => {
  console.error(
    `lore: ${error instanceof Error ? error.message : String(error)}`,
  );
  process.exitCode = 1;
});
