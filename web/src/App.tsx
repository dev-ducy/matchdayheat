import { useEffect, useMemo, useRef, useState } from "react";
import { api, type CalendarDay, type League, type Match, type Reveal, type Team, type Verdict } from "./api";
import { addDays, iso, label, parse, time, today } from "./dates";
import { deviceId, useStored } from "./store";
import { startAnalytics, track } from "./analytics";

const VERDICTS: { id: Verdict; title: string; blurb: string }[] = [
  { id: "must_watch", title: "Must watch", blurb: "Clear the evening." },
  { id: "worth_it", title: "Worth it", blurb: "A good watch." },
  { id: "background", title: "Background", blurb: "Fine with something else on." },
  { id: "skip", title: "Skip", blurb: "You will not miss it." },
];

const FALLBACK_LEAGUES: League[] = [
  { id: "eng.1", name: "Premier League", country: "England" },
  { id: "esp.1", name: "La Liga", country: "Spain" },
  { id: "ger.1", name: "Bundesliga", country: "Germany" },
  { id: "ita.1", name: "Serie A", country: "Italy" },
  { id: "fra.1", name: "Ligue 1", country: "France" },
  { id: "uefa.champions", name: "Champions League", country: "Europe" },
  { id: "usa.1", name: "MLS", country: "United States" },
];

// ---- data hooks ------------------------------------------------------------

function useLoad<T>(load: (signal: AbortSignal) => Promise<T>, deps: unknown[]) {
  const [state, setState] = useState<{ data?: T; error?: string; loading: boolean }>({ loading: true });
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    const ctl = new AbortController();
    setState((s) => ({ ...s, loading: true, error: undefined }));
    load(ctl.signal).then(
      (data) => setState({ data, loading: false }),
      (e: Error) => { if (!ctl.signal.aborted) setState({ error: e.message, loading: false }); },
    );
    return () => ctl.abort();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, attempt]);
  return { ...state, retry: () => setAttempt((n) => n + 1) };
}

// ---- small pieces ----------------------------------------------------------

function Crest({ team, size = 28 }: { team: Team; size?: number }) {
  const [broken, setBroken] = useState(false);
  if (broken) {
    // No cached crest: a badge in the club's colour does the job.
    return (
      <span className="badge" style={{ width: size, height: size, background: `#${team.color || "333"}`, fontSize: size * 0.36 }}>
        {team.abbr.slice(0, 3)}
      </span>
    );
  }
  return <img className="crest" src={team.crest} alt="" width={size} height={size} loading="lazy" onError={() => setBroken(true)} />;
}

function Star({ on, onToggle, name }: { on: boolean; onToggle: () => void; name: string }) {
  return (
    <button className={`star${on ? " on" : ""}`} onClick={onToggle} aria-pressed={on}
      title={on ? `${name} is one of your teams` : `Make ${name} one of your teams`}>
      {on ? "★" : "☆"}
    </button>
  );
}

const WEIGHT: Record<string, number> = { goal: 8, penalty_goal: 8, own_goal: 8, red: 6, penalty_miss: 5, var: 2, yellow: 1 };
const ICON: Record<string, string> = { goal: "⚽", penalty_goal: "⚽", own_goal: "⚽", red: "🟥", yellow: "🟨", penalty_miss: "✖", sub: "⇄", var: "📺" };
const KIND: Record<string, string> = {
  goal: "Goal", penalty_goal: "Penalty scored", own_goal: "Own goal", red: "Red card", yellow: "Yellow card",
  penalty_miss: "Penalty missed", sub: "Substitution", var: "VAR review",
};
const STATS: [string, string][] = [
  ["totalShots", "Shots"], ["shotsOnTarget", "On target"], ["possessionPct", "Possession %"],
  ["wonCorners", "Corners"], ["saves", "Saves"], ["foulsCommitted", "Fouls"],
];

function HeatStrip({ reveal }: { reveal: Reveal }) {
  const buckets = new Array<number>(18).fill(0);
  for (const e of reveal.events) {
    if (e.shootout) continue;
    const i = Math.min(17, Math.max(0, Math.floor((Math.min(e.minute, 90) - 1) / 5)));
    buckets[i] += WEIGHT[e.kind] ?? 0;
  }
  const max = Math.max(...buckets, 1);
  return (
    <div className="heat" role="img" aria-label="Match heat by five-minute spell">
      {buckets.map((v, i) => (
        <span key={i} title={`${i * 5 + 1}–${(i + 1) * 5}′`} style={{ opacity: v ? 0.25 + 0.75 * (v / max) : 0.07 }} />
      ))}
    </div>
  );
}

function RevealPanel({ match, reveal }: { match: Match; reveal: Reveal }) {
  const events = reveal.events.filter((e) => e.kind !== "sub");
  const stat = new Map(reveal.stats.map((s) => [s.name, s]));
  return (
    <div className="reveal">
      <div className="scoreline">
        <span>{match.home.short}</span>
        <strong>{reveal.home_score}–{reveal.away_score}</strong>
        <span>{match.away.short}</span>
      </div>
      {reveal.home_pens != null && <div className="pens">{reveal.home_pens}–{reveal.away_pens} on penalties</div>}
      <HeatStrip reveal={reveal} />
      <div className="heat-axis"><span>1′</span><span>45′</span><span>90′</span></div>
      <ul className="events">
        {events.map((e, i) => (
          <li key={i} className={e.side}>
            <span className="clock">{e.clock}</span>
            <span aria-hidden>{ICON[e.kind] ?? "•"}</span>
            <span>{KIND[e.kind] ?? e.kind}{e.player ? ` · ${e.player}` : ""}{e.shootout ? " (shootout)" : ""}</span>
          </li>
        ))}
        {events.length === 0 && <li className="none">No goals, cards or penalties.</li>}
      </ul>
      <table className="stats">
        <tbody>
          {STATS.filter(([k]) => stat.has(k)).map(([k, name]) => (
            <tr key={k}><td>{stat.get(k)!.home ?? "–"}</td><th>{name}</th><td>{stat.get(k)!.away ?? "–"}</td></tr>
          ))}
        </tbody>
      </table>
      <div className="why">
        {(["drama", "quality", "stakes", "surprise"] as const).map((k) => (
          <span key={k}>{k} {reveal.scores[k] == null ? "n/a" : Math.round(reveal.scores[k]! * 100)}</span>
        ))}
      </div>
    </div>
  );
}

// A readable label for analytics. Who played is never a spoiler.
const matchName = (m: Match) => `${m.home.short} v ${m.away.short}`;

// ---- match card ------------------------------------------------------------

type Step = "idle" | "confirm" | "loading" | "shown";

// Your own call on a match you have watched. It feeds the verdict other
// people see, and it is how the scoring gets tuned.
function Thumb({ down }: { down?: boolean }) {
  return (
    <svg className={down ? "thumb down" : "thumb"} viewBox="0 0 24 24" width="18" height="18" aria-hidden="true">
      <path d="M2 10h4v11H2zM8 21h9.3a2 2 0 0 0 1.9-1.4l2.6-7.8A2 2 0 0 0 19.9 9H14l.8-4.2A2 2 0 0 0 12.9 2.5L8 10z" fill="currentColor" />
    </svg>
  );
}

// Agreeing is one tap. Disagreeing asks what the match really was, offering
// only the verdicts the site did not give.
function RateRow({ match, verdict, mine, rate }: {
  match: Match; verdict: { id: Verdict; title: string }; mine?: Verdict; rate: (m: Match, v: Verdict) => Promise<void>;
}) {
  const [mode, setMode] = useState<"idle" | "disagree" | "change">("idle");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const pick = (v: Verdict) => {
    setBusy(true);
    rate(match, v).then(() => { setMode("idle"); setError(null); }, (e: Error) => setError(e.message)).finally(() => setBusy(false));
  };
  const options = mode === "disagree" ? VERDICTS.filter((v) => v.id !== verdict.id) : VERDICTS;
  return (
    <div className="rate">
      {mode !== "idle" ? (
        <div className="rate-pick" role="group" aria-label="Your verdict on this match">
          <span>{mode === "disagree" ? "What was it really?" : "How was it?"}</span>
          {options.map((v) => (
            <button key={v.id} className={`chip ${v.id}`} aria-pressed={mine === v.id} disabled={busy} onClick={() => pick(v.id)}>{v.title}</button>
          ))}
          <button className="plain" onClick={() => setMode("idle")}>Cancel</button>
        </div>
      ) : mine ? (
        <span className="rate-done">
          {mine === verdict.id
            ? <><span className="voted"><Thumb /></span> You agreed</>
            : <>You said <b className={`chip ${mine}`}>{VERDICTS.find((v) => v.id === mine)!.title}</b></>}
          <button className="plain" onClick={() => setMode("change")}>Change</button>
        </span>
      ) : (
        <span className="rate-ask">
          <span>Watched it? Was <b className={`chip ${verdict.id}`}>{verdict.title}</b> right?</span>
          <button className="vote up" aria-label={`Yes, ${verdict.title} was right`} disabled={busy} onClick={() => pick(verdict.id)}><Thumb /></button>
          <button className="vote down" aria-label={`No, ${verdict.title} was wrong`} disabled={busy} onClick={() => setMode("disagree")}><Thumb down /></button>
        </span>
      )}
      {error && <p className="error">{error}</p>}
    </div>
  );
}

function MatchCard({ match, mine, toggleTeam, hideVerdict, rated, rate }: {
  match: Match; mine: Set<string>; toggleTeam: (t: Team) => void; hideVerdict: boolean;
  rated?: Verdict; rate: (m: Match, v: Verdict) => Promise<void>;
}) {
  const [unlocked, setUnlocked] = useState(false);
  const [hints, setHints] = useState<string[] | null>(null);
  const [reveal, setReveal] = useState<Reveal | null>(null);
  const [step, setStep] = useState<Step>("idle");
  const [error, setError] = useState<string | null>(null);

  const verdict = VERDICTS.find((v) => v.id === match.verdict);
  const masked = hideVerdict && !unlocked && !reveal;

  const about = { match_id: match.id, match_name: matchName(match), league: match.league, verdict: match.verdict ?? "none" };
  const loadHints = () => { track("hint_view", about); return api.hints(match.id).then(setHints, (e: Error) => setError(e.message)); };
  const loadReveal = () => {
    setStep("loading");
    track("reveal_score", about);
    api.reveal(match.id).then((r) => { setReveal(r); setStep("shown"); }, (e: Error) => { setError(e.message); setStep("idle"); });
  };

  return (
    <article className={`card ${match.state}`}>
      <header>
        <span className="when">
          {match.state === "live" ? <b className="live">● In progress</b>
            : match.state === "postponed" ? "Postponed"
            : match.state === "canceled" ? "Cancelled"
            : time(match.kickoff)}
          {match.round && <em> · {match.round.replace(/-/g, " ")}</em>}
        </span>
        {verdict && (masked
          ? <button className="chip masked" onClick={() => { setUnlocked(true); track("unmask_verdict", about); }}>Your team · show verdict</button>
          : <span className={`chip ${verdict.id}`}>{verdict.title}</span>)}
      </header>

      {[match.home, match.away].map((t) => (
        <div className="team" key={t.id}>
          <Crest team={t} />
          <span className="name">{t.name}</span>
          <Star on={mine.has(t.id)} onToggle={() => toggleTeam(t)} name={t.name} />
        </div>
      ))}

      {match.venue && match.state === "upcoming" && <div className="venue">{match.venue}</div>}

      {verdict && !masked && step !== "shown" && (
        <footer>
          {!hints && <button onClick={loadHints}>Give me a hint</button>}
          {step === "idle" && <button onClick={() => setStep("confirm")}>Reveal</button>}
          {step === "confirm" && (
            <span className="confirm">
              Show the score? <button className="danger" onClick={loadReveal}>Yes, spoil it</button>
              <button onClick={() => setStep("idle")}>No</button>
            </span>
          )}
          {step === "loading" && <span className="muted">Loading…</span>}
        </footer>
      )}
      {error && <p className="error">{error}</p>}
      {hints && !reveal && <ul className="hints">{hints.map((h) => <li key={h}>{h}</li>)}</ul>}
      {reveal && <RevealPanel match={match} reveal={reveal} />}
      {verdict && !masked && <RateRow match={match} verdict={verdict} mine={rated} rate={rate} />}
    </article>
  );
}

// ---- date bar --------------------------------------------------------------

// A month grid that marks the days with matches, which a native date input
// cannot do.
function CalendarButton({ date, setDate, has }: { date: string; setDate: (d: string) => void; has: Map<string, number> }) {
  const [open, setOpen] = useState(false);
  const [month, setMonth] = useState(() => date.slice(0, 7));
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => { if (open) setMonth(date.slice(0, 7)); }, [open, date]);
  useEffect(() => {
    if (!open) return;
    const away = (e: MouseEvent) => { if (!ref.current?.contains(e.target as Node)) setOpen(false); };
    const esc = (e: KeyboardEvent) => { if (e.key === "Escape") setOpen(false); };
    document.addEventListener("mousedown", away);
    document.addEventListener("keydown", esc);
    return () => { document.removeEventListener("mousedown", away); document.removeEventListener("keydown", esc); };
  }, [open]);

  const first = parse(`${month}-01`);
  const shift = (n: number) => setMonth(iso(new Date(first.getFullYear(), first.getMonth() + n, 1)).slice(0, 7));
  const count = new Date(first.getFullYear(), first.getMonth() + 1, 0).getDate();
  const cells: (string | null)[] = [
    ...Array.from({ length: first.getDay() }, () => null),
    ...Array.from({ length: count }, (_, i) => `${month}-${String(i + 1).padStart(2, "0")}`),
  ];
  return (
    <div className="cal" ref={ref}>
      <button className="wide" onClick={() => setOpen((o) => !o)} aria-expanded={open} aria-haspopup="dialog">
        <span aria-hidden>📅</span> {parse(date).toLocaleDateString(undefined, { month: "short", day: "numeric" })}
      </button>
      {open && (
        <div className="cal-pop" role="dialog" aria-label="Pick a day">
          <div className="cal-head">
            <button onClick={() => shift(-1)} aria-label="Previous month">‹</button>
            <strong>{first.toLocaleDateString(undefined, { month: "long", year: "numeric" })}</strong>
            <button onClick={() => shift(1)} aria-label="Next month">›</button>
          </div>
          <div className="cal-grid">
            {["S", "M", "T", "W", "T", "F", "S"].map((d, i) => <small key={i}>{d}</small>)}
            {cells.map((d, i) => d === null ? <span key={i} /> : (
              <button key={d} onClick={() => { setDate(d); setOpen(false); }}
                className={`${d === date ? "sel" : ""}${d === today() ? " today" : ""}${has.get(d) ? " has" : ""}`}
                aria-label={`${parse(d).toLocaleDateString(undefined, { month: "long", day: "numeric" })}${has.get(d) ? `, ${has.get(d)} matches` : ", no matches"}`}>
                {Number(d.slice(8))}
                <i className={has.get(d) ? "dot" : ""} />
              </button>
            ))}
          </div>
          <p className="cal-key"><i className="dot" /> match day</p>
        </div>
      )}
    </div>
  );
}

function DateBar({ date, setDate, days }: { date: string; setDate: (d: string) => void; days: CalendarDay[] }) {
  const has = useMemo(() => new Map(days.map((d) => [d.date, d.matches])), [days]);
  const strip = Array.from({ length: 9 }, (_, i) => addDays(date, i - 4));
  // Jump straight to the nearest day with football, in either direction.
  const jump = (dir: 1 | -1) => {
    const sorted = days.map((d) => d.date);
    const next = dir === 1 ? sorted.find((d) => d > date) : [...sorted].reverse().find((d) => d < date);
    setDate(next ?? addDays(date, dir));
  };
  return (
    <nav className="datebar" aria-label="Choose a day">
      <button onClick={() => jump(-1)} aria-label="Previous match day">‹</button>
      <div className="strip">
        {strip.map((d) => {
          const p = parse(d);
          return (
            <button key={d} className={`${d === date ? "sel" : ""}${d === today() ? " today" : ""}`} onClick={() => setDate(d)}
              aria-current={d === date ? "date" : undefined}>
              <small>{p.toLocaleDateString(undefined, { weekday: "short" })}</small>
              <span>{p.getDate()}</span>
              <i className={has.get(d) ? "dot" : ""} />
            </button>
          );
        })}
      </div>
      <button onClick={() => jump(1)} aria-label="Next match day">›</button>
      <CalendarButton date={date} setDate={setDate} has={has} />
      {date !== today() && <button className="wide" onClick={() => setDate(today())}>Today</button>}
    </nav>
  );
}

// ---- app -------------------------------------------------------------------

function Section({ title, blurb, tone, children }: { title: string; blurb?: string; tone: string; children: React.ReactNode }) {
  return (
    <section className={`group ${tone}`}>
      <h2>{title}{blurb && <small>{blurb}</small>}</h2>
      <div className="grid">{children}</div>
    </section>
  );
}

export default function App() {
  // The address bar carries league and day, so a view can be bookmarked or
  // shared. It never carries anything about a result.
  const params = useMemo(() => new URLSearchParams(location.search), []);
  const [savedLeague, saveLeague] = useStored("mh.league", "eng.1");
  const [league, setLeagueState] = useState(() => params.get("league") ?? savedLeague);
  const [date, setDate] = useState(() => (/^\d{4}-\d{2}-\d{2}$/.test(params.get("date") ?? "") ? params.get("date")! : iso(new Date())));
  const setLeague = (id: string) => { setLeagueState(id); saveLeague(id); track("select_league", { league: id }); };
  const pickDate = (d: string) => { setDate(d); track("select_date", { league, date: d }); };
  useEffect(() => { api.config().then((c) => startAnalytics(c.analytics), () => {}); }, []);
  useEffect(() => {
    history.replaceState(null, "", `?${new URLSearchParams({ league, date })}`);
  }, [league, date]);
  const [mineList, setMineList] = useStored<string[]>("mh.teams", []);
  const mine = useMemo(() => new Set(mineList), [mineList]);
  const toggleTeam = ({ id, name }: Team) => {
    track(mine.has(id) ? "unfollow_team" : "follow_team", { team_id: id, team_name: name, league });
    setMineList(mine.has(id) ? mineList.filter((t) => t !== id) : [...mineList, id]);
  };
  // Ratings you have given, remembered here so the card can show them back.
  const [ratings, setRatings] = useStored<Record<string, Verdict>>("mh.ratings", {});
  const rate = async (m: Match, v: Verdict) => {
    await api.rate(m.id, deviceId(), v);
    setRatings({ ...ratings, [m.id]: v });
    track("rate_match", { match_id: m.id, match_name: matchName(m), league: m.league, rating: v, verdict: m.verdict ?? "none", agrees: v === m.verdict });
  };

  const leagues = useLoad<League[]>((s) => api.leagues(s), []);
  // The tabs must never be missing, even if the list fails to load.
  const leagueList = leagues.data?.length ? leagues.data : FALLBACK_LEAGUES;
  const calendar = useLoad<CalendarDay[]>((s) => api.calendar(league, s), [league]);
  const matches = useLoad<Match[]>((s) => api.matches(league, date, s), [league, date]);

  // Opening the site on a day with no football is a dead end, so the first
  // view jumps to the next match day (or the latest one, out of season).
  const days = calendar.data ?? [];
  const nextDay = days.find((d) => d.date > date)?.date;
  const prevDay = [...days].reverse().find((d) => d.date < date)?.date;
  const [settled, setSettled] = useState(() => params.has("date"));
  useEffect(() => {
    if (settled || !calendar.data) return;
    setSettled(true);
    const t = today();
    if (calendar.data.some((d) => d.date === t)) return;
    const target = calendar.data.find((d) => d.date > t) ?? calendar.data[calendar.data.length - 1];
    if (target) setDate(target.date);
  }, [calendar.data, settled]);

  const list = matches.data ?? [];
  const isMine = (m: Match) => mine.has(m.home.id) || mine.has(m.away.id);
  const played = list.filter((m) => m.state === "played");
  // Your own teams get their own group: where a match sits in the verdict
  // groups is itself a hint, and you are going to watch these anyway.
  const yours = played.filter(isMine);
  const others = played.filter((m) => !isMine(m));
  const card = (m: Match, hide = false) => <MatchCard key={m.id} match={m} mine={mine} toggleTeam={toggleTeam} hideVerdict={hide} rated={ratings[m.id]} rate={rate} />;
  const rest = (state: Match["state"][]) => list.filter((m) => state.includes(m.state));

  return (
    <div className="app">
      <header className="top">
        <div className="brand">
          <img src="/favicon.svg" alt="" width={30} height={30} />
          <div><h1>MATCHDAY HEAT</h1><p>Find the games worth watching. No scores.</p></div>
        </div>
        <nav className="leagues" aria-label="Competition">
          {leagueList.map((l) => (
            <button key={l.id} className={l.id === league ? "sel" : ""} onClick={() => setLeague(l.id)}>{l.name}</button>
          ))}
        </nav>
        <DateBar date={date} setDate={pickDate} days={calendar.data ?? []} />
      </header>

      <main>
        <p className="context">{label(date)}{!matches.loading && list.length > 0 && ` · ${list.length} ${list.length === 1 ? "match" : "matches"}`}</p>

        {matches.error ? (
          <div className="empty"><p>Could not load matches: {matches.error}</p><button onClick={matches.retry}>Try again</button></div>
        ) : matches.loading && !matches.data ? (
          <div className="empty"><p>Loading…</p></div>
        ) : list.length === 0 ? (
          <div className="empty">
            <p>No matches on this day.</p>
            <div className="jump">
              {prevDay && <button onClick={() => pickDate(prevDay)}>‹ Last played: {label(prevDay)}</button>}
              {nextDay && <button onClick={() => pickDate(nextDay)}>Next up: {label(nextDay)} ›</button>}
            </div>
          </div>
        ) : (
          <>
            {yours.length > 0 && <Section title="Your teams" blurb="Verdicts hidden until you ask." tone="yours">{yours.map((m) => card(m, true))}</Section>}
            {VERDICTS.map((v) => {
              const ms = others.filter((m) => m.verdict === v.id);
              return ms.length > 0 && <Section key={v.id} title={v.title} blurb={v.blurb} tone={v.id}>{ms.map((m) => card(m))}</Section>;
            })}
            {others.some((m) => !m.verdict) && (
              <Section title="Verdict on its way" blurb="Finished; being scored." tone="pending">{others.filter((m) => !m.verdict).map((m) => card(m))}</Section>
            )}
            {rest(["live"]).length > 0 && <Section title="In progress" tone="live">{rest(["live"]).map((m) => card(m))}</Section>}
            {rest(["upcoming"]).length > 0 && <Section title="Still to come" tone="upcoming">{rest(["upcoming"]).map((m) => card(m))}</Section>}
            {rest(["postponed", "canceled"]).length > 0 && <Section title="Off" tone="off">{rest(["postponed", "canceled"]).map((m) => card(m))}</Section>}
          </>
        )}

        <aside className="about">
          <h3>How this works</h3>
          <p>
            Each finished match gets one of four verdicts, worked out from how much the result was in the balance, how
            much goalmouth action there was, what was at stake, and how unexpected it was. This page never receives a
            score unless you press Reveal on a match. Star a team and its matches keep even their verdict hidden.
            Once you have watched a match, rate it: when enough people have, their view nudges the verdict, and
            every rating tells us where the scoring is wrong.
          </p>
        </aside>
        <nav className="legal" aria-label="About this site">
          <a href="/watch">All competitions</a>
          <a href="/privacy">Privacy</a>
          <a href="/support">Support</a>
        </nav>
      </main>
    </div>
  );
}
