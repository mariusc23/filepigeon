import { useEffect, useMemo, useState } from "preact/hooks";
import { api, SignedOut, type RecipeAddResult, type RecipeInfo } from "../api";
import { configStore } from "../configstore";
import { useApp, useCan, useTilde } from "../context";
import { Icon } from "../icons";
import { useStore } from "../store";
import { definedNames } from "../yamlpath";
import s from "./recipes.module.css";

// A recipe goes into the editor text only. The editor saves it, so the
// preview and the reference show the change first.
export function RecipesPanel() {
  const { fail } = useApp();
  const { configure } = useCan();
  const { draft } = useStore(configStore);
  const [list, setList] = useState<RecipeInfo[] | null>(null);
  const providers = useMemo(() => definedNames(draft ?? "", "providers"), [draft]);
  const [open, setOpen] = useState("");
  const [others, setOthers] = useState(false);

  useEffect(() => {
    if (!configure) return;
    api<RecipeInfo[]>("/api/recipes").then(setList, fail);
  }, [configure, fail]);
  if (!configure || !list) return null;

  const shown = list.filter((r) => r.here || others);
  const hidden = list.length - list.filter((r) => r.here).length;
  return (
    <section class={s.panel} aria-labelledby="recipes-title">
      <div class={s.head}>
        <h2 id="recipes-title">Recipes</h2>
        <p class="lede">
          Tested rules for common jobs. A recipe goes into the editor above with a comment that names it, so you see the
          change before you save. Paths start with a place, so they fit this computer.
        </p>
      </div>
      <ul class={`frame ${s.list}`}>
        {shown.map((r) => (
          <Recipe
            key={r.name}
            recipe={r}
            providers={providers}
            open={open === r.name}
            onToggle={() => setOpen(open === r.name ? "" : r.name)}
            onDone={() => setOpen("")}
          />
        ))}
      </ul>
      {hidden > 0 && (
        <button type="button" class={`quiet small ${s.others}`} onClick={() => setOthers(!others)}>
          {others ? "Hide the recipes for other systems" : `Show ${hidden} recipes for other systems`}
        </button>
      )}
    </section>
  );
}

function Recipe(props: {
  recipe: RecipeInfo;
  providers: string[];
  open: boolean;
  onToggle(): void;
  onDone(): void;
}) {
  const { recipe: r, providers, open } = props;
  const { toast, fail } = useApp();
  const tilde = useTilde();
  const [params, setParams] = useState<Record<string, string>>({});
  const [folder, setFolder] = useState("");
  const [provider, setProvider] = useState("");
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
        body: { name: r.name, yaml, params, folder: folder.trim(), provider },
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
      toast(`Recipe ${r.name} is in the editor: ${rules} on ${tilde(res.folder)}. Check it, then save.`);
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
    <li class={`${s.item} ${open ? s.open : ""}`}>
      <div class={s.row}>
        <div class={s.text}>
          <div class={s.title}>
            <code class={s.name}>{r.name}</code>
            {notes.map((n) => (
              <span key={n as string} class={s.note}>
                {n}
              </span>
            ))}
          </div>
          <p class={s.desc}>{r.description}</p>
          <p class={s.where}>
            On <span class="path">{tilde(r.folder_dir)}</span>
            {r.folder.path !== r.folder_dir && <span class={s.place}> ({r.folder.path})</span>}
          </p>
        </div>
        <button type="button" class="small" aria-expanded={open} disabled={!r.here} onClick={props.onToggle}>
          {open ? "Close" : "Add"}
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
          {r.needs_model && providers.length > 1 && (
            <label class={s.field}>
              <span>Provider</span>
              <select value={provider} onChange={(e) => setProvider(e.currentTarget.value)}>
                <option value="">The folder's provider</option>
                {providers.map((p) => (
                  <option key={p} value={p}>
                    {p}
                  </option>
                ))}
              </select>
            </label>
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
