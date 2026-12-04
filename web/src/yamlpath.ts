export const ITEM = "[]";

export interface Cursor {
  // For want "key": the mapping or list item that gets a key. For want
  // "value": the key whose value is at the cursor.
  path: string[];
  want: "key" | "value";
  from: number;
  to: number;
  partial: string;
  // The word after the cursor, so that a key on the cursor shows its doc.
  rest: string;
  flow: boolean;
  template?: { from: number; partial: string };
  // The offset of the "{" before the cursor when the cursor is on the first
  // key of a flow mapping. A plain "{" before a place name opens a flow
  // mapping, so a place replaces the text from here.
  brace?: number;
  siblings: string[];
  indent: number;
  // The cursor is on the line of a key, but at no place that takes a
  // suggestion, such as after a closed flow mapping.
  inert?: boolean;
}

interface Item {
  col: number;
  key?: string;
}

const keyPattern = /^("([^"]*)"|'([^']*)'|[^\s#'"{}[\],][^:#]*?)\s*:(\s|$)/;

function items(line: string): Item[] | null {
  let i = 0;
  while (line[i] === " ") i++;
  if (i === line.length || line[i] === "#") return null;
  const out: Item[] = [];
  while (line[i] === "-" && (line[i + 1] === " " || i + 1 === line.length)) {
    out.push({ col: i });
    i++;
    while (line[i] === " ") i++;
  }
  const m = keyPattern.exec(line.slice(i));
  if (m) out.push({ col: i, key: m[2] ?? m[3] ?? m[1] ?? "" });
  return out;
}

// A list may sit at the indent of its key, so after a dash the parent key
// can be at the same column.
function ancestors(lines: string[], from: number, col: number, afterDash: boolean): string[] {
  const path: string[] = [];
  for (let l = from - 1; l >= 0 && (col > 0 || afterDash); l--) {
    const found = items(lines[l] ?? "");
    if (!found) continue;
    for (let j = found.length - 1; j >= 0; j--) {
      const it = found[j];
      if (!it) continue;
      const parent = it.col < col || (afterDash && it.key !== undefined && it.col === col);
      if (!parent) continue;
      path.unshift(it.key ?? ITEM);
      col = it.col;
      afterDash = it.key === undefined;
    }
  }
  return path;
}

function siblingKeys(lines: string[], at: number, col: number): string[] {
  const keys: string[] = [];
  const scan = (l: number, step: number) => {
    for (; l >= 0 && l < lines.length; l += step) {
      const found = items(lines[l] ?? "");
      if (!found || !found[0]) continue;
      const key = found.find((it) => it.col === col && it.key);
      if (found[0].col < col) {
        if (step < 0 && key?.key) keys.push(key.key);
        return;
      }
      if (key?.key) keys.push(key.key);
    }
  };
  scan(at - 1, -1);
  scan(at + 1, 1);
  return keys;
}

const word = /[\w.*/-]*$/;

function templateAt(token: string, offset: number): Cursor["template"] {
  const open = token.lastIndexOf("{");
  if (open < 0 || token.indexOf("}", open) >= 0) return undefined;
  const partial = token.slice(open + 1);
  if (!/^\w*$/.test(partial)) return undefined;
  return { from: offset + open + 1, partial };
}

function keyPath(lines: string[], l: number, found: Item[]): string[] {
  const first = found[0];
  const dashes = found.filter((it) => it.key === undefined);
  if (!first) return [];
  return [...ancestors(lines, l, first.col, dashes.length > 0), ...dashes.map(() => ITEM), found.at(-1)?.key ?? ""];
}

// openFlow finds a flow collection that an earlier line opened and that is
// still open at the caret. Its lines can look like block keys, so it must
// be found before the block rules apply.
function openFlow(text: string, lines: string[], lineNo: number, caret: number, base: Base): Cursor | null | undefined {
  const indent = /^ */.exec(lines[lineNo] ?? "")?.[0].length ?? 0;
  let start = text.lastIndexOf("\n", caret - 1) + 1;
  for (let l = lineNo - 1; l >= 0; l--) {
    const line = lines[l] ?? "";
    start -= line.length + 1;
    const found = items(line);
    if (!found) continue;
    const lead = found[0]?.col ?? /^ */.exec(line)?.[0].length ?? 0;
    const last = found.at(-1);
    if (last?.key !== undefined) {
      const m = keyPattern.exec(line.slice(last.col));
      const valueCol = last.col + (m?.[0].length ?? 0);
      if (/[[{]/.test(line.slice(valueCol)) && flowCursor(line.slice(valueCol), 0, [], base).open) {
        const scan = flowCursor(text.slice(start + valueCol, caret), start + valueCol, keyPath(lines, l, found), base);
        if (scan.open) return scan.cursor;
      }
      if (lead === 0) return undefined;
    }
    if (lead < indent) return undefined;
  }
  return undefined;
}

export function cursorAt(text: string, caret: number): Cursor | null {
  const lineStart = text.lastIndexOf("\n", caret - 1) + 1;
  let lineEnd = text.indexOf("\n", caret);
  if (lineEnd < 0) lineEnd = text.length;
  const line = text.slice(lineStart, lineEnd);
  const col = caret - lineStart;
  const prefix = line.slice(0, col);
  const lines = text.split("\n");
  const lineNo = text.slice(0, lineStart).split("\n").length - 1;
  const after = /^[\w.-]*/.exec(line.slice(col))?.[0] ?? "";

  const inFlow = openFlow(text, lines, lineNo, caret, { to: caret + after.length, rest: after, indent: 0 });
  if (inFlow !== undefined) return inFlow;

  let i = 0;
  while (prefix[i] === " ") i++;
  const dashes: number[] = [];
  while (prefix[i] === "-" && (prefix[i + 1] === " " || i + 1 === prefix.length)) {
    dashes.push(i);
    i++;
    while (prefix[i] === " ") i++;
  }
  if (prefix.slice(0, i).includes("\t")) return null;
  const contentCol = i;
  const path = [...ancestors(lines, lineNo, dashes[0] ?? contentCol, dashes.length > 0), ...dashes.map(() => ITEM)];
  const rest = prefix.slice(contentCol);
  const base = { to: caret + after.length, rest: after, indent: contentCol };

  const m = keyPattern.exec(rest);
  if (!m) {
    if (rest.includes("#")) return null;
    const quote = rest[0] === '"' || rest[0] === "'";
    const token = quote ? rest.slice(1) : rest;
    const template = templateAt(token, caret - token.length);
    if (!template && !/^[\w.*/-]*$/.test(rest)) return null;
    return {
      ...base,
      path,
      want: "key",
      from: caret - rest.length,
      partial: rest,
      flow: false,
      template,
      siblings: siblingKeys(lines, lineNo, contentCol),
    };
  }
  const key = m[2] ?? m[3] ?? m[1] ?? "";
  const valueStart = lineStart + contentCol + m[0].length;
  return (
    flowCursor(text.slice(valueStart, caret), valueStart, [...path, key], base).cursor ?? {
      ...base,
      path: [...path, key],
      want: "value",
      from: caret,
      to: caret,
      partial: "",
      flow: false,
      siblings: [],
      inert: true,
    }
  );
}

interface Frame {
  open: "{" | "[";
  at: number;
  path: string[];
  keys: string[];
}

type Base = Pick<Cursor, "to" | "rest" | "indent">;

// flowCursor reads the value of a key up to the caret. open is true when a
// flow collection in it is not closed at the caret.
function flowCursor(
  value: string,
  offset: number,
  keyPath: string[],
  base: Base,
): { open: boolean; cursor: Cursor | null } {
  const frames: Frame[] = [];
  let valuePath = keyPath;
  let want: Cursor["want"] = "value";
  let start = 0;
  let quote = "";
  let closed = false;
  for (let i = 0; i < value.length; i++) {
    const c = value[i] ?? "";
    if (quote) {
      if (quote === '"' && c === "\\") i++;
      else if (c === quote) quote = "";
      continue;
    }
    const empty = value.slice(start, i).trim() === "";
    if ((c === '"' || c === "'") && empty) {
      quote = c;
      continue;
    }
    if (c === "#" && (i === 0 || /\s/.test(value[i - 1] ?? ""))) {
      const end = value.indexOf("\n", i);
      if (end < 0) return { open: frames.length > 0, cursor: null };
      value = value.slice(0, i) + " ".repeat(end - i) + value.slice(end);
      i = end - 1;
      continue;
    }
    const top = frames.at(-1);
    if (c === "{" && empty && !closed) {
      frames.push({ open: "{", at: i, path: valuePath, keys: [] });
      want = "key";
      start = i + 1;
    } else if (c === "[" && empty && !closed) {
      valuePath = [...valuePath, ITEM];
      frames.push({ open: "[", at: i, path: valuePath, keys: [] });
      want = "value";
      start = i + 1;
    } else if (c === ":" && top?.open === "{" && want === "key" && /^\s?$/.test(value[i + 1] ?? "")) {
      const key = value.slice(start, i).trim().replace(/^["']|["']$/g, "");
      top.keys.push(key);
      valuePath = [...top.path, key];
      want = "value";
      start = i + 1;
    } else if (c === "," && top) {
      want = top.open === "{" ? "key" : "value";
      valuePath = top.path;
      closed = false;
      start = i + 1;
    } else if ((c === "}" || c === "]") && top) {
      frames.pop();
      closed = true;
      start = i + 1;
    }
  }
  const open = frames.length > 0;
  if (closed) return { open, cursor: null };
  const top = frames.at(-1);
  const raw = value.slice(start);
  const lead = raw.length - raw.trimStart().length;
  let token = raw.slice(lead);
  let tokenOffset = offset + start + lead;
  if (quote) {
    token = token.slice(1);
    tokenOffset++;
  }
  const template = templateAt(token, tokenOffset);
  const partial = word.exec(token)?.[0] ?? "";
  if (!template && (quote || partial.length !== token.length)) return { open, cursor: null };
  const brace = top?.open === "{" && want === "key" && start === top.at + 1 && !quote ? offset + top.at : undefined;
  return {
    open,
    cursor: {
      ...base,
      path: want === "key" && top ? top.path : valuePath,
      want,
      from: offset + value.length - partial.length,
      partial,
      flow: open,
      template,
      brace,
      siblings: top?.keys ?? [],
    },
  };
}

function scalar(s: string): string {
  const t = s.trim();
  const quoted = /^"([^"]*)"|^'([^']*)'/.exec(t);
  if (quoted) return quoted[1] ?? quoted[2] ?? "";
  return t.replace(/(^|\s)#.*$/, "").trim();
}

export function definedNames(text: string, top: string): string[] {
  const lines = text.split("\n");
  const at = lines.findIndex((l) => new RegExp(`^${top}\\s*:`).test(l));
  if (at < 0) return [];
  const open = /^[^:]*:\s*\[/.exec(lines[at] ?? "");
  if (open) {
    const body = [(lines[at] ?? "").slice(open[0].length)];
    for (let l = at + 1; l < lines.length && !/^[^\s\]]/.test(lines[l] ?? ""); l++) body.push(lines[l] ?? "");
    const list = body.map((l) => l.replace(/(^|\s)#.*$/, "")).join("\n");
    return list
      .slice(0, list.includes("]") ? list.indexOf("]") : list.length)
      .split(",")
      .map(scalar)
      .filter(Boolean);
  }
  const out: string[] = [];
  let col = -1;
  for (let l = at + 1; l < lines.length; l++) {
    const line = lines[l] ?? "";
    const found = items(line);
    if (!found) continue;
    const first = found[0];
    if (!first || (first.col === 0 && first.key !== undefined)) break;
    if (col < 0) col = first.col;
    if (first.col !== col) continue;
    if (first.key !== undefined) out.push(first.key);
    else {
      const item = scalar(line.slice(col + 1));
      if (item) out.push(item);
    }
  }
  return out;
}
