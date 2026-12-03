import { readdir, readFile } from "node:fs/promises";
import path from "node:path";
import { frontmatter } from "./okf";

/** Validation of Lore's producer profile over the explicitly pinned OKF 0.3 format. */
export interface BundleValidation {
  version: "0.3";
  concepts: number;
  errors: string[];
  warnings: string[];
}
function timestamp(value: unknown): boolean {
  if (typeof value !== "string") return false;
  return (
    /^\d{4}-\d{2}-\d{2}(?:T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2}))?$/.test(
      value,
    ) && Number.isFinite(Date.parse(value))
  );
}
export async function validateBundle(root: string): Promise<BundleValidation> {
  const base = path.resolve(root);
  const result: BundleValidation = {
    version: "0.3",
    concepts: 0,
    errors: [],
    warnings: [],
  };
  const references: { file: string; target: string }[] = [];
  const known = new Set<string>();
  const error = (file: string, message: string) =>
    result.errors.push(`${file}: ${message}`);
  const warn = (file: string, message: string) =>
    result.warnings.push(`${file}: ${message}`);
  try {
    const index = frontmatter(
      await readFile(path.join(base, "index.md"), "utf8"),
    );
    if (index.okf_version !== "0.3")
      error("index.md", 'Lore requires okf_version: "0.3"');
  } catch {
    error("index.md", "Missing or malformed Lore bundle metadata");
  }
  async function walk(directory: string): Promise<void> {
    for (const entry of await readdir(directory, { withFileTypes: true })) {
      if (entry.name.startsWith(".")) continue;
      const full = path.join(directory, entry.name);
      const name = path.relative(base, full);
      if (entry.isSymbolicLink()) {
        warn(name, "Symbolic link not followed");
        continue;
      }
      if (entry.isDirectory()) {
        await walk(full);
        continue;
      }
      known.add(full);
      if (
        !entry.name.endsWith(".md") ||
        ["index.md", "log.md"].includes(entry.name)
      )
        continue;
      const text = await readFile(full, "utf8");
      if (!text.startsWith("---\n") && !text.startsWith("---\r\n")) {
        warn(name, "Markdown without frontmatter skipped");
        continue;
      }
      let metadata: Record<string, any>;
      try {
        metadata = frontmatter(text);
      } catch {
        error(name, "Invalid frontmatter");
        continue;
      }
      if (metadata.type === undefined) {
        warn(name, "Markdown without type skipped");
        continue;
      }
      if (typeof metadata.type !== "string" || !metadata.type.trim()) {
        error(name, "type must be a nonempty string");
        continue;
      }
      result.concepts++;
      for (const key of ["title", "description", "resource"])
        if (metadata[key] !== undefined && typeof metadata[key] !== "string")
          error(name, `${key} must be a string`);
      if (
        metadata.tags !== undefined &&
        (!Array.isArray(metadata.tags) ||
          !metadata.tags.every((t: unknown) => typeof t === "string"))
      )
        error(name, "tags must be a string array");
      if (
        metadata.status !== undefined &&
        !["draft", "stable", "deprecated"].includes(metadata.status)
      )
        warn(
          name,
          `Unknown status ${String(metadata.status)}; not current knowledge`,
        );
      if (metadata.superseded_by !== undefined) {
        if (metadata.status !== "deprecated")
          error(name, "superseded_by requires status: deprecated");
        if (typeof metadata.superseded_by !== "string")
          error(name, "superseded_by must be a path");
        else references.push({ file: full, target: metadata.superseded_by });
      }
      if (metadata.generated !== undefined) {
        if (
          !metadata.generated ||
          typeof metadata.generated.by !== "string" ||
          !metadata.generated.by.trim()
        )
          error(name, "generated.by is required");
        if (
          metadata.generated?.at !== undefined &&
          !timestamp(metadata.generated.at)
        )
          error(name, "generated.at must be an RFC 3339 timestamp");
      }
      if (metadata.verified !== undefined) {
        for (const event of Array.isArray(metadata.verified)
          ? metadata.verified
          : [metadata.verified]) {
          if (!event || typeof event.by !== "string" || !timestamp(event.at))
            error(name, "verified events require by and at");
          else if (
            metadata.generated?.at &&
            Date.parse(event.at) < Date.parse(metadata.generated.at)
          )
            warn(name, "Verification predates latest meaningful change");
        }
      }
      if (metadata.stale_after != null && !timestamp(metadata.stale_after))
        error(name, "stale_after must be an RFC 3339 timestamp");
      const ids = new Set<string>();
      if (metadata.sources !== undefined) {
        if (!Array.isArray(metadata.sources))
          error(name, "sources must be an array");
        else
          for (const source of metadata.sources) {
            if (
              !source ||
              typeof source.resource !== "string" ||
              !source.resource.trim()
            ) {
              error(name, "Each source requires resource");
              continue;
            }
            if (source.id !== undefined) {
              if (typeof source.id !== "string" || !source.id)
                error(name, "Source id must be a nonempty string");
              else if (ids.has(source.id))
                error(name, `Duplicate source id ${source.id}`);
              else ids.add(source.id);
            }
            if (
              source.last_modified !== undefined &&
              !timestamp(source.last_modified)
            )
              error(name, "Source last_modified must be an RFC 3339 timestamp");
            if (
              source.resource.startsWith("/") ||
              source.resource.startsWith("./") ||
              source.resource.startsWith("../")
            )
              references.push({ file: full, target: source.resource });
          }
      }
      // Lore claims join footnote labels to their source IDs; originals may contain arbitrary user Markdown.
      if (metadata["x-lore-record"]) {
        const body = text.replace(/^---\r?\n[\s\S]*?\r?\n---\r?\n?/, "");
        const labels = new Set(
          [...body.matchAll(/\[\^([^\]]+)\]/g)].map((m) => m[1]),
        );
        for (const label of labels)
          if (!ids.has(label))
            error(name, `Claim attribution ${label} has no matching source id`);
      }
    }
  }
  try {
    await walk(base);
  } catch (e) {
    error("bundle", e instanceof Error ? e.message : "Cannot read bundle");
  }
  for (const reference of references) {
    let target: string;
    try {
      const value = decodeURIComponent(reference.target.split("#")[0]);
      target = value.startsWith("/")
        ? path.resolve(base, "." + value)
        : path.resolve(path.dirname(reference.file), value);
    } catch {
      error(path.relative(base, reference.file), "Malformed path encoding");
      continue;
    }
    const relative = path.relative(base, target);
    if (relative.startsWith("..") || path.isAbsolute(relative)) {
      warn(
        path.relative(base, reference.file),
        `External file reference not followed: ${reference.target}`,
      );
      continue;
    }
    if (!known.has(target))
      warn(
        path.relative(base, reference.file),
        `Unresolved reference: ${reference.target}`,
      );
  }
  return result;
}
