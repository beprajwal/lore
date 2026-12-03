import {
  cp,
  mkdir,
  readFile,
  writeFile,
  chmod,
  lstat,
  realpath,
  readdir,
} from "node:fs/promises";
import path from "node:path";
async function canonicalFuture(input: string): Promise<string> {
  try {
    return await realpath(input);
  } catch (error: any) {
    if (error.code !== "ENOENT") throw error;
    const parent = path.dirname(input);
    if (parent === input) throw error;
    return path.join(await canonicalFuture(parent), path.basename(input));
  }
}
async function rejectSymlink(target: string, recursive = false): Promise<void> {
  try {
    const stat = await lstat(target);
    if (stat.isSymbolicLink())
      throw new Error(`Refusing symlink in install destination: ${target}`);
    if (recursive && stat.isDirectory())
      for (const name of await readdir(target))
        await rejectSymlink(path.join(target, name), true);
  } catch (error: any) {
    if (error.code !== "ENOENT") throw error;
  }
}
export type Agent = "claude" | "codex" | "opencode" | "pi";
function quote(value: string): string {
  return `'${value.replaceAll("'", "'\\''")}'`;
}
/** Installs to an explicitly selected root. Does not discover or modify real agent homes. */
export async function installAgent(agent: Agent, destination: string) {
  if (!["claude", "codex", "opencode", "pi"].includes(agent))
    throw new Error("--agent must be claude, codex, opencode, or pi");
  const dest = path.resolve(destination);
  const root = path.resolve(import.meta.dir, "..");
  const resolvedDest = await canonicalFuture(dest),
    resolvedRoot = await realpath(root);
  const inside = path.relative(resolvedRoot, resolvedDest);
  if (
    inside === "" ||
    (!inside.startsWith(`..${path.sep}`) &&
      inside !== ".." &&
      !path.isAbsolute(inside))
  )
    throw new Error(
      "Install destination must be outside the Lore checkout/runtime",
    );
  const runtimeRoot = path.join(dest, "lib", "lore");
  // Refuse existing links at every destination component we may write through.
  const touched = [
    "bin/lore",
    "lib/lore",
    "skills/lore/SKILL.md",
    ...(agent === "claude"
      ? ["commands/lore"]
      : agent === "opencode"
        ? ["commands"]
        : agent === "pi"
          ? ["prompts"]
          : []),
  ];
  await rejectSymlink(dest);
  for (const relative of touched) {
    let current = dest;
    for (const component of relative.split("/")) {
      current = path.join(current, component);
      await rejectSymlink(current);
    }
  }
  for (const subtree of [
    runtimeRoot,
    path.join(dest, "skills/lore"),
    ...(agent === "claude" ? [path.join(dest, "commands/lore")] : []),
  ])
    await rejectSymlink(subtree, true);
  for (const name of ["context", "remember", "capture", "history"])
    if (agent === "opencode" || agent === "pi")
      await rejectSymlink(
        path.join(
          dest,
          agent === "pi" ? "prompts" : "commands",
          `lore-${name}.md`,
        ),
      );
  // Snapshot the runtime: installed launchers do not depend on the original checkout.
  await mkdir(runtimeRoot, { recursive: true });
  for (const entry of ["src", "skills", "commands", "adapters"])
    await cp(path.join(root, entry), path.join(runtimeRoot, entry), {
      recursive: true,
    });
  const launcher = path.join(dest, "bin", "lore");
  await mkdir(path.dirname(launcher), { recursive: true });
  await writeFile(
    launcher,
    `#!/bin/sh\nexec ${quote(process.execPath)} ${quote(path.join(runtimeRoot, "src", "cli.ts"))} "$@"\n`,
  );
  await chmod(launcher, 0o755);
  const skill = path.join(dest, "skills", "lore", "SKILL.md");
  await mkdir(path.dirname(skill), { recursive: true });
  await writeFile(
    skill,
    (
      await readFile(path.join(root, "skills/lore/SKILL.md"), "utf8")
    ).replaceAll("@LORE_BIN@", quote(launcher)),
  );
  const commands: string[] = [];
  for (const name of ["context", "remember", "capture", "history"]) {
    const relative =
      agent === "claude"
        ? `commands/lore/${name}.md`
        : agent === "opencode"
          ? `commands/lore-${name}.md`
          : agent === "pi"
            ? `prompts/lore-${name}.md`
            : undefined;
    if (!relative) continue;
    const output = path.join(dest, relative);
    await mkdir(path.dirname(output), { recursive: true });
    await writeFile(
      output,
      (
        await readFile(path.join(root, `commands/lore/${name}.md`), "utf8")
      ).replaceAll("@LORE_BIN@", quote(launcher)),
    );
    commands.push(output);
  }
  return {
    agent,
    destination: dest,
    launcher,
    skill,
    commands,
    mapping:
      agent === "claude"
        ? "/lore:context"
        : agent === "codex"
          ? "$lore skill"
          : "/lore-context",
  };
}
