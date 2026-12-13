// Google Analytics, only if the server names an id, and never for a browser
// that has asked not to be tracked. The id is either a GA4 measurement id
// (G-...), loaded directly, or a Tag Manager container (GTM-...), in which
// case the container decides what is sent on. Event parameters carry match
// and team ids and verdicts; they never carry a result.

declare global {
  interface Window { dataLayer: unknown[] }
  interface Navigator { globalPrivacyControl?: boolean }
}

let mode: "off" | "gtag" | "gtm" = "off";

// gtag.js reads the arguments object itself off the queue; an array of the
// same values is silently ignored.
function gtag(..._args: unknown[]) {
  // eslint-disable-next-line prefer-rest-params
  window.dataLayer.push(arguments);
}

function load(src: string) {
  const s = document.createElement("script");
  s.async = true;
  s.src = src;
  document.head.append(s);
}

export function startAnalytics(id: string | undefined) {
  if (mode !== "off" || !id || !/^(G|GTM)-[A-Z0-9]+$/.test(id)) return;
  if (navigator.globalPrivacyControl || navigator.doNotTrack === "1") return;
  window.dataLayer = window.dataLayer || [];
  if (id.startsWith("GTM-")) {
    window.dataLayer.push({ "gtm.start": Date.now(), event: "gtm.js" });
    load(`https://www.googletagmanager.com/gtm.js?id=${id}`);
    mode = "gtm";
  } else {
    gtag("js", new Date());
    gtag("config", id, { allow_google_signals: false, allow_ad_personalization_signals: false });
    load(`https://www.googletagmanager.com/gtag/js?id=${id}`);
    mode = "gtag";
  }
}

export type EventName =
  | "select_league" | "select_date" | "hint_view" | "reveal_score" | "unmask_verdict"
  | "rate_match" | "follow_team" | "unfollow_team";

export function track(name: EventName, params: Record<string, string | number | boolean> = {}) {
  // Tag Manager takes plain objects and matches triggers on `event`.
  if (mode === "gtm") window.dataLayer.push({ event: name, ...params });
  else if (mode === "gtag") gtag("event", name, params);
}
