import { useEffect, useMemo, useState } from "preact/hooks";
import { api, SignedOut, type Detected, type Providers, type RecipeAddResult, type RecipeInfo } from "../api";
import { Empty, PageHeader } from "../components";
import { configStore, loadConfig } from "../configstore";
import { serverName } from "../format";
import { useApp, useCan, useTilde } from "../context";
import { Icon } from "../icons";
import { useStore } from "../store";
import { definedNames } from "../yamlpath";
import s from "./recipes.module.css";

// A recipe goes into the editor text only. The editor saves it, so the
// preview and the reference show the change first.
export function Recipes({ arg }: { arg: string }) {
  const { fail } = useApp();
  const { configure } = useCan();
  const { draft, saved } = useStore(configStore);
  const [list, setList] = useState<RecipeInfo[] | null>(null);
  const [found, setFound] = useState<Detected[]>([]);
  const providers = useMemo(() => definedNames(draft ?? "", "providers"), [draft]);
  const inSaved = useMemo(() => addedRecipes(saved), [saved]);
  const inDraft = useMemo(() => addedRecipes(draft ?? ""), [draft]);
  const [open, setOpen] = useState("");
  const [filters, setFilters] = useState(() => parseFilters(arg));
  const { query, tags, status, rulesOnly, others } = filters;

  // The filters change the address with replaceState, so the route can keep
  // an old arg. A hashchange, such as a click on Recipes in the sidebar,
  // reads the address again.
  useEffect(() => {
    const sync = () => {
      const hash = location.hash.slice(1);
      const slash = hash.indexOf("/");
      setFilters(parseFilters(slash < 0 ? "" : decodeURIComponent(hash.slice(slash + 1))));
    };
    addEventListener("hashchange", sync);
    return () => removeEventListener("hashchange", sync);
  }, []);
  useEffect(() => {
    if (!configure) return;
    if (configStore.get().draft === null) loadConfig().catch(fail);
    api<RecipeInfo[]>("/api/recipes").then(setList, fail);
    api<Providers>("/api/providers").then((p) => setFound(p.detected.filter((d) => d.Found)), fail);
  }, [configure, fail]);

  // replaceState changes the address without a hashchange event, so typing
  // in the search box does not add an entry to the history for each key.
  const update = (patch: Partial<Filters>) => {
    const next = { ...filters, ...patch };
    setFilters(next);
    const text = formatFilters(next);
    history.replaceState(null, "", text ? `#recipes/${encodeURIComponent(text)}` : "#recipes");
  };

  const lede =
    "Tested rules for common jobs. Adding a recipe puts it in the config editor with a comment that names it, so you see the change before you save.";
  if (!configure) {
    return (
      <>
        <PageHeader title="Recipes" lede={lede} />
        <Empty title="Recipes need full access">This web UI may not change the config.</Empty>
      </>
    );
  }
  if (!list) return <PageHeader title="Recipes" lede={lede} />;

  const stateOf = (r: RecipeInfo): RecipeState => {
    const savedV = inSaved.get(r.name);
    const draftV = inDraft.get(r.name);
    if (draftV !== undefined && (savedV === undefined || draftV > savedV)) return "unsaved";
    if (savedV === undefined) return "new";
    return savedV < r.version ? "update" : "added";
  };
  const isAdded = (r: RecipeInfo) => ["added", "update"].includes(stateOf(r));
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  const base = (r: RecipeInfo, skipTags = false) =>
    (r.here || others) &&
    (!rulesOnly || !r.needs_model) &&
    (status === "all" || (status === "added") === isAdded(r)) &&
    words.every((w) => haystack(r).includes(w)) &&
    (skipTags || tags.every((t) => r.tags.includes(t)));
  const shown = list.filter((r) => base(r));
  const elsewhere = list.filter((r) => !r.here).length;
  const facets = new Map<string, number>();
  for (const r of list) {
    if (!base(r, true)) continue;
    for (const t of r.tags) if (tags.every((x) => r.tags.includes(x))) facets.set(t, (facets.get(t) ?? 0) + 1);
  }
  const tagList = [...new Set([...list.flatMap((r) => r.tags)])]
    .filter((t) => tags.includes(t) || facets.has(t))
    .sort((a, b) => (facets.get(b) ?? 0) - (facets.get(a) ?? 0) || a.localeCompare(b));
  const toggleTag = (t: string) => update({ tags: tags.includes(t) ? tags.filter((x) => x !== t) : [...tags, t] });
  const filtered = words.length > 0 || tags.length > 0 || status !== "all" || rulesOnly;
  const clear = () => update({ query: "", tags: [], status: "all", rulesOnly: false });
  const addedCount = list.filter((r) => (r.here || others) && isAdded(r)).length;

  return (
    <>
      <PageHeader title="Recipes" lede={lede} />
      <div class={s.toolbar}>
        <input
          type="search"
          class={s.search}
          placeholder="Search recipes"
          aria-label="Search recipes"
          value={query}
          spellcheck={false}
          onInput={(e) => update({ query: e.currentTarget.value })}
        />
        <span class="segmented" role="group" aria-label="Show">
          {(
            [
              ["all", "All"],
              ["new", "Not added"],
              ["added", `Added${addedCount ? ` ${addedCount}` : ""}`],
            ] as const
          ).map(([value, label]) => (
            <button key={value} type="button" aria-pressed={status === value} onClick={() => update({ status: value })}>
              {label}
            </button>
          ))}
        </span>
        <label class={s.check}>
          <input type="checkbox" checked={rulesOnly} onChange={(e) => update({ rulesOnly: e.currentTarget.checked })} />
          Works without a model
        </label>
        {elsewhere > 0 && (
          <label class={s.check}>
            <input type="checkbox" checked={others} onChange={(e) => update({ others: e.currentTarget.checked })} />
            Other systems ({elsewhere})
          </label>
        )}
      </div>
      {tagList.length > 0 && (
        <div class={s.tags} role="group" aria-label="Tags">
          {tagList.map((t) => (
            <button
              key={t}
              type="button"
              class={s.tag}
              aria-pressed={tags.includes(t)}
              onClick={() => toggleTag(t)}
            >
              {t}
              <span class={s.count}>{facets.get(t) ?? 0}</span>
            </button>
          ))}
        </div>
      )}
      <p class={s.summary} aria-live="polite">
        {shown.length === list.length ? `${list.length} recipes` : `${shown.length} of ${list.length} recipes`}
        {filtered && (
          <button type="button" class="quiet small" onClick={clear}>
            Clear filters
          </button>
        )}
      </p>
      {shown.length === 0 ? (
        <Empty title="No recipe matches">Try other words, or remove a tag.</Empty>
      ) : (
        <ul class={s.grid}>
          {shown.map((r) => (
            <Recipe
              key={r.name}
              recipe={r}
              state={stateOf(r)}
              providers={providers}
              servers={found.filter((d) => !providers.includes(d.Name))}
              selectedTags={tags}
              onTag={toggleTag}
              open={open === r.name}
              onToggle={() => setOpen(open === r.name ? "" : r.name)}
              onDone={() => setOpen("")}
            />
          ))}
        </ul>
      )}
    </>
  );
}

type Status = "all" | "new" | "added";
type RecipeState = "new" | "unsaved" | "added" | "update";

interface Filters {
  query: string;
  tags: string[];
  status: Status;
  rulesOnly: boolean;
  others: boolean;
}

function parseFilters(text: string): Filters {
  const p = new URLSearchParams(text);
  const show = p.get("show");
  return {
    query: p.get("q") ?? "",
    tags: (p.get("tags") ?? "").split(",").filter(Boolean),
    status: show === "new" || show === "added" ? show : "all",
    rulesOnly: p.get("rules") === "1",
    others: p.get("others") === "1",
  };
}

function formatFilters(f: Filters): string {
  const p = new URLSearchParams();
  if (f.query) p.set("q", f.query);
  if (f.tags.length) p.set("tags", f.tags.join(","));
  if (f.status !== "all") p.set("show", f.status);
  if (f.rulesOnly) p.set("rules", "1");
  if (f.others) p.set("others", "1");
  return p.toString();
}

const haystack = (r: RecipeInfo) =>
  [r.name, r.description, r.folder.path, r.folder_dir, ...r.tags].join(" ").toLowerCase();

// addedRecipes reads the comments that "recipe add" writes, such as
// "# recipe receipts v1", and gives the highest version of each recipe.
function addedRecipes(yaml: string): Map<string, number> {
  const out = new Map<string, number>();
  for (const m of yaml.matchAll(/#.*?\brecipe ([a-z0-9][a-z0-9-]*) v(\d+)/g)) {
    const [, name = "", version = ""] = m;
    const v = Number(version);
    if (v > (out.get(name) ?? 0)) out.set(name, v);
  }
  return out;
}

function Recipe(props: {
  recipe: RecipeInfo;
  state: RecipeState;
  providers: string[];
  servers: Detected[];
  selectedTags: string[];
  onTag(tag: string): void;
  open: boolean;
  onToggle(): void;
  onDone(): void;
}) {
  const { recipe: r, providers, servers, open } = props;
  const { toast, fail } = useApp();
  const tilde = useTilde();
  const [params, setParams] = useState<Record<string, string>>({});
  const [folder, setFolder] = useState("");
  const [choice, setChoice] = useState("");
  const firstServer = servers[0];
  const picked = choice || (providers.length === 0 && firstServer ? `server:${firstServer.Name}` : "");
  const [kind, pickedName = ""] = picked.split(":");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const add = async (e: Event) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      const yaml = configStore.get().draft ?? "";
      const res = await api<RecipeAddResult>("/api/recipes/add", {
        method: "POST",
        body: {
          name: r.name,
          yaml,
          params,
          folder: folder.trim(),
          provider: kind === "config" ? pickedName : "",
          detected: kind === "server" ? pickedName : "",
        },
      });
      if (configStore.get().draft !== yaml) {
        setError("The text in the editor changed while the recipe was added. Add it again.");
        return;
      }
      if (!res.changed) {
        toast(`The config has recipe ${r.name} already.`);
        props.onDone();
        return;
      }
      configStore.set({ draft: res.yaml, error: "" });
      const rules = res.rules.length ? `rules ${res.rules.join(", ")}` : "its folder";
      const added = res.new_provider ? ` and provider ${res.new_provider}` : "";
      toast(`Recipe ${r.name}${added} ${added ? "are" : "is"} in the editor: ${rules} on ${tilde(res.folder)}. Check it, then save.`);
      props.onDone();
      location.hash = res.rules[0] ? `#config/${encodeURIComponent(res.rules[0])}` : "#config";
    } catch (err) {
      if (err instanceof SignedOut) fail(err);
      else setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const notes = [
    r.needs_model && "needs a provider",
    r.platforms.length > 0 && `${r.platforms.join(", ")} only`,
  ].filter(Boolean);
  return (
    <li class={`frame ${s.card} ${open ? s.open : ""}`}>
      <div class={s.row}>
        <div class={s.text}>
          <div class={s.title}>
            <code class={s.name}>{r.name}</code>
            {props.state === "added" && <span class={`${s.note} ${s.added}`}>Added</span>}
            {props.state === "unsaved" && (
              <a class={`${s.note} ${s.unsaved}`} href="#config">
                In the editor, not saved
              </a>
            )}
            {props.state === "update" && <span class={`${s.note} ${s.update}`}>v{r.version} available</span>}
            {notes.map((n) => (
              <span key={n as string} class={s.note}>
                {n}
              </span>
            ))}
          </div>
          <p class={s.desc}>{r.description}</p>
        </div>
      </div>
      <div class={s.foot}>
        <div class={s.meta}>
          {r.tags.length > 0 && (
            <span class={s.cardTags}>
              {r.tags.map((t) => (
                <button
                  key={t}
                  type="button"
                  class={s.tagLink}
                  aria-pressed={props.selectedTags.includes(t)}
                  title={`Show the recipes tagged ${t}`}
                  onClick={() => props.onTag(t)}
                >
                  #{t}
                </button>
              ))}
            </span>
          )}
          <span class={s.where}>
            On <span class="path">{tilde(r.folder_dir)}</span>
          </span>
        </div>
        <button type="button" class="small" aria-expanded={open} disabled={!r.here} onClick={props.onToggle}>
          {open ? "Close" : props.state === "new" ? "Add" : "Add again"}
        </button>
      </div>
      {open && (
        <form class={s.form} onSubmit={add}>
          <label class={s.field}>
            <span>Folder</span>
            <input
              type="text"
              placeholder={tilde(r.folder_dir)}
              value={folder}
              spellcheck={false}
              autocapitalize="off"
              onInput={(e) => setFolder(e.currentTarget.value)}
            />
          </label>
          {r.params.map((p) => (
            <label key={p.name} class={s.field}>
              <span>{p.description}</span>
              <input
                type="text"
                placeholder={p.default}
                value={params[p.name] ?? ""}
                spellcheck={false}
                autocapitalize="off"
                onInput={(e) => {
                  const v = e.currentTarget.value;
                  setParams((cur) => {
                    const next = { ...cur };
                    if (v.trim()) next[p.name] = v;
                    else delete next[p.name];
                    return next;
                  });
                }}
              />
            </label>
          ))}
          {r.needs_model && (providers.length > 1 || servers.length > 0) && (
            <label class={s.field}>
              <span>Provider</span>
              <select value={picked} onChange={(e) => setChoice(e.currentTarget.value)}>
                {providers.length > 0 && <option value="">The folder's provider</option>}
                {providers.map((p) => (
                  <option key={p} value={`config:${p}`}>
                    {p}
                  </option>
                ))}
                {servers.map((d) => (
                  <option key={d.Name} value={`server:${d.Name}`}>
                    {serverName(d.Name)}, {d.Model} (adds a provider)
                  </option>
                ))}
              </select>
            </label>
          )}
          {r.needs_model && providers.length === 0 && servers.length === 0 && (
            <p class={s.hint}>
              This recipe needs a model, and no model server is running. Start LM Studio, Ollama or the filepigeon app,
              or add a provider on the <a href="#models">Models</a> screen.
            </p>
          )}
          <div class={s.actions}>
            <details class={s.source}>
              <summary>Show the recipe</summary>
              <pre>{r.yaml}</pre>
            </details>
            <button type="submit" class="approve small" disabled={busy}>
              <Icon name="config" />
              Put in the editor
            </button>
          </div>
          {error && (
            <div class={s.error} role="alert">
              <pre>{error}</pre>
            </div>
          )}
        </form>
      )}
    </li>
  );
}
