# HTTP stack — serve wiring and cache doctrine

<!-- Living doc extracted from AGENTS.md 2026-10-12 (220-line budget).
     The WHY behind the middleware chain, the ETag skip policy, and the
     render-buffering fix. Adoption history and considered-but-not-adopted
     alternatives: docs/planning/archived/2026-10-12_12-47_SUPERB-*.md.
     Post-adoption gate receipt (2026-11-12 run 9: 65/0/0, exit 0, tree
     114a54d): docs/buildflow-dev-gate.md — this exact stack passed the
     formal calm-window gate. -->

## Middleware chain

appkit defaults (since the v0.12 bump, 2026-11-12): **Server-Timing → Recovery
→ RequestID → Logging → [Timeout(30s)] → SecurityHeaders** — Server-Timing is
the appkit default OUTERMOST middleware (v0.10+), so the header observes the
full span including auth; pbx-lens wires NO explicit timing middleware.
`WriteTimeout: appkit.NoTimeout` drops the Timeout middleware — exports and
the recording WAV stream are unbounded by contract, and the former 30 s
deadline truncated both (`StreamExportCalls` honors ctx; the WAV proxy
builds its upstream request on `r.Context()`).

ExtraMiddlewares, in strict order (Server-Timing left this list on the
appkit v0.12 bump — it is the default stack's outermost entry, ABOVE these;
the opt-in CSP nonce and report-only middlewares from the CSP section ride
between SecurityHeaders and Compression):

1. **auth** — the identity session gate when `-auth-db` is set (2026-11-11
   usermgmt adoption; the htpasswd middleware it replaced is gone from the
   tree): session enrichment → CSRF → public-path bypass + session
   requirement, composed ONCE in `internal/identity/identity.go`. `/login`,
   `/auth/*`, `/app.css`, and `/robots.txt` stay public; browsers (Accept:
   text/html or HX-Request) get 303 to `/login`, API clients 401. Sessions
   are SQL-backed (`session_token` cookie, SameSite=Strict; the `Secure` flag
   follows the WebAuthn origins' scheme — all-HTTPS origins set it
   (`allOriginsHTTPS`), plain-http origins omit it, because browsers drop
   Secure cookies on plain http and localhost is the exempt dev posture) in
   the identity DB — they survive restarts. Registration closes itself after
   the first account (`MaxUsers: 1`): the first `/login` visitor on a
   trusted LAN becomes the operator. WebAuthn needs a secure context
   (HTTPS or localhost); `-auth-rpid`/`-auth-origin` override the derived
   RPID/origin (IP/localhost listen addresses derive `localhost`, since
   go-webauthn refuses an IP RPID at construction). An optional Pocket ID
   SSO lane (the `-auth-oidc-*` flags) rides `/auth/oauth/pocketid/*`
   beside the passkey panel: lazy IdP discovery (an outage costs a login,
   never the boot) and a fail-closed group allowlist. Identity projections
   join `/health/ready` (live/stopped ready; backoff/draining/failed not).
   Without `-auth-db` the serve runs unauthenticated — the localhost dev
   posture the probes rely on. CSRF (httputil/nosurf, `X-Csrf-Token`
   header, `csrf_token` cookie) guards the only mutations, the `/auth/*`
   ceremonies; the loginpage's JS carries the token from its meta tag.
   NOTE: nosurf requires same-origin attestation (Origin/Referer) on
   secure-classified POSTs — tests must send Host+Origin+Referer like a
   browser.
2. **`httputil.SecurityHeaders`** (Pareto P1-T5/T6, 2026-10-17) — tightens the
   appkit default for an internal single-operator tool: `Referrer-Policy:
   no-referrer` (the internal host + query strings must not leak to the
   recording/audio origin), `X-Content-Type-Options: nosniff`, and
   `X-Robots-Tag: noindex` via the config's `Custom` map (the HTML pages
   carry the meta robots tag already; the header covers exports and
   `/api/*` uniformly). The appkit default SecurityHeaders still runs OUTER
   in the default stack; the inner `Set` calls win, so the effective values
   are ours while the default's `X-Frame-Options: DENY` survives untouched.
   Header-only and set before the first write, so every value rides into
   304 revalidations. Pinned by `TestSecurityHeadersContract`.
3. **Server-Timing** — NO explicit wiring since the appkit v0.12 bump
   (2026-11-12): the library middleware is appkit's default OUTERMOST stack
   entry (v0.10+; the explicit `servertiming.ServerTimingMiddleware()` append
   that sat here between CSP and Compression was deleted on the bump). The
   library constructor was adopted 2026-11-04 (the pre-constructor hand-wrap
   around `WrapServerTiming` was deleted then — one wrapper, the library's).
   Gating decision: UNCONDITIONAL — the serve UI is single-operator behind the
   identity session gate (login is the operator's own passkey, or the
   group-gated Pocket ID SSO lane when `-auth-oidc-issuer` is set), the
   header's
   timing detail is accepted leak surface, and the
   probes pin header presence; if a public route ever appears,
   `ServerTimingMiddlewareWhen(pred)` gates it per request at zero
   overhead when the predicate fails. The library constructor also
   propagates the matched `r.Pattern` back from its forked request (the
   hand-wrap did not).
   Handlers add named metrics with `MeasureServerTiming(r.Context(), name)`
   and MUST call `stop()` BEFORE any `if err` branch and before the first
   body write: the header flushes at the first write, and metrics recorded
   after it are silently dropped. Streaming routes therefore time only their
   pre-first-write hops (metadata fetch, response headers).
4. **`httputil.Compression`** (`DefaultCompressionConfig`) — q-value
   negotiation. MUST sit OUTER of ETag so tags hash identity bodies
   (go-etag's ordering doctrine: compress-inner would hash the compressed
   bytes per encoding).
5. **`web.ETagMiddleware`** (go-etag/server, `DefaultETagConfig` +
   `SkipIfPresent: true`).

## ETag skip policy

`skipBodyCaching` in `internal/web/caching.go` excludes:

- `/frag/staleness` + `/api/freshness` — the embedded age changes every
  response; a tag would never match.
- prefix `/api/export.` + suffix `/recording` — unbounded streams must never
  be buffered for hashing.

All four `ETagConfig` hooks are wired (pinned v0.6.2): `OnETagGenerated` /
`On304` / `OnBufferOverflow` feed the `/api/ops` cache counters, and
`OnError` (2026-11-04) counts post-commit write failures — a client gone
mid-flush drops the buffered body after the header already committed,
unreportable through net/http, so the counter is the only witness
(`write_errors` in the JSON payload, the ops page's ETag card).

## Recording proxy: two bounded hops, unbounded body (T19 extraction, 2026-10-18)

The recording proxy (`GET /calls/{kind}/{id}/recording`, WAV with MP3
fallback) makes TWO upstream hops, both bounded by
`web.DefaultUpstreamTimeout` (30 s; the serve flag `-recording-timeout`
overrides): (1) the recording-metadata fetch
deadline and (2) the WAV response-headers deadline. The BODY then streams
unbounded (WriteTimeout is NoTimeout by contract) — a slow download never
trips the hop budget, and the Server-Timing metrics name each hop
(pre-first-write only, per the Server-Timing rule above). Total request
lifetime is therefore bounded by hops + body size, never by a global
deadline that would truncate large recordings (the former 30 s WriteTimeout
did exactly that). Pinned end-to-end by
`TestRecordingProxyTimingHopBudget` (both hops appear in Server-Timing,
no body metric) and by the fast-fail pair
`TestRecordingUpstreamTimeoutBoundsMetadata` (504) /
`TestRecordingUpstreamTimeoutBoundsWavHeaders` (502) — the stalled
upstream fails fast without stretching the header budget. (2026-10-25:
the doc previously named a `TestRecordingProxySlowUpstreamStaysBounded`
that never existed; the claims are now pinned under their real names.)

Auth adds no third hop (2026-11-12): the identity gate answers from the
LOCAL session store — one indexed SQL read of the cookie's session row —
before the first upstream hop, so the two-hop budget is unchanged under
`-auth-db`; an unauthenticated request never reaches the recording
handler at all (303 to `/login` for browsers, 401 for API clients), and
the per-client-address recording throttle (429 + `Retry-After`, loopback
exempt) sits behind the gate, so only authenticated peers can spend it.

## Export streams: the firstpage metric (plan P13, 2026-10-25)

The export endpoints (`/api/export.jsonl`, `/api/export.csv`) carry ONE
named metric, `firstpage`: request parse plus the FIRST keyset page
fetch — the time-to-first-row a consumer feels. It is stopped at the
first emitted row, or at stream end when a filter matched nothing; the
body loop is never timed (the doctrine above). A zero-row stream writes
no body, so the handler commits the header explicitly
(`WriteHeader(200)` after the fallback stop) — without that, the
wrapper's lazy header injection would silently drop `firstpage` AND
`total` exactly when nothing matched. Pinned by
`TestExportCarriesFirstPageTiming` (both formats, plus the zero-row
case).

## Render buffering (the flush trap)

`web.render` renders templ components into a `bytes.Buffer` and performs ONE
atomic write. templ's streaming writer flushes per section; go-etag bails to
untagged streaming on any Flush — without the buffer, HTML pages got ZERO
ETags. Found by live probe, not by tests; the war story lives in
docs/gotchas.md.

Exact `Content-Length` on buffered identity renders (2026-10-15, plan
M11/F29): the buffer alone still shipped chunked at 25k+ bytes — Go's
implicit 2 KiB sniffing buffer overshoots on big bodies — so `render` states
the length explicitly before writing. The compression middleware then owns
it: `httputil` v1.5.0 DELETES the handler-set length when it actually
gzip-encodes and PRESERVES it on identity responses (verified in the module
source at v1.5.0 and re-verified at the current v1.9.1 pin). `TestCacheSemanticsHardening` pins both directions.

## Cache-Control: no-cache (2026-10-12)

Every HTML response (pages AND fragments — all funnel through `render`)
carries `Cache-Control: no-cache`: browsers and htmx polls must revalidate
(ETag → 304 when unchanged) instead of silently serving stale HTML. The
header survives into go-etag's 304 because it is set before the first write;
`assertConditionalGET(..., wantNoCache=true)` pins the contract on the 200
AND the 304. Streams (export/recording) opt out; the static assets are not
HTML but carry `no-cache` too and revalidate through the same ETag chain.

### The nav-id volatility trap (found live, 2026-10-15 — plan M8/F28)

The no-cache contract above was DOCUMENTED but never exercised live after a
real change. The live probe found it silently broken: the shell's
`SimpleNav` carried no `BaseProps.ID`, so the library's
`utils.EnsureID("mobile-menu", "")` minted a RANDOM id (crypto/rand, 8
bytes) into the mobile-menu markup on EVERY render. Page bodies were unique
per request → ETags never matched → every navigation and fragment poll was a
full 200 (fragments dodge it only because they embed no nav). Measured:
three consecutive `/` fetches carried three different ETags.

Fix, then resolution: the shell first pinned `BaseProps.ID: "pbx-lens-nav"`
(EnsureID returns a non-empty id unchanged; it flows SimpleNav → Nav →
mobile-menu), and the live probe then showed `/`, `/app.css`,
`/frag/dashboard` all 304 on If-None-Match, `no-cache` surviving into the
304, and the skip policy still keeping `/frag/staleness` untagged. On
2026-11-20 the workaround retired: templ-components v1.27.x derives a
CONTENT-HASHED mobile-menu id from the nav's props (`tc-n-<16-hex>`), so
the nav renders deterministically with no shell pin. Pinned by
`TestNavIDIsDeterministic` (rewritten 2026-11-20): it renders the page
twice and fails if any `aria-controls` id varies between renders. The
UPSTREAM FILING CANDIDATE is closed: deterministic-by-default now ships in
the library itself; evidence above.

Fragment Server-Timing budget (2026-10-15, empty-ish index, M8/F29):
`/frag/dashboard` total ≈ 1.2 ms, `/frag/staleness` ≈ 0.5 ms — both orders
of magnitude under the 30 s/60 s poll intervals; polling cost is negligible
per pass.

## CSP report-only sweep (2026-10-17, Pareto P1-T7)

`scripts/csp-sweep.js` boots the chain with `CSP_NONCE=1 CSP_REPORT_ONLY=1`
(both flags: scripts carry no nonce attribute in non-nonce mode, so
report-only alone would report every inline script against the empty
`'nonce-'`), drives six surfaces (/ , /dashboard, /ops, /search,
`/search?q=…`, a detail page) plus the theme-toggle and copy clicks, and
collects `securitypolicyviolation` events. First run: REAL violations — two
un-nonced library singleton scripts (the calls Table row-href script and the
CopyButton scripts, once per button). Fix: thread the per-request nonce into
`tableProps` and both copy affordances (the library already nonce-threads;
we just never passed it). Re-run: ZERO violations — the nonce policy is
**enforce-clean**. The enforce call: flip = enabling nonce mode
(`CSP_NONCE=1`) in the deploy config; kept report-only as the standing
opt-in until the next host deploy (owner gate, TODO_LIST).

**The nonce has ONE source in this stack: `httputil.WithNonce`.** Handlers read
it through `internal/web/nonce(r)` → `httputil.NonceFromRequest`. templ ships
its own reader (`templ.GetNonce(ctx)`), but it looks up a DIFFERENT context
key — it returns `""` here, and in nonce mode that is a silently blocked
script, not an error. Do not "simplify" the helper to `templ.GetNonce` unless
the middleware is replaced too (2026-10-25 go-appkit/templ deep dive, finding
F4).

Concurrent-poll ceiling (re-measured 2026-10-25 on a quiet box, 15-min load
≈ 5.9, poll-gate-verified window; original 2026-10-15 numbers in
parentheses): 304 revalidation ≈ 88 µs/op (82), full 200 ≈ 94 µs/op (101)
→ ~11k polls/s per box. At the 30 s
dashboard poll a viewer costs ~0.033 req/s; the cache contract, not CPU, is
the scaling story. (The raw FNV-64a tag hash alone is µs-scale, sized by
body: ≈22 µs @ 25 KB, ≈104 µs @ 122 KB — measured 2026-10-15.) The
2026-11-04 swap to the library `ServerTimingMiddleware` constructor was
verified performance-neutral: identical allocs/op (1216–1218 both trees)
and ns/op inside run noise on the loaded audit box (quiet-box ceiling
stands). The 2026-11-12 identity generation (`BenchmarkConcurrentPollIdentity`,
plan P08.7) adds the native-login tax: the same gated fragment through
session → CSRF → gate measured **+165 allocs/op (1223 → 1388) and +10.5
KB/op** against the auth-free chain — the stable signal, because ns/op on
that loaded box (sibling nix build + a concurrent session running) was
noise (358–443 µs vs 346–420 µs, the 304 arm "slower" and the 200 arm
"faster" simultaneously). Quiet-box ns comparisons await the next
poll-gate-verified window; the allocs say the identity chain is a fixed
~14% allocation overhead per poll, not a scaling hazard. The gate chain
alone (`BenchmarkIdentityGate*`, plan A19, session minted through the real
/auth/register ceremony): public-path bypass ≈ 7.4 µs (32 allocs),
sessionless 401 fast path ≈ 10.4 µs (38 allocs), valid session ≈ 47 µs
(150 allocs) — the operator's steady-state per-request auth cost is ~47 µs
(moderate-load box, 2026-11-12).

Ingest per-row cost (re-measured 2026-10-25 on the same quiet box,
`BenchmarkIngestCDR{Parse,Dispatch}`; the 2026-10-25 numbers taken under
concurrent build load — loadavg ≈ 30 — were ceilings, as suspected):
CDR parse ≈ 8.7 µs/row single-row batches (was 16–26 under load; the
encoding/csv reader setup dominates, so real poller batches amortize it),
≈ 72.5 KB and 29 allocs/row. Dispatch of a fresh stream through the memory
engine (command build + OCC save + bus + fold) ≈ 6.1 µs/row (was 10–12
under load), ≈ 7.9 KB and 85 allocs/row — per-new-row, not per-poll.
Identical replays cost the decide's hash compare plus a no-op round trip,
now measured (`BenchmarkIngestCDRReplayNoOp`, 2026-10-25, 15-min load ≈ 20
— expect the quiet-box number slightly lower): ≈ 5.1 µs/row, ≈ 3.3 KB and
76 allocs — ~20% under a fresh dispatch and ~2.4× less memory, so a source
re-offering already-indexed rows is priced just above the parse floor.

## Version, metrics, and readiness

`ServiceConfig.Version` → `GET /version` + `appkit_build_info`; `Metrics`
with the explicit `AllowUnauthenticated` opt-in → `GET /metrics` (Prometheus
text). Both exist beside the appkit `/health{,/live,/ready}` routes; auth
posture is the identity session gate (`-auth-db`) or loopback-only dev.

`/health/ready` is projection-worker readiness (2026-11-04, plan T17): the
serve wiring sets `ReadyCheck` to `cli.ProjectionWorkersReady` over
`sys.ProjectionHost().Status()`. The predicate asks ONE question — **is any
worker broken?** A worker in `backoff` (restarting, budget not yet spent) or
`failed` (restart budget exhausted, read model permanently behind) votes 503;
everything else votes ready. That asymmetry is forced by the host's
lifecycle: it is a **batch drainer**, not a live tail, so a healthy worker is
`idle` before the first drain, `running`/`live` during it, `draining` while
in-flight events finish, and `stopped` once caught up — and the serve poller
re-drains on every tick, so a healthy process spends most of its life
`stopped`. (The startup drain runs before `svc.Run`, so the first probe
already sees a caught-up read model.) The first cut of this predicate
required `running`/`live` and therefore answered 503 on a perfectly healthy
serve — `scripts/verify-ui-contract.js` Contract F caught it; the comment
pairs in `internal/cli/system.go` now cross-link the predicate with
`workerRoundState`, which reads the SAME states the opposite way (drain
success requires `stopped`). (Idea attribution: the readiness bridge pattern
is cqrs-htmx's health-bridge idea — docs/review/libs/cqrs-htmx.md — built
here on appkit's `ReadyCheck` plus projectionhost worker states.) The
identity context (2026-11-12) joins the SAME gate: `Identity.Ready()`
reports its projection workers by the same live/stopped-ready rule, and
the serve wiring ANDs the two verdicts — /ready answers only when both
bounded contexts' read models are servable. `/live` stays process-only by
design: a restarting projection worker is a readiness fact, not a liveness
one — killing the process over it would only prolong the outage.

## Route table: `GET /endpoints` (2026-11-28)

`http.ServeMux` cannot enumerate its patterns, so a hand-kept route list
drifts. The seam is `github.com/larsartmann/httputil/endpoints` (v0.2.0):
a `Registry` is the source of truth, and each route is declared through the
package's `mount` helper (`internal/web/server.go`,
`internal/identity/identity.go`), which mounts the handler AND records it
for the `GET /endpoints` listing in the same declaration. A rejected
declaration (a pattern ServeMux refuses) is boot-fatal, exactly as
ServeMux's own panic was. `web.Register(mux, sys, opts, routes)` mounts the
listing last; `internal/serve/serve.go` creates the registry and hands it
to both registrars.

- **Posture:** the listing sits on the service mux, so the identity session
  gate (in front of the mux) protects it like every page when `-auth-db` is
  set; without it the serve is the unauthenticated localhost dev posture.
- **What it lists:** only the routes pbx-lens declares itself (the web
  table, `GET /login`, the static assets). Library-owned routes are NOT
  listed: appkit's `/health{,/live,/ready}`, `/version`, `/metrics`, and
  usermgmt's `/auth/*` ceremonies (registered straight on the mux through
  unexported handlers). Close that gap when appkit exposes `Service.Routes`
  (pass `svc.Routes` instead of a local registry) and when usermgmt exposes
  its route table.
- **Adding a route:** add one `mount` row (pattern byte-identical to the
  ServeMux form, a one-line summary a developer can scan), then add the
  pattern to `webRouteTable` in `internal/web/endpoints_test.go`. Never
  call `mux.Handle`/`mux.HandleFunc` on the service mux.
- **Guards** (`internal/web/endpoints_test.go`): set equality between the
  listing and the explicit route table (both directions), HTML negotiation,
  HEAD through a real server, `405` on POST, the session-gate contract, and
  `TestServiceRoutesGoThroughTheRegistry`, a static scan of the `web` and
  `identity` packages that fails on any raw `mux.Handle*`. The ETag drift
  guard in `caching_test.go` parses the same `mount` literals.
- **Nix:** `endpoints` is a public module fetched from the proxy at the
  go.mod pin; after the go.mod change repair the vendor hash with
  `nix run .#update-vendor-hash` (CLEAN tree).
