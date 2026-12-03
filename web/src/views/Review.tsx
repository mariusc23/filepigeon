import { useEffect, useState } from "preact/hooks";
import { api, type ApproveResult, type QueueItem } from "../api";
import { Empty, PageHeader, Path, Reasons, Tags } from "../components";
import { Icon } from "../icons";
import { useApp, useTilde } from "../context";
import { addedTags, base, dir, fileActions, plural, rel, where } from "../format";
import { Tree } from "./Tree";
import s from "./review.module.css";

type Verb = "approve" | "reject";

export function Review({ arg }: { arg: string }) {
  const { queue, reload, toast, fail } = useApp();
  const tilde = useTilde();
  const [edits, setEdits] = useState<Record<number, string>>({});
  const [selected, setSelected] = useState<Set<number>>(new Set());
  const [leaving, setLeaving] = useState<Set<number>>(new Set());
  const tree = arg === "tree";

  useEffect(() => {
    const ids = new Set(queue.map((it) => it.id));
    setSelected((sel) => new Set([...sel].filter((id) => ids.has(id))));
    setEdits((e) => Object.fromEntries(Object.entries(e).filter(([id]) => ids.has(Number(id)))));
    setLeaving(new Set());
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
      setLeaving(new Set());
    }
    await reload();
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

  const busy = leaving.size > 0;
  const groups = Map.groupBy(queue, (it) => it.folder);
  return (
    <>
      <PageHeader
        title="Review"
        lede="Approve to apply. You can change a proposed name before you approve it. Rejected files stay out of the queue until they change."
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
      {[...groups].map(([folder, items]) => {
        const ids = items.map((it) => it.id);
        if (tree) {
          return (
            <section key={folder} class={`frame ${s.group}`} aria-label={tilde(folder)}>
              <div class="frame-head">
                <Path path={tilde(folder)} class={s.folder} />
                <button type="button" class="reject small" disabled={busy} onClick={() => decide("reject", ids)}>
                  Reject all
                </button>
                <button type="button" class="approve small" disabled={busy} onClick={() => decide("approve", ids)}>
                  <Icon name="check" />
                  Approve all
                </button>
              </div>
              <Tree items={items} edits={edits} />
            </section>
          );
        }
        const all = ids.every((id) => selected.has(id));
        return (
          <section key={folder} class={`frame ${s.group}`} aria-label={tilde(folder)}>
            <div class="frame-head">
              <input
                type="checkbox"
                aria-label={`Select every file in ${tilde(folder)}`}
                checked={all}
                indeterminate={!all && ids.some((id) => selected.has(id))}
                onChange={() => toggle(ids, !all)}
              />
              <Path path={tilde(folder)} class={s.folder} />
              <span class="badge">{items.length}</span>
            </div>
            <ul class="rows">
              {items.map((it) => (
                <Item
                  key={it.id}
                  item={it}
                  folder={folder}
                  checked={selected.has(it.id)}
                  onCheck={(on) => toggle([it.id], on)}
                  name={edits[it.id]}
                  onName={(name) => setEdits((e) => ({ ...e, [it.id]: name }))}
                  leaving={leaving.has(it.id)}
                  busy={busy}
                  onDecide={(verb) => decide(verb, [it.id])}
                />
              ))}
            </ul>
          </section>
        );
      })}
      {!tree && selected.size > 0 && (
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

interface ItemProps {
  item: QueueItem;
  folder: string;
  checked: boolean;
  onCheck(on: boolean): void;
  name: string | undefined;
  onName(name: string): void;
  leaving: boolean;
  busy: boolean;
  onDecide(verb: Verb): void;
}

function Item({ item, folder, checked, onCheck, name, onName, leaving, busy, onDecide }: ItemProps) {
  const { status } = useApp();
  const home = status.home;
  const dest = status.folders.find((f) => f.path === folder)?.dest ?? folder;
  const [first] = item.actions;
  if (!first) return null;
  const files = fileActions(item.actions);
  const tags = addedTags(item.actions);
  const last = files.at(-1);
  const original = base(first.from);
  const proposed = last && last.kind !== "trash" ? base(last.to ?? "") : "";
  const value = name ?? proposed;

  let target;
  if (!last) {
    target = (
      <>
        Add <Tags tags={tags} />
      </>
    );
  } else if (last.kind === "trash") {
    target = (
      <span class={s.trash}>
        <Icon name="trash" />
        Move to Trash
      </span>
    );
  } else {
    const edited = value.trim() !== proposed;
    target = (
      <>
        <Icon name="arrow" />
        <label class={`${s.field} ${edited ? s.edited : ""}`}>
          <Path path={`${where(dir(last.to ?? ""), folder, dest, home)}/`} class={s.prefix} />
          <input
            class={s.name}
            value={value}
            aria-label={`New name for ${original}`}
            spellcheck={false}
            onInput={(e) => onName(e.currentTarget.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !busy) onDecide("approve");
              if (e.key === "Escape") onName(proposed);
            }}
          />
          {edited && (
            <button type="button" class={s.reset} title="Use the proposed name" onClick={() => onName(proposed)}>
              <Icon name="undo" />
            </button>
          )}
        </label>
        {tags.length > 0 && <Tags tags={tags} />}
      </>
    );
  }

  return (
    <li class={`${s.item} ${checked ? s.picked : ""} ${leaving ? s.leaving : ""}`}>
      <input
        type="checkbox"
        aria-label={`Select ${original}`}
        checked={checked}
        onChange={(e) => onCheck(e.currentTarget.checked)}
      />
      <div class={s.main}>
        <div class={s.from}>{rel(first.from, folder, home)}</div>
        <div class={s.to}>{target}</div>
      </div>
      <div class={s.actions}>
        <button type="button" class="reject small" disabled={busy} onClick={() => onDecide("reject")}>
          Reject
        </button>
        <button type="button" class="approve small" disabled={busy} onClick={() => onDecide("approve")}>
          Approve
        </button>
      </div>
      <div class={s.meta}>
        <Reasons text={(last ?? first).reason} />
      </div>
      {item.status === "failed" && <div class={s.failed}>Could not apply: {item.error}</div>}
    </li>
  );
}
