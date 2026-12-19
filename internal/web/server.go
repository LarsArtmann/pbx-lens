package web

import (
	"context"
	"embed"
	"encoding/json/v2"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/larsartmann/go-cqrs-lite/system/v4"
	errorfamily "github.com/larsartmann/go-error-family"
	"github.com/larsartmann/httputil/endpoints"
	servertiming "github.com/larsartmann/httputil/server_timing"
	"github.com/larsartmann/pbx-lens/internal/calls"
	"github.com/larsartmann/pbx-lens/internal/identity"
	"github.com/larsartmann/pbx-lens/internal/query"
	"github.com/larsartmann/pbx-lens/internal/search"
)

//go:embed static
var staticFS embed.FS

// staleAfter is the freshness threshold (T12): when the newest indexed call
// is older than this, the list page shows the staleness banner.
const staleAfter = 6 * time.Hour

// Options bundles the web server's data sources beyond the read model.
type Options struct {
	Recordings RecordingOptions

	// Search answers FTS content queries (search.Index). Nil disables
	// /search with an explanatory 503.
	Search Searcher

	// Log receives mid-response failures the handler cannot turn into an
	// HTTP error (the body has already started). Nil logs nothing; serve
	// passes the process logger (slog-compatible shape: msg + kv args).
	Log func(msg string, args ...any)

	// Ops serves the poller's per-source ingest counters for /api/ops
	// (R15). Nil leaves the poller section out; the endpoint still answers
	// when Cache is wired.
	Ops func() any

	// Cache serves the ETag middleware's outcome counters as the "cache"
	// section of /api/ops (R26): generated tags, 304 revalidations, hit
	// ratio, buffer overflows. Nil leaves the section out; the endpoint
	// answers when at least one of Ops and Cache is wired.
	Cache *CacheCounters

	// RetentionMaxAge is the age window the ops page reports on (05-40
	// M10): the serve poller's ingest gate, shown alongside a live count of
	// indexed calls currently past it. Zero renders "off — keeping
	// everything"; retention must be opted into, never silent.
	RetentionMaxAge time.Duration

	// Now overrides the wall clock the dashboard buckets by (T22: the
	// today-count and day-bucket position are wall-clock-relative, so the
	// golden test pins them with a frozen clock; nil uses time.Now).
	Now func() time.Time

	// AuthEnabled reports whether the identity surface is live (serve
	// passes identity != nil). It gates the nav's logout form: on an
	// auth-free boot the button would be a lie — there is no session to
	// end. False is the zero value, so auth-free probes need no change.
	AuthEnabled bool

	// Identity is the live identity surface (serve passes it when -auth-db
	// is set). The ops page/api read their native-login section from it;
	// nil leaves the section out (auth-free boots show no identity card).
	Identity *identity.Identity

	// ExportBatchSize pages the streaming exports (JSONL and CSV) in
	// batches of this many rows; zero is the query layer's default (5000).
	// It is per server, never a shared global: tests walk a tiny corpus
	// across several pages with a small value without disturbing any other
	// server, however concurrently it runs.
	ExportBatchSize int

	// PBXHealth answers the PBX health report for /api/pbx-health and the
	// polled health cards on /ops (serve passes the pbxhealth Monitor). Nil,
	// or a source that is not configured, leaves the health view off: both
	// routes answer 503 and the ops page shows no health region.
	PBXHealth PBXHealthSource

	// DialplanDir is the directory of generated FreeSWITCH dialplan XML
	// the /simulate page dry-runs calls through. Empty leaves the page
	// unconfigured (503 with the way out).
	DialplanDir string
}

// Searcher is the content-query surface the web UI needs: the call view
// and the per-turn transcript view.
type Searcher interface {
	Query(ctx context.Context, query string, limit int) ([]search.Hit, error)
	QueryTurns(ctx context.Context, query string, limit int) ([]search.TurnHit, error)
}

// Register mounts every pbx-lens route on mux and records each one in
// routes, the registry behind the GET /endpoints listing it mounts last.
// The handler surface is strictly read-only over the read model.
func Register(mux *http.ServeMux, sys *system.System, opts Options, routes *endpoints.Registry) {
	// A nil registry would mount the first route and only then die inside
	// the registry: refuse before anything reaches the mux.
	if routes == nil {
		panic("web.Register: route registry must not be nil")
	}

	timeout := resolveUpstreamTimeout(opts.Recordings.UpstreamTimeout)

	web := &server{
		sys:               sys,
		recordings:        opts.Recordings,
		search:            opts.Search,
		log:               opts.Log,
		ops:               opts.Ops,
		cache:             opts.Cache,
		retention:         opts.RetentionMaxAge,
		authEnabled:       opts.AuthEnabled,
		identity:          opts.Identity,
		exportBatchSize:   opts.ExportBatchSize,
		pbxHealth:         opts.PBXHealth,
		dialplanDir:       opts.DialplanDir,
		recTimeout:        timeout,
		upstream:          newUpstreamClient(timeout),
		now:               opts.Now,
		recordingThrottle: newRecordingThrottle(),
	}

	if web.now == nil {
		web.now = time.Now
	}

	// The declarations below ARE the service's web route table: each one
	// mounts its handler AND records it for the GET /endpoints listing
	// (httputil/endpoints), so the listing cannot drift from what is served.
	mount(
		routes,
		mux,
		"GET /{$}",
		web.list,
		"Call list page: paginated table with direction, AI, number and date filters",
	)
	mount(
		routes,
		mux,
		"GET /dashboard",
		web.dashboard,
		"Quality dashboard page: stat cards, volume chart, durations, AI share",
	)
	mount(routes, mux, "GET /dashboard/{$}", redirectTrailingSlash("/dashboard"), "Permanent redirect to /dashboard")
	mount(routes, mux, "GET /ops", web.opsPage, "Ops page: the /api/ops counters rendered for a glance")
	mount(routes, mux, "GET /ops/{$}", redirectTrailingSlash("/ops"), "Permanent redirect to /ops")
	mount(
		routes,
		mux,
		"GET /frag/dashboard",
		web.dashboardFragment,
		"Polled dashboard region (htmx, 30 s): the live stat cards",
	)
	mount(routes, mux, "GET /frag/staleness", web.stalenessFragment, "Polled stale-index banner (htmx, every 60 s)")
	mount(
		routes,
		mux,
		"GET /frag/pbx-health",
		web.pbxHealthFragment,
		"Polled PBX health region (htmx, every 15 s): sofia profiles, gateways, units, certificate",
	)
	mount(
		routes,
		mux,
		"GET /api/pbx-health",
		web.pbxHealthJSON,
		"PBX health report JSON (sofia profiles, gateways, units, certificate)",
	)
	mount(
		routes,
		mux,
		"GET /simulate",
		web.simulatePage,
		"Dialplan simulator page: dry-run one call through the generated dialplan",
	)
	mount(routes, mux, "GET /search", web.searchPage, "Search page: full-text search over calls or transcript turns")
	mount(routes, mux, "GET /search/{$}", redirectTrailingSlash("/search"), "Permanent redirect to /search")
	mount(
		routes,
		mux,
		"GET /api/freshness",
		web.freshness,
		"Index freshness JSON: call count, newest call age, stale flag",
	)
	mount(
		routes,
		mux,
		"GET /api/ops",
		web.opsHandler,
		"Ops counters JSON (poller, cache, coverage, retention, identity)",
	)
	mount(routes, mux, "GET /api/export.jsonl", web.exportJSONL, "Whole-index export as streamed JSONL (?pii=hash)")
	mount(routes, mux, "GET /api/export.csv", web.exportCSV, "Whole-index export as streamed CSV (?pii=hash)")
	mount(
		routes,
		mux,
		"GET /calls/{kind}/{id}",
		web.detail,
		"Call detail page: metadata, transcript, counterpart history",
	)
	mount(routes, mux, "GET /calls/{kind}/{id}/recording", web.recording, "Recording audio proxy: local WAV or Telnyx")
	mount(
		routes,
		mux,
		"GET /segments/{number}",
		web.segmentPage,
		"Per-number segment page: dashboard aggregates over its calls",
	)
	mount(
		routes,
		mux,
		"GET /recordings",
		web.recordingsBrowser,
		"Recordings browser page: one directory of the recordings tree, subdirectories first",
	)
	mount(
		routes,
		mux,
		"GET /recordings/{$}",
		redirectTrailingSlash(recordingsRoutePath),
		"Permanent redirect to /recordings",
	)
	mount(
		routes,
		mux,
		"GET /recordings/file/{path...}",
		web.recordingsFile,
		"Recordings browser file stream: one file of the recordings tree (Range-capable)",
	)

	for route, asset := range staticRoutes {
		mount(routes, mux, route, asset.serve, asset.summary)
	}

	mount(routes, mux, "GET /robots.txt", serveRobots, "robots.txt disallowing all crawling (public by necessity)")

	// The listing sits on the same mux, so whatever wraps the mux guards it
	// exactly like every other route: the identity session gate when
	// -auth-db is set, nothing on an auth-free dev boot.
	mustMount(endpoints.Register(mux, routes))
}

// mount registers handler on mux under pattern and records it for the
// GET /endpoints listing in the same declaration (httputil/endpoints): the
// only way a route joins this mux, so the listing cannot drift from what is
// served. A pattern ServeMux rejects was a boot-time panic before the
// registry seam; mustMount keeps it one.
func mount(
	routes *endpoints.Registry,
	mux *http.ServeMux,
	pattern string,
	handler func(http.ResponseWriter, *http.Request),
	summary string,
) {
	mustMount(routes.HandleFunc(mux, pattern, handler, summary))
}

// mustMount makes a rejected route declaration boot-fatal: a service that
// cannot mount or record every route must never start serving a listing
// that omits one.
func mustMount(err error) {
	if err != nil {
		panic(fmt.Errorf("web routes: %w", err))
	}
}

// serveRobots answers the one honest robots.txt (M15/F46): everything is
// disallowed. The pages are auth-gated operator data on a private host;
// crawlers have no business here, and the file is cheaper than robots
// meta alone (which the pages ALSO carry via BaseProps SEO.NoIndex). It
// is intentionally public — robots.txt must be fetchable to be honored.
func serveRobots(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write([]byte("User-agent: *\nDisallow: /\n"))
}

// redirectTrailingSlash answers /name/ with a permanent redirect to the
// canonical /name: the mux only auto-redirects the other direction (a subtree
// root missing its slash), so without this a trailing-slash bookmark 404s
// instead of reaching the canonical document's ETag chain.
func redirectTrailingSlash(canonical string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, canonical, http.StatusMovedPermanently)
	}
}

type server struct {
	sys               *system.System
	recordings        RecordingOptions
	search            Searcher
	log               func(msg string, args ...any)
	ops               func() any
	cache             *CacheCounters
	retention         time.Duration
	recTimeout        time.Duration
	upstream          *http.Client
	now               func() time.Time
	recordingThrottle recordingThrottle
	authEnabled       bool
	identity          *identity.Identity
	exportBatchSize   int
	pbxHealth         PBXHealthSource
	dialplanDir       string
}

// logf reports a failure that surfaces after the response body started —
// at that point an http.Error would append plaintext to a half-written
// body, so the only honest move is to log and let the truncated response
// stand.
func (s *server) logf(msg string, args ...any) {
	if s.log != nil {
		s.log(msg, args...)
	}
}

// slogger adapts the injected log func to *slog.Logger so family-aware
// emitters (errorfamily.LogErrorContext) can send their structured
// family/code/retryable/context.* fields through the same sink the rest
// of the web layer logs to. Nil log falls back to slog.Default (tests).
func (s *server) slogger() *slog.Logger {
	if s.log == nil {
		return slog.Default()
	}

	return slog.New(&logFuncHandler{log: s.log})
}

type logFuncHandler struct {
	log func(msg string, args ...any)
}

// attrsPerRecord is how many slice slots one slog.Attr needs: the key plus
// its value, because the log func takes a flat key/value list.
const attrsPerRecord = 2

func (h *logFuncHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *logFuncHandler) Handle(_ context.Context, r slog.Record) error {
	args := make([]any, 0, r.NumAttrs()*attrsPerRecord)

	r.Attrs(func(a slog.Attr) bool {
		args = append(args, a.Key, a.Value.Any())

		return true
	})

	h.log(r.Message, args...)

	return nil
}

func (h *logFuncHandler) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h *logFuncHandler) WithGroup(string) slog.Handler { return h }

// listStaleness is the list page plus its staleness-banner inputs — the
// shared read behind the list page and its polled region.
type listStaleness struct {
	filters  query.ListCallsQuery
	page     query.CallListPage
	staleFor time.Duration
	stale    bool
}

// badFilterMsg is the client-facing text for a rejected call-list filter: it
// restates the accepted shapes rather than err.Error(), because the family
// writer ships only crafted text (the raw error, with its family and code
// prefix and the caller's own value, goes to the server log instead). The
// number clause must keep explaining its limit: that is the one rejection an
// operator hits by pasting several numbers, so the line has to say why.
const badFilterMsg = "invalid call-list filter: direction is inbound or outbound, ai is yes or no, " +
	"from/to/before/after take a YYYY-MM-DD or RFC3339 date, and number takes one number at a time " +
	"(a number is longer than the limit when several are pasted together); " +
	"the detail is in the server log"

// queryListStaleness is the shared body of the list page and its polled
// staleness region: parse the filters, read the page under the "query"
// Server-Timing span, and derive the banner inputs. Bad filters and index
// failures already wrote their error response; callers that get ok only
// render.
func (s *server) queryListStaleness(w http.ResponseWriter, r *http.Request) (listStaleness, bool) {
	filters, err := parseFilters(r)
	if err != nil {
		s.writeIndexError(w, r, err, http.StatusBadRequest, badFilterMsg, false)

		return listStaleness{}, false
	}

	stop := servertiming.MeasureServerTiming(r.Context(), "query")
	page, err := query.ListCalls(r.Context(), s.sys, filters)

	stop()

	if err != nil {
		s.writeIndexError(w, r, err, http.StatusInternalServerError, indexReadFailureMsg, false)

		return listStaleness{}, false
	}

	staleFor, stale := staleness(filters, page)

	return listStaleness{filters: filters, page: page, staleFor: staleFor, stale: stale}, true
}

func (s *server) list(w http.ResponseWriter, r *http.Request) {
	view, ok := s.queryListStaleness(w, r)
	if !ok {
		return
	}

	render(
		w,
		r,
		listRoute(
			nonce(r),
			csrfToken(r),
			s.authEnabled,
			view.page,
			view.filters,
			view.staleFor,
			view.stale,
		),
	)
}

// parseFilters turns query parameters into the typed query; garbage values
// reject with a 400-class error instead of silently ignoring.
func parseFilters(r *http.Request) (query.ListCallsQuery, error) {
	filters := query.ListCallsQuery{}

	if v := r.URL.Query().Get("direction"); v != "" {
		dir := calls.Direction(v)
		if !dir.Valid() {
			return query.ListCallsQuery{}, errorfamily.NewRejection(
				"lens.web.bad_direction",
				"direction must be inbound or outbound, got "+strconv.Quote(v),
			)
		}

		filters.Direction = dir
	}

	if err := parseAIFilter(r.URL.Query().Get("ai"), &filters); err != nil {
		return query.ListCallsQuery{}, err
	}

	if number := strings.TrimSpace(r.URL.Query().Get("number")); number != "" {
		if len(number) > query.MaxNumberFilterLen {
			return query.ListCallsQuery{}, errorfamily.NewRejection(
				"lens.web.bad_number",
				"number is longer than "+strconv.Itoa(
					query.MaxNumberFilterLen,
				)+" characters; paste one number at a time",
			)
		}

		filters.Number = number
	}

	for _, field := range []struct {
		name   string
		target *time.Time
	}{
		{name: "from", target: &filters.From},
		{name: "to", target: &filters.To},
		{name: "before", target: &filters.Before},
		{name: "after", target: &filters.After},
	} {
		v := r.URL.Query().Get(field.name)
		if v == "" {
			continue
		}

		parsed, dateOnly, err := parseDateParam(v)
		if err != nil {
			return query.ListCallsQuery{}, errorfamily.NewRejection(
				"lens.web.bad_date",
				field.name+" must be YYYY-MM-DD or RFC3339, got "+strconv.Quote(v),
			)
		}

		// A bare date on the upper bound means the whole day, not its
		// midnight — otherwise ?to= excludes the day it names.
		if field.name == "to" && dateOnly {
			parsed = parsed.AddDate(0, 0, 1).Add(-time.Second)
		}

		*field.target = parsed
	}

	return filters, nil
}

func parseAIFilter(v string, filters *query.ListCallsQuery) error {
	switch v {
	case "":
		return nil
	case "yes":
		yes := true
		filters.AI = &yes
	case "no":
		no := false
		filters.AI = &no
	default:
		return errorfamily.NewRejection(
			"lens.web.bad_ai",
			"ai must be yes or no, got "+strconv.Quote(v),
		)
	}

	return nil
}

// parseDateParam accepts a bare YYYY-MM-DD in the dashboard zone (flagged
// dateOnly, so callers can widen the bound to the whole day) or an RFC3339
// timestamp in whatever zone it carries. Bare dates mean the operator's
// own day (R2): ?from=2026-10-12 is the Berlin day, not UTC midnight.
func parseDateParam(v string) (time.Time, bool, error) {
	if t, err := time.ParseInLocation("2006-01-02", v, query.DashboardLocation); err == nil {
		return t, true, nil
	}

	t, err := time.Parse(time.RFC3339, v)

	return t, false, err
}

// staleness reports the age of the newest indexed call and whether it
// crosses the threshold. It rides ONLY the unfiltered first page, where
// "newest" is what the page itself already shows — no second scan, and a
// typed-filtered view (a deliberate slice) never carries a global-freshness
// warning. Walk cursors are pagination, not filtering: a walked page is
// still the unfiltered view, so its banner survives (plan T9). An empty
// index is never stale (the empty state explains itself).
func staleness(filters query.ListCallsQuery, page query.CallListPage) (time.Duration, bool) {
	if hasTypedFilters(filters) || len(page.Rows) == 0 {
		return 0, false
	}

	age := time.Since(page.Rows[0].When)

	return age, age > staleAfter
}

// hasTypedFilters reports whether the query narrows the SLICE (as opposed
// to walking it): direction/ai/from/to change what the list means;
// before/after only change where in the same list you stand.
func hasTypedFilters(filters query.ListCallsQuery) bool {
	return filters.Direction != "" || filters.AI != nil || filters.Number != "" ||
		!filters.From.IsZero() || !filters.To.IsZero()
}

// queryDashboardStats is the shared body of the dashboard page and its
// polled region: resolve the range picker, read the stats under the
// "stats" Server-Timing span. Bad ranges and index failures already wrote
// their error response; callers that get ok only render. The fragment URL
// rides along so the polled region re-requests the same range and window.
func (s *server) queryDashboardStats(
	w http.ResponseWriter,
	r *http.Request,
) (query.DashboardStats, string, bool) {
	filters, fragURL, window, ok := parseRange(w, r)
	if !ok {
		return query.DashboardStats{}, "", false
	}

	stop := servertiming.MeasureServerTiming(r.Context(), "stats")
	stats, err := query.DashboardStatsQuery(r.Context(), s.sys, s.now(), filters, window)

	stop()

	if err != nil {
		s.writeIndexError(w, r, err, http.StatusInternalServerError, indexReadFailureMsg, false)

		return query.DashboardStats{}, "", false
	}

	return stats, fragURL, true
}

// dashboard serves the quality-dashboard page (T25). The from/to picker
// narrows the underlying scan; the cards region polls for updates (R9).
func (s *server) dashboard(w http.ResponseWriter, r *http.Request) {
	stats, fragURL, ok := s.queryDashboardStats(w, r)
	if !ok {
		return
	}

	render(w, r, dashboardRoute(nonce(r), csrfToken(r), s.authEnabled, stats, s.now(), fragURL))
}

// dashboardFragment is the polled region payload (R9): the same live cards
// the page renders, without the shell — the region replaces itself.
func (s *server) dashboardFragment(w http.ResponseWriter, r *http.Request) {
	stats, fragURL, ok := s.queryDashboardStats(w, r)
	if !ok {
		return
	}

	render(w, r, dashboardLive(nonce(r), stats, s.now(), fragURL))
}

// parseRange reads the dashboard's date-range picker (from/to only — list
// filters like direction/ai are not dashboard concepts and stay ignored)
// and derives the polled-region URL carrying the same range, plus the chart
// window preset (?window=7|30), which rides the fragment URL so the polled
// region re-renders the same chart span the page chose. Garbage dates or
// windows reject with a 400, house style.
func parseRange(w http.ResponseWriter, r *http.Request) (query.ListCallsQuery, string, int, bool) {
	var filters query.ListCallsQuery

	window, ok := parseWindowParam(w, r)
	if !ok {
		return query.ListCallsQuery{}, "", 0, false
	}

	if !parseRangeDates(w, r, &filters) {
		return query.ListCallsQuery{}, "", 0, false
	}

	fragURL := "/frag/dashboard"

	vals := url.Values{}

	if window != query.DashboardWindowDays {
		vals.Set("window", strconv.Itoa(window))
	}

	if !filters.From.IsZero() {
		vals.Set("from", filters.From.Format(query.DayFormat))
	}

	if !filters.To.IsZero() {
		// To was widened to end-of-day; the date format drops the time,
		// so the picker echo shows the day the operator picked.
		vals.Set("to", filters.To.Format(query.DayFormat))
	}

	if len(vals) > 0 {
		fragURL += "?" + vals.Encode()
	}

	return filters, fragURL, window, true
}

// parseWindowParam reads the chart-window preset (?window=7|30); anything
// else rejects with a 400 and reports false.
func parseWindowParam(w http.ResponseWriter, r *http.Request) (int, bool) {
	window := query.DashboardWindowDays

	if v := r.URL.Query().Get("window"); v != "" {
		parsed, err := strconv.Atoi(v)
		if err != nil || (parsed != 7 && parsed != 30) {
			http.Error(w, "window must be 7 or 30, got "+strconv.Quote(v), http.StatusBadRequest)

			return 0, false
		}

		window = parsed
	}

	return window, true
}

// parseRangeDates fills from/to from the picker params; garbage rejects
// with a 400 and reports false.
func parseRangeDates(w http.ResponseWriter, r *http.Request, filters *query.ListCallsQuery) bool {
	for _, field := range []struct {
		name   string
		target *time.Time
	}{
		{name: "from", target: &filters.From},
		{name: "to", target: &filters.To},
	} {
		v := r.URL.Query().Get(field.name)
		if v == "" {
			continue
		}

		parsed, dateOnly, err := parseDateParam(v)
		if err != nil || !dateOnly {
			http.Error(
				w,
				field.name+" must be YYYY-MM-DD, got "+strconv.Quote(v),
				http.StatusBadRequest,
			)

			return false
		}

		// A bare upper bound covers the whole day it names (same semantics
		// as the list filters).
		if field.name == "to" {
			parsed = parsed.AddDate(0, 0, 1).Add(-time.Second)
		}

		*field.target = parsed
	}

	return true
}

// stalenessFragment re-checks the freshness banner (R9): the polled region
// re-renders the banner, or nothing once the index is fresh again.
func (s *server) stalenessFragment(w http.ResponseWriter, r *http.Request) {
	view, ok := s.queryListStaleness(w, r)
	if !ok {
		return
	}

	render(w, r, staleLive(view.filters, view.staleFor, view.stale))
}

func (s *server) detail(w http.ResponseWriter, r *http.Request) {
	searchTerm := strings.TrimSpace(r.URL.Query().Get("q"))

	stop := servertiming.MeasureServerTiming(r.Context(), "query")
	page, found, err := query.CallDetailPage(
		r.Context(),
		s.sys,
		r.PathValue("kind"),
		r.PathValue("id"),
	)

	stop()

	if err != nil {
		s.writeIndexError(w, r, err, http.StatusInternalServerError, indexReadFailureMsg, false)

		return
	}

	if !found {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)

		render(
			w,
			r,
			notFoundPage(nonce(r), csrfToken(r), s.authEnabled, "No indexed call with that id."),
		)

		return
	}

	// The recordings directory is the server's to know: resolve the call's
	// on-disk WAV here so the template can offer the player (the CDR row's
	// RecordingRef is empty by design — FreeSWITCH recordings are local
	// files named after the call uuid, not an indexed reference). Only the
	// uuid-keyed sources are probed: a Telnyx id must not trigger a
	// directory walk for an audio file that naming scheme cannot hold.
	if localRecordingKind(page.Kind) {
		if path, ok := s.localRecordingPath(page.CallView); ok {
			page.LocalRecording = filepath.Base(path)
		}
	}

	// Search deep link (?q=, plan T21): when the query matches transcript
	// turns, one redirect lands the browser on the first match's anchor.
	// The URL fragment never reaches the server, so the at param breaks
	// the would-be redirect loop — its presence means "already jumped".
	if searchTerm != "" && !r.URL.Query().Has("at") {
		if first, ok := firstMatchedTurn(page.Transcript, searchTerm); ok {
			//nolint:gosec // same-origin by construction, pinned by TestSearchJumpTargetSameOrigin
			http.Redirect(
				w,
				r,
				searchJumpTarget(page.CallView, searchTerm, first),
				http.StatusFound,
			)

			return
		}
	}

	render(w, r, detailRoute(nonce(r), csrfToken(r), s.authEnabled, page, searchTerm))
}

// staticAsset is one embedded build artifact served verbatim: a missing
// artifact (a build that skipped its codegen step) rejects with the
// asset's own hint, and every response revalidates on each load
// (no-cache) instead of caching stale.
type staticAsset struct {
	path        string
	contentType string
	missingMsg  string
	// summary is the route's line in the GET /endpoints listing.
	summary string
}

func (a staticAsset) serve(w http.ResponseWriter, _ *http.Request) {
	src, err := fs.ReadFile(staticFS, a.path)
	if err != nil {
		http.Error(w, a.missingMsg, http.StatusNotFound)

		return
	}

	w.Header().Set("Content-Type", a.contentType)
	w.Header().Set("Cache-Control", "no-cache")

	_, _ = w.Write(src)
}

// staticRoutes maps each embedded build artifact to its route: the
// Tailwind-built stylesheet (/app.css, produced by the build pipeline —
// source css files are never served), the self-hosted htmx runtime (R9: a
// LAN-bound ops tool must not reach a public CDN for its JavaScript; pinned
// at htmx.org 2.0.10, the exact version templ-components
// layout.DefaultPageProps pins upstream), and the lens-mark favicon
// (layout.Base pins /favicon.svg upstream, else every page load logs a 404
// in the browser console).
var staticRoutes = map[string]staticAsset{ //nolint:gochecknoglobals // declarative route table, read-only
	"GET /app.css": {
		path:        "static/styles.css",
		contentType: "text/css; charset=utf-8",
		missingMsg:  "styles not built (run the tailwind build step)",
		summary:     "Tailwind-built stylesheet for the app and the login page (embedded build artifact)",
	},
	"GET /static/htmx.min.js": {
		path:        "static/htmx.min.js",
		contentType: "text/javascript; charset=utf-8",
		missingMsg:  "htmx runtime missing from the build",
		summary:     "Self-hosted htmx runtime (embedded build artifact)",
	},
	"GET /static/recent-views.js": {
		path:        "static/recent-views.js",
		contentType: "text/javascript; charset=utf-8",
		missingMsg:  "recent-views script missing from the build",
		summary:     "Recent-views script for the list page's saved-view chips (embedded build artifact)",
	},
	"GET /favicon.svg": {
		path:        "static/favicon.svg",
		contentType: "image/svg+xml",
		missingMsg:  "favicon missing from the build",
		summary:     "Lens-mark favicon (embedded build artifact)",
	},
}

// ops serves the operator counters (R15 poller per-source ingest health,
// R26 etag cache outcomes): offered, recorded, corrected, and rejected per
// source from the latest pass, plus the cache hit ratio and overflow count
// and the retention age-posture section (P16: oldest unretired view,
// purge lag), so ingest, cache, and age health are visible without
// shelling into the host.
// The route sits behind the same auth middleware as every other route.
func (s *server) opsHandler(w http.ResponseWriter, r *http.Request) {
	var poller any

	if s.ops != nil {
		poller = s.ops()
	}

	var cache *CacheStats

	if s.cache != nil {
		snapshot := s.cache.Snapshot()
		cache = &snapshot
	}

	if poller == nil && cache == nil {
		s.writeIndexError(
			w,
			r,
			errorfamily.NewInfrastructure(
				"lens.web.ops_unwired",
				"no ops counters are wired: /api/ops needs a running poller or the etag cache middleware behind it",
			),
			http.StatusServiceUnavailable,
			"no ops counters are wired: /api/ops needs a running poller or the etag cache middleware behind it",
			true,
		)

		return
	}

	retention, retentionFailures := s.retentionWireView(r.Context())

	var identity *identity.IdentityOps

	if s.identity != nil {
		snapshot := s.identity.OpsSnapshot(r.Context())
		identity = &snapshot
	}

	coverage, coverageFailures := s.coverageWireView(r.Context())

	failures := make([]opsScanFailure, 0, len(coverageFailures)+len(retentionFailures))
	failures = append(failures, coverageFailures...)
	failures = append(failures, retentionFailures...)

	payload, err := json.Marshal(
		composeOpsPayload(poller, cache, coverage, retention, identity, failures),
	)
	if err != nil {
		s.writeIndexError(
			w,
			r,
			err,
			http.StatusInternalServerError,
			"encoding ops counters failed",
			true,
		)

		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")

	// 503-honest scan failures: the status says the endpoint could not do
	// its whole job, the payload keeps every section that stayed healthy,
	// and scan_failures names what is missing (never a silent partial 200).
	if len(failures) > 0 {
		w.WriteHeader(http.StatusServiceUnavailable)
	}

	_, _ = w.Write(append(payload, '\n'))
}

// coverageWire is the machine view of one source's index coverage (plan
// P17): what the source delivered and how fresh its newest row is. Stale
// is the gap flag against the coverageStaleAfter SLO ceiling.
type coverageWire struct {
	Kind             string    `json:"kind"`
	Views            int       `json:"views"`
	Oldest           time.Time `json:"oldest"`
	Newest           time.Time `json:"newest"`
	NewestAgeSeconds float64   `json:"newest_age_seconds"`
	Stale            bool      `json:"stale"`
}

// coverageWireView computes the JSON coverage section; nil when the walk fails
// (the key is simply absent — consumers treat absence as unknown, never as
// an empty index). The failure itself rides out as an opsScanFailure so
// the 503-honest contract can name what is missing.
func (s *server) coverageWireView(ctx context.Context) ([]coverageWire, []opsScanFailure) {
	rows, err := query.IngestCoverageQuery(ctx, s.sys, s.now())
	if err != nil {
		s.logf("ingest coverage walk failed: %v", err)

		return nil, []opsScanFailure{{Scan: "ingest-coverage", Code: scanCode(err)}}
	}

	wire := make([]coverageWire, 0, len(rows))

	for _, row := range rows {
		wire = append(wire, coverageWire{
			Kind:             string(row.Kind),
			Views:            row.Views,
			Oldest:           row.Oldest,
			Newest:           row.Newest,
			NewestAgeSeconds: row.NewestAge(s.now()).Seconds(),
			Stale:            row.Stale(s.now()),
		})
	}

	return wire, nil
}

// composeOpsPayload merges the independent counter sources into one
// top-level payload: the poller section keeps the keys it always had
// (sources, last_pass) and the cache section joins as a sibling, so R15
// consumers parse unchanged. Coverage (plan P17), the retention
// age-posture section (plan P16), and the native-login section (plan P08)
// ride as their own keys for the same reason. scan_failures (the
// 503-honest contract) joins the same way — absent, never empty. A typed
// poller payload flattens at the top level through its json tags (the wire
// contract); nothing nests under a "poller" key.
// opsPayloadSections sizes the merged payload map: poller wrap + cache +
// coverage + retention + identity + scan_failures at most beyond an
// existing map.
const opsPayloadSections = 6

func composeOpsPayload(
	poller any,
	cache *CacheStats,
	coverage []coverageWire,
	retention *retentionWire,
	identity *identity.IdentityOps,
	failures []opsScanFailure,
) any {
	if cache == nil && len(coverage) == 0 && retention == nil && identity == nil &&
		len(failures) == 0 {
		return poller
	}

	pollerMap := ensureOpsPayloadMap(poller)
	mergeOpsSections(pollerMap, cache, coverage, retention, identity, failures)

	return pollerMap
}

// ensureOpsPayloadMap stages the merged payload's base map: a raw poller
// payload wraps under "poller", an existing map is copied (never mutated —
// the payload may alias the poller's own state).
// ensureOpsPayloadMap stages the merged payload's base map. A typed poller
// payload (cli.PollerHealth) flattens through its json tags: the tags ARE
// the /api/ops wire keys at the TOP level (the 2026-11-20 deepening
// accidentally nested it under "poller" through the old wrap branch and
// silently moved every consumer's keys — paid for 2026-11-21 by
// verify-ops-verdict). An existing map is copied, never mutated — the
// payload may alias the poller's own state.
func ensureOpsPayloadMap(poller any) map[string]any {
	if pollerMap, merged := poller.(map[string]any); merged {
		copied := make(map[string]any, len(pollerMap)+opsPayloadSections)
		maps.Copy(copied, pollerMap)

		return copied
	}

	out := make(map[string]any, opsPayloadSections)

	if poller == nil {
		return out
	}

	raw, err := json.Marshal(poller)
	if err == nil {
		// A payload that does not decode into an object cannot be
		// flattened honestly; out stays empty and the section keys
		// still serve.
		_ = json.Unmarshal(raw, &out)
	}

	return out
}

// mergeOpsSections writes each wired section into the payload map under
// its stable wire key; absent sections stay absent, never zeroed.
func mergeOpsSections(
	pollerMap map[string]any,
	cache *CacheStats,
	coverage []coverageWire,
	retention *retentionWire,
	identity *identity.IdentityOps,
	failures []opsScanFailure,
) {
	if cache != nil {
		pollerMap["cache"] = *cache
	}

	if len(coverage) > 0 {
		pollerMap["coverage"] = coverage
	}

	if retention != nil {
		pollerMap["retention"] = retention
	}

	if identity != nil {
		pollerMap["identity"] = *identity
	}

	if len(failures) > 0 {
		pollerMap["scan_failures"] = failures
	}
}
