export type Kind = "move" | "copy" | "trash" | "tag";

export interface Action {
  kind: Kind;
  from: string;
  to?: string;
  reason?: string;
  review?: boolean;
  tags?: string[];
}

export interface QueueItem {
  id: number;
  folder: string;
  path: string;
  actions: Action[];
  status: string;
  error?: string;
}

export type Mode = "review" | "auto";

export interface FolderStatus {
  path: string;
  dest: string;
  mode: Mode;
  schedule?: string;
  copy?: boolean;
  provider?: string;
  rules: string[];
  rename?: string;
  recursive?: boolean;
  paused: boolean;
  last_run: string;
  last_error?: string;
  applied: number;
  queued: number;
}

export type WebAccess = "full" | "review" | "read";

export interface Status {
  home: string;
  config: string;
  paused_all: boolean;
  folders: FolderStatus[];
  web_access: WebAccess;
}

export interface PlanSummary {
  id: string;
  at: string;
  actions: number;
  reverted: number;
  first: Action;
}

export interface Entry {
  id: number;
  plan_id: string;
  at: string;
  action: Action;
  reverted: boolean;
}

export interface Provider {
  name: string;
  url: string;
  model: string;
  status: string;
}

export interface Detected {
  Name: string;
  URL: string;
  Model: string;
  Found: boolean;
}

export interface Providers {
  configured: Provider[];
  detected: Detected[];
}

export interface ConfigFile {
  path: string;
  yaml: string;
  version: string;
}

export type FieldKind = "object" | "map" | "list" | "string" | "bool" | "duration" | "strings" | "compare";

export type FieldRef = "rules" | "providers" | "categories";

export interface ConfigField {
  key: string;
  kind: FieldKind;
  doc: string;
  entry?: string;
  values?: string[];
  ref?: FieldRef;
  template?: boolean;
  place?: boolean;
  default?: string;
  example?: string;
  fields?: ConfigField[];
}

export interface Placeholder {
  name: string;
  doc: string;
  model?: boolean;
}

export interface PlaceDir {
  name: string;
  dir: string;
}

export interface ConfigReference {
  fields: ConfigField[];
  placeholders: Placeholder[];
  places: PlaceDir[];
  date_tokens: string[];
  default_categories: string[];
}

export interface EditResult {
  version: string;
  reload_error?: string;
}

export interface PreviewResult {
  groups: Action[][];
  skipped: string[];
  problems: { path: string; error: string }[];
}

export interface RecipeParam {
  name: string;
  description: string;
  default: string;
}

export interface RecipeInfo {
  name: string;
  description: string;
  version: number;
  author?: string;
  platforms: string[];
  tags: string[];
  params: RecipeParam[];
  folder: { path: string; dest?: string; rules: string[] };
  source: string;
  sum: string;
  needs_model: boolean;
  folder_dir: string;
  here: boolean;
  yaml: string;
}

export interface RecipeAddResult {
  yaml: string;
  section: string;
  rules: string[];
  folder: string;
  new: boolean;
  changed: boolean;
  new_provider?: string;
}

export interface SuggestPreview {
  folder: string;
  dest: string;
  groups: Action[][];
  skipped: string[];
  problems: { path: string; error: string }[];
  error?: string;
}

export interface SuggestResult {
  summary: string;
  provider: string;
  model: string;
  section: string;
  yaml: string;
  previews: SuggestPreview[];
}

export interface ApproveResult {
  plan_id: string;
  done: number;
  error?: string;
}

export interface UndoResult {
  plan_id: string;
  reverted: number;
  error?: string;
}

export interface ServerEvent {
  type: "status" | "queue" | "history" | "run" | "config";
  data?: { error?: string; version?: string };
}

export class SignedOut extends Error {}

interface Request {
  method?: "GET" | "POST" | "PUT";
  body?: unknown;
  headers?: Record<string, string>;
}

const keyItem = "filepigeon.key";

function storedKey(): string {
  try {
    return localStorage.getItem(keyItem) ?? "";
  } catch {
    return "";
  }
}

export async function api<T>(path: string, { method = "GET", body, headers = {} }: Request = {}): Promise<T> {
  const key = storedKey();
  const res = await fetch(path, {
    method,
    headers: {
      ...(body === undefined ? {} : { "Content-Type": "application/json" }),
      ...(key ? { "X-Filepigeon-Key": key } : {}),
      ...headers,
    },
    body: body === undefined ? undefined : JSON.stringify(body),
    credentials: "same-origin",
  });
  if (res.status === 401) throw new SignedOut();
  const text = await res.text();
  let data: { error?: string } | null = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch (err) {
    if (res.ok) throw err;
  }
  if (!res.ok) throw new Error(data?.error || `${res.status} ${res.statusText}`.trim());
  return data as T;
}

export async function startSession(token: string): Promise<void> {
  const res = await api<{ key?: string } | null>("/api/session", {
    method: "POST",
    headers: { Authorization: `Bearer ${token}` },
  });
  if (!res?.key) throw new Error("The server did not send a session key.");
  localStorage.setItem(keyItem, res.key);
}
