import { useEffect, useRef, useState } from "preact/hooks";
import { api, type ApproveResult, type QueueItem } from "../api";
import { Empty, PageHeader, Path, Reasons, Tags } from "../components";
import { Icon } from "../icons";
import { useApp, useCan, useTilde } from "../context";
import { addedTags, base, dir, fileActions, plural, rel, where } from "../format";
import { Tree } from "./Tree";
import s from "./review.module.css";

type Verb = "approve" | "reject";

const foldedKey = "filepigeon.review.folded";

function readFolded(): Set<string> {
  try {
    return new Set(JSON.parse(localStorage.getItem(foldedKey) ?? "[]"));
  } catch {
    return new Set();
  }
}

const destKey = (folder: string, d: Destination) => `${folder}\n${d.key}`;

export function Review({ arg }: { arg: string }) {
  const { queue, status, reload, toast, fail } = useApp();
  const { act } = useCan();
  const tilde = useTilde();
  const [edits, setEdits] = useState<Record<number, string>>({});
  const [editing, setEditing] = useState<number | null>(null);
  const [selected, setSelected] = useState<Set<number>>(new Set());
  const [leaving, setLeaving] = useState<Set<number>>(new Set());
  const [busy, setBusy] = useState(false);
  const deciding = useRef(false);
  const [folded, setFolded] = useState(readFolded);
  const anchor = useRef<number | null>(null);
  const tree = arg === "tree";

  useEffect(() => localStorage.setItem(foldedKey, JSON.stringify([...folded])), [folded]);

  useEffect(() => {
    const ids = new Set(queue.map((it) => it.id));
    setSelected((sel) => new Set([...sel].filter((id) => ids.has(id))));
    setEdits((e) => Object.fromEntries(Object.entries(e).filter(([id]) => ids.has(Number(id)))));
    setLeaving((l) => new Set([...l].filter((id) => ids.has(id))));
  }, [queue]);

  if (queue.length === 0) {
    return (
      <>
        <PageHeader title="Review" />
        <Empty title="Nothing waits for review">
          New files in review folders, and renames that a model proposes, show up here.
        </Empty>
      </>
    );
  }

  const decide = async (verb: Verb, ids: number[]) => {
    if (deciding.current) return;
    deciding.current = true;
    setBusy(true);
    setEditing(null);
    setLeaving(new Set(ids));
    try {
      if (verb === "approve") {
        const names = Object.fromEntries(ids.flatMap((id) => (edits[id] === undefined ? [] : [[String(id), edits[id].trim()]])));
        const res = await api<ApproveResult>("/api/queue/approve", { method: "POST", body: { ids, names } });
        if (res.error) toast(`Applied ${res.done} of ${ids.length}. ${res.error}`, true);
        else toast(`Applied ${plural(res.done, "item", "items")}. Undo it from History.`);
      } else {
        await api("/api/queue/reject", { method: "POST", body: { ids } });
        toast(`Rejected ${plural(ids.length, "item", "items")}.`);
      }
    } catch (err) {
      fail(err);
    }
    await reload();
    deciding.current = false;
    setLeaving(new Set());
    setBusy(false);
  };

  const toggle = (ids: number[], on: boolean) =>
    setSelected((sel) => {
      const next = new Set(sel);
      for (const id of ids) {
        if (on) next.add(id);
        else next.delete(id);
      }
      return next;
    });

  const destOf = (folder: string) => status.folders.find((f) => f.path === folder)?.dest ?? folder;
  const groups = [...Map.groupBy(queue, (it) => it.folder)].map(([folder, items]) => ({
    folder,
    items,
    dests: destinations(items, folder, destOf(folder), status.home),
  }));
  const order = groups.flatMap((g) =>
    folded.has(g.folder)
      ? []
      : g.dests.flatMap((d) => (folded.has(destKey(g.folder, d)) ? [] : d.items.map((it) => it.id))),
  );

  const fold = (key: string) =>
    setFolded((prev) => {
      const next = new Set(prev);
      if (!next.delete(key)) next.add(key);
      return next;
    });

  const check = (id: number, on: boolean, shift: boolean) => {
    const from = anchor.current === null ? -1 : order.indexOf(anchor.current);
    const to = order.indexOf(id);
    if (shift && from >= 0) toggle(order.slice(Math.min(from, to), Math.max(from, to) + 1), on);
    else toggle([id], on);
    anchor.current = id;
  };
  return (
    <>
      <PageHeader
        title="Review"
        lede={
          act ? (
            "Approve to apply. Click a new name to change it. Rejected files stay out of the queue until they change."
          ) : (
            <>
              This web UI can only show the queue. To approve or reject, run <code>filepigeon review</code>.
            </>
          )
        }
        actions={
          <nav class="segmented" aria-label="Layout">
            <a href="#review" aria-current={tree ? undefined : "page"}>
              <Icon name="list" />
              List
            </a>
            <a href="#review/tree" aria-current={tree ? "page" : undefined}>
              <Icon name="tree" />
              Tree
            </a>
          </nav>
        }
      />
      {groups.map(({ folder, items, dests }, gi) => {
        const ids = items.map((it) => it.id);
        const all = ids.every((id) => selected.has(id));
        const shut = folded.has(folder);
        return (
          <section key={folder} class={`frame ${s.group} ${shut ? s.shut : ""}`} aria-label={tilde(folder)}>
            <div class="frame-head">
              {!tree && act && (
                <input
                  type="checkbox"
                  aria-label={`Select every file in ${tilde(folder)}`}
                  checked={all}
                  indeterminate={!all && ids.some((id) => selected.has(id))}
                  onChange={() => toggle(ids, !all)}
                />
              )}
              <button
                type="button"
                class={s.toggle}
                title={tilde(folder)}
                aria-expanded={!shut}
                aria-controls={`review-${gi}`}
                onClick={() => fold(folder)}
              >
                <span class={s.folder}>{base(folder) || folder}</span>
                <span class="badge">{items.length}</span>
                <Icon name="chevron" class={s.chevron} />
              </button>
              <span class={s.spacer} />
              {act && (
                <>
                  <button type="button" class="quiet small" disabled={busy} onClick={() => decide("reject", ids)}>
                    Reject all
                  </button>
                  <button type="button" class="small" disabled={busy} onClick={() => decide("approve", ids)}>
                    <Icon name="check" />
                    Approve all
                  </button>
                </>
              )}
            </div>
            <div id={`review-${gi}`} hidden={folded.has(folder)}>
              {tree ? (
                <Tree items={items} edits={edits} />
              ) : (
                dests.map((d, di) => {
                  const dids = d.items.map((it) => it.id);
                  const dshut = folded.has(destKey(folder, d));
                  return (
                    <div key={d.key} class={s.dest} role="group" aria-label={d.label}>
                      <div class={s.destHead}>
                        <Icon name={d.kind === "trash" ? "trash" : "folder"} class={s.destIcon} />
                        <button
                          type="button"
                          class={s.toggle}
                          aria-expanded={!dshut}
                          aria-controls={`review-${gi}-${di}`}
                          onClick={() => fold(destKey(folder, d))}
                        >
                          <Path path={d.label} class={`${s.destName} ${d.kind === "trash" ? s.toTrash : ""}`} />
                          <span class={s.count}>{d.items.length}</span>
                          <Icon name="chevron" class={s.chevron} />
                        </button>
                        <span class={s.spacer} />
                        {act && (
                          <span class={s.buttons}>
                            <button
                              type="button"
                              class={s.icon}
                              title={`Reject ${plural(dids.length, "file", "files")}`}
                              aria-label={`Reject every file for ${d.label}`}
                              disabled={busy}
                              onClick={() => decide("reject", dids)}
                            >
                              <Icon name="x" />
                            </button>
                            <button
                              type="button"
                              class={`${s.icon} ${s.yes}`}
                              title={`Approve ${plural(dids.length, "file", "files")}`}
                              aria-label={`Approve every file for ${d.label}`}
                              disabled={busy}
                              onClick={() => decide("approve", dids)}
                            >
                              <Icon name="check" />
                            </button>
                          </span>
                        )}
                      </div>
                      <ul class={s.list} id={`review-${gi}-${di}`} hidden={dshut}>
                        {d.items.map((it) => (
                          <Row
                            key={it.id}
                            item={it}
                            folder={folder}
                            checked={selected.has(it.id)}
                            onCheck={(on, shift) => check(it.id, on, shift)}
                            name={edits[it.id]}
                            onName={(name) => setEdits((e) => ({ ...e, [it.id]: name }))}
                            editing={editing === it.id}
                            onEdit={(on) => setEditing(on ? it.id : null)}
                            leaving={leaving.has(it.id)}
                            busy={busy}
                            onDecide={(verb) => decide(verb, [it.id])}
                          />
                        ))}
                      </ul>
                    </div>
                  );
                })
              )}
            </div>
          </section>
        );
      })}
      {!tree && act && selected.size > 0 && (
        <div class={s.bulk}>
          <span>{selected.size} selected</span>
          <button type="button" class="quiet small" onClick={() => setSelected(new Set())}>
            Clear
          </button>
          <button type="button" class="reject small" disabled={busy} onClick={() => decide("reject", [...selected])}>
            Reject
          </button>
          <button type="button" class="approve small" disabled={busy} onClick={() => decide("approve", [...selected])}>
            <Icon name="check" />
            Approve
          </button>
        </div>
      )}
    </>
  );
}

interface Destination {
  key: string;
  label: string;
  kind: "move" | "stay" | "trash";
  items: QueueItem[];
}

const kindOrder = { move: 0, stay: 1, trash: 2 };

function destinations(items: QueueItem[], folder: string, dest: string, home: string): Destination[] {
  const byKey = new Map<string, Destination>();
  for (const it of items) {
    const last = fileActions(it.actions).at(-1);
    const kind = !last ? "stay" : last.kind === "trash" ? "trash" : "move";
    const label =
      kind === "stay"
        ? `Stays in ${base(folder) || folder}`
        : kind === "trash"
          ? "Trash"
          : where(dir(last?.to ?? ""), folder, dest, home);
    const key = `${kind}:${label}`;
    const d = byKey.get(key) ?? { key, label, kind, items: [] };
    d.items.push(it);
    byKey.set(key, d);
  }
  return [...byKey.values()].sort((a, b) => kindOrder[a.kind] - kindOrder[b.kind] || a.label.localeCompare(b.label));
}

interface RowProps {
  item: QueueItem;
  folder: string;
  checked: boolean;
  onCheck(on: boolean, shift: boolean): void;
  name: string | undefined;
  onName(name: string): void;
  editing: boolean;
  onEdit(on: boolean): void;
  leaving: boolean;
  busy: boolean;
  onDecide(verb: Verb): void;
}

function Row({ item, folder, checked, onCheck, name, onName, editing, onEdit, leaving, busy, onDecide }: RowProps) {
  const { status } = useApp();
  const { act } = useCan();
  const [first] = item.actions;
  if (!first) return null;
  const tags = addedTags(item.actions);
  const last = fileActions(item.actions).at(-1);
  const original = base(first.from);
  const moves = last !== undefined && last.kind !== "trash";
  const proposed = moves ? base(last.to ?? "") : "";
  const value = name ?? proposed;
  const edited = value.trim() !== proposed;

  let target = null;
  if (moves && editing) {
    target = <NameInput value={value} original={original} onName={onName} onDone={() => onEdit(false)} />;
  } else if (moves && !act) {
    target = (
      <span class={`${s.fixedName} ${value === original ? s.same : ""}`} title={value}>
        {value === original ? "Same name" : value}
      </span>
    );
  } else if (moves) {
    target = (
      <>
        <button
          type="button"
          class={`${s.name} ${edited ? s.edited : value === original ? s.same : ""}`}
          title={edited ? `Changed from ${proposed}. Click to change it again.` : "Click to change the name"}
          onClick={() => onEdit(true)}
        >
          {value === original && !edited ? "Same name" : value}
        </button>
        {edited && (
          <button type="button" class={s.reset} title="Use the proposed name" onClick={() => onName(proposed)}>
            <Icon name="undo" />
          </button>
        )}
      </>
    );
  }

  return (
    <li class={`${s.item} ${checked ? s.picked : ""} ${leaving ? s.leaving : ""}`}>
      {act ? (
        <input
          type="checkbox"
          class={s.check}
          aria-label={`Select ${original}`}
          checked={checked}
          onMouseDown={(e) => {
            if (e.shiftKey) e.preventDefault();
          }}
          onClick={(e) => onCheck(e.currentTarget.checked, e.shiftKey)}
        />
      ) : (
        <span />
      )}
      <span class={s.file} title={first.from}>
        {rel(first.from, folder, status.home)}
      </span>
      {moves ? <Icon name="arrow" class={s.arrow} /> : <span />}
      <span class={s.target}>{target}</span>
      <span class={s.tags} title={tags.length > 1 ? tags.join(", ") : undefined}>
        <Tags tags={tags} />
      </span>
      <span class={s.why}>
        <Reasons text={(last ?? first).reason} />
      </span>
      {act && (
        <span class={s.buttons}>
          <button
            type="button"
            class={s.icon}
            title="Reject"
            aria-label={`Reject ${original}`}
            disabled={busy}
            onClick={() => onDecide("reject")}
          >
            <Icon name="x" />
          </button>
          <button
            type="button"
            class={`${s.icon} ${s.yes}`}
            title="Approve"
            aria-label={`Approve ${original}`}
            disabled={busy}
            onClick={() => onDecide("approve")}
          >
            <Icon name="check" />
          </button>
        </span>
      )}
      {item.status === "failed" && <div class={s.failed}>Could not apply: {item.error}</div>}
    </li>
  );
}

function NameInput({
  value,
  original,
  onName,
  onDone,
}: {
  value: string;
  original: string;
  onName(name: string): void;
  onDone(): void;
}) {
  const el = useRef<HTMLInputElement>(null);
  const start = useRef(value);
  useEffect(() => {
    const input = el.current;
    if (!input) return;
    input.focus();
    const dot = input.value.lastIndexOf(".");
    input.setSelectionRange(0, dot > 0 ? dot : input.value.length);
  }, []);
  return (
    <input
      ref={el}
      class={s.input}
      value={value}
      aria-label={`New name for ${original}`}
      spellcheck={false}
      onInput={(e) => onName(e.currentTarget.value)}
      onBlur={onDone}
      onKeyDown={(e) => {
        if (e.key === "Enter") onDone();
        if (e.key === "Escape") {
          onName(start.current);
          onDone();
        }
      }}
    />
  );
}
