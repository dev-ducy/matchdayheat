// Types mirror the API's three reveal levels. Nothing at level 0 can carry a
// result, so the list view cannot leak one even by accident.

export type Verdict = "must_watch" | "worth_it" | "background" | "skip";
export type State = "upcoming" | "live" | "played" | "postponed" | "canceled";

export interface League { id: string; name: string; country: string }
export interface Team { id: string; name: string; short: string; abbr: string; color: string; crest: string }
export interface Match {
  id: string; league: string; round?: string; kickoff: string; state: State;
  home: Team; away: Team; venue?: string; verdict: Verdict | null;
}
export interface CalendarDay { date: string; matches: number }

export interface RevealEvent { clock: string; minute: number; kind: string; side: "home" | "away" | ""; player?: string; shootout?: boolean }
export interface RevealStat { name: string; home: number | null; away: number | null }
export interface Reveal {
  id: string; home_score: number; away_score: number; home_pens?: number; away_pens?: number;
  attendance?: number; events: RevealEvent[]; stats: RevealStat[];
  scores: Record<"drama" | "quality" | "stakes" | "surprise", number | null>; total: number; hints: string[];
}

export const tz = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";

async function get<T>(path: string, signal?: AbortSignal): Promise<T> {
  const res = await fetch(path, { signal, headers: { Accept: "application/json" } });
  if (!res.ok) throw new Error(res.status === 404 ? "Not available yet" : `Server returned ${res.status}`);
  return res.json() as Promise<T>;
}

async function post(path: string, body: unknown): Promise<void> {
  const res = await fetch(path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
  if (!res.ok) throw new Error(res.status === 429 ? "Too many ratings from your network; try again in a minute" : `Server returned ${res.status}`);
}

const q = (params: Record<string, string>) => new URLSearchParams(params).toString();

export const api = {
  leagues: (s?: AbortSignal) => get<League[]>("/api/v1/leagues", s),
  matches: (league: string, date: string, s?: AbortSignal) =>
    get<{ matches: Match[] }>(`/api/v1/matches?${q({ league, date, tz })}`, s).then((r) => r.matches),
  calendar: (league: string, s?: AbortSignal) =>
    get<{ days: CalendarDay[] }>(`/api/v1/leagues/${encodeURIComponent(league)}/calendar?${q({ tz })}`, s).then((r) => r.days),
  hints: (id: string) => get<{ hints: string[] }>(`/api/v1/matches/${encodeURIComponent(id)}/hints`).then((r) => r.hints),
  reveal: (id: string) => get<Reveal>(`/api/v1/matches/${encodeURIComponent(id)}/reveal`),
  rate: (id: string, device: string, verdict: Verdict) => post(`/api/v1/matches/${encodeURIComponent(id)}/rating`, { device, verdict }),
  config: () => get<{ analytics?: string }>("/api/v1/config"),
};
