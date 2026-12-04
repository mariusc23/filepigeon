import { useEffect, useRef, useState } from "preact/hooks";
import { api, type ConfigField, type ConfigReference } from "../api";
import { kindLabel, type Suggestion } from "../complete";
import s from "./reference.module.css";

let loading: Promise<ConfigReference> | null = null;

export function useReference(): ConfigReference | null {
  const [ref, setRef] = useState<ConfigReference | null>(null);
  useEffect(() => {
    loading ??= api<ConfigReference>("/api/config/reference");
    let live = true;
    loading.then(
      (r) => live && setRef(r),
      () => {
        loading = null;
      },
    );
    return () => {
      live = false;
    };
  }, []);
  return ref;
}

interface Entry {
  path: string;
  depth: number;
  field: ConfigField;
}

function flatten(fields: ConfigField[], prefix = "", depth = 0, out: Entry[] = []): Entry[] {
  for (const f of fields) {
    const path = prefix ? `${prefix}.${f.key}` : f.key;
    out.push({ path, depth, field: f });
    if (f.fields) flatten(f.fields, path, depth + 1, out);
  }
  return out;
}


const refLabel = { rules: "a rule name", providers: "a provider name", categories: "a category name" };

function Facts({ field }: { field: ConfigField }) {
  const values = field.values ?? [];
  return (
    <>
      <p class={s.doc}>{field.doc}</p>
      {(values.length > 0 || field.ref) && (
        <p class={s.facts}>
          {values.map((v) => (
            <code key={v} class={s.value}>
              {v}
            </code>
          ))}
          {field.ref && <span>{values.length ? `or ${refLabel[field.ref]}` : `Takes ${refLabel[field.ref]}`}</span>}
        </p>
      )}
      {field.entry && <p class={s.facts}>Each key is a {field.entry}.</p>}
      {field.template && <p class={s.facts}>Takes placeholders.</p>}
      {field.default && (
        <p class={s.facts}>
          Default: <code>{field.default}</code>
        </p>
      )}
      {field.example && (
        <p class={s.facts}>
          Example: <code>{field.example}</code>
        </p>
      )}
    </>
  );
}

function Crumbs({ path }: { path: string }) {
  const parts = path.split(".");
  return (
    <span class={s.crumbs}>
      {parts.map((p, i) => (
        <span key={i} class={i === parts.length - 1 ? s.leaf : undefined}>
          {p}
        </span>
      ))}
    </span>
  );
}

interface PanelProps {
  refDoc: ConfigReference | null;
  focus: string;
  editable: boolean;
}

export function ReferencePanel({ refDoc, focus, editable }: PanelProps) {
  const [query, setQuery] = useState("");
  const list = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const box = list.current;
    const el = box?.querySelector<HTMLElement>(`[data-path="${CSS.escape(focus)}"]`);
    if (!box || !el || query) return;
    const top = el.offsetTop - box.offsetTop;
    if (top < box.scrollTop || top + el.offsetHeight > box.scrollTop + box.clientHeight) {
      box.scrollTop = Math.max(0, top - 8);
    }
  }, [focus, query, refDoc]);

  if (!refDoc) {
    return (
      <aside class={`frame ${s.panel}`} aria-label="Config reference">
        <div class={`frame-head ${s.head}`}>Reference</div>
      </aside>
    );
  }

  const q = query.trim().toLowerCase();
  const entries = flatten(refDoc.fields).filter(
    (e) => !q || e.path.toLowerCase().includes(q) || e.field.doc.toLowerCase().includes(q),
  );
  const placeholders = refDoc.placeholders.filter(
    (p) => !q || p.name.includes(q) || p.doc.toLowerCase().includes(q) || "placeholders".includes(q),
  );
  const places = refDoc.places.filter((p) => !q || p.name.includes(q) || "places".includes(q));
  const current = flatten(refDoc.fields).find((e) => e.path === focus);

  return (
    <aside class={`frame ${s.panel}`} aria-label="Config reference">
      <div class={`frame-head ${s.head}`}>
        <span>Reference</span>
        <input
          type="search"
          class={s.search}
          placeholder="Filter"
          aria-label="Filter the reference"
          value={query}
          onInput={(e) => setQuery(e.currentTarget.value)}
        />
      </div>
      <div class={s.cursor} aria-live="polite">
        {current ? (
          <>
            <Crumbs path={current.path} />
            <span class={s.kind}>{kindLabel[current.field.kind]}</span>
            <Facts field={current.field} />
          </>
        ) : (
          <p class={s.hint}>
            Put the cursor on a key to see what it does.{editable && " Ctrl+Space suggests keys and values."}
          </p>
        )}
      </div>
      <div class={s.list} ref={list}>
        {entries.map((e) => (
          <section
            key={e.path}
            data-path={e.path}
            class={`${s.entry} ${e.depth === 0 ? s.top : ""} ${e.path === focus ? s.on : ""}`}
            style={{ "--depth": e.depth }}
          >
            <div class={s.line}>
              <code class={s.key}>{e.field.key}</code>
              <span class={s.kind}>{kindLabel[e.field.kind]}</span>
            </div>
            <Facts field={e.field} />
          </section>
        ))}
        {placeholders.length > 0 && (
          <section class={`${s.entry} ${s.top}`} style={{ "--depth": 0 }}>
            <div class={s.line}>
              <code class={s.key}>placeholders</code>
            </div>
            <p class={s.doc}>
              Templates put values into folder and file names: <code>{"{date} {vendor}"}</code>. Dates take a format
              with {refDoc.date_tokens.join(", ")}: <code>{"{created:yyyy-mm}"}</code>. A file that has no value for a
              placeholder keeps its name or place. A placeholder with a ? at the end, such as <code>{"{person?}"}</code>,
              is optional: without a value, the folder or the words that it is in drop out.
            </p>
            <dl class={s.placeholders}>
              {placeholders.map((p) => (
                <div key={p.name}>
                  <dt>
                    <code class={s.field}>{`{${p.name}}`}</code>
                    {p.model && <span class={s.kind}>model</span>}
                  </dt>
                  <dd>{p.doc}</dd>
                </div>
              ))}
            </dl>
            <p class={s.facts}>Any other name works too: the model fills it.</p>
          </section>
        )}
        {places.length > 0 && (
          <section class={`${s.entry} ${s.top}`} style={{ "--depth": 0 }}>
            <div class={s.line}>
              <code class={s.key}>places</code>
            </div>
            <p class={s.doc}>
              A path can start with a place, so that one config works on each computer:{" "}
              <code>{'path: "{downloads}/Invoices"'}</code>. Put quotes around it. On this computer:
            </p>
            <dl class={s.placeholders}>
              {places.map((p) => (
                <div key={p.name}>
                  <dt>
                    <code class={s.field}>{`{${p.name}}`}</code>
                  </dt>
                  <dd>{p.dir}</dd>
                </div>
              ))}
            </dl>
          </section>
        )}
        {entries.length === 0 && placeholders.length === 0 && places.length === 0 && <p class={s.hint}>Nothing matches “{query}”.</p>}
      </div>
    </aside>
  );
}

export interface PopupProps {
  id: string;
  items: Suggestion[];
  active: number;
  top: number;
  left: number;
  above: boolean;
  onPick(i: number): void;
}

export function Suggestions({ id, items, active, top, left, above, onPick }: PopupProps) {
  const list = useRef<HTMLUListElement>(null);
  useEffect(() => {
    list.current?.querySelector(`[aria-selected="true"]`)?.scrollIntoView({ block: "nearest" });
  }, [active]);
  const chosen = items[active];
  return (
    <div class={`${s.popup} ${above ? s.above : ""}`} style={{ top: `${top}px`, left: `${left}px` }}>
      <ul id={id} role="listbox" ref={list} aria-label="Suggestions">
        {items.map((it, i) => (
          <li
            key={it.label}
            id={`${id}-${i}`}
            role="option"
            aria-selected={i === active}
            onMouseDown={(e) => {
              e.preventDefault();
              onPick(i);
            }}
          >
            <span>{it.label}</span>
            <span class={s.detail}>{it.detail}</span>
          </li>
        ))}
      </ul>
      {chosen?.doc && <p class={s.popupDoc}>{chosen.doc}</p>}
    </div>
  );
}
