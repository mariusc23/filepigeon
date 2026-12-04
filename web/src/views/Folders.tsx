import { api, type ConfigFile, type EditResult, type Entry, type FolderStatus, type Mode, type QueueItem } from "../api";
import { Empty, PageHeader, Path, Tags } from "../components";
import { useApp, useCan, useTilde } from "../context";
import { useFetch } from "../fetch";
import { addedTags, ago, base, dir, fileActions, plural, rel, when, where } from "../format";
import { Icon } from "../icons";
import s from "./folders.module.css";
import { SuggestPanel } from "./Suggest";

const modes: [Mode, string][] = [
  ["review", "Asks first"],
  ["auto", "Applies changes"],
];

const modeLabel = (m: Mode) => modes.find(([v]) => v === m)?.[1] ?? m;
const ran = (iso: string) => ago(iso) !== "never";

function State({ folder: f }: { folder: FolderStatus }) {
  if (f.paused) return <span class={`${s.state} ${s.paused}`}>Paused</span>;
  if (f.last_error) return <span class={`${s.state} ${s.failing}`}>Failing</span>;
  return <span class={s.state}>{f.schedule ? "Scheduled" : "Watching"}</span>;
}

function useFolderActions(f: FolderStatus) {
  const { reload, toast, fail } = useApp();
  const tilde = useTilde();
  const name = tilde(f.path);

  const act = async (verb: "run" | "pause" | "resume") => {
    try {
      await api(verb === "run" ? "/api/folders/run" : `/api/${verb}`, { method: "POST", body: { path: f.path } });
      toast(verb === "run" ? `Running ${name}.` : `${verb === "pause" ? "Paused" : "Resumed"} ${name}.`);
    } catch (err) {
      fail(err);
    }
    reload();
  };

  const setMode = async (mode: Mode) => {
    try {
      const { version } = await api<ConfigFile>("/api/config");
      const res = await api<EditResult>("/api/config/set", {
        method: "POST",
        body: { version, folder: f.path, path: ["mode"], value: mode },
      });
      if (res.reload_error) toast(res.reload_error, true);
      else toast(`${name} ${mode === "auto" ? "now applies changes that need no review" : "now asks before every change"}.`);
    } catch (err) {
      fail(err);
    }
    reload();
  };

  return { act, setMode };
}

export function Folders({ arg }: { arg: string }) {
  const { status } = useApp();
  const can = useCan();
  if (status.folders.length === 0) {
    return (
      <>
        <PageHeader title="Folders" />
        <Empty title="No folders yet">
          Add one under <code>folders:</code> in the <a href="#config">config</a>, or let the model draft one below.
          filepigeon starts on it when you save.
        </Empty>
        <SuggestPanel />
      </>
    );
  }
  const one = status.folders.find((f) => f.path === arg);
  if (one) return <FolderPage folder={one} />;
  return (
    <>
      <PageHeader
        title="Folders"
        lede="Each folder runs when it changes, or on its schedule. Paused folders wait until you resume them."
      />
      <ul class={`frame rows ${s.list} ${can.act ? "" : s.fixed}`}>
        {status.folders.map((f) => (
          <FolderRow key={f.path} folder={f} />
        ))}
      </ul>
      <SuggestPanel />
    </>
  );
}

function FolderRow({ folder: f }: { folder: FolderStatus }) {
  const { status } = useApp();
  const can = useCan();
  const tilde = useTilde();
  const { act } = useFolderActions(f);
  const name = base(f.path) || f.path;
  return (
    <li class={s.row}>
      <Icon name="folder" class={s.icon} />
      <div class={s.title}>
        <a class={s.name} href={`#folders/${encodeURIComponent(f.path)}`}>
          {name}
        </a>
        <Path path={tilde(f.path)} class={s.path} />
      </div>
      <div class={s.meta}>
        <span class={s.mode}>{modeLabel(f.mode)}</span>
        {f.queued ? (
          <a class={`${s.queued} ${s.lift}`} href="#review">
            {f.queued} to review
          </a>
        ) : (
          <span class={s.idle}>None to review</span>
        )}
        <span class={s.ran} title={ran(f.last_run) ? when(f.last_run) : undefined}>
          {ran(f.last_run) ? `Ran ${ago(f.last_run)}` : "Never ran"}
        </span>
        <State folder={f} />
      </div>
      {can.act && (
        <span class={`${s.buttons} ${s.lift}`}>
          <button
            type="button"
            class={s.iconButton}
            title="Run now"
            aria-label={`Run ${name} now`}
            disabled={f.paused}
            onClick={() => act("run")}
          >
            <Icon name="run" />
          </button>
          {f.paused ? (
            <button
              type="button"
              class={s.iconButton}
              title="Resume"
              aria-label={`Resume ${name}`}
              disabled={status.paused_all}
              onClick={() => act("resume")}
            >
              <Icon name="play" />
            </button>
          ) : (
            <button
              type="button"
              class={s.iconButton}
              title="Pause"
              aria-label={`Pause ${name}`}
              onClick={() => act("pause")}
            >
              <Icon name="pause" />
            </button>
          )}
        </span>
      )}
    </li>
  );
}

interface Change {
  entry: Entry;
  tags: string[];
}

function changesIn(entries: Entry[], folder: string): Change[] {
  const inside = (p: string) => p.startsWith(folder + "/");
  const key = (e: Entry, p: string) => `${e.plan_id}\n${p}`;
  const tags = new Map<string, string[]>();
  const moved = new Set<string>();
  for (const e of entries) {
    if (e.action.kind === "tag") tags.set(key(e, e.action.from), e.action.tags ?? []);
    else if (e.action.to) moved.add(key(e, e.action.to));
  }
  const out: Change[] = [];
  for (const e of entries) {
    const a = e.action;
    if (a.kind === "tag") {
      if (!moved.has(key(e, a.from)) && inside(a.from)) out.push({ entry: e, tags: a.tags ?? [] });
    } else if (inside(a.from)) {
      out.push({ entry: e, tags: a.to ? (tags.get(key(e, a.to)) ?? []) : [] });
    }
  }
  return out;
}

const shown = 8;

function FolderPage({ folder: f }: { folder: FolderStatus }) {
  const { status, queue } = useApp();
  const can = useCan();
  const tilde = useTilde();
  const { act, setMode } = useFolderActions(f);
  const name = base(f.path) || f.path;
  const waiting = queue.filter((it) => it.folder === f.path);
  const entries = useFetch<Entry[] | null>("/api/activity?limit=500", null);
  const recent = entries && changesIn(entries, f.path).slice(0, shown);

  return (
    <>
      <PageHeader
        title={name}
        lede={
          <span class={s.lede}>
            <State folder={f} />
            <Path path={tilde(f.path)} class="path" />
          </span>
        }
        actions={
          can.act && (
            <>
              {f.paused ? (
                <button type="button" class="quiet" disabled={status.paused_all} onClick={() => act("resume")}>
                  <Icon name="play" />
                  Resume
                </button>
              ) : (
                <button type="button" class="quiet" onClick={() => act("pause")}>
                  <Icon name="pause" />
                  Pause
                </button>
              )}
              <button type="button" disabled={f.paused} onClick={() => act("run")}>
                <Icon name="run" />
                Run now
              </button>
            </>
          )
        }
      />
      {f.last_error && (
        <div class={s.error} role="alert">
          <strong>The last run failed.</strong> {f.last_error}
        </div>
      )}
      <div class={s.detail}>
        <div class={s.main}>
          <section class="frame" aria-labelledby="folder-waiting">
            <div class="frame-head">
              <h2 id="folder-waiting">Waiting for review</h2>
              {waiting.length > 0 && <span class="badge">{waiting.length}</span>}
              <span class={s.spacer} />
              {waiting.length > 0 && (
                <a class={s.headLink} href="#review">
                  Open Review
                </a>
              )}
            </div>
            {waiting.length ? (
              <ul class={`rows ${s.changes} ${s.queue}`}>
                {waiting.slice(0, shown).map((it) => (
                  <Waiting key={it.id} item={it} folder={f} />
                ))}
                {waiting.length > shown && (
                  <li class={s.more}>
                    <a href="#review">{plural(waiting.length - shown, "more file", "more files")} in Review</a>
                  </li>
                )}
              </ul>
            ) : (
              <p class={s.none}>
                {f.mode === "auto"
                  ? "Nothing waits. This folder applies changes itself; only changes that need a review wait here."
                  : "Nothing waits. New files show up here before filepigeon changes them."}
              </p>
            )}
          </section>
          <section class="frame" aria-labelledby="folder-recent">
            <div class="frame-head">
              <h2 id="folder-recent">Recent changes</h2>
              <span class={s.spacer} />
              {recent && recent.length > 0 && (
                <a class={s.headLink} href="#activity">
                  All activity
                </a>
              )}
            </div>
            {recent &&
              (recent.length ? (
                <ul class={`rows ${s.changes}`}>
                  {recent.map((c) => (
                    <Recent key={c.entry.id} change={c} folder={f} />
                  ))}
                </ul>
              ) : (
                <p class={s.none}>filepigeon has not changed a file in this folder yet.</p>
              ))}
          </section>
        </div>
        <aside class={s.side}>
          <section class="frame" aria-labelledby="folder-status">
            <div class="frame-head">
              <h2 id="folder-status">Status</h2>
            </div>
            <dl class={s.facts}>
              <dt>Last run</dt>
              <dd>{ran(f.last_run) ? when(f.last_run) : "Never"}</dd>
              <dt>Applied</dt>
              <dd>{plural(f.applied, "change", "changes")}</dd>
              <dt>Waiting</dt>
              <dd>{f.queued ? <a href="#review">{plural(f.queued, "file", "files")}</a> : "None"}</dd>
            </dl>
          </section>
          <section class="frame" aria-labelledby="folder-settings">
            <div class="frame-head">
              <h2 id="folder-settings">Settings</h2>
              <span class={s.spacer} />
              <a class={s.headLink} href="#config">
                {can.configure ? "Edit config" : "View config"}
              </a>
            </div>
            <dl class={s.facts}>
              <dt>Mode</dt>
              <dd>
                {can.configure ? (
                  <span class="segmented" role="group" aria-label={`Mode of ${name}`}>
                    {modes.map(([value, label]) => (
                      <button
                        key={value}
                        type="button"
                        aria-pressed={f.mode === value}
                        onClick={() => f.mode !== value && setMode(value)}
                      >
                        {label}
                      </button>
                    ))}
                  </span>
                ) : (
                  modeLabel(f.mode)
                )}
              </dd>
              <dt>Runs</dt>
              <dd>
                {f.schedule ? (
                  <>
                    On schedule <code>{f.schedule}</code>
                  </>
                ) : (
                  "When it changes"
                )}
              </dd>
              <dt>{f.copy ? "Copies to" : "Sorts into"}</dt>
              <dd>{f.dest === f.path ? "This folder" : <Path path={tilde(f.dest)} class="path" />}</dd>
              <dt>Subfolders</dt>
              <dd>{f.recursive ? "Included" : "Not included"}</dd>
              <dt>Model</dt>
              <dd>{f.provider || "Rules only"}</dd>
              {f.rename && (
                <>
                  <dt>Rename</dt>
                  <dd>
                    <code>{f.rename}</code>
                  </dd>
                </>
              )}
              <dt>Rules</dt>
              <dd class={s.rules}>
                {f.rules.length
                  ? f.rules.map((r) => (
                      <a key={r} class="chip" href={`#config/${encodeURIComponent(r)}`} title={`Show rule ${r} in the config`}>
                        <Icon name="config" />
                        {r}
                      </a>
                    ))
                  : "None"}
              </dd>
            </dl>
          </section>
        </aside>
      </div>
      <SuggestPanel key={f.path} folder={f.path} />
    </>
  );
}

function Target({ kind, from, to, folder: f }: { kind: string; from: string; to?: string; folder: FolderStatus }) {
  const { status } = useApp();
  if (kind === "trash") return <span class={`${s.to} ${s.trash}`}>Trash</span>;
  if (kind === "tag" || !to) return <span class={`${s.to} ${s.stays}`}>Stays here</span>;
  const into = dir(to) === dir(from) ? "Same folder" : where(dir(to), f.path, f.dest, status.home);
  return (
    <span class={s.to}>
      <span class={s.newName} title={base(to)}>
        {base(to)}
      </span>
      <Path path={into} class={s.into} />
    </span>
  );
}

function Waiting({ item, folder: f }: { item: QueueItem; folder: FolderStatus }) {
  const { status } = useApp();
  const [first] = item.actions;
  if (!first) return null;
  const last = fileActions(item.actions).at(-1);
  return (
    <li class={s.change}>
      <span class={s.from} title={first.from}>
        {rel(first.from, f.path, status.home)}
      </span>
      <Icon name="arrow" class={s.arrow} />
      <Target kind={last?.kind ?? "tag"} from={first.from} to={last?.to} folder={f} />
      <span class={s.tags}>
        <Tags tags={addedTags(item.actions)} />
      </span>
    </li>
  );
}

function Recent({ change: { entry: e, tags }, folder: f }: { change: Change; folder: FolderStatus }) {
  const { status } = useApp();
  const a = e.action;
  return (
    <li class={`${s.change} ${e.reverted ? s.reverted : ""}`}>
      <span class={s.from} title={e.reverted ? `${a.from} (undone)` : a.from}>
        {rel(a.from, f.path, status.home)}
      </span>
      <Icon name="arrow" class={s.arrow} />
      <Target kind={a.kind} from={a.from} to={a.to} folder={f} />
      <span class={s.tags}>
        <Tags tags={tags} />
      </span>
      <time class={s.when} dateTime={e.at} title={when(e.at)}>
        {ago(e.at)}
      </time>
    </li>
  );
}
