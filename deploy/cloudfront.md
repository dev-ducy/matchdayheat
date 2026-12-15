# CloudFront in front of the cluster

How `matchdayheat.com` is served through CloudFront while the OpenShift
cluster stays the only origin.

## Shape

```
visitor ──> CloudFront (matchdayheat.com, www) ──> matchdayheat-origin.ducy.dev ──> router ──> nginx ──> API
             Amazon certificate                     Let's Encrypt certificate
```

- Visitors only ever see CloudFront. The cluster's address appears in DNS
  only under the `origin` name, and nginx refuses requests that did not
  come through CloudFront.
- Everything the site reads is identical for every visitor, so CloudFront
  serves it from cache. Only rating submissions always reach the cluster.

## What gets cached

The origin already sends suitable headers; CloudFront is set to honour them
rather than impose its own lifetimes.

| Path | Lifetime today | Notes |
|---|---|---|
| `/assets/*` | 1 year, immutable | content-hashed build output |
| `/` and other pages | revalidate every time | cheap: answered with 304 |
| `/api/v1/matches` | 1 minute | new verdicts appear within a minute of scoring |
| `/api/v1/leagues`, `/config` | 5 minutes | |
| calendar | 15 minutes | |
| hints, reveal | 1 hour | |
| team crests | 1 week | |
| `POST …/rating` | never cached | passed straight through |

Query strings are part of the cache key (the matches endpoint uses them).
Cookies and other headers are not.

## Changes needed in this repo

1. **Stop the router's session cookie.** The router currently adds
   `Set-Cookie` and `Cache-Control: private` to every response, which would
   stop CloudFront caching anything. Fix: annotate the origin route with
   `haproxy.router.openshift.io/disable_cookies: "true"`.
2. **Origin route and certificate.** Retarget `deploy/k8s/prod/matchdayheat.yaml`
   from `matchdayheat.com` / `www` to the single name `matchdayheat-origin.ducy.dev`.
   Let's Encrypt keeps working because that name points straight at the
   cluster.
3. **Origin lock.** CloudFront adds a secret header to every origin request;
   nginx returns 403 without it (`/healthz` exempt for the kubelet). The
   value lives in a Secret mounted into the web pod, not in the image or
   this repo.
4. **Visitor address for rating limits.** Behind CloudFront the router sees
   Amazon's address, so the per-address rate limit and the five-devices
   rule would treat all visitors as one. nginx should take the address from
   `CloudFront-Viewer-Address` instead, and only when the secret header is
   present.
5. **Serve stale on outage.** Add `stale-if-error=86400` to API responses so
   CloudFront keeps serving the last good copy for a day if the cluster or
   its uplink is down.
6. **Content Security Policy.** No change: the site and API stay same-origin.

## AWS resources

| Resource | Setting |
|---|---|
| Route 53 hosted zone | `matchdayheat.com` |
| ACM certificate (us-east-1) | `matchdayheat.com`, `www.matchdayheat.com`, DNS-validated |
| CloudFront distribution | aliases: both names; HTTP/2 and HTTP/3; redirect HTTP to HTTPS; compression on |
| Origin | `matchdayheat-origin.ducy.dev`, HTTPS only, TLS 1.2+, secret header |
| Default behaviour | GET/HEAD, cache by origin headers |
| `/api/*` behaviour | all methods, cache GET by origin headers plus query string, forward `CloudFront-Viewer-Address` |
| `www` | CloudFront function redirecting to the bare domain |

Not included, deliberately: WAF (the origin lock and rate limits cover the
one write endpoint), S3, Lambda, logging to S3.

## DNS

Registration stays at Directnic; only the nameservers change.

| Record | Type | Value | When |
|---|---|---|---|
| nameservers (at Directnic) | NS | the four Route 53 servers for the new zone | first |
| `origin` | A | cluster's public address | before the origin certificate |
| ACM validation names | CNAME | values ACM generates | before the distribution |
| `matchdayheat.com` | A + AAAA alias | the distribution | last |
| `www` | A + AAAA alias | the distribution | last |

No mail records exist for the domain today. If mail is wanted on it later,
MX/SPF/DKIM go in the same zone.

## Order of work

1. Create the hosted zone; switch nameservers at Directnic; wait for the
   change to be visible.
2. Add `origin`; apply the origin route and certificate; confirm
   `https://matchdayheat-origin.ducy.dev` serves the site.
3. Ship the nginx and API changes (cookie annotation, origin lock in
   report-only form, viewer address, stale-if-error).
4. Request the ACM certificate; create the distribution; test it on its
   `*.cloudfront.net` name, including a rating and the rate limit.
5. Point the bare domain and `www` at the distribution.
6. Turn the origin lock from report-only to enforcing.
7. Remove the hostname the site used before the rename: its route, certificate
   and DNS record.

Nothing is live on `matchdayheat.com` today, so no step causes downtime.

## Limits of this design

- Ratings fail while the cluster or its uplink is down; reads carry on from
  cache.
- A match scored during an outage does not appear until the cluster is back.
- The cluster's inbound port stays open, protected by the secret header
  rather than closed.
- Cost is expected to sit inside CloudFront's free allowance at current
  traffic, plus the hosted zone's monthly fee. Confirm against current AWS
  pricing before relying on it.
