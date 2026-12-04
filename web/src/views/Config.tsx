import { Fragment, type Ref } from "preact";
import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { api, SignedOut, type Action, type EditResult, type PreviewResult } from "../api";
import { complete, type Completion } from "../complete";
import { Empty, PageHeader, Reasons, Tags } from "../components";
import { Icon } from "../icons";
import { configStore, fileText, loadConfig, STALE } from "../configstore";
import { useApp, useCan, useTilde } from "../context";
import { addedTags, base, fileActions, plural, rel, where } from "../format";
import { useStore } from "../store";
import { tokens } from "../yaml";
import s from "./config.module.css";
import { ReferencePanel, Suggestions, useReference } from "./ConfigReference";

const saveKey = navigator.userAgent.includes("Mac") ? "⌘S" : "Ctrl+S";

const popupId = "cfg-suggestions";

interface Popup extends Completion {
  active: number;
  top: number;
  left: number;
  above: boolean;
}

let charWidth = 0;

function measure(el: HTMLTextAreaElement): number {
  if (!charWidth) {
    const ctx = document.createElement("canvas").getContext("2d");
    if (!ctx) return 7;
    ctx.font = getComputedStyle(el).font;
    charWidth = ctx.measureText("0".repeat(100)).width / 100;
  }
  return charWidth;
}

function place(el: HTMLTextAreaElement, offset: number): Pick<Popup, "top" | "left" | "above"> {
  const style = getComputedStyle(el);
  const before = el.value.slice(0, offset).split("\n");
  const line = before.length - 1;
  const col = before.at(-1)?.length ?? 0;
  const height = parseFloat(style.lineHeight);
  const y = parseFloat(style.paddingTop) + line * height - el.scrollTop;
  const left = Math.max(0, Math.min(parseFloat(style.paddingLeft) + col * measure(el) - el.scrollLeft, el.clientWidth - 224));
  const above = y + height + 220 > el.clientHeight && y > 220;
  return { top: above ? y : y + height, left, above };
}

// Typing opens the list only after a word, a template brace, or a place
// where a value starts, so that plain typing and indenting stay quiet.
const valueStart = /(: |\[|, |- |\{)$/;

const caretKeys = new Set(["ArrowLeft", "ArrowRight", "Home", "End"]);

function ruleLine(yaml: string, name: string): number {
  const lines = yaml.split("\n");
  const start = lines.findIndex((l) => /^rules:\s*(#.*)?$/.test(l));
  if (start < 0) return -1;
  let indent = "";
  for (let i = start + 1; i < lines.length; i++) {
    const line = lines[i] ?? "";
    if (!line.trim() || line.trimStart().startsWith("#")) continue;
    if (/^\S/.test(line)) break;
    const m = /^(\s+)(?:"([^"]*)"|'([^']*)'|([^\s:#'"][^:#]*?))\s*:(\s|$)/.exec(line);
    if (!m) continue;
    indent ||= m[1] ?? "";
    if (m[1] === indent && (m[2] ?? m[3] ?? m[4]) === name) return i;
  }
  return -1;
}

export function Config({ arg }: { arg: string }) {
  const { toast, fail } = useApp();
  const { configure } = useCan();
  const tilde = useTilde();
  const cfg = useStore(configStore);
  const gutter = useRef<HTMLPreElement>(null);
  const text = useRef<HTMLTextAreaElement>(null);
  const paint = useRef<HTMLPreElement>(null);
  const leaving = useRef(false);
  const shown = useRef("");
  const refDoc = useReference();
  const [caret, setCaret] = useState(0);
  const [popup, setPopup] = useState<Popup | null>(null);

  useEffect(() => {
    if (cfg.draft === null) loadConfig().catch(fail);
  }, [cfg.draft, fail]);

  useEffect(() => {
    const el = text.current;
    if (!arg) shown.current = "";
    if (!arg || cfg.draft === null || !el || shown.current === arg) return;
    shown.current = arg;
    const i = ruleLine(cfg.draft, arg);
    if (i < 0) return;
    const lines = cfg.draft.split("\n");
    const from = lines.slice(0, i).reduce((n, l) => n + l.length + 1, 0);
    const height = parseFloat(getComputedStyle(el).lineHeight);
    setTimeout(() => {
      el.focus({ preventScroll: true });
      el.setSelectionRange(from, from + (lines[i]?.length ?? 0));
      el.scrollTop = Math.max(0, (i - 3) * height);
    });
  }, [arg, cfg.draft]);

  const focus = useMemo(
    () => (refDoc && cfg.draft !== null ? (complete(refDoc, cfg.draft, caret)?.focus.join(".") ?? "") : ""),
    [refDoc, cfg.draft, caret],
  );

  if (cfg.draft === null) return <PageHeader title="Config" />;
  const draft = cfg.draft;
  const dirty = draft !== cfg.saved;
  const lines = draft.split("\n").length;
  const missing = arg !== "" && ruleLine(draft, arg) < 0;

  const save = async () => {
    configStore.set({ saving: true });
    try {
      const res = await api<EditResult>("/api/config", {
        method: "PUT",
        body: { yaml: fileText(draft), version: cfg.version },
      });
      configStore.set({ version: res.version, saved: draft, error: res.reload_error ?? "" });
      if (!res.reload_error) toast("Saved the config. filepigeon uses it now.");
    } catch (err) {
      if (err instanceof SignedOut) fail(err);
      else if (err instanceof Error && err.message.startsWith("the config file changed")) {
        configStore.set({ stale: true, error: STALE });
      } else {
        configStore.set({ error: err instanceof Error ? err.message : String(err) });
      }
    } finally {
      configStore.set({ saving: false });
    }
  };

  const suggest = (el: HTMLTextAreaElement, auto: boolean) => {
    const at = el.selectionStart;
    const found = refDoc && configure && at === el.selectionEnd ? complete(refDoc, el.value, at) : null;
    if (!found?.items.length || (auto && at === found.from && !valueStart.test(el.value.slice(0, at)))) {
      setPopup(null);
      return;
    }
    setPopup({ ...found, active: 0, ...place(el, found.from) });
  };

  const accept = (i: number) => {
    const el = text.current;
    const item = popup?.items[i];
    if (!el || !popup || !item) return;
    el.focus();
    el.setSelectionRange(popup.from, popup.to);
    document.execCommand("insertText", false, item.insert);
    if (item.back) {
      const at = el.selectionStart - item.back;
      el.setSelectionRange(at, at);
      suggest(el, false);
    }
  };

  const track = (e: Event) => {
    const el = e.currentTarget as HTMLTextAreaElement;
    setCaret(el.selectionStart);
    const at = el.selectionStart;
    if (popup && (at !== el.selectionEnd || at < popup.from || at > popup.to)) setPopup(null);
  };

  const onKeyDown = (e: KeyboardEvent) => {
    const el = e.currentTarget as HTMLTextAreaElement;
    if (popup) {
      const n = popup.items.length;
      const move = { ArrowDown: 1, ArrowUp: n - 1, PageDown: 5, PageUp: n - 5 }[e.key];
      if (move !== undefined) {
        e.preventDefault();
        setPopup({ ...popup, active: (((popup.active + move) % n) + n) % n });
        return;
      }
      if (e.key === "Enter" || e.key === "Tab") {
        e.preventDefault();
        accept(popup.active);
        return;
      }
      if (e.key === "Escape") {
        e.preventDefault();
        setPopup(null);
        return;
      }
      // A held key repeats without a keyup, so the caret can leave the
      // replaced range before track sees it.
      if (caretKeys.has(e.key)) setPopup(null);
    }
    if (e.ctrlKey && (e.key === " " || e.code === "Space")) {
      e.preventDefault();
      suggest(el, false);
      return;
    }
    if (e.key === "Escape") {
      leaving.current = true;
      return;
    }
    if ((e.metaKey || e.ctrlKey) && e.key === "s") {
      e.preventDefault();
      if (configure && dirty && !cfg.saving) save();
      return;
    }
    if (configure && e.key === "Tab" && !leaving.current && !e.shiftKey) {
      e.preventDefault();
      document.execCommand("insertText", false, "  ");
    }
    leaving.current = false;
  };

  return (
    <>
      <PageHeader
        title="Config"
        lede={
          configure ? (
            <>
              filepigeon checks the config before it saves it, keeps the previous file as{" "}
              <code>{base(cfg.path)}.bak</code>, and uses the new config at once. Your comments and layout stay as you
              wrote them.
            </>
          ) : (
            "The web UI cannot change the config. Edit the file in a text editor; filepigeon uses it when you save."
          )
        }
        actions={
          configure && (
            <>
              <button
                type="button"
                class="quiet"
                disabled={!dirty}
                onClick={() =>
                  cfg.stale ? loadConfig().catch(fail) : configStore.set({ draft: cfg.saved, error: "" })
                }
              >
                Discard changes
              </button>
              <button type="button" class="approve" disabled={!dirty || cfg.saving} onClick={save}>
                <Icon name="check" />
                Save config
              </button>
            </>
          )
        }
      />
      <div class={s.workspace}>
        <div class={`frame ${s.editor}`}>
          <div class={`frame-head ${s.head}`}>
            <span class="path">{tilde(cfg.path)}</span>
            {configure ? (
              <span class={`${s.saved} ${dirty ? s.dirty : ""}`}>{dirty ? "Not saved" : "Saved"}</span>
            ) : (
              <span class={s.saved}>Read only</span>
            )}
          </div>
          {missing && (
            <div class={s.note}>
              The file has no rule named <code>{arg}</code>. It is a built-in rule, or it is not in the file anymore.
            </div>
          )}
          {cfg.error && (
            <div class={s.error} role="alert">
              <pre>{cfg.error}</pre>
              {cfg.stale && (
                <>
                  <button type="button" class="small" onClick={() => loadConfig().catch(fail)}>
                    Load the file from disk
                  </button>{" "}
                  Your changes are lost when you load it, so copy them first.
                </>
              )}
            </div>
          )}
          <div class={s.body}>
            <pre class={s.gutter} ref={gutter} aria-hidden="true">
              {Array.from({ length: lines }, (_, i) => i + 1).join("\n")}
            </pre>
            <div class={s.stack}>
              <Highlight text={draft} paint={paint} />
              {popup && (
                <Suggestions
                  id={popupId}
                  items={popup.items}
                  active={popup.active}
                  top={popup.top}
                  left={popup.left}
                  above={popup.above}
                  onPick={accept}
                />
              )}
              <textarea
                ref={text}
                class={s.text}
                value={draft}
                spellcheck={false}
                autocapitalize="off"
                autocomplete="off"
                wrap="off"
                readOnly={!configure}
                aria-label="Config file"
                aria-describedby={configure ? "cfg-hint" : undefined}
                aria-autocomplete={configure ? "list" : undefined}
                aria-controls={popup ? popupId : undefined}
                aria-activedescendant={popup ? `${popupId}-${popup.active}` : undefined}
                onInput={(e) => {
                  const el = e.currentTarget;
                  configStore.set({ draft: el.value });
                  setCaret(el.selectionStart);
                  const typed = e instanceof InputEvent && e.inputType === "insertText";
                  if (typed || popup) suggest(el, true);
                }}
                onKeyDown={onKeyDown}
                onKeyUp={track}
                onClick={(e) => {
                  track(e);
                  setPopup(null);
                }}
                onFocus={track}
                onBlur={() => setPopup(null)}
                onScroll={(e) => {
                  setPopup(null);
                  const { scrollTop, scrollLeft } = e.currentTarget;
                  if (gutter.current) gutter.current.scrollTop = scrollTop;
                  if (paint.current) {
                    paint.current.scrollTop = scrollTop;
                    paint.current.scrollLeft = scrollLeft;
                  }
                }}
              />
            </div>
          </div>
          {configure && (
            <div class={s.foot}>
              <span class="stamp" id="cfg-hint">
                Tab indents. Ctrl+Space suggests keys and values. Press Esc, then Tab, to leave the editor. {saveKey}{" "}
                saves.
              </span>
            </div>
          )}
        </div>
        <ReferencePanel refDoc={refDoc} focus={focus} editable={configure} />
      </div>
      <Preview draft={draft} />
      <p class={`lede ${s.recipes}`}>
        Start from a tested recipe instead of writing rules from nothing. <a href="#recipes">Browse the recipes</a>
      </p>
    </>
  );
}

function Highlight({ text, paint }: { text: string; paint: Ref<HTMLPreElement> }) {
  return (
    <pre class={s.paint} ref={paint} aria-hidden="true">
      {text.split("\n").map((line, i) => (
        <Fragment key={i}>
          {tokens(line).map((t, j) => (t.kind === "plain" ? t.text : <span key={j} class={s[t.kind]}>{t.text}</span>))}
          {"\n"}
        </Fragment>
      ))}
    </pre>
  );
}

type Outcome = { result: PreviewResult } | { error: string } | null;

function Preview({ draft }: { draft: string }) {
  const { status, fail } = useApp();
  const { act, configure } = useCan();
  const tilde = useTilde();
  const [picked, setFolder] = useState("");
  const folder = picked || status.folders[0]?.path || "";
  const [model, setModel] = useState(false);
  const [planning, setPlanning] = useState(false);
  const [outcome, setOutcome] = useState<Outcome>(null);
  const seq = useRef(0);

  const run = async (yaml: string, folder: string, model: boolean) => {
    if (!folder) return;
    const n = ++seq.current;
    setPlanning(true);
    try {
      const result = await api<PreviewResult>("/api/preview", { method: "POST", body: { yaml, folder, model } });
      if (n === seq.current) setOutcome({ result });
    } catch (err) {
      if (n !== seq.current) return;
      if (err instanceof SignedOut) fail(err);
      else setOutcome({ error: err instanceof Error ? err.message : String(err) });
    } finally {
      if (n === seq.current) setPlanning(false);
    }
  };

  const shown = outcome !== null;
  useEffect(() => {
    if (!shown || model) return;
    const timer = setTimeout(() => run(draft, folder, model), 700);
    return () => clearTimeout(timer);
  }, [draft]);

  let state = "";
  if (planning) state = model ? "Planning; the model can take a while" : "Planning";
  else if (outcome && "result" in outcome) {
    const { groups, skipped, problems } = outcome.result;
    state = `${plural(groups.length, "file", "files")} would change, ${skipped.length} would stay`;
    if (problems.length) state += `, ${problems.length} could not be planned`;
  }

  return (
    <section class={s.preview} aria-labelledby="preview-title">
      <div class={s.previewHead}>
        <div>
          <h2 id="preview-title">Try it on a folder</h2>
          <p class="lede">
            {configure
              ? "See what the text in the editor would do, before you save it. Nothing moves."
              : "See what this config would do to a folder now. Nothing moves."}
          </p>
        </div>
        <div class={s.controls}>
          <select
            aria-label="Folder"
            value={folder}
            onChange={(e) => {
              setFolder(e.currentTarget.value);
              run(draft, e.currentTarget.value, model);
            }}
          >
            {status.folders.map((f) => (
              <option key={f.path} value={f.path}>
                {tilde(f.path)}
              </option>
            ))}
          </select>
          {act && (
            <label>
              <input
                type="checkbox"
                checked={model}
                onChange={(e) => {
                  setModel(e.currentTarget.checked);
                  run(draft, folder, e.currentTarget.checked);
                }}
              />
              Ask the model
            </label>
          )}
          <button type="button" disabled={!folder} onClick={() => run(draft, folder, model)}>
            <Icon name="play" />
            Preview
          </button>
        </div>
      </div>
      {state && <p class={`stamp ${s.result}`}>{state}</p>}
      {outcome && "error" in outcome && (
        <div class={`${s.error} ${s.boxed}`}>
          <pre>{outcome.error}</pre>
        </div>
      )}
      {outcome && "result" in outcome && outcome.result.problems.length > 0 && (
        <div class={`${s.error} ${s.boxed}`}>
          <pre>{outcome.result.problems.map((p) => p.error).join("\n")}</pre>
        </div>
      )}
      {outcome &&
        "result" in outcome &&
        (outcome.result.groups.length ? (
          <ul class="frame rows">
            {outcome.result.groups.map((g, i) => (
              <PreviewRow key={g[0]?.from ?? i} actions={g} folder={folder} />
            ))}
          </ul>
        ) : (
          <Empty title="No file in this folder would change" />
        ))}
    </section>
  );
}

function PreviewRow({ actions, folder }: { actions: Action[]; folder: string }) {
  const { status } = useApp();
  const dest = status.folders.find((f) => f.path === folder)?.dest ?? folder;
  const [first] = actions;
  if (!first) return null;
  const last = fileActions(actions).at(-1);
  const tags = addedTags(actions);
  const held = actions.some((a) => a.review);
  return (
    <li class={s.row}>
      <div>
        <div class={s.from}>{rel(first.from, folder, status.home)}</div>
        <div class={s.to}>
          {last?.kind === "trash" && (
            <span class={s.trash}>
              <Icon name="trash" />
              Move to Trash
            </span>
          )}
          {last && last.kind !== "trash" && (
            <>
              <Icon name="arrow" />
              <span class={s.dir}>{where(last.to ?? "", folder, dest, status.home)}</span>
            </>
          )}
          {tags.length > 0 && <Tags tags={tags} />}
        </div>
      </div>
      <div class={s.meta}>
        <Reasons text={first.reason} />
        {held && <span>The rename waits for review in auto mode</span>}
      </div>
    </li>
  );
}
