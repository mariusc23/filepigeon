import type { Action } from "./api";

export function tilde(p: string, home: string): string {
  if (home && (p === home || p.startsWith(home + "/"))) return "~" + p.slice(home.length);
  return p;
}

export function rel(p: string, base: string, home: string): string {
  if (base && p.startsWith(base + "/")) return p.slice(base.length + 1);
  return tilde(p, home);
}

export const base = (p: string) => p.slice(p.lastIndexOf("/") + 1);
export const dir = (p: string) => p.slice(0, p.lastIndexOf("/"));

export function ago(iso: string): string {
  const t = Date.parse(iso);
  if (!t || t < 0) return "never";
  const s = Math.round((Date.now() - t) / 1000);
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.round(s / 60)} min ago`;
  if (s < 86400) return `${Math.round(s / 3600)} h ago`;
  return new Date(t).toLocaleDateString(undefined, { month: "short", day: "numeric" });
}

export const when = (iso: string) =>
  new Date(iso).toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });

export const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;

export interface Why {
  kind: "rule" | "model";
  name: string;
  cached: boolean;
}

export function reasons(text = ""): Why[] {
  return text
    .split("; ")
    .filter(Boolean)
    .map((part) => {
      const cached = part.endsWith(" (cached)");
      const words = (cached ? part.slice(0, -" (cached)".length) : part).split(" ");
      return { kind: words[0] === "llm" ? "model" : "rule", name: words.slice(1).join(" "), cached };
    });
}

export const fileActions = (actions: Action[]) => actions.filter((a) => a.kind !== "tag");
export const addedTags = (actions: Action[]) => actions.flatMap((a) => (a.kind === "tag" ? (a.tags ?? []) : []));

export function where(path: string, folder: string, dest: string, home: string): string {
  if (path === folder) return ".";
  if (path.startsWith(folder + "/")) return path.slice(folder.length + 1);
  if (path === dest) return base(dest);
  if (path.startsWith(dest + "/")) return `${base(dest)}/${path.slice(dest.length + 1)}`;
  return tilde(path, home);
}

const serverNames: Record<string, string> = {
  lmstudio: "LM Studio",
  ollama: "Ollama",
  apple: "Apple on-device model",
};

export const serverName = (name: string) => serverNames[name] ?? name;
