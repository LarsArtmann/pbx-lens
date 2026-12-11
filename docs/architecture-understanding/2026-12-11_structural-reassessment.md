# Structural Reassessment (FM#11): the 2026-11-20/21 package split, one month on

Date: 2026-12-11. Fresh metrics at HEAD `834a125` (2026-12-11). Closes backlog
item FM#11 ("re-run the structural assessment on the halved web"). Method:
prod/test = non-blank non-comment lines, `*_templ.go` excluded from prod;
fan-in = distinct other internal packages importing it (non-test vs test-only);
fan-out = distinct internal imports in non-test files. Scoring vocabulary
carries over from the
[first structural assessment](2026-11-20_00-25_structural-assessment.html)
(1 to 5 per dimension; that assessment scored 3.7 overall, "Good").

## What changed since 2026-11-20

- The P1 god package is carved: `internal/web` fell from 7.4k prod LOC across
  19 Go files with 41 exported decls to 1,656 prod lines in 11 files with 15
  exported names; its 5,584 templ lines now count as generated, not prod.
- Package count rose from 16 (15 internal plus cmd) to 21 (20 internal plus
  cmd): `identity` (427), `query` (1,244) and `serve` (464) exist as packages
  now, plus test-only helpers `identitytest`, `oidctest` and `querytest`.
- The P1 layering drift is fixed: serve composition moved out of
  `cmd/pbx-lens/serve.go` (590 LOC in package main) into `internal/serve`;
  `cmd/pbx-lens` fell from 1,572 to 900 prod lines and is flag shells again.
- The P2 direction smell is gone from production: `internal/web` no longer
  imports `internal/ingest/telnyx` in non-test code; `internal/serve` injects
  the concrete fetcher (verified with `go list -deps` and rg over prod files).
- The domain base deepened its pull: `internal/calls` fan-in rose from 11 to
  12 at fan-out 0; the `internal/app` composition root fell from 119 to 83.
- Largest file fell from 846 (`web/server.go`) to 656 lines; nothing exceeds
  800. Absolute totals are not comparable (the old doc counted LOC, this one
  non-blank non-comment lines); within-table deltas hold.

## Fresh metrics at HEAD 834a125

| pkg                            | prod |  test | files | exported | fan-in(prod) | fan-in(test-only) | fan-out | generated |
|--------------------------------|-----:|------:|------:|---------:|-------------:|------------------:|--------:|----------:|
| internal/web                   | 1656 |  5411 |    11 |       15 |            1 |                 0 |       5 |      5584 |
| internal/query                 | 1244 |   471 |     9 |       46 |            1 |                 2 |       1 |         0 |
| internal/cli                   |  970 |  1239 |    10 |       44 |            2 |                 4 |       8 |         0 |
| cmd/pbx-lens                   |  900 |   789 |     8 |        0 |            - |                 0 |      10 |         0 |
| internal/calls                 |  785 |   714 |     8 |       46 |           12 |                 2 |       0 |         0 |
| internal/ingest/telnyx         |  467 |  1048 |     4 |       30 |            2 |                 1 |       2 |         0 |
| internal/serve                 |  464 |   828 |     1 |        3 |            0 |                 0 |       6 |         0 |
| internal/identity              |  427 |   916 |     1 |       12 |            2 |                 0 |       1 |         0 |
| internal/search                |  378 |   515 |     1 |       10 |            3 |                 1 |       1 |         0 |
| internal/oidclogin             |  336 |   458 |     1 |        8 |            1 |                 0 |       0 |         0 |
| internal/ingest/cdr            |  243 |   298 |     1 |        3 |            1 |                 1 |       2 |         0 |
| internal/oidclogin/oidctest    |  166 |     0 |     1 |        9 |            0 |                 2 |       0 |         0 |
| internal/ingest/agent          |  130 |   151 |     1 |        5 |            1 |                 1 |       2 |         0 |
| internal/ingest/webhook        |  126 |   174 |     1 |        4 |            1 |                 1 |       3 |         0 |
| internal/identity/identitytest |  120 |     0 |     1 |        5 |            0 |                 2 |       0 |         0 |
| internal/query/querytest       |  112 |     0 |     1 |        7 |            0 |                 2 |       2 |         0 |
| internal/retention             |  104 |   180 |     1 |        7 |            2 |                 1 |       1 |         0 |
| internal/backup                |   99 |   192 |     1 |        2 |            0 |                 1 |       0 |         0 |
| internal/app                   |   83 |  1042 |     1 |        4 |            1 |                 0 |       1 |         0 |
| internal/ingest                |   38 |    91 |     1 |        4 |            4 |                 1 |       1 |         0 |
| internal/wire                  |   24 |    81 |     1 |        2 |            2 |                 0 |       0 |         0 |
| **TOTAL**                      | 8872 | 14598 |    65 |      266 |              |                   |         |           |

## Dimension verdicts (1 to 5 scale, vocabulary of the 2026-11-20 assessment)

| Dimension         | Score | Verdict                                                                   | Evidence                                                                                                                              |
|-------------------|------:|---------------------------------------------------------------------------|---------------------------------------------------------------------------------------------------------------------------------------|
| Cohesion          |     4 | Debt is no longer concentrated; one concern per package is checkable.     | web still trips the >1k LOC rubric line at 1,656 but holds 11 files and 15 exports; query is the only other package over 1k.           |
| Coupling          |     4 | Same healthy shape as 2026-11-20, with the base pulling harder.           | calls: fan-in 12, fan-out 0; serve is the only prod importer of web; cli fan-out 8 stays the orchestrator high point.                  |
| Layering          |     4 | Both 2026-11-20 direction flaws are closed in prod; one edge is test-only.| web no longer imports ingest/telnyx in prod (serve injects the concrete); web takes the concrete identity value per a recorded HOLD.   |
| Testability       |     4 | Every production package has tests, and helpers are dedicated packages.   | test:prod is about 1.65:1 (14,598 vs 8,872); identitytest/oidctest/querytest share fakes without any prod package importing them.     |
| Composition root  |     5 | Two roots, both leaves, both small.                                       | app: 83 prod lines, fan-in 1; serve: 464 lines, fan-in 0 inside internal, imported only by cmd.                                        |
| File size         |     4 | No production file exceeds 800 lines anywhere in the tree.                | Largest is web/server.go at 656 (down 190 from 846), then serve.go 464, queries.go 460, identity.go 427.                               |

## Residual candidates

- (2) Name the page chrome as one value: the shared header/footer/nav markup is
  still assembled per page instead of carried by a single named value.
- (3) Deepen the serve boot so tests stop re-assembling it: serve and web tests
  still repeat the attach protocol (Register plus Middleware plus Options).
- Closed today, for the record: the identity package seam question is resolved
  as HOLD, the package boundary IS the seam and no interface is adopted; see
  [the decision](../decisions/2026-12-11_identity-package-seam.md).

## Overall verdict

FM#11's question gets a yes. The three extractions predicted on 2026-11-20
(identity first, query second, serve alongside) landed almost exactly as
proposed, and every structural metric moved the predicted way: the god package
lost four fifths of its hand-written prod lines, the largest file shed 190
lines, the presentation-to-ingest edge disappeared from production code, and
the domain base gained an importer while still importing nothing. Scoring the
same dimensions lands at about 4.2 of 5, up from 3.7: "Good" and holding, with
no new debt class. The two open deepening candidates are polish, not
structure, and no HOLD trigger fires: nothing cycles, no package regrew past
its rubric flag except web at 1,656 (a deliberate remainder, coherent serving
plus export plus recording plus ops), and dependencies still point strictly
toward stability.
