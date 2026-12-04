import { useEffect, useState } from "preact/hooks";
import { api, type ConfigFile, type Detected, type EditResult, type Providers } from "../api";
import { Empty, PageHeader } from "../components";
import { useApp, useCan, useTilde } from "../context";
import s from "./models.module.css";

const serverNames: Record<string, string> = { lmstudio: "LM Studio", ollama: "Ollama" };

export function Models() {
  const { status, configTick, reload, toast, fail } = useApp();
  const { configure } = useCan();
  const tilde = useTilde();
  const [providers, setProviders] = useState<Providers | null>(null);

  useEffect(() => {
    let current = true;
    api<Providers>("/api/providers").then(
      (p) => current && setProviders(p),
      (err) => current && fail(err),
    );
    return () => {
      current = false;
    };
  }, [configTick, fail]);

  const add = async (d: Detected) => {
    try {
      const { version } = await api<ConfigFile>("/api/config");
      const res = await api<EditResult>("/api/config/providers", {
        method: "POST",
        body: { version, name: d.Name, url: d.URL, model: d.Model },
      });
      if (res.reload_error) toast(res.reload_error, true);
      else toast(`Added ${d.Name} to the config. Set provider: ${d.Name} on a folder to use it.`);
    } catch (err) {
      fail(err);
    }
    reload();
  };

  const header = (
    <PageHeader
      title="Models"
      lede={
        <>
          Providers come from <code>providers:</code> in{" "}
          <code>{status.config ? tilde(status.config) : "the config"}</code>.
        </>
      }
    />
  );
  if (!providers) {
    return (
      <>
        {header}
        <p class="stamp">Checking model servers.</p>
      </>
    );
  }
  const { configured, detected } = providers;
  return (
    <>
      {header}
      <section class={s.section}>
        <h2>In your config</h2>
        {configured.length ? (
          <ul class="frame rows">
            {configured.map((p) => {
              const ok = p.status.startsWith("ok");
              return (
                <li key={p.name} class={s.row}>
                  <span class={s.name}>{p.name}</span>
                  <span class={s.detail}>
                    <code>{p.model}</code>
                    <span>{p.url}</span>
                  </span>
                  <span class={`${s.state} ${ok ? s.ok : s.bad}`}>{ok ? "Available" : p.status}</span>
                </li>
              );
            })}
          </ul>
        ) : (
          <Empty title="No providers">Folders use rules only.</Empty>
        )}
      </section>
      <section class={s.section}>
        <h2>On this computer</h2>
        <ul class="frame rows">
          {detected.map((d) => {
            const inConfig = configured.some((p) => p.url === d.URL);
            return (
              <li key={d.Name} class={s.row}>
                <span class={s.name}>{serverNames[d.Name] ?? d.Name}</span>
                <span class={s.detail}>
                  {d.Found ? (
                    <>
                      <code>{d.Model}</code>
                      <span>
                        {d.URL}
                        {inConfig ? ", in your config" : ""}
                      </span>
                    </>
                  ) : (
                    <span>{d.URL}</span>
                  )}
                </span>
                {d.Found && !inConfig && configure ? (
                  <button type="button" class="small" onClick={() => add(d)}>
                    Add to config
                  </button>
                ) : (
                  <span class={`${s.state} ${d.Found ? s.ok : s.bad}`}>{d.Found ? "Running" : "Not running"}</span>
                )}
              </li>
            );
          })}
        </ul>
      </section>
    </>
  );
}
