import { api, type ConfigFile } from "./api";
import { store } from "./store";

export interface ConfigState {
  path: string;
  version: string;
  saved: string;
  draft: string | null;
  // The file on disk uses CRLF line ends. The editor text uses LF, as the
  // textarea does, so that offsets in the text match the textarea.
  crlf: boolean;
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
  crlf: false,
  saving: false,
  stale: false,
  error: "",
});

function fromFile(c: ConfigFile): Partial<ConfigState> {
  const text = c.yaml.replace(/\r\n?/g, "\n");
  const end = /\r?\n/.exec(c.yaml)?.[0];
  return { path: c.path, version: c.version, saved: text, draft: text, crlf: end === "\r\n", stale: false };
}

export async function loadConfig(): Promise<void> {
  configStore.set({ ...fromFile(await api<ConfigFile>("/api/config")), error: "" });
}

export function fileText(draft: string): string {
  return configStore.get().crlf ? draft.replace(/\n/g, "\r\n") : draft;
}

// onConfigEvent keeps a draft with unsaved changes when the file changes on
// disk, and marks it stale, so that a save cannot silently replace the new
// file.
export function onConfigEvent(data: { error?: string; version?: string }, fail: (err: unknown) => void): string {
  const cfg = configStore.get();
  if (data.error) {
    configStore.set({ error: data.error });
    if (!cfg.saving && cfg.draft !== null) checkInvalid(data.error).catch(fail);
    return data.error;
  }
  if (cfg.saving || data.version === cfg.version) return "";
  if (cfg.draft === null || cfg.draft === cfg.saved) configStore.set({ draft: null });
  else configStore.set({ stale: true, error: STALE });
  return "";
}

// An event for a file that does not load has no version, so the file on
// disk tells if the change came from another editor.
async function checkInvalid(error: string): Promise<void> {
  const disk = await api<ConfigFile>("/api/config");
  const cfg = configStore.get();
  if (cfg.saving || cfg.draft === null || disk.version === cfg.version) return;
  if (cfg.draft === cfg.saved) configStore.set({ ...fromFile(disk), error });
  else configStore.set({ stale: true, error: `${error}\n\n${STALE}` });
}
