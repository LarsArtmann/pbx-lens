<!-- docs/DOMAIN_LANGUAGE.md — the ubiquitous language of pbx-lens.
     Domain terms and definitions, not implementation details or API docs. -->

# Domain Language

> The ubiquitous language of pbx-lens. Every term used in code, conversations,
> and docs is defined here unambiguously. If a term is not in this table, it
> does not belong in a pbx-lens conversation.

## Core terms

| Term                            | Definition                                                                                                                                                                                                                                                                                                                                                                                                    | Where used in code                                                 |
| ------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------ |
| Observation                     | One row as seen by ONE source: the atomic unit of ingest. Immutable in practice; re-observing the same row must produce the same content.                                                                                                                                                                                                                                                                     | `calls.Observation`, `internal/calls/domain.go`                    |
| SourceKind                      | Which family a source row came from: `freeswitch-cdr`, `telnyx-conversation`, `webhook-log`, `agent-transcript`.                                                                                                                                                                                                                                                                                              | `calls.SourceKind`, `internal/calls/domain.go`                     |
| Direction                       | Call leg orientation: `inbound` or `outbound`. Caller-declared for Telnyx (its metadata exposes none); derived from dialplan context for FreeSWITCH.                                                                                                                                                                                                                                                          | `calls.Direction`, `internal/calls/domain.go`                      |
| NativeID                        | The source's own identifier for the row (CDR `uuid`, Telnyx conversation id). Never invented by the lens.                                                                                                                                                                                                                                                                                                     | `calls.NativeID`, `internal/calls/domain.go`                       |
| StreamID                        | `<kind>:<native-id>`. Deterministic, so re-ingesting the same source row targets the same event stream.                                                                                                                                                                                                                                                                                                       | `Observation.StreamID`, `internal/calls/events.go`                 |
| ContentHash                     | sha256 over the canonical Observation fields. Equality of hashes IS equality of observations: same hash on a live stream replays to zero events; a different hash supersedes via `call.corrected` (sources grow between polls — a Telnyx conversation gains messages).                                                                                                                                        | `Observation.ContentHash`, `internal/calls/events.go`              |
| Call stream                     | The event stream behind one StreamID; type `Call`. Holds the current observation (`call.observed`, superseded by `call.corrected` when the snapshot changes), its enrichment, and optionally a `call.retired` tombstone.                                                                                                                                                                                      | `calls.StreamType`, `internal/calls/events.go`                     |
| `call.record` / `call.observed` | The command (record this observation) and the event emitted when a stream is new; a changed snapshot on a live stream emits `call.corrected` instead.                                                                                                                                                                                                                                                         | `internal/calls/commands.go`, `internal/calls/events.go`           |
| Enrichment                      | Derived per-call data fetched from Telnyx — `CostMicros`/`CostCurrency` (Detail Records) and `InsightSummary` (conversations-insights, newest completed row). Hash-idempotent by value: an unchanged enrichment replays to zero events, and corrections carry it forward.                                                                                                                                     | `calls.Enrichment`, `internal/calls/domain.go`                     |
| EnrichmentSeed                  | The poller's per-pass work list: streams that still lack cost/insight, so enrichment fetches stay lazy (≤1 detail-list request per pass) and already-final fields skip their fetch.                                                                                                                                                                                                                           | `cli.SeedsFor`, `internal/cli/telnyx.go`                           |
| MOS                             | The call's Mean Opinion Score (1.0–5.0 voice quality) when a source reports one. Zero means "not reported" — it is the domain's "no data", not a score, so the dashboard keeps its honest placeholder until the first score lands and averages only over scored calls (`MOSKnown`).                                                                                                                           | `Observation.MOS`, `internal/calls/domain.go`                      |
| CostMicros / CostCurrency       | The call's billed cost from Telnyx Detail Records: an integer micro-unit amount (1 micro = 10⁻⁶ of the currency unit) plus its ISO currency. CostMicros zero means "not reported yet"; a later value arrives as `call.enriched` and is hash-idempotent thereafter.                                                                                                                                            | `calls.Enrichment`, `internal/calls/domain.go`                     |
| CallView                        | The read-model row the UI will render; one per stream, folded from `call.observed` into the `call_views` collection.                                                                                                                                                                                                                                                                                          | `calls.CallView`, `internal/calls/projection.go`                   |
| Index (the lens)                | The disposable sqlite database of CallViews. Always re-derivable from sources; delete-and-rebuild is a supported operation, not a failure mode.                                                                                                                                                                                                                                                               | `internal/app/app.go` (composition root)                           |
| Master.csv                      | FreeSWITCH's CDR export file; ships in 13- and 18-column templates the parser recognizes.                                                                                                                                                                                                                                                                                                                     | `internal/ingest/cdr/cdr.go` (`ParseWithOptions`)                  |
| FlexTime                        | Wire-level timestamp decoder for Telnyx: RFC3339Nano, then offset-less `2006-01-02T15:04:05`. Exists because Telnyx timestamps are precision-unstable across responses.                                                                                                                                                                                                                                       | `wire.FlexTime`, `internal/wire/flextime.go`                       |
| Excerpt                         | Short transcript preview stored on the Observation: the first user turn (what did they want?), falling back to the first turn of any role, capped at `DefaultExcerptMax` (200 runes). The selection rule is domain-owned (`calls.Excerpt`); mappers feed turns in.                                                                                                                                            | `calls.Excerpt`, `internal/calls/domain.go`                        |
| TurnRole                        | The transcript speaker role — `user` or `assistant`; every source's vocabulary normalizes onto it (the agent's caller/agent maps via `normalizeTurn`). Constants are byte-identical to the pre-enum strings, so ContentHash is unchanged.                                                                                                                                                                     | `calls.TurnRole`, `internal/calls/domain.go`                       |
| Age gate                        | Ingest-side retention: observations older than `-max-age` are refused with a `retention:age-cutoff` label instead of recorded (the ingest half of retention; the purge half is the tombstone). Shared by the serve poller and the one-shot ingest commands.                                                                                                                                                   | `cli.AgeGate`, `internal/cli/ingest.go`                            |
| Recording correlation           | Client-side join matching a Telnyx recording to its conversation via the shared `call_control_id` metadata field.                                                                                                                                                                                                                                                                                             | `RecordingByCallControl`, `internal/ingest/telnyx/map.go`          |
| E164 / ParticipantHash          | PII-policy primitives: normalized number and its sha256-truncated hash. Load-bearing in the `?pii=hash` export mode.                                                                                                                                                                                                                                                                                          | `internal/calls/domain.go`, `internal/web/export.go`               |
| Tombstone (call.retired)        | The retention event that removes a call from every read surface while its stream stays append-only; re-retiring is a no-op, so an interrupted purge reruns safely. Nothing may append after the tombstone: enrichment rejects (`call.enrich.after_retired`) and a changed snapshot rejects (`call.corrected.after_retired`) — either would re-create the purged view row; an unchanged re-poll stays a no-op. | `calls.CallRetired`, `internal/calls/events.go`                    |
| PollerHealth                    | The typed pass-health snapshot that crosses the ops seam: the poller's per-source counters plus the honest age/stale verdict (age -1 = no pass ever), produced by `cli.SourceCounters.Snapshot` and JSON-encoded only at the /api/ops route (routes declare through the `mount` seam and list at `GET /endpoints`). Replaced five hand-maintained map copies (deepening #1, 2026-11-20).                      | `cli.PollerHealth`, `internal/cli/poller.go`                       |
| Voice log                       | The transcript's presentation form: a terminal-style, top-down, tone-tagged line log (library Scrollback; the `?q=` search path hand-rolls the same look with per-turn anchors). A transcript is READING content, not a replay — no stagger animation.                                                                                                                                                        | `web.transcriptPane`, `internal/web/detail.templ`                  |
| Signal palette                  | The teal theming contract: `app.css` overrides the library's semantic tokens (`--color-tc-primary/-hover/-info`) after the theme import, so every library blue re-skins from one block. Raw `*-blue-*` classes in pbx-lens templates are banned (gate: `TestNoRawPaletteClasses`).                                                                                                                            | `internal/web/static/app.css`, `internal/web/palette_gate_test.go` |

## Transcript truth (2026-10-23)

**The lens performs NO speech-to-text.** `Transcript` is a verbatim mapping of
the source's own turns (Telnyx `user`/`assistant`; the FreeSWITCH agent's
`caller`/`agent`), so a transcript with no user turn means THE SOURCE wrote
none — never that a page filtered one out.

- **`SourceEvents`** — the source's non-speech rows (Telnyx `system` idle
  markers such as `[long silence]`, tool calls, blank text). They render as a
  muted "Source log" and are deliberately OUTSIDE `ContentHash`: hashing them
  would fork every stored view.
- **Idle markers** — match on role and shape only; the wording is explicitly
  not a contract. `[long silence]` means "no user turn arrived", NOT "the
  caller was silent". The 2026-10-23 forensic call had a human greeting and a
  closing line in the audio and zero user turns in the log (a greeting
  collision plus a turn that never closed before teardown).
- **Call-fact signals** on that shape: `no user turn`, `self-dial` (both
  parties the same number), and `Recording tail` (the recording runs well past
  the last turn).
- **Turn times** come from Telnyx's `sent_at`, never `created_at` — the latter
  is persistence time and can be a full minute late. Measured 2026-10-23 over
  the account's whole history: all 25 of 25 conversations carried wrong turn
  times under `created_at`, so this correction rewrote every Telnyx stream
  once (247 spoken turns, 37 markers across 6 streams).
- **A second ASR layer** is an owner-gated, clearly labelled variant that must
  never overwrite a source transcript.

## Signal thresholds — the single home for the NUMBERS (2026-10-23)

The vocabularies live above; the numbers live here, so a reader never has to
reverse-engineer `templ` or a scorer to learn what a bar actually is.

| Signal                    | Bar                                           | Where it fires                                        | What it does NOT mean                                                                                                                                                                                                                                                                  |
| ------------------------- | --------------------------------------------- | ----------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `no user turn` badge      | `len(Transcript) > 0 && CountRole(user) == 0` | call detail page (`internal/web/detail.templ`)        | not "the caller said nothing" — the SOURCE closed no turn                                                                                                                                                                                                                              |
| `source markers` badge    | `len(SourceEvents) > 0`                       | call detail page                                      | markers are not speech; they are the source's own notes                                                                                                                                                                                                                                |
| `self-dial` badge         | `FromNumber != "" && FromNumber == ToNumber`  | call detail page                                      | not proof of a misconfiguration — a test dial looks identical                                                                                                                                                                                                                          |
| `Recording tail` badge    | recording end − last turn START ≥ **20 s**    | call detail page (`query.TranscriptTailThreshold`)    | not "nobody spoke"; it means the source stopped annotating long before the line dropped. 20 s, not 30: the forensic call's tail was 29.2 s while the far end was still speaking at 44.3 s                                                                                              |
| bench `no-user-turn` rule | `expectations.expectsUserTurns` tri-state     | `inkasso-bench` (pbx-artmann `internal/inkassobench`) | absent ⇒ **WARN** (fact, not verdict); `true` ⇒ **FAIL** (a real conversation must have a user turn); `false` ⇒ rule off (voicemail/answering-machine fixtures). The offline modes (`--transcript`, `--conversation`) always WARN — an archived call cannot prove the collector failed |

Two rules of interpretation, worth more than the table:

- **A WARN is a fact about the source; a FAIL is a claim about the agent.** Never
  promote the first to the second without a live call that could have had a
  user turn.
- **Span vs tail are different questions.** The forensic report asked for the
  speech span (first to last speech in the AUDIO); the page renders the
  transcript tail (last recorded TURN to line end). Both are honest; they
  disagree whenever the recognizer lost the audio, which is exactly the case
  the badge exists to expose.

## Analytics denominators (2026-10-25)

Every dashboard rate names what it divides; these are the canonical
denominators, and a new card must pick one of them (or define its own here
first).

| Figure                                     | Denominator                                                                                           | Never includes                                                                                                 |
| ------------------------------------------ | ----------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------- |
| AI share (`AIRatio`)                       | all calls in the window (`Total`)                                                                     | nothing excluded — human calls are the complement, not a third bucket                                          |
| Spend mean (`CostPerMinute`)               | priced calls' own billed seconds (`CostSeconds`)                                                      | unpriced calls; a zero-second priced call; a second currency (mixed currency refuses to sum entirely)          |
| Segment rate (`CostPerMinute` per segment) | that segment's own priced seconds                                                                     | the window's other segments — a segment's rate never borrows another's seconds                                 |
| Answer rate (`Quality.Answered`)           | calls whose source reports a billsec (`DurationReported`, kind-gated by `SourceKind.ReportsDuration`) | agent-native rows (their zero duration means "not reported", never "unanswered" — silence is not failure)      |
| Short-call share (`Quality.ShortCalls`)    | ANSWERED calls (`Answered`)                                                                           | unanswered calls (they are the answer rate's own story, told in `UnansweredTop`)                               |
| No-user-turn share                         | calls whose transcript has any turns (`Transcripts`)                                                  | calls with no transcript at all — "no speech rows" is not "no user turn"                                       |
| Quality trend (`QualityTrend`)             | the prior week's transcribed calls                                                                    | a week whose share was zero (no meaningful move exists); rendered in percentage POINTS, never % of %           |
| Weekday baseline (`VolumeNote`)            | that weekday's complete days in the window                                                            | today's partial day (it must not dilute its own baseline); fewer than two prior same-weekdays → no note at all |

## Additive fields and the schema version (2026-10-23)

`ContentHash` is the observation's identity, and the decider answers an equal
hash with a no-op. That makes a field which is persisted but NOT hashed
(`SourceEvents`) invisible to history: it lands only when something else moves
the hash.

- **The mechanism:** `calls.ObservationSchemaVersion` (and
  `EnrichmentSchemaVersion`) rides the hash pre-image. Bumping it forces
  exactly ONE correction per re-ingested stream — the deliberate, sized
  alternative to silent drift. Bump it only when an unhashed field must reach
  history, and never for a cosmetic edit.
- **The backfill:** `pbx-lens refresh -db <dsn>` fetches from the source and
  classifies every stream (new / stale / additive-only / unchanged /
  unbuildable) WITHOUT writing; `-apply` re-ingests and rebuilds the search
  index. It defaults to an unbounded look-back, because the 48 h poll window
  is exactly what leaves history behind.
- **The detector:** `additive-only` in that report is the alarm for "the hashes
  match but the stored row lacks data the source has" — the class that would
  otherwise never heal.
- **Delivery is never automatic for Telnyx history.** Local-file sources
  (CDR, webhook log, agent transcripts) re-parse on every poller pass and heal
  for free; Telnyx conversations cost API budget, so the backfill stays an
  explicit operator command.

## Read-time call join (2026-10-23)

The per-call detail page is a READ-TIME join (`CallDetailPage`): the requested
source row is completed from its sibling row that observed the same call.

- **What joins:** only the FreeSWITCH uuid is shared (CDR ↔ agent-transcript);
  Telnyx and webhook ids live in other key spaces, so they never participate.
- **Precedence:** the requested row's facts and identity always win;
  `Also indexed as` names what was borrowed.
- **Local WAVs** resolve by the dialplan's stems plus a `{uuid}_*` sweep,
  because a FreeSWITCH row indexes no `RecordingRef`.
- **The list and dashboard** collapse duplicates into the REPRESENTATIVE row
  (CDR first, transcript only as fallback): one call renders once, and a call
  keeps the facts only its sibling recorded (the CDR cannot know the opening
  line). The export deliberately stays per-source — a forensic dump carries
  every row under its own identity (`internal/query/representative.go`).

## Identity and access (2026-11-12)

The lens serves ONE human — the pbx.artmann.tech operator. The identity
bounded context (cqrs-htmx usermgmt, `internal/identity/identity.go`) replaced
the htpasswd file; every term here is code truth:

- **Identity DB** (`-auth-db`, default `<state>/identity.db`) — the SQLite
  database holding user events, sessions, read models, and checkpoints over
  ONE shared handle. NOT the index DB: the index is re-derivable, the
  identity DB is not — it rides the nightly backup beside it.
- **Identity durability (2026-11-12, plan A5)** — `pbx-lens backup -db
  <identity.db> -out …` snapshots it with the same VACUUM INTO + verify
  chain as the index (`internal/backup` is DSN-agnostic; the nightly job
  backs up BOTH files). Retention and purge CANNOT touch it — structurally:
  `retention.Retire` dispatches only through the index `*system.System`, so
  the identity store is unreachable from that API; operationally: never
  point `-db` of ingest/refresh/purge at the identity file (those commands
  create index tables wherever `-db` points — see the lockout runbook).
  Pinned by `TestIdentityDBSnapshotRoundTripWhileLive` /
  `TestIdentityDBSnapshotCarriesSessionRows` (internal/identity).
- **The JSON export is a record, not a restore path (2026-11-21)** —
  `pbx-lens identity-export -auth-db <identity.db> -out users.json`
  writes who the identity database holds as plain JSON (`id`, `email`,
  `display_name`, `email_verified`, `totp_enabled` — no credential). The
  upstream import creates a user WITHOUT a passkey and, on the one-seat
  deployment, closes registration: an imported operator is locked out
  (`TestImportedAccountIsLockedOut`). Moving the account means restoring
  the snapshot. The verb opens EXISTING identity databases only
  (`identity.OpenExisting`): the identity opener creates its tables in
  whichever SQLite file it is handed — the mirror image of the index
  footgun above — so it refuses a missing file or a foreign database
  before writing anything, and takes `-auth-db`, never `-db`.
- **Operator bootstrap** — first-visitor becomes operator: `MaxUsers: 1`
  closes registration after the first completed signup; every later
  /auth/register is refused. There is no pre-provisioned account.
- **Session** — a server-side session row (SQL session store) addressed by
  the signed cookie (`CookieName`, default from loginpage). The session —
  not any long-lived credential — is what the gate checks; CSRF token
  rides the session.
- **The gate** — middleware after session+CSRF: public paths (`/login`,
  `/auth/*`, `/app.css`, `/robots.txt`) pass; browsers (HTML Accept or
  `Hx-Request`) get 303 to /login, everything else 401. Public paths are
  code, not config (`publicAuthPath`).
- **Passkey / WebAuthn — the ONLY factor** (correction 2026-11-12, found
  while wiring the deploy receipts): registration is email-only and login
  is WebAuthn-only — usermgmt ships no password login at all. Ceremonies
  are keyed by RPID + origins (`-auth-rpid`/`-auth-origin`; an explicit
  origin seeds the RPID from its host, `deriveAuthDefaults`). WebAuthn
  REQUIRES a secure context: over plain http the ceremony can run ONLY on
  localhost — on the LAN there is NO working login until TLS fronts the
  lens, so a fresh identity DB that registers before TLS exists owns an
  account that cannot log in (and the registration door is already
  closed). TLS-first is deploy doctrine, not a nice-to-have.
- **Lockout** — five consecutive FAILED WEBAUTHN LOGIN CEREMONIES lock the
  account for 15 minutes (per account, upstream default; there are no
  passwords to mistype); the htpasswd-era serve auth-failure throttle
  (per client address) is GONE from the tree — brute-force defense is the
  lockout plus the per-IP ceremony rate limits in `Identity.Register`
  (registration 10/min, WebAuthn 30/min).
- **Session lifetime (2026-11-12, recorded as chosen-for-now)** — the
  session TTL is usermgmt's upstream default: a FIXED 24h from issuance
  (`defaultSessionTTL = 24 * time.Hour`), no sliding refresh and no idle
  timeout — the cookie carries Max-Age 86400 and the server-side row
  expires on the same clock (`sessionValid` = `now.After(ExpiresAt)`).
  pbx-lens sets no `SessionMaxAge`, so what ships is exactly the library
  default; a shorter/longer operator window is one `HandlerConfig` field
  away (an identity deployment answer, not a code change). Logout kills
  the row immediately (`service.Logout`), so the nav's Sign out is a real
  server-side invalidation, not a cookie deletion.

## Typed error carriers (2026-10-27)

A function that creates an error internally keeps the idiomatic `error`
return and never assembles the value inline — it constructs a named
carrier through a `newXxxError` constructor:

- **`pollFileError`** (internal/cli) — Op/Path/Err, the os.PathError
  triplet, one per failed poll step (open, feed, close).
- **`RefreshReadError`** (internal/cli) — Stream/Err, a failed read-model
  lookup while classifying one stream.

The constructor satisfies erraudit `--enforce-generic-return`'s
pure-forwarder exemption, so `lint --max` clears without retyping
signatures, and it keeps the typed-nil trap of concrete pointer returns
unrepresentable (docs/gotchas.md, paid for 2026-10-27). Every carrier
implements `Unwrap`, so `errors.Is`/`errors.As` and
`errorfamily.Classify` reach the cause; the carriers stay deliberately
UNclassified in go-error-family terms until a consumer needs the family.
New code follows this shape deliberately; the remaining
forwarder-exempt functions are accepted as-is (the 2026-10-27 doctrine
call: fix what `--max` flags, no repo-wide sweep).

### Forwarder-exemption census (2026-10-27 evening; re-verified clean 2026-11-19)

Every inline error-creation site outside tests, judged against `--max`
(census grep `fmt\.Errorf\|errors\.New(` over `internal/` + `cmd/`:
8 sites, 5 files; the webhook and telnyx parse paths carry ZERO inline
creations — kept clean deliberately, not accidentally).
Re-verified 2026-11-19 under erraudit `ee8a415`: census 8/8 named
exemptions (line coordinates refreshed below), fix dry-run empty,
`lint --type-aware` and `lint --max` both exit 0, enforce-* tool gap
still silent:

| Site (lines re-verified 2026-11-19)        | Function                                | Satisfying exemption                | Verdict  |
| ------------------------------------------ | --------------------------------------- | ----------------------------------- | -------- |
| internal/ingest/cdr/cdr.go:265             | `parseStartStamp`                       | `Parse*` constructor name           | accepted |
| internal/ingest/agent/agent.go:133,140,144 | `ParseDir` (open/read/close transcript) | `Parse*` constructor name           | accepted |
| internal/wire/flextime.go:44               | `(*FlexTime).UnmarshalJSON`             | stdlib interface method             | accepted |
| internal/wire/flextime.go:15               | sentinel `ErrUnparseableTimestamp`      | package-level sentinel (no fn body) | accepted |
| internal/search/search.go:569              | sentinel `ErrNoSearchIndex`             | package-level sentinel (no fn body) | accepted |
| cmd/pbx-lens/refresh.go:22                 | sentinel `errDBRequired`                | package-level sentinel (no fn body) | accepted |

All eight ride NAMED exemptions (constructor-name, stdlib-interface,
sentinel), so the silence under `lint --max` is known-good for the
generic_return rule: a new inline creation inside a non-exempt function
re-flags immediately. CAVEAT (2026-10-27 evening, source-verified against
erraudit 61a744c): the `--enforce-go-error-family`/`--enforce-coded-errors`
silence under `lint` is a TOOL GAP, not acceptance — erraudit's own lint_runner.go keeps
only generic_return violations from the AST path and skips that path
entirely unless generic-return is on, so the constructor check never runs
(filing staged). If erraudit fixes it, these 8 sites WILL flag (all are
stdlib constructors); the standing doctrine answer is to keep sentinels
idiomatic and carriers unclassified, i.e. NOT migrate — the flag scope
becomes an owner call at that point. Re-run the census grep whenever
error-handling code changes.

### erraudit posture for the CLI message carriers (decided 2026-12-11)

Carriers: `pollFileError`, `RefreshReadError` (internal/cli, named
`newPollFileError`/`newRefreshReadError` constructors) and the cli_messages.go
helpers `errMissingAuthDB`, `errMissingOut`. Decision: the standing doctrine
holds, no migration. The internal/cli carriers stay constructor-named,
generic-return-exempt, UNclassified and codeless; the cli_messages helpers
are the classified layer already (`errorfamily.NewRejection`, non-empty
codes, registered templates), so `--enforce-coded-errors` (it flags only
empty-string code literals) marks neither layer, tool gap aside. A code
waits for a CONSUMER needing one: a user-facing `/api/ops` card or a CLI
exit-code mapping keyed on the carrier. Census: not re-run this pass; a grep
(2026-12-11) confirms all 8 listed coordinates but finds two newer unlisted
sites, so the table is stale and the 2026-11-19 receipts above stand.

## PBX operator surfaces (2026-12-18)

The surfaces the telephony stack's Python operator window served now live
in the lens; every term here is code truth:

- **Simulation (dry-run)**: one call walked through a directory of
  generated FreeSWITCH dialplan XML without a PBX. Nothing is dialled
  and nothing is changed (`internal/dialplan`, `(*Dialplan).Simulate`).
- **Simulate input**: what an operator types on any surface (the
  `simulate` verb, `/simulate`): the destination, an optional context,
  time, channel variables and the first IVR digit. `(*Dialplan).Request`
  validates it and infers what was left empty.
- **Outcome**: where a dry-run ends: bridge, voicemail, fax, IVR, echo,
  conference, park, hangup, unallocated or error, with the trace of the
  steps taken (`dialplan.Outcome`, `dialplan.TraceEntry`).
- **Report**: the operator's text of one outcome, identical on the verb
  and the page (`dialplan.Report`).
- **Health card**: one of four verdicts about the PBX: sofia profiles,
  gateways, watched systemd units, TLS certificate (`pbxhealth.Card`;
  JSON keys `sofia_profiles`, `gateways`, `units`, `certificate`).
- **Card state**: a card's one-word verdict: `ok`, `degraded`,
  `unavailable`, `empty` (gateways only), `expiring` or `expired`
  (certificate only). `degraded` is an answer that found something
  wrong; `unavailable` means the probe itself could not run.
- **Probe failure reason**: the public half of a failed probe:
  `connect`, `timeout`, `auth`, `refused`, `protocol`, `exec`,
  `unreadable`. The page shows "probe failed (reason)" and the cause
  stays in the serve log (`pbxhealth.ReasonConnect` and siblings).
- **Monitor**: the health view's cache: one report reused for three
  seconds, one probe in flight however many dashboard polls arrive
  (`pbxhealth.Monitor`).
- **Codes of these surfaces** (all Rejection family unless noted):
  `lens.cli.missing_dest`, `lens.cli.bad_args`, `lens.cli.bad_context`
  is gone (renamed `lens.dialplan.bad_context` on 2026-12-18),
  `lens.dialplan.bad_time`, `lens.dialplan.bad_destination`,
  `lens.dialplan.invalid`, `lens.dialplan.unsupported` (Corruption),
  `lens.serve.esl_password_file`, and the Infrastructure code
  `lens.web.pbx_health_unconfigured`.

## Bounded contexts

| Term         | Telnyx context                                                                                                             | FreeSWITCH context                                                                                                                                             |
| ------------ | -------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Conversation | An AI assistant's message thread (`/ai/conversations`) — the unit ingested                                                 | Not a concept; a call is the CDR row identified by `uuid`                                                                                                      |
| Duration     | Recording `duration_millis` when a recording matched, else `last_message_at − created_at`                                  | `billsec` from the CDR row                                                                                                                                     |
| Direction    | Caller-declared at ingest (`-direction` flag), overridden to inbound when the To number is a configured AI DID (`-ai-did`) | Derived in precedence order: template `call_direction` column → `context == "public"` → external caller ringing an internal extension (the transfer heuristic) |
| AI-ness      | `assistant_id` present in conversation metadata                                                                            | Destination badge: `destination_number` matching an AI extension (`cdr.ParseOptions.AIDestinations`)                                                           |

## Time vocabulary (owner R2, 2026-10-12; audited 2026-10-15)

One rule: **the operator's wall clock is Europe/Berlin; the wire and the
query string are UTC.**

| Surface                                            | Zone                           | Why                                                                               | Code                                                             |
| -------------------------------------------------- | ------------------------------ | --------------------------------------------------------------------------------- | ---------------------------------------------------------------- |
| Dashboard day buckets + heatmap hour buckets       | Europe/Berlin                  | "Calls today" must match the operator's calendar, incl. DST (`DashboardLocation`) | `internal/query/dashboard.go`                                    |
| Bare date filter inputs (`dateValue`)              | Berlin wall date               | The operator types their own today/yesterday                                      | `internal/web/calls.templ`                                       |
| Detail "Started", search-hit `<time>` display text | Server-local (`Local()`)       | Deployment-tz wall clock; server runs Europe/Berlin in prod                       | `internal/web/detail.templ:152`, `internal/web/search.templ:106` |
| Calls-table "When" column                          | Relative text (`RelativeTime`) | Scanning recency, not reading clocks                                              | `internal/web/calls.templ`                                       |
| Walk cursors (`before`/`after` query params)       | UTC RFC3339                    | Keyset pagination must be zone-unambiguous and sortable                           | `internal/web/calls.templ` (`listHref`)                          |
| Wire timestamps (`FlexTime`)                       | UTC at decode                  | Telnyx precision-unstable; normalized once at the boundary                        | `internal/wire/flextime.go`                                      |

Known mismatch (deliberate): detail/search render `Local()` while buckets
render Berlin — these coincide in prod (server tz = Berlin) and the split
keeps buckets DST-correct even when the server is not. Revisit only if the
deploy tz ever diverges (see owner decision pack D1 for the FORMAT
question, which is orthogonal to the ZONE rule above).

## Deprecated terms

| Old term   | Current term | Why changed                                                                                                                                   |
| ---------- | ------------ | --------------------------------------------------------------------------------------------------------------------------------------------- |
| CallRecord | Observation  | Plan-era name (SUPERB plan T2); renamed because rows are per-source observations, not merged call records — merging happens in the read model |
