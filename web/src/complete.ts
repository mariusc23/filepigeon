import type { ConfigField, ConfigReference, FieldRef } from "./api";
import { cursorAt, definedNames, ITEM, type Cursor } from "./yamlpath";

export interface Suggestion {
  label: string;
  insert: string;
  detail: string;
  doc: string;
  // The cursor goes this many characters back from the end of insert.
  back?: number;
}

export interface Completion {
  from: number;
  to: number;
  items: Suggestion[];
  focus: string[];
}

export const kindLabel: Record<ConfigField["kind"], string> = {
  object: "mapping",
  map: "named entries",
  list: "list",
  string: "text",
  bool: "true or false",
  duration: "duration",
  strings: "one or a list",
  compare: "comparison",
};

type Node = Pick<ConfigField, "kind" | "doc" | "values" | "ref" | "template" | "place" | "fields">;

export function resolve(ref: ConfigReference, path: string[]): Node | null {
  let node: Node = { kind: "object", doc: "", fields: ref.fields };
  for (const seg of path) {
    if (node.kind === "object") {
      const next: ConfigField | undefined = node.fields?.find((f) => f.key === seg);
      if (!next) return null;
      node = next;
    } else if (node.kind === "map") {
      node = node.fields ? { kind: "object", doc: node.doc, fields: node.fields } : { kind: "string", doc: node.doc };
    } else if ((node.kind === "list" || node.kind === "strings") && seg === ITEM) {
      node = node.fields
        ? { kind: "object", doc: node.doc, fields: node.fields }
        : { kind: "string", doc: node.doc, values: node.values, ref: node.ref, template: node.template };
    } else {
      return null;
    }
  }
  return node;
}

// focusPath drops list items and map entry names, so that the path names a
// field of the reference.
export function focusPath(ref: ConfigReference, path: string[]): string[] {
  const out: string[] = [];
  let fields: ConfigField[] | undefined = ref.fields;
  let inMap = false;
  for (const seg of path) {
    if (seg === ITEM) continue;
    if (inMap) {
      inMap = false;
      continue;
    }
    const f: ConfigField | undefined = fields?.find((x) => x.key === seg);
    if (!f) break;
    out.push(f.key);
    fields = f.fields;
    inMap = f.kind === "map";
  }
  return out;
}

function refNames(ref: ConfigReference, text: string, kind: FieldRef): string[] {
  const names = definedNames(text, kind);
  if (kind === "categories" && names.length === 0) return ref.default_categories;
  return names;
}

function rank(items: Suggestion[], partial: string): Suggestion[] {
  const p = partial.toLowerCase();
  const starts = items.filter((s) => s.label.toLowerCase().startsWith(p));
  const contains = p ? items.filter((s) => !s.label.toLowerCase().startsWith(p) && s.label.toLowerCase().includes(p)) : [];
  return [...starts, ...contains].filter((s) => s.label !== partial);
}

function keyInsert(f: ConfigField, c: Cursor): Pick<Suggestion, "insert" | "back"> {
  if (f.kind === "list" && !f.fields) return { insert: `${f.key}: []`, back: 1 };
  if (c.flow) return { insert: `${f.key}: ` };
  const pad = " ".repeat(c.indent + 2);
  if (f.kind === "list") return { insert: `${f.key}:\n${pad}- ` };
  if ((f.kind === "object" && !f.values) || f.kind === "map") return { insert: `${f.key}:\n${pad}` };
  return { insert: `${f.key}: ` };
}

function placeItems(ref: ConfigReference, node: Node): Suggestion[] {
  return ref.places.map((p) => ({ label: `"{${p.name}}"`, insert: `"{${p.name}}"`, detail: p.dir, doc: node.doc }));
}

function valueItems(ref: ConfigReference, text: string, node: Node): Suggestion[] {
  const out: Suggestion[] = [];
  const seen = new Set<string>();
  const add = (label: string, detail: string) => {
    if (seen.has(label)) return;
    seen.add(label);
    out.push({ label, insert: label, detail, doc: node.doc });
  };
  for (const v of node.values ?? []) add(v, node.ref === "rules" ? "built-in rule" : "value");
  if (node.ref) for (const n of refNames(ref, text, node.ref)) add(n, node.ref.replace(/s$/, ""));
  if (node.kind === "bool") for (const v of ["true", "false"]) add(v, "value");
  if (node.place) out.push(...placeItems(ref, node));
  return out;
}

export function complete(ref: ConfigReference, text: string, caret: number): Completion | null {
  const c = cursorAt(text, caret);
  if (!c) return null;
  const node = resolve(ref, c.path);
  const onKey = c.want === "key" ? [...c.path, c.partial + c.rest] : c.path;
  const exact = focusPath(ref, resolve(ref, onKey) ? onKey : c.path);

  if (c.template) {
    if (!node?.template && !node?.place) return { from: caret, to: caret, items: [], focus: exact };
    const close = /^[}:]/.test(text.slice(c.to)) ? "" : "}";
    const places = node.place
      ? ref.places.map((p) => ({ label: p.name, insert: p.name + close, detail: p.dir, doc: `The ${p.name} folder.` }))
      : [];
    const fields = node.template
      ? ref.placeholders.map((p) => ({
          label: p.name,
          insert: p.name + close,
          detail: p.model ? "model field" : "placeholder",
          doc: p.doc,
        }))
      : [];
    const items = [...places, ...fields];
    return { from: c.template.from, to: c.to, items: rank(items, c.template.partial), focus: exact };
  }
  if (!node || c.inert) return { from: caret, to: caret, items: [], focus: exact };
  if (c.brace !== undefined && node.place && node.kind !== "object") {
    const to = text[c.to] === "}" ? c.to + 1 : c.to;
    return { from: c.brace, to, items: rank(placeItems(ref, node), `"{${c.partial}`), focus: exact };
  }

  let items: Suggestion[] = [];
  if (c.want === "key" && node.kind === "object") {
    items = (node.fields ?? [])
      .filter((f) => !c.siblings.includes(f.key))
      .map((f) => ({
        label: f.key,
        ...(/^\s*:/.test(text.slice(c.to)) ? { insert: f.key } : keyInsert(f, c)),
        detail: kindLabel[f.kind],
        doc: f.doc,
      }));
  } else if (c.want === "value" || node.kind !== "object") {
    items = valueItems(ref, text, node);
    if (node.kind === "list") items = items.map((it) => ({ ...it, insert: `[${it.insert}]` }));
  }
  return { from: c.from, to: c.to, items: rank(items, c.partial), focus: exact };
}
