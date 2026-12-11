# Owner Decision — Identity package seam (2026-12-11, deepening #4)

**Decision: B, HOLD the interface. The package boundary IS the seam (in place since 2026-11-20);
serve and web keep the concrete `*identity.Identity` and no interface is adopted now.** Resolves the
"place Identity at a package seam (Speculative)" backlog row.

## Why HOLD

1. **The card's problem is already solved.** Candidate #4 objected that web compiled the whole
   cqrs-htmx identity stack (`docs/architecture-understanding/2026-11-20_00-13-deepening.html:1221`).
   No file outside `internal/identity` references `usermgmt.`, `loginpage.`, or `webauthn.` today
   (prod or test): one constructor, `OpenIdentity` (`internal/identity/identity.go:183`), builds
   the stores, the session, CSRF and gate chain, and the manual PATH B wiring.
2. **The surface is small and fully load-bearing.** The package exports 14 names (8 package-level,
   6 methods); production code uses 12 of them, across 3 packages in 5 files. serve touches 8:
   `OpenIdentity`, `IdentityConfig`, `OIDCConfig`, `Identity`, `Close`, `Middleware`, `Ready`,
   `Register` (`internal/serve/serve.go:230,253,266,284,298,574-579`). web touches 3: `Identity`,
   `IdentityOps`, `OpsSnapshot` (`internal/web/server.go:79,841`; `internal/web/ops.go:33,137`).
3. **One implementation exists, and tests want the real one:** "the web tests need a real session
   cookie, not a mock" (`internal/web/identity_flow_test.go:19`). The one stand-in a test needed,
   the exported value provided (`internal/web/ops_page_test.go:545`).
4. **Tests re-assemble the attach protocol, not identity wiring.** `Register` + `Middleware()` +
   `Options{AuthEnabled, Identity}` recurs at `internal/serve/serve_test.go:80-82`,
   `internal/web/flow_test.go:90-91` and `internal/web/endpoints_test.go:116-122`; nothing outside the
   package builds the service, stores, or gate. An interface removes none of it: deepening #3 (serve boot).
5. **The "second composition consumer" already arrived and needed no interface.** The
   `pbx-lens identity-export` verb calls the same constructor (`cmd/pbx-lens/ops.go:204`); its
   real cost is config-shaped: WebAuthn values it never uses (`cmd/pbx-lens/ops.go:158-160`).
6. **An interface now would cost, not pay.** serve and web read nil as the auth-off fact
   (`internal/serve/serve.go:265,284,297,316`; `internal/web/server.go:840`), so an interface invites
   the typed-nil trap, and web still imports the package for `IdentityOps`. This is the E003 doctrine,
   HOLD with a pre-agreed seam (`docs/cqrs-lint-policy.md:60-68`: "a split today would be ceremony, not
   boundary"). That file's identity verdict (:196-203) still says "one composition call" under the
   pre-move `web.OpenIdentity` name; there are two call sites today.

## Re-check trigger

Reopen when a SECOND IMPLEMENTATION of the identity surface appears: a replacement for usermgmt,
or the first test or package that must drive web or serve gated routes without `OpenIdentity`
(a fake). A further consumer that opens the real context does not reopen it. If it fires, the
shape is consumer-side, like `web.Searcher` (`internal/web/server.go:91`): web needs only
`OpsSnapshot(context.Context) identity.IdentityOps`; serve needs `Middleware`, `Register`, `Ready`, `Close`.
Not pinned by a test: `internal/web/import_guard_test.go` guards only the web to ingest edge, so
"the identity stack stays inside `internal/identity`" is true by grep today, not by test.
