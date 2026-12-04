import { Fragment } from "preact";
import { useState } from "preact/hooks";
import { api, SignedOut, type Action, type SuggestPreview, type SuggestResult } from "../api";
import { Tags } from "../components";
import { configStore, loadConfig } from "../configstore";
import { useApp, useCan, useTilde } from "../context";
import { addedTags, fileActions, plural, rel, where } from "../format";
import { Icon } from "../icons";
import { tokens } from "../yaml";
import s from "./suggest.module.css";

type Outcome = { result: SuggestResult; sent: string } | { error: string } | null;

// The draft goes into the config editor only when the user asks, and only the
// editor saves it.
export function SuggestPanel({ folder: fixed }: { folder?: string }) {
  const { status, fail, toast } = useApp();
  const { configure } = useCan();
  const tilde = useTilde();
  const [folder, setFolder] = useState("");
  const [prompt, setPrompt] = useState("");
  const [metadataOnly, setMetadataOnly] = useState(false);
  const [asking, setAsking] = useState(false);
  const [outcome, setOutcome] = useState<Outcome>(null);
  if (!configure) return null;

  const target = fixed ?? folder.trim();
  const ask = async (e: Event) => {
    e.preventDefault();
    setAsking(true);
    setOutcome(null);
    try {
      if (configStore.get().draft === null) await loadConfig();
      const yaml = configStore.get().draft ?? "";
      const result = await api<SuggestResult>("/api/suggest", {
        method: "POST",
        body: { yaml, folder: target, prompt: prompt.trim(), metadata_only: metadataOnly },
      });
      setOutcome({ result, sent: yaml });
    } catch (err) {
      if (err instanceof SignedOut) fail(err);
      else setOutcome({ error: err instanceof Error ? err.message : String(err) });
    } finally {
      setAsking(false);
    }
  };

  const insert = (result: SuggestResult, sent: string) => {
    if (configStore.get().draft !== sent) {
      setOutcome({ error: "The text in the config editor changed after you asked. Ask again, so that the draft starts from it." });
      return;
    }
    configStore.set({ draft: result.yaml, error: "" });
    toast("The draft is in the config editor. Check it, then save it.");
    location.hash = "#config";
  };

  return (
    <section class={s.panel} aria-labelledby="suggest-title">
      <div class={s.head}>
        <h2 id="suggest-title">{fixed ? "Ask the model for better rules" : "Draft rules with the model"}</h2>
        <p class="lede">
          {fixed
            ? "The model reads the names, types and dates in this folder, and a short part of a few files, and proposes rules."
            : "Give a folder, and the model proposes rules for it from its names, types, dates and a short part of a few files. Or describe a change to the config."}{" "}
          Nothing is saved and nothing moves until you save the config.
        </p>
      </div>
      <form class={s.form} onSubmit={ask}>
        {!fixed && (
          <label class={s.labelled}>
            <span>Folder</span>
            <input
              type="text"
              list="suggest-folders"
              placeholder="~/Downloads"
              value={folder}
              spellcheck={false}
              autocapitalize="off"
              onInput={(e) => setFolder(e.currentTarget.value)}
            />
            <datalist id="suggest-folders">
              {status.folders.map((f) => (
                <option key={f.path} value={tilde(f.path)} />
              ))}
            </datalist>
          </label>
        )}
        <label class={s.labelled}>
          <span>{fixed ? "What to change (optional)" : "What to change"}</span>
          <input
            type="text"
            placeholder="Put invoices by year under Documents"
            value={prompt}
            onInput={(e) => setPrompt(e.currentTarget.value)}
          />
        </label>
        <div class={s.controls}>
          <label class={s.check}>
            <input type="checkbox" checked={metadataOnly} onChange={(e) => setMetadataOnly(e.currentTarget.checked)} />
            Names and metadata only, no file content
          </label>
          <button type="submit" disabled={asking || (!target && !prompt.trim())}>
            <Icon name="models" />
            {asking ? "Asking the model" : "Ask the model"}
          </button>
        </div>
      </form>
      {asking && <p class="stamp">The model reads the folder and writes rules. A local model can take a minute.</p>}
      {outcome && "error" in outcome && (
        <div class={s.error} role="alert">
          <pre>{outcome.error}</pre>
        </div>
      )}
      {outcome && "result" in outcome && (
        <Draft result={outcome.result} onInsert={() => insert(outcome.result, outcome.sent)} onDiscard={() => setOutcome(null)} />
      )}
    </section>
  );
}

function Draft({ result, onInsert, onDiscard }: { result: SuggestResult; onInsert(): void; onDiscard(): void }) {
  const by = result.provider ? `${result.provider} (${result.model})` : result.model;
  return (
    <div class={`frame ${s.draft}`}>
      <div class={`frame-head ${s.draftHead}`}>
        <h3>Draft by {by}</h3>
        <span class={s.spacer} />
        <button type="button" class="quiet small" onClick={onDiscard}>
          Discard
        </button>
        <button type="button" class="approve small" onClick={onInsert}>
          <Icon name="config" />
          Put in the config editor
        </button>
      </div>
      {result.summary && <p class={s.summary}>{result.summary}</p>}
      <pre class={s.yaml} aria-label="Draft config">
        {result.section.split("\n").map((line, i) => (
          <Fragment key={i}>
            {tokens(line).map((t, j) => (t.kind === "plain" ? t.text : <span key={j} class={s[t.kind]}>{t.text}</span>))}
            {"\n"}
          </Fragment>
        ))}
      </pre>
      {result.previews.map((p) => (
        <Preview key={p.folder} preview={p} />
      ))}
      <p class={`stamp ${s.note}`}>
        The preview does not ask the model, so rules on a category match nothing in it. In the editor, “Try it on a
        folder” can ask the model once the folder is saved.
      </p>
    </div>
  );
}

function Preview({ preview: p }: { preview: SuggestPreview }) {
  const tilde = useTilde();
  let state = p.error ?? "";
  if (!p.error) {
    state = `${plural(p.groups.length, "file", "files")} would change, ${p.skipped.length} would stay`;
    if (p.problems.length) state += `, ${p.problems.length} could not be planned`;
  }
  return (
    <div class={s.preview}>
      <h4>
        In <span class="path">{tilde(p.folder)}</span>
      </h4>
      <p class="stamp">{state}</p>
      {p.groups.length > 0 && (
        <ul class="rows">
          {p.groups.map((g, i) => (
            <Row key={g[0]?.from ?? i} actions={g} folder={p.folder} dest={p.dest || p.folder} />
          ))}
        </ul>
      )}
    </div>
  );
}

function Row({ actions, folder, dest }: { actions: Action[]; folder: string; dest: string }) {
  const { status } = useApp();
  const [first] = actions;
  if (!first) return null;
  const last = fileActions(actions).at(-1);
  const tags = addedTags(actions);
  return (
    <li class={s.row}>
      <span class={s.from}>{rel(first.from, folder, status.home)}</span>
      <Icon name="arrow" class={s.arrow} />
      <span class={s.to}>
        {last?.kind === "trash" && "Move to Trash"}
        {last && last.kind !== "trash" && where(last.to ?? "", folder, dest, status.home)}
        {!last && "Stays here"}
        {tags.length > 0 && <Tags tags={tags} />}
      </span>
    </li>
  );
}
