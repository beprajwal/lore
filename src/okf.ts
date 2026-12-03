import { createHash } from "node:crypto";
import { YAML } from "bun";
import type { KnowledgeRecord } from "./types";
/** OKF 0.3: only type is mandatory; decision states remain Lore extensions. */
export function document(
  metadata: Record<string, unknown>,
  body: string,
): string {
  return `---\n${YAML.stringify(metadata, null, 2).trimEnd()}\n---\n${body}\n`;
}
export function frontmatter(text: string): Record<string, any> {
  const match = /^---\r?\n([\s\S]*?)\r?\n---(?:\r?\n|$)/.exec(text);
  if (!match) throw new Error("Missing OKF frontmatter");
  const value = YAML.parse(match[1]);
  if (!value || typeof value !== "object")
    throw new Error("Invalid OKF frontmatter");
  return value as Record<string, any>;
}
export function recordDocument(record: KnowledgeRecord): string {
  const retired =
    record.decisionState === "superseded" || record.decisionState === "revoked";
  const { body, ...metadata } = record;
  const contributions = [
    { source: record.source, evidence: record.evidence },
    ...(record.additionalSources ?? []),
  ].map((entry) => ({
    ...entry,
    citation: `e-${createHash("sha256").update(entry.source.path).digest("hex").slice(0, 24)}`,
  }));
  return document(
    {
      type: record.kind[0].toUpperCase() + record.kind.slice(1),
      title: record.title,
      generated: { by: "lore/0.1.0", at: record.generatedAt },
      status: retired
        ? "deprecated"
        : record.decisionState === "proposed"
          ? "draft"
          : "stable",
      sources: contributions.map(({ source, citation }) => ({
        id: citation,
        resource: `/${source.path}`,
        title: source.title,
      })),
      ...(record.supersededBy
        ? { superseded_by: `/decisions/${record.supersededBy}.md` }
        : {}),
      "x-lore-record": metadata,
    },
    `# ${record.title}\n\n## Summary\n\n${body}\n\n## Evidence\n\nSupported by ${contributions.map((e) => `[^${e.citation}]`).join(", ")}.\n\n${contributions.map(({ evidence, citation, source }) => `${evidence.map((e) => `> ${e.quote.replaceAll("\n", "\n> ")}`).join("\n\n")}\n\n[^${citation}]: [${source.title}](/${source.path}), revision ${source.revision}`).join("\n\n")}`,
  );
}
