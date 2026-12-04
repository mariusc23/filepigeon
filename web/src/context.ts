import { createContext } from "preact";
import { useContext } from "preact/hooks";
import type { QueueItem, Status } from "./api";
import { tilde } from "./format";

export interface App {
  status: Status;
  queue: QueueItem[];
  tick: number;
  configTick: number;
  reload(): Promise<void>;
  toast(message: string, error?: boolean): void;
  fail(err: unknown): void;
}

export const AppContext = createContext<App | null>(null);

export function useApp(): App {
  const app = useContext(AppContext);
  if (!app) throw new Error("useApp outside AppContext");
  return app;
}

export function useCan(): { act: boolean; configure: boolean } {
  const { status } = useApp();
  return { act: status.web_access !== "read", configure: status.web_access === "full" };
}

export function useTilde(): (p: string) => string {
  const { status } = useApp();
  return (p) => tilde(p, status.home);
}
