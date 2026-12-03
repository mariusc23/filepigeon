import { api, type ConfigFile } from "./api";
import { store } from "./store";

export interface ConfigState {
  path: string;
  version: string;
  saved: string;
  draft: string | null;
  saving: boolean;
  stale: boolean;
  error: string;
}

export const STALE = "The file changed on disk after you opened it.";

export const configStore = store<ConfigState>({
  path: "",
  version: "",
  saved: "",
  draft: null,
  saving: false,
  stale: false,
  error: "",
});

export async function loadConfig(): Promise<void> {
  const c = await api<ConfigFile>("/api/config");
  configStore.set({ path: c.path, version: c.version, saved: c.yaml, draft: c.yaml, stale: false, error: "" });
}

// onConfigEvent keeps a draft with unsaved changes when the file changes on
// disk, and marks it stale, so that a save cannot silently replace the new
// file.
export function onConfigEvent(data: { error?: string; version?: string }): string {
  const cfg = configStore.get();
  if (data.error) {
    configStore.set({ error: data.error });
    return data.error;
  }
  if (cfg.saving || data.version === cfg.version) return "";
  if (cfg.draft === null || cfg.draft === cfg.saved) configStore.set({ draft: null });
  else configStore.set({ stale: true, error: STALE });
  return "";
}
