import type { ComponentChildren } from "preact";
import { reasons } from "./format";
import { Icon } from "./icons";

export function Tags({ tags }: { tags: string[] }) {
  return (
    <>
      {tags.map((t) => (
        <span key={t} class="tag">
          <span>{t}</span>
        </span>
      ))}
    </>
  );
}

export function PageHeader({
  title,
  lede,
  actions,
}: {
  title: string;
  lede?: ComponentChildren;
  actions?: ComponentChildren;
}) {
  return (
    <header class="page-header">
      <div>
        <h1>{title}</h1>
        {lede && <p class="lede">{lede}</p>}
      </div>
      {actions && <div class="page-actions">{actions}</div>}
    </header>
  );
}

export function Empty({ title, children }: { title: string; children?: ComponentChildren }) {
  return (
    <div class="empty">
      <strong>{title}</strong>
      {children && <p>{children}</p>}
    </div>
  );
}

export function Path({ path, class: cls }: { path: string; class?: string }) {
  return (
    <span class={cls ? `clip ${cls}` : "clip"} title={path}>
      <bdi>{path}</bdi>
    </span>
  );
}

export function Reasons({ text }: { text?: string }) {
  return (
    <>
      {reasons(text).map((w) =>
        w.kind === "rule" ? (
          <a key={w.name} class="chip" href={`#config/${encodeURIComponent(w.name)}`} title={`Show rule ${w.name} in the config`}>
            <Icon name="config" />
            {w.name}
          </a>
        ) : (
          <span
            key={w.name}
            class="chip"
            role="img"
            aria-label={`Model ${w.name}`}
            title={w.cached ? `Model ${w.name}, answer from the cache` : `Model ${w.name}`}
          >
            <Icon name="models" />
          </span>
        ),
      )}
    </>
  );
}
