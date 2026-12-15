import { useCallback, useState } from "react";

// Preferences live in the browser only; the server never learns them. The one
// thing sent is a rating you choose to give, under the random id below.
function read<T>(key: string, fallback: T): T {
  try {
    const raw = localStorage.getItem(key);
    return raw ? (JSON.parse(raw) as T) : fallback;
  } catch {
    return fallback;
  }
}

export function useStored<T>(key: string, fallback: T): [T, (v: T) => void] {
  const [value, setValue] = useState<T>(() => read(key, fallback));
  const set = useCallback((v: T) => {
    setValue(v);
    try { localStorage.setItem(key, JSON.stringify(v)); } catch { /* private mode: keep in memory */ }
  }, [key]);
  return [value, set];
}

// A random id for this browser, so a second rating of the same match replaces
// the first. It is not tied to anything else.
export function deviceId(): string {
  let id = read<string>("mh.device", "");
  if (!/^[0-9a-f-]{36}$/.test(id)) {
    id = crypto.randomUUID();
    try { localStorage.setItem("mh.device", JSON.stringify(id)); } catch { /* private mode: a new id each visit */ }
  }
  return id;
}
