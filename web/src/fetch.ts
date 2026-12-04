import { useEffect, useState } from "preact/hooks";
import { api } from "./api";
import { useApp } from "./context";

export function useFetch<T>(path: string, initial: T, enabled = true): T {
  const { tick, fail } = useApp();
  const [data, setData] = useState<T>(initial);
  useEffect(() => {
    if (!enabled) return;
    let current = true;
    api<T>(path).then(
      (d) => current && setData(d),
      (err) => current && fail(err),
    );
    return () => {
      current = false;
    };
  }, [path, tick, enabled, fail]);
  return data;
}
