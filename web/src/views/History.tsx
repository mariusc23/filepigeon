import { useEffect, useState } from "preact/hooks";
import { api, type Entry, type PlanSummary, type UndoResult } from "../api";
import { Empty, PageHeader, Tags } from "../components";
import { Icon } from "../icons";
import { useApp, useTilde } from "../context";
import { base, dir, plural, rel, when } from "../format";
import s from "./history.module.css";

function useFetch<T>(path: string, initial: T, enabled = true): T {
  const { tick, fail } = useApp();
  const [data, setData] = useState<T>(initial);
  useEffect(() => {
    if (!enabled) return;
    let current = true;
    api<T>(path).then(
      (d) => current && setData(d),
      (err) => current && fail(err),
    );
    return () => {
      current = false;
    };
  }, [path, tick, enabled, fail]);
  return data;
}

export function History() {
  const plans = useFetch<PlanSummary[] | null>("/api/history?limit=100", null);
  const header = (
    <PageHeader title="History" lede="Each entry is one batch of changes. Undo puts the files back where they were." />
  );
  if (plans === null) return header;
  if (plans.length === 0) {
    return (
      <>
        {header}
        <Empty title="Nothing applied yet">Every change filepigeon makes shows up here, and you can undo it.</Empty>
      </>
    );
  }
  return (
    <>
      {header}
      <ul class="frame rows">
        {plans.map((p) => (
          <Plan key={p.id} plan={p} />
        ))}
      </ul>
    </>
  );
}

function Plan({ plan: p }: { plan: PlanSummary }) {
  const { reload, toast, fail } = useApp();
  const [open, setOpen] = useState(false);
  const entries = useFetch<Entry[] | null>(`/api/history/${encodeURIComponent(p.id)}`, null, open);
  const undone = p.reverted === p.actions;
  const state = undone ? "Undone" : p.reverted ? `${p.reverted} undone` : "";

  const undo = async () => {
    if (!confirm("Put the files of this batch back where they were?")) return;
    try {
      const res = await api<UndoResult>(`/api/history/${encodeURIComponent(p.id)}/undo`, { method: "POST" });
      if (res.error) toast(`Undid ${res.reverted}. ${res.error}`, true);
      else toast(`Undid ${plural(res.reverted, "change", "changes")}.`);
    } catch (err) {
      fail(err);
    }
    reload();
  };

  return (
    <li>
      <details class={s.plan} onToggle={(e) => setOpen(e.currentTarget.open)}>
        <summary>
          <Icon name="chevron" />
          <span class={s.when}>{when(p.at)}</span>
          <span class={s.what}>
            {base(p.first.from)}
            {p.actions > 1 && <span class={s.more}> and {plural(p.actions - 1, "more change", "more changes")}</span>}
          </span>
          <span class={s.right}>
            {state && <span class="badge">{state}</span>}
            <button
              type="button"
              class="quiet small"
              disabled={undone}
              onClick={(e) => {
                e.preventDefault();
                undo();
              }}
            >
              <Icon name="undo" />
              Undo
            </button>
          </span>
        </summary>
        <ul class={s.entries}>
          {entries === null ? (
            <li class="stamp">Loading</li>
          ) : (
            entries.toReversed().map((e) => <EntryRow key={e.id} entry={e} />)
          )}
        </ul>
      </details>
    </li>
  );
}

function EntryRow({ entry: e, withTime = false }: { entry: Entry; withTime?: boolean }) {
  const { status } = useApp();
  const tilde = useTilde();
  const a = e.action;
  let what;
  if (a.kind === "tag") {
    what = (
      <>
        {tilde(a.from)} {a.tags?.length ? <Tags tags={a.tags} /> : "(had the tags already)"}
      </>
    );
  } else {
    const target = a.kind === "trash" ? "Trash" : rel(a.to ?? "", dir(a.from), status.home);
    what = (
      <>
        {tilde(a.from)} <span class={s.to}>→ {target}</span>
      </>
    );
  }
  const kindClass = a.kind === "trash" ? s.trash : a.kind === "tag" ? s.tag : "";
  return (
    <li class={`${s.entry} ${e.reverted ? s.reverted : ""}`}>
      {withTime && <span class={s.when}>{when(e.at)}</span>}
      <span class={`${s.kind} ${kindClass}`}>{a.kind}</span>
      <span class={s.change}>{what}</span>
    </li>
  );
}

export function Activity() {
  const entries = useFetch<Entry[] | null>("/api/activity?limit=200", null);
  const header = (
    <PageHeader title="Activity" lede="The latest file changes, newest first. Struck-through changes were undone." />
  );
  if (entries === null) return header;
  if (entries.length === 0) {
    return (
      <>
        {header}
        <Empty title="No file changes yet" />
      </>
    );
  }
  return (
    <>
      {header}
      <ul class={`frame rows ${s.table}`}>
        {entries.map((e) => (
          <EntryRow key={e.id} entry={e} withTime />
        ))}
      </ul>
    </>
  );
}
