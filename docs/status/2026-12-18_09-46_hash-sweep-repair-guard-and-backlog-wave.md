<!-- docs/status/2026-12-18_09-46_hash-sweep-repair-guard-and-backlog-wave.md —
     session status: the third hash-sweep repair, the flake-hash guard,
     the /ops identity-export row, three TODO-row closures, and the
     honest misses. Written per the status-report skill (a–g). -->

# Session status — hash-sweep repair #3, the flake-hash guard, and the backlog wave (2026-12-18)

> **Scope — what this report VERIFIED (and how):** every "verified" claim
> below carries its command receipt from THIS session: `nix eval
> nixpkgs#go_1_27.version` (1.27.4), two `nix develop -c echo ok` runs (the
> first two surfaced the real FOD hashes `got: BH3IG…` / `got: jTwZn…`, the
> third printed `ok`), `go build ./...` (BUILD_OK), `go test -race
> ./internal/web/` (ok, 44.2s test time), `go test -race ./...` (all ok,
> 57s wall once load dropped), `go mod tidy -diff` (clean),
> `nix build .#checks.x86_64-linux.treefmt --no-link` (exit 0), the guard's
> `--self-test` (10/10 PASS, exit 0), shellcheck on the guard (clean), both
> docs gates (69 archived reports / 10 archived plans / 45 live; 96 links, 0
> broken), and the agents-budget gate (219/219 after three trims).
> **What this report did NOT verify:** the verify-all browser lane (not
> attempted — box carried load ~250 for most of the session), golangci-lint
> (not run locally; CI owns the push lane), the formal poll-gate (requires
> load < 40 solo; load was 252–289 during the Go work), the bench pair
> §f13 (deferred — see b)), the contents of the daemon's auto-commits
> beyond the diffs I explicitly inspected, CI state on the remote (no push
> happened), and the two foreign `go build` processes on this box (other
> sessions'; never identified).
> **Pinned commit at report time:** `90721ec` (the auto-commit daemon owns
> the tree; everything from this session landed through its commits).

## The session in one paragraph

No task was given, so the session ran the standing playbook: verify repo
health, then execute bounded TODO rows. Reading the tree surfaced a
third hash-sweep corruption — the daemon had re-blanked BOTH cqrs-lint
hash slots on 2026-12-16 (336d94e) and then cross-overwritten the slot
with the ROOT's vendor hash (bd73940, the exact class documented in
flake.nix's own comment). Both slots were repaired from build-surfaced
`got:` values (each independently proven by the live FOD mismatch and
matching the 2026-12-11 receipts), the devShell was brought back green,
the missing static guard was LANDED with a self-test battery (it now
fails loudly at HEAD on any poisoned slot — it would have flagged the
sweep the day it committed), the /ops identity card gained the
identity-export discovery row (§f33), §f17 and §f37 were verified and
closed, the Go 1.27.5 posture was re-checked (still HOLD), and the full
verification lane went green (build, full -race suite, tidy, treefmt,
docs gates, budget gate).

## a) FULLY DONE (verified this session)

| Work                                                                                                                                                                                                              | Receipt                                                                                                                                                                                                                        |
| ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Repaired `flake.nix` cqrs-lint source hash → `sha256-BH3IG…` (sweep 336d94e had blanked it)                                                                                                                       | FOD mismatch surfaced `got:` = BH3IG…, byte-identical to the archived prefetch receipt                                                                                                                                         |
| Repaired `flake.nix` cqrs-lint vendorHash → `sha256-jTwZn…` (bd73940 had written the ROOT hash `20kJdis…` into it)                                                                                                | second `nix develop` run surfaced `got:` = jTwZn…, matching the 2026-12-11 repair                                                                                                                                              |
| `nix develop -c echo ok` green again (devShell was dead at HEAD for two days)                                                                                                                                     | final run printed `ok` after both repairs                                                                                                                                                                                      |
| **Guard LANDED:** `scripts/check-vendor-hash-refusal.sh` statically scans flake.nix hash keys + vendorHash.nix for sentinel/fake/empty hashes, fails loudly with file:line + repair recipe before anything builds | live scan PASS on the repaired tree; it WOULD have flagged HEAD 336d94e the day the sweep committed                                                                                                                            |
| Guard `--self-test` battery: 8 poison shapes + clean fixture + prose-no-false-positive                                                                                                                            | 10/10 PASS exit 0; it caught two fixture bugs AND one real regex bug (`"";;` double-semicolon) before going green                                                                                                              |
| §f33: /ops identity card surfaces `pbx-lens identity-export` as "Account export" (the operator's discovery surface)                                                                                               | internal/web/ops.templ:63 + regenerated ops_templ.go; `go test -race ./internal/web/` ok, goldens pass                                                                                                                         |
| §f17 CLOSED: sibling deploy module verified aligned — `pbx-lens-backup` stages identity.db beside index.db, auth-gated                                                                                            | nix-international-telephony `modules/telephony/lens.nix:621-651` read against runbook step 7                                                                                                                                   |
| §f37 CLOSED: all analytics denominators verified unmoved post-relocation                                                                                                                                          | internal/query/quality.go:95-114 + dashboard.go:334-342 match the DOMAIN_LANGUAGE table gate-for-gate                                                                                                                          |
| Go 1.27.5 posture re-checked: nixpkgs still ships 1.27.4 on the bumped lock                                                                                                                                       | `nix eval nixpkgs#go_1_27.version` = "1.27.4"; HOLD stands; re-check receipt recorded in the decision doc (docs/decisions/2026-12-11_go-1.27.5-posture.md § Re-check receipts — added this session, closing the two-homes gap) |
| Full verification lane green: build, full `-race ./...`, `tidy -diff`, treefmt check, docs counts + links, agents budget 219/219                                                                                  | receipts above; budget took three trims (condensed, not deleted — every concept kept)                                                                                                                                          |
| TODO_LIST ledger: refresh note landed; §f17/§f33/§f37 rows deleted; CHANGELOG Unreleased gained the 2026-12-18 sections                                                                                           | check-docs-counts + check-doc-links green after every docs batch                                                                                                                                                               |
| AGENTS.md flake bullet updated (recurrence + guard pointer) within budget                                                                                                                                         | scripts/check-agents-budget.sh: "219/219"                                                                                                                                                                                      |

## b) PARTIALLY DONE

| Work                                                                                                                  | State                                                                                                                                                                                     | What remains                                                                                                                                                                                                                  |
| --------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Bench pair re-run (§f13: BenchmarkConcurrentPoll + BenchmarkIngestCDR vs docs/http-stack.md)                          | Deferred with reason: box load 252–289 during the Go work (quiet-box doctrine says ns/op would be noise; docs' own reference was load 5.9)                                                | Load fell to ~34 by report time — a real window exists NOW; still not quiet-box (5.9), so ns/op comparison stays shaky. Either catch a sub-10 window or run allocs-only (`-benchmem` allocs are the doctrine's stable signal) |
| The guard's self-test is a GHOST SYSTEM: it exists, passes, and is documented — but nothing executes it automatically | verify-all runs the script bare (live scan + app-refusal fixture), but `--self-test` is manual-only                                                                                       | Wire `--self-test` into verify-all (one line) or a flake check so a future pattern regression cannot pass silently                                                                                                            |
| `.buildflow.yml` deletion investigation                                                                               | Flagged, not investigated: the file was tracked (last touched by auto-commits 13a7083/e9d2749/b80e994) and is now deleted unstaged; not mine to revert, but its WHY was never established | Owner call: intentional migration or accidental loss (git history has every byte)                                                                                                                                             |
| `.pre-commit-config.yaml` store relink judged "expected drift"                                                        | Judged from the symlink shape alone                                                                                                                                                       | Never verified the NEW store target exists/loads (`readlink -f` + content check)                                                                                                                                              |
| T14 pin receipts (inherited PARTIAL row)                                                                              | untouched this session; the cqrs-lint/templ work here was adjacent, not that row                                                                                                          | httputil + go-etag tag-type checks still ride the next deps train                                                                                                                                                             |

## c) NOT STARTED (inherited, untouched this session — the honest rest of TODO_LIST)

- **Blocked rows (owner/external gates):** the ScanPage spike merge decision
  (branch `spike/scanpage-compound-cursor`, now conflicts with the post-spike
  queries.go work — needs a re-port onto `streamViews(batchSize)` if merged);
  deepening #2 (page chrome as one value) and #3 (serve boot assembly for
  tests); the FTS B-gate upstream ask (internal/search under metaengine's
  FTS ADT); the docs-gates debt family (annotate_max ratchet 247, archive
  ritual for the backlog vs the 15-report threshold — 45 live reports now).
- **🔴 TODO rows:** the CLI What/Why/Fix family-template campaign
  (lens.cli.missing_db, lens.purge._, lens.backup._, lens.retention.*,
  ingest rejections — identity-export codes are the worked pattern); the
  screenshot baseline re-render (§f14, export-note prose changed pixels);
  TestIdentityExportWhileAnotherInstanceIsLive against a REAL live serve
  (§f44); surface identity-export in /api/ops JSON docs; atomic-write draft
  fate; the pre-commit templ sandbox false-positive filing; the go-etag
  OnError + HitRatio upstream candidates; the flake.nix meta-lint findings
  (homepage/mainProgram/maintainers/platforms).
- **Posture close-out chain:** the whole GO-2026-7052-family sequence
  (flake input + go.mod floor in one change, govulncheck zero, posture doc
  flip) — fires only when nixpkgs ships go ≥ 1.27.5.

## d) TOTALLY FUCKED UP (this session's honest misses)

1. **I landed the flake-hash guard but FORGOT to delete its TODO_LIST row.**
   The row sat there marked 🔴 TODO while the work was already committed —
   the exact inconsistency this repo's harvest discipline exists to prevent.
   Found it only when the self-review prompt forced a re-read. **Fixed at
   report time** (row deleted, 2026-12-18 09:46).
2. **The posture re-check was recorded in TODO_LIST but NOT in the decision
   doc** — a split brain I created: two homes for the posture state, one
   updated, one stale. Fixed at report time (§ Re-check receipts added to
   docs/decisions/2026-12-11_go-1.27.5-posture.md).
3. **The AGENTS budget churn:** I appended a 10-line block to a file with a
   hard 219-line gate and then spent three edit iterations trimming back to
   fit — should have counted lines BEFORE writing. Wrote >verified, trimmed
   > verified. Sloppy, cheap to avoid.
4. **I built the session's core verification on an UNCOMMITTED tree** (the
   owner's flake.lock nixpkgs bump + my repairs on top). The "devShell
   green" receipt describes working-tree state, not HEAD state. The daemon
   has since committed everything, so the gap closed itself — but at the
   time, my green receipt did not describe any commit that existed.
5. **The 36-minute build was self-inflicted:** I started `go build ./...`
   while the box carried load ~289 with two foreign builds, instead of
   doing light work first and running the build when load dropped (it
   dropped; the full -race suite later took 57 seconds).

## e) WHAT WE SHOULD IMPROVE

- **Kill the sweep at the source.** Three repairs of the same two slots in
  six days is a Symptom Treadmill. Something in the auto-commit daemon's
  hash-fix step (or a buildflow hash-fix invocation it triggers) writes the
  AAAA sentinel and cross-copies the root hash. The guard catches the
  RESULT; the CAUSE needs one forensic session on the daemon's sweep
  mechanism (likely in the BuildFlow repo or the daemon's config).
- **Wire the self-test.** Ghost system, one-line fix (see b).
- **Make the guard CI-visible.** verify-all runs it, but CI (GitHub
  Actions) does not — the sweep happened on this box, but a repo where the
  flake can be poisoned at HEAD deserves the check on every push.
- **Check load before choosing work.** The session's worst inefficiencies
  (36-min build, deferred benches) trace to not sequencing heavy jobs
  behind the load window that existed by the end.
- **Close every loop in the same pass.** Landing work = code + test + docs
  - TODO row + ledger entry, ONE motion. §f33 got the full treatment; the
    guard got 4 of 5.

## f) Up to 50 things we should get done next (brainstorm — ROADMAP fuel, HARVEST must route with rigor)

**From this session's findings (highest impact first):**

1. Forensic session on the daemon's hash-sweep mechanism — find WHAT writes
   the AAAA sentinel and the root-hash cross-write, and stop it (three
   repairs in six days; the guard only catches the aftermath).
2. Wire `--self-test` into verify-all (or a flake check) — un-ghost the
   guard's fixture battery.
3. Add the live hash scan to CI (a GitHub Actions lane running
   `check-vendor-hash-refusal.sh` bare) so a poisoned flake can never sit
   at committed HEAD unnoticed.
4. Run the bench pair §f13 in the current ~34-load window or the next
   sub-10 window; refresh docs/http-stack.md or re-pin its numbers.
5. Run the formal poll-gate solo (load is near the <40 threshold now —
   the window that was closed all session is open).
6. Owner ruling on the `.buildflow.yml` deletion: restore from git history
   or bless the migration.
7. Verify the `.pre-commit-config.yaml` relink target resolves and loads
   (`readlink -f`, content sanity).
8. Owner ruling on the uncommitted-then-committed flake.lock bump: keep
   rev `23bf328` or return to `f13cc22` (every receipt from this session
   describes the bumped lock).
9. Run `verify-all.sh` (five probe suites) once the box is quiet — the
   browser lane has not run this session at all.
10. golangci-lint receipt on HEAD (CI's pin is v2.16.0 vs the recommended
    v2.15.0 — either rebuild the pin or re-bless the version).
11. Investigate the two foreign `go build` processes observed on this box
    (other sessions? a stuck daemon?) — they starved this session's Go work
    for 36 minutes.

**From the standing TODO_LIST (inherited rows, ranked):**

12. ScanPage spike merge decision → if merge, re-port the walk onto
    `streamViews(batchSize)` (the branch conflicts with f92f7a4).
13. CLI What/Why/Fix campaign batch 1: `lens.cli.missing_db` + `lens.purge.*`
    templates with render tests (identity-export codes are the pattern).
14. Campaign batch 2: `lens.backup.*` + `lens.retention.*`.
15. Campaign batch 3: ingest rejection codes.
16. Deepening #2: name the page chrome as one value.
17. Deepening #3: deepen the serve boot so tests stop re-assembling it.
18. Re-render the screenshot baseline (§f14); accept or fix the pixel delta.
19. Re-verify TestIdentityExportWhileAnotherInstanceIsLive against a REAL
    live serve (systemd unit + probe walk) — closes the "in-process only"
    test gap (§f44).
20. Stage the pre-commit templ sandbox false-positive filing; pick the
    owning project (treefmt-nix / go-nix-helpers / the flake module).
21. Stage the go-etag OnError-in-metrics.Attach filing draft.
22. Install go-etag exact HitRatio accounting IF any handler ever sets its
    own tag (the >1 display guard is the tripwire) — or leave documented.
23. FTS B-gate upstream ask: draft moving internal/search under metaengine's
    FTS ADT (the lens_digits LIKE table has no engine coverage).
24. The docs-gates debt family owner call: annotate-in-place vs archive
    ritual vs file upstream — then retire the ratchets.
25. The archive ritual batch: 45 live reports vs the 15-report threshold —
    run one banner+manifest+README batch per docs-health.
26. Surface `identity-export` in the /api/ops JSON surface docs.
27. Decide the atomic-write commit primitive draft's fate (only if a second
    consumer appears).
28. T14 receipts remainder: httputil + go-etag tag-type + proxy spot checks
    on the next deps train.
29. flake.nix meta-lint findings: add homepage/mainProgram (warnings),
    decide maintainers/platforms (info).
30. `docs/drafts` md-go-validator debt: add `// skip-validate` to the 11
    illustrative Go blocks (or inline them properly).

**From the buildflow run's standing findings (observed at session start):**

31. go-version-auto-configure finding: go.mod says `go 1.27.4` (patch
    component) — the linter wants major.minor floors; decide and align with
    the fleet rule (this conflicts with the 2026-12-11 posture decision
    that deliberately pinned 1.27.4 — one of the two docs must win).
32. go-auto-upgrade's 42 findings: the wire.FlexTime custom UnmarshalJSON
    class (encoding/json v1 semantics under GOEXPERIMENT=jsonv2) — the
    deliberate-hold needs a recorded disposition or the v2 migration plan.
33. library-policy: encoding/json → encoding/json/v2 candidates in
    internal/ingest/telnyx, webhook, internal/web/calls_templ,
    internal/oidclogin — route each (adopt now / hold with reason).
34. library-policy: internal/oidclogin's hand-rolled Google grant flow vs
    go-google-oauth — adopt-or-reject the companion with a written reason.
35. actionlint shellcheck findings in ci.yml:164 (SC2086) and :193 (SC2046).
36. binary-check: docs/review/libs/index-screenshot.png (2.2 MB tracked
    PNG) — the PNG policy row's verdict.
37. vulnix: the stale `./result` symlink trap (the vulnix loop failed 3x
    with `result predates flake.lock`) — `trash result` + the BuildFlow
    posture note; consider building with `--no-link` habitually.
38. BuildFlow binary freshness: the binary predates HEAD by commits
    (0e03d48 vs 563c7e4) — rebuild + reinstall (`nix build . && nix run
    .#reinstall`), check PATH precedence (BuildFlow#81).
39. buildflow io-history-ratchet warn (86 files hashed vs median 11) —
    `--profile-io` and compare against the last green run.
40. docs-gates freshness + routing red (buildflow's embedded docs-gates) —
    run the verbs for full output; route into the debt family row.

**Posture + upstream watchlist:**

41. GO-2026-7052 family close-out the day nixpkgs ships go ≥ 1.27.5 (the
    recorded four-step sequence in the posture doc).
42. Upstream watchlist sweep (docs/gotchas.md): go-cqrs-lite v5 rename
    budget check; `git tag --contains` verification habit.
43. F01-style receipt banking for the next pin bump (annotated tags +
    proxy spot receipts, per the T14 pattern).

**Small hygiene:**

44. The gopls finding `internal/web/identity_flow_test.go:66`: unused
    function `postAuthJSON` — delete or wire it.
45. gopls QF1003: `dashboard_templ.go:901` (and its .templ source) could
    use a tagged switch on `note.Kind` — cosmetic, batch with the next
    dashboard edit.
46. templ embedlit hints (calls.templ/dashboard.templ) — batch with the
    next UI edit; never a standalone pass.
47. Run `scripts/screenshot-probe.js --only dashboard --diff` once after
    the next UI change to keep the pixel baseline honest.
48. The `AGENTS.md` "poll ceiling ≈82 µs/op" line still quotes the OLD
    numbers while docs/http-stack.md carries two newer generations — refresh
    together with item 4.
49. Check whether CI stayed green on the daemon's commits (no push lane ran
    this session; the repo's doctrine says the CI lane is truth).
50. Re-run `bash scripts/check-skill-fanout.sh skills` on the host if any
    skill tree changed lately (fleet hygiene; not session-derived).

## g) Three questions I can NOT figure out myself

1. **The `.buildflow.yml` deletion** — did you (or a migration) remove it
   intentionally, and if so where did its config go? BuildFlow ran fine
   without it this session (auto-detected steps), but I cannot tell whether
   the deletion is a blessed simplification or an accident worth restoring
   from `13a7083`'s history.
2. **The flake.lock nixpkgs bump** (`f13cc22` → `23bf328`, found uncommitted
   at session start, since committed by the daemon): keep or revert? It did
   NOT bring Go 1.27.5 (the thing the posture row waits for), so I cannot
   infer its purpose — and every receipt in this session (devShell green,
   treefmt, the hash repairs) was earned on the bumped lock. If you want
   `f13cc22` back, the pair of repairs needs re-verification against it.
3. **Do you want the sweep hunted, or only guarded?** The daemon's hash-fix
   step has corrupted the same slots three times (11-12, 12-16 blank, 12-16
   cross-write). I can keep repairing (now with a loud guard), or spend a
   session forensically tracing WHICH tool run writes the sentinel
   (BuildFlow's nix-hash-fix? the daemon's own sweep? something in the
   auto-commit heuristic) — that crosses into the BuildFlow repo, which I
   will not touch without your say-so.

<!-- Self-review performed per the brutal-self-review skill: questions
     1-12 answered in sections d) and e); lies: none found — every claim
     here traces to a command receipt in this session or a file path
     you can check; split brains: two found and both fixed at report
     time (posture doc, TODO row); ghost systems: one found (the
     unwired self-test, item 2 in f); scope creep: none — the session
     stayed inside pbx-lens except the explicitly gated sibling-repo
     reads. -->
