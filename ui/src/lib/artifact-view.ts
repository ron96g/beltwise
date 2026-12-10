// The schema-driven view model for a structured (JSON) artifact (ADR-0137 §2). It walks the content with the
// ArtifactType's JSON Schema — titles/descriptions as labels, the schema's property order, enums as badges — into a
// small tree the generic renderer draws, so no artifact is shown as raw JSON by default. Pure, so it is unit-testable.

/** A JSON Schema fragment, as much of it as the renderer reads. */
export interface SchemaNode {
  title?: string;
  description?: string;
  type?: string | string[];
  enum?: unknown[];
  const?: unknown;
  properties?: Record<string, SchemaNode>;
  items?: SchemaNode;
  $ref?: string;
  $defs?: Record<string, SchemaNode>;
  definitions?: Record<string, SchemaNode>;
}

export type ViewNode =
  | { kind: "text"; label?: string; description?: string; text: string }
  | { kind: "value"; label?: string; description?: string; value: string }
  | { kind: "enum"; label?: string; description?: string; value: string }
  | { kind: "object"; label?: string; description?: string; fields: ViewNode[] }
  | { kind: "list"; label?: string; description?: string; items: ViewNode[] }
  | { kind: "table"; label?: string; description?: string; columns: { key: string; label: string }[]; rows: Record<string, string>[] }
  | { kind: "cards"; label?: string; description?: string; items: ViewNode[] }
  | { kind: "empty"; label?: string; description?: string };

/** humanize turns a property key into a label: `requiredChanges` → "Required changes", `unit_id` → "Unit id". */
export function humanize(key: string): string {
  const spaced = key
    .replace(/[_-]+/g, " ")
    .replace(/([a-z0-9])([A-Z])/g, "$1 $2")
    .trim()
    .toLowerCase();
  return spaced.charAt(0).toUpperCase() + spaced.slice(1);
}

/** resolveRef follows a local `#/$defs/x` (or `#/definitions/x`) reference against the root schema. */
function resolve(node: SchemaNode | undefined, root: SchemaNode | undefined): SchemaNode | undefined {
  let current = node;
  for (let i = 0; i < 8 && current?.$ref; i++) {
    const m = /^#\/(\$defs|definitions)\/(.+)$/.exec(current.$ref);
    if (!m || !root) return current;
    const defs = m[1] === "$defs" ? root.$defs : root.definitions;
    current = { ...defs?.[m[2]!], title: current.title ?? defs?.[m[2]!]?.title, description: current.description ?? defs?.[m[2]!]?.description };
  }
  return current;
}

const isScalar = (v: unknown) => v === null || ["string", "number", "boolean"].includes(typeof v);

function scalarText(v: unknown): string {
  if (v === null || v === undefined) return "—";
  return String(v);
}

/** buildView walks content with its schema (or none) into a view tree. */
export function buildView(content: unknown, schema?: SchemaNode, label?: string, root: SchemaNode | undefined = schema): ViewNode {
  const s = resolve(schema, root);
  const meta = { label: s?.title ?? label, description: s?.description };
  if (content === null || content === undefined || (Array.isArray(content) && content.length === 0)) {
    return { kind: "empty", ...meta };
  }
  if (s?.enum || s?.const !== undefined) {
    if (isScalar(content)) return { kind: "enum", ...meta, value: scalarText(content) };
  }
  if (typeof content === "string") return { kind: "text", ...meta, text: content };
  if (isScalar(content)) return { kind: "value", ...meta, value: scalarText(content) };
  if (Array.isArray(content)) {
    const itemSchema = resolve(s?.items, root);
    if (content.every(isScalar)) {
      return { kind: "list", ...meta, items: content.map((v) => buildView(v, itemSchema, undefined, root)) };
    }
    const flat = content.every(
      (v) => v && typeof v === "object" && !Array.isArray(v) && Object.values(v as Record<string, unknown>).every(isScalar),
    );
    if (flat) {
      const keys = orderedKeys(content as Record<string, unknown>[], itemSchema);
      if (keys.length <= 6) {
        return {
          kind: "table",
          ...meta,
          columns: keys.map((k) => ({ key: k, label: resolve(itemSchema?.properties?.[k], root)?.title ?? humanize(k) })),
          rows: (content as Record<string, unknown>[]).map((row) =>
            Object.fromEntries(keys.map((k) => [k, k in row ? scalarText(row[k]) : ""])),
          ),
        };
      }
    }
    return { kind: "cards", ...meta, items: content.map((v) => buildView(v, itemSchema, undefined, root)) };
  }
  const obj = content as Record<string, unknown>;
  const keys = orderedKeys([obj], s);
  return {
    kind: "object",
    ...meta,
    fields: keys.map((k) => buildView(obj[k], s?.properties?.[k], humanize(k), root)),
  };
}

/** orderedKeys lists the keys present in the rows: the schema's property order first, then any other key. */
function orderedKeys(rows: Record<string, unknown>[], schema?: SchemaNode): string[] {
  const present = new Set(rows.flatMap((r) => Object.keys(r)));
  const out = Object.keys(schema?.properties ?? {}).filter((k) => present.has(k));
  for (const k of present) if (!out.includes(k)) out.push(k);
  return out;
}

/** parseJSON parses an artifact's content; anything that is not JSON is null (the caller shows it as text). */
export function parseJSON(content: string): unknown | null {
  try {
    return JSON.parse(content);
  } catch {
    return null;
  }
}
