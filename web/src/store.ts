import { useEffect, useState } from "preact/hooks";

export interface Store<T> {
  get(): T;
  set(next: Partial<T>): void;
  subscribe(fn: () => void): () => void;
}

export function store<T extends object>(initial: T): Store<T> {
  let value = initial;
  const subs = new Set<() => void>();
  return {
    get: () => value,
    set(next) {
      value = { ...value, ...next };
      subs.forEach((fn) => fn());
    },
    subscribe(fn) {
      subs.add(fn);
      return () => subs.delete(fn);
    },
  };
}

export function useStore<T>(s: Store<T>): T {
  const [, setVersion] = useState(0);
  useEffect(() => s.subscribe(() => setVersion((n) => n + 1)), [s]);
  return s.get();
}
