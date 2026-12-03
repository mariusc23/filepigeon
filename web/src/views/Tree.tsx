import type { QueueItem } from "../api";
import { Tags } from "../components";
import { useTilde } from "../context";
import { addedTags, base, dir, fileActions } from "../format";
import { Icon } from "../icons";
import s from "./tree.module.css";

type Change = "removed" | "added" | "tagged";

interface Leaf {
  path: string;
  change: Change;
  tags: string[];
  note: string;
}

interface Node {
  name: string;
  children: Map<string, Node>;
  leaf?: Leaf;
  added: number;
  removed: number;
}

function leaves(item: QueueItem, edit: string | undefined): Leaf[] {
  const [first] = item.actions;
  if (!first) return [];
  const tags = addedTags(item.actions);
  const last = fileActions(item.actions).at(-1);
  if (!last) return [{ path: first.from, change: "tagged", tags, note: "" }];
  if (last.kind === "trash") return [{ path: first.from, change: "removed", tags: [], note: "to Trash" }];
  const to = `${dir(last.to ?? "")}/${edit?.trim() || base(last.to ?? "")}`;
  if (to === first.from) return [{ path: first.from, change: "tagged", tags, note: "" }];
  const added: Leaf = { path: to, change: "added", tags, note: `from ${base(first.from)}` };
  if (first.kind === "copy") return [{ ...added, note: `copy of ${base(first.from)}` }];
  return [{ path: first.from, change: "removed", tags: [], note: "" }, added];
}

function commonDir(paths: string[]): string {
  const split = paths.map((p) => dir(p).split("/"));
  const [head = []] = split;
  let n = head.length;
  for (const parts of split) {
    let i = 0;
    while (i < n && parts[i] === head[i]) i++;
    n = i;
  }
  return head.slice(0, n).join("/") || "/";
}

function build(all: Leaf[], root: string): Node {
  const top: Node = { name: "", children: new Map(), added: 0, removed: 0 };
  const prefix = root === "/" ? "/" : `${root}/`;
  for (const leaf of all) {
    const parts = leaf.path.slice(prefix.length).split("/");
    let node = top;
    for (const part of parts) {
      if (leaf.change === "added") node.added++;
      if (leaf.change === "removed") node.removed++;
      let next = node.children.get(part);
      if (!next) {
        next = { name: part, children: new Map(), added: 0, removed: 0 };
        node.children.set(part, next);
      }
      node = next;
    }
    node.leaf = leaf;
  }
  return top;
}

function compact(node: Node): Node {
  let n = node;
  while (!n.leaf && n.children.size === 1) {
    const [only] = n.children.values();
    if (!only || only.leaf) break;
    n = { ...only, name: `${n.name}/${only.name}` };
  }
  return n;
}

const sorted = (node: Node) =>
  [...node.children.values()].sort((a, b) => Number(!!a.leaf) - Number(!!b.leaf) || a.name.localeCompare(b.name));

const sign: Record<Change, string> = { removed: "−", added: "+", tagged: "~" };

function Branch({ node }: { node: Node }) {
  return (
    <ul class={s.list}>
      {sorted(node).map((child) => {
        const n = child.leaf ? child : compact(child);
        const leaf = n.leaf;
        return (
          <li key={n.name}>
            {leaf ? (
              <div class={`${s.row} ${s[leaf.change]}`}>
                <span class={s.sign} aria-hidden="true">
                  {sign[leaf.change]}
                </span>
                <span class={s.file}>{n.name}</span>
                {leaf.tags.length > 0 && <Tags tags={leaf.tags} />}
                {leaf.note && <span class={s.note}>{leaf.note}</span>}
              </div>
            ) : (
              <div class={s.row}>
                <Icon name="folder" class={s.icon} />
                <span class={s.dirName}>{n.name}/</span>
                <span class={s.counts}>
                  {n.added > 0 && <span class={s.added}>+{n.added}</span>}
                  {n.removed > 0 && <span class={s.removed}>−{n.removed}</span>}
                </span>
              </div>
            )}
            {!leaf && <Branch node={n} />}
          </li>
        );
      })}
    </ul>
  );
}

export function Tree({ items, edits }: { items: QueueItem[]; edits: Record<number, string> }) {
  const tilde = useTilde();
  const all = items.flatMap((it) => leaves(it, edits[it.id]));
  const root = commonDir(all.map((l) => l.path));
  return (
    <div class={s.tree}>
      <div class={`${s.row} ${s.root}`}>
        <Icon name="folder" class={s.icon} />
        <span class={s.dirName}>{tilde(root)}/</span>
      </div>
      <Branch node={build(all, root)} />
    </div>
  );
}
