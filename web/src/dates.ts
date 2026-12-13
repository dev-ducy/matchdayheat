// Local calendar days as YYYY-MM-DD strings.
export const iso = (d: Date) =>
  `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
export const parse = (s: string) => { const [y, m, d] = s.split("-").map(Number); return new Date(y, m - 1, d); };
export const addDays = (s: string, n: number) => { const d = parse(s); d.setDate(d.getDate() + n); return iso(d); };
export const today = () => iso(new Date());
export const label = (s: string) => {
  const t = today();
  if (s === t) return "Today";
  if (s === addDays(t, -1)) return "Yesterday";
  if (s === addDays(t, 1)) return "Tomorrow";
  return parse(s).toLocaleDateString(undefined, { weekday: "long", month: "short", day: "numeric" });
};
export const time = (isoTime: string) =>
  new Date(isoTime).toLocaleTimeString(undefined, { hour: "numeric", minute: "2-digit" });
