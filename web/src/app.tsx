import "./fonts.css";
import "./tokens.css";
import "./base.css";
import { render, type ComponentType } from "preact";
import { useCallback, useEffect, useMemo, useRef, useState } from "preact/hooks";
import { api, SignedOut, startSession, type QueueItem, type ServerEvent, type Status } from "./api";
import { onConfigEvent } from "./configstore";
import { Empty } from "./components";
import { AppContext, type App as AppValue } from "./context";
import { base, tilde } from "./format";
import { Icon, Mark, type IconName } from "./icons";
import s from "./shell.module.css";
import { Activity, History } from "./views/History";
import { Config } from "./views/Config";
import { Folders } from "./views/Folders";
import { Models } from "./views/Models";
import { Recipes } from "./views/Recipes";
import { Review } from "./views/Review";

interface ViewDef {
  title: string;
  icon: IconName;
  view: ComponentType<{ arg: string }>;
}

const views: Record<string, ViewDef> = {
  review: { title: "Review", icon: "review", view: Review },
  folders: { title: "Folders", icon: "folder", view: Folders },
  history: { title: "History", icon: "history", view: History },
  activity: { title: "Activity", icon: "activity", view: Activity },
  recipes: { title: "Recipes", icon: "recipes", view: Recipes },
  models: { title: "Models", icon: "models", view: Models },
  config: { title: "Config", icon: "config", view: Config },
};

const route = (): [string, string] => {
  const hash = location.hash.slice(1);
  const slash = hash.indexOf("/");
  const name = slash < 0 ? hash : hash.slice(0, slash);
  const arg = slash < 0 ? "" : decodeURIComponent(hash.slice(slash + 1));
  return name in views ? [name, arg] : ["review", ""];
};

const viewName = () => route()[0];

const message = (err: unknown) => (err instanceof Error ? err.message : String(err));

function App() {
  const [[name, arg], setRoute] = useState(route);
  const [status, setStatus] = useState<Status>({
    home: "",
    config: "",
    paused_all: false,
    folders: [],
    web_access: "full",
  });
  const [queue, setQueue] = useState<QueueItem[]>([]);
  const [tick, setTick] = useState(0);
  const [configTick, setConfigTick] = useState(0);
  const [signedOut, setSignedOut] = useState(false);
  const [live, setLive] = useState(false);
  const [note, setNote] = useState<{ text: string; error: boolean } | null>(null);
  const main = useRef<HTMLElement>(null);
  const noteTimer = useRef<number>(undefined);
  const reloads = useRef(0);

  const toast = useCallback((text: string, error = false) => {
    setNote({ text, error });
    clearTimeout(noteTimer.current);
    noteTimer.current = setTimeout(() => setNote(null), error ? 8000 : 3500);
  }, []);

  const fail = useCallback(
    (err: unknown) => {
      if (err instanceof SignedOut) setSignedOut(true);
      else toast(message(err), true);
    },
    [toast],
  );

  const reload = useCallback(async () => {
    const n = ++reloads.current;
    try {
      const [st, q] = await Promise.all([api<Status>("/api/status"), api<QueueItem[]>("/api/queue")]);
      if (n !== reloads.current) return;
      setStatus(st);
      setQueue(q);
      setTick((t) => t + 1);
    } catch (err) {
      if (n === reloads.current) fail(err);
    }
  }, [fail]);

  useEffect(() => {
    const onHash = () => setRoute(route());
    window.addEventListener("hashchange", onHash);
    return () => window.removeEventListener("hashchange", onHash);
  }, []);

  useEffect(() => {
    main.current?.focus({ preventScroll: true });
  }, [name, arg]);

  useEffect(() => {
    let events: EventSource | undefined;
    let interval: number | undefined;
    let debounce: number | undefined;
    const refresh = () => {
      clearTimeout(debounce);
      debounce = setTimeout(reload, 400);
    };
    (async () => {
      const params = new URLSearchParams(location.hash.slice(1));
      const token = params.get("token");
      if (token) {
        history.replaceState(null, "", location.pathname + "#" + (params.get("to") ?? "review"));
        setRoute(route());
        try {
          await startSession(token);
        } catch (err) {
          fail(err);
        }
      }
      await reload();
      // EventSource cannot send the session key header, so the server does
      // not ask for it on this stream.
      events = new EventSource("/api/events");
      events.onopen = () => setLive(true);
      events.onerror = () => setLive(false);
      events.onmessage = (e) => {
        const event: ServerEvent = JSON.parse(e.data);
        if (event.type === "config") {
          const error = onConfigEvent(event.data ?? {}, fail);
          if (error && viewName() !== "config") toast(error, true);
          setConfigTick((t) => t + 1);
        }
        refresh();
      };
      interval = setInterval(refresh, 30000);
    })();
    return () => {
      events?.close();
      clearInterval(interval);
      clearTimeout(debounce);
    };
  }, [reload, fail, toast]);

  const value = useMemo<AppValue>(
    () => ({ status, queue, tick, configTick, reload, toast, fail }),
    [status, queue, tick, configTick, reload, toast, fail],
  );

  const pauseAll = async () => {
    try {
      await api(status.paused_all ? "/api/resume" : "/api/pause", { method: "POST", body: {} });
      toast(status.paused_all ? "Resumed every folder." : "Paused every folder.");
    } catch (err) {
      fail(err);
    }
    reload();
  };

  const View = views[name]?.view ?? Review;
  const nav = (key: string) => {
    const v = views[key];
    if (!v) return null;
    return (
      <a class={s.row} href={`#${key}`} aria-current={key === name && (key !== "folders" || !arg) ? "page" : undefined}>
        <Icon name={v.icon} />
        <span class={s.label}>{v.title}</span>
        {key === "review" && queue.length > 0 && <span class={s.count}>{queue.length}</span>}
      </a>
    );
  };
  return (
    <AppContext.Provider value={value}>
      <div class={s.app}>
        <nav class={s.sidebar} aria-label="filepigeon">
          <div class={s.brand}>
            <span class={s.logo}>
              <Mark />
            </span>
            filepigeon
          </div>
          {nav("review")}
          {nav("folders")}
          {status.folders.length > 0 && (
            <div class={s.folders}>
              {status.folders.map((f) => (
                <a
                  key={f.path}
                  class={s.folder}
                  href={`#folders/${encodeURIComponent(f.path)}`}
                  aria-current={name === "folders" && arg === f.path ? "page" : undefined}
                  title={tilde(f.path, status.home)}
                >
                  <span class={`${s.dot} ${f.paused ? s.paused : f.last_error ? s.failing : ""}`} />
                  <span class={s.label}>
                    {base(f.path) || f.path}
                    <span class={s.sub}>{f.paused ? "Paused" : f.mode === "auto" ? "Applies changes" : "Asks first"}</span>
                  </span>
                  {f.queued > 0 && <span class={`${s.count} ${s.dim}`}>{f.queued}</span>}
                </a>
              ))}
            </div>
          )}
          {nav("history")}
          {nav("activity")}
          <div class={s.spacer} />
          {nav("recipes")}
          {nav("models")}
          {nav("config")}
          <div class={s.foot}>
            <span
              class={`${s.live} ${live ? s.on : ""}`}
              title={live ? "Changes show up as they happen" : "Live updates are off. filepigeon serve may have stopped."}
            >
              {live ? "Live" : "Offline"}
            </span>
            {status.web_access === "read" ? (
              <span class="badge" title="The web UI cannot change anything. Use the CLI to make changes.">
                Read only
              </span>
            ) : (
              <button type="button" class="small" onClick={pauseAll} disabled={signedOut}>
                <Icon name={status.paused_all ? "play" : "pause"} />
                {status.paused_all ? "Resume all" : "Pause all"}
              </button>
            )}
          </div>
        </nav>
        <main class={s.main} ref={main} tabIndex={-1} aria-live="polite">
          <div class={name === "config" ? `${s.content} ${s.full}` : s.content}>{signedOut ? <SignedOutView /> : <View arg={arg} />}</div>
        </main>
      </div>
      {note && (
        <div class={`${s.toast} ${note.error ? s.error : ""}`} role="status">
          {note.text}
        </div>
      )}
    </AppContext.Provider>
  );
}

function SignedOutView() {
  return (
    <Empty title="Open filepigeon from the terminal">
      This page needs the key that <code>filepigeon serve</code> keeps on your computer. Run{" "}
      <code>filepigeon open</code> to open it signed in.
    </Empty>
  );
}

const root = document.getElementById("app");
if (root) render(<App />, root);
