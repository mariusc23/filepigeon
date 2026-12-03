import { api, type ConfigFile, type EditResult, type FolderStatus, type Mode } from "../api";
import { Empty, PageHeader, Path } from "../components";
import { useApp, useTilde } from "../context";
import { ago, base } from "../format";
import { Icon } from "../icons";
import s from "./folders.module.css";

export function Folders({ arg }: { arg: string }) {
  const { status } = useApp();
  const tilde = useTilde();
  if (status.folders.length === 0) {
    return (
      <>
        <PageHeader title="Folders" />
        <Empty title="No folders yet">
          Add one under <code>folders:</code> in the <a href="#config">config</a>. filepigeon starts on it when you
          save.
        </Empty>
      </>
    );
  }
  const one = status.folders.find((f) => f.path === arg);
  if (one) {
    return (
      <>
        <PageHeader title={base(one.path) || one.path} lede={tilde(one.path)} />
        <Card folder={one} />
      </>
    );
  }
  return (
    <>
      <PageHeader
        title="Folders"
        lede="Each folder runs when it changes, or on its schedule. Paused folders wait until you resume them."
      />
      <div class={s.grid}>
        {status.folders.map((f) => (
          <Card key={f.path} folder={f} />
        ))}
      </div>
    </>
  );
}

const modes: [Mode, string][] = [
  ["review", "Asks first"],
  ["auto", "Applies changes"],
];

function Card({ folder: f }: { folder: FolderStatus }) {
  const { status, reload, toast, fail } = useApp();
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

  const state = f.paused ? "Paused" : f.last_error ? "Failing" : "Watching";
  return (
    <section class={s.card} aria-label={name}>
      <div class={s.head}>
        <Icon name="folder" />
        <div class={s.title}>
          <a class={s.name} href={`#folders/${encodeURIComponent(f.path)}`}>
            {base(f.path) || f.path}
          </a>
          <Path path={name} class={s.path} />
        </div>
        <span class={`${s.state} ${f.paused ? s.paused : f.last_error ? s.failing : ""}`}>{state}</span>
      </div>
      <dl class={s.stats}>
        <div>
          <dt>Waiting</dt>
          <dd class={f.queued ? s.waiting : ""}>{f.queued ? <a href="#review">{f.queued}</a> : 0}</dd>
        </div>
        <div>
          <dt>Applied</dt>
          <dd>{f.applied}</dd>
        </div>
        <div>
          <dt>Last run</dt>
          <dd class={s.small}>{ago(f.last_run)}</dd>
        </div>
      </dl>
      <dl class={s.facts}>
        <dt>Mode</dt>
        <dd>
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
        {f.dest !== f.path && (
          <>
            <dt>{f.copy ? "Copies to" : "Sorts into"}</dt>
            <dd>
              <Path path={tilde(f.dest)} class="path" />
            </dd>
          </>
        )}
        <dt>Model</dt>
        <dd>{f.provider || "Rules only"}</dd>
      </dl>
      {f.last_error ? <div class={s.err}>Last run failed: {f.last_error}</div> : <div />}
      <div class={s.foot}>
        <button type="button" class="small" disabled={f.paused} onClick={() => act("run")}>
          <Icon name="run" />
          Run now
        </button>
        {f.paused ? (
          <button type="button" class="small" disabled={status.paused_all} onClick={() => act("resume")}>
            <Icon name="play" />
            Resume
          </button>
        ) : (
          <button type="button" class="quiet small" onClick={() => act("pause")}>
            <Icon name="pause" />
            Pause
          </button>
        )}
      </div>
    </section>
  );
}
