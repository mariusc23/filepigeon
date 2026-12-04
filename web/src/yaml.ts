export type Kind = "key" | "string" | "field" | "number" | "literal" | "comment" | "punct" | "plain";

export interface Token {
  kind: Kind;
  text: string;
}

const literal = /^(true|false|null|yes|no|on|off|~)$/i;
const number = /^[-+]?(\d[\d_]*(\.\d+)?|\.\d+)$/;

function stringTokens(text: string, out: Token[], kind: Kind = "string") {
  let at = 0;
  for (const m of text.matchAll(/\{[^{}"']*\}/g)) {
    if (m.index > at) out.push({ kind, text: text.slice(at, m.index) });
    out.push({ kind: "field", text: m[0] });
    at = m.index + m[0].length;
  }
  if (at < text.length) out.push({ kind, text: text.slice(at) });
}

function quoted(line: string, at: number): number {
  const q = line[at];
  let i = at + 1;
  while (i < line.length) {
    if (q === '"' && line[i] === "\\") i += 2;
    else if (line[i] === q && q === "'" && line[i + 1] === "'") i += 2;
    else if (line[i] === q) return i + 1;
    else i++;
  }
  return line.length;
}

function plainEnd(line: string, at: number): number {
  let i = at;
  while (i < line.length) {
    const c = line[i] ?? "";
    if ("{}[],".includes(c)) break;
    if (c === ":" && (i + 1 === line.length || line[i + 1] === " ")) break;
    if (c === "#" && line[i - 1] === " ") break;
    i++;
  }
  while (i > at && line[i - 1] === " ") i--;
  return i;
}

export function tokens(line: string): Token[] {
  const out: Token[] = [];
  let i = 0;
  let lineStart = true;
  while (i < line.length) {
    const c = line[i] ?? "";
    if (c === " " || c === "\t") {
      let j = i;
      while (line[j] === " " || line[j] === "\t") j++;
      out.push({ kind: "plain", text: line.slice(i, j) });
      i = j;
      continue;
    }
    if (c === "#" && (i === 0 || line[i - 1] === " " || line[i - 1] === "\t")) {
      out.push({ kind: "comment", text: line.slice(i) });
      break;
    }
    if (lineStart && c === "-" && (line[i + 1] === " " || i + 1 === line.length)) {
      out.push({ kind: "punct", text: "-" });
      i++;
      continue;
    }
    lineStart = false;
    if ("{}[],".includes(c) || c === ":") {
      out.push({ kind: "punct", text: c });
      i++;
      continue;
    }
    const end = c === '"' || c === "'" ? quoted(line, i) : plainEnd(line, i);
    const text = line.slice(i, Math.max(end, i + 1));
    i += text.length;
    let after = i;
    while (line[after] === " ") after++;
    if (line[after] === ":" && (after + 1 === line.length || line[after + 1] === " ")) {
      out.push({ kind: "key", text });
    } else if (c === '"' || c === "'") {
      stringTokens(text, out);
    } else if (number.test(text)) {
      out.push({ kind: "number", text });
    } else if (literal.test(text)) {
      out.push({ kind: "literal", text });
    } else {
      stringTokens(text, out, "plain");
    }
  }
  return out;
}
