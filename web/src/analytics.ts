// Google Analytics 4, only if the server names a measurement id, and never
// for a browser that has asked not to be tracked. Event parameters carry
// match and team ids and verdicts; they never carry a result.

declare global {
  interface Window { dataLayer: unknown[] }
  interface Navigator { globalPrivacyControl?: boolean }
}

let on = false;

// gtag.js reads the arguments object itself off the queue; an array of the
// same values is silently ignored.
function gtag(..._args: unknown[]) {
  // eslint-disable-next-line prefer-rest-params
  window.dataLayer.push(arguments);
}

export function startAnalytics(id: string | undefined) {
  if (on || !id || !/^G-[A-Z0-9]+$/.test(id)) return;
  if (navigator.globalPrivacyControl || navigator.doNotTrack === "1") return;
  window.dataLayer = window.dataLayer || [];
  gtag("js", new Date());
  gtag("config", id, { allow_google_signals: false, allow_ad_personalization_signals: false });
  const s = document.createElement("script");
  s.async = true;
  s.src = `https://www.googletagmanager.com/gtag/js?id=${id}`;
  document.head.append(s);
  on = true;
}

export type EventName =
  | "select_league" | "select_date" | "hint_view" | "reveal_score" | "unmask_verdict"
  | "rate_match" | "follow_team" | "unfollow_team";

export function track(name: EventName, params: Record<string, string | number | boolean> = {}) {
  if (on) gtag("event", name, params);
}
