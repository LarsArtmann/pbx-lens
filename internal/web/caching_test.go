package web

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
)

// routePattern extracts the literal method+path patterns from Register's
// mount calls, the route registry seam (the drift-guard parse). It tolerates
// golines wrapping a long mount call onto several lines, so a longer summary
// cannot silently drop a route from this guard.
var routePattern = regexp.MustCompile(`mount\(\s*routes,\s*mux,\s*"([^"]+)"`)

// TestETagMiddlewareCounters proves the hooks observe every outcome the
// middleware can produce: a fresh tag on the first response, a 304 on the
// conditional replay, and the derived hit ratio. The replay also re-fires
// OnETagGenerated (go-etag resolves the tag on 304s too), which is why
// ETagGenerated doubles as the tag-resolved request count.
func TestETagMiddlewareCounters(t *testing.T) {
	stats := NewCacheCounters()

	handler := ETagMiddleware(stats, nil)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("stable body"))
	}))

	first := httptest.NewRecorder()
	handler.ServeHTTP(first, httptestRequest(t, "/"))

	if first.Code != http.StatusOK {
		t.Fatalf("first response status = %d, want 200", first.Code)
	}

	tag := first.Header().Get("ETag")
	if tag == "" {
		t.Fatal("first response missing ETag")
	}

	replay := httptest.NewRecorder()
	conditional := httptestRequest(t, "/")
	conditional.Header.Set("If-None-Match", tag)
	handler.ServeHTTP(replay, conditional)

	if replay.Code != http.StatusNotModified {
		t.Fatalf("conditional replay status = %d, want 304", replay.Code)
	}

	snapshot := stats.Snapshot()

	if snapshot.ETagGenerated != 2 {
		t.Errorf("ETagGenerated = %d, want 2 (200 and its 304 replay both resolve a tag)", snapshot.ETagGenerated)
	}

	if snapshot.NotModified != 1 {
		t.Errorf("NotModified = %d, want 1", snapshot.NotModified)
	}

	if snapshot.HitRatio != 0.5 {
		t.Errorf("HitRatio = %v, want 0.5", snapshot.HitRatio)
	}

	if snapshot.BufferOverflows != 0 {
		t.Errorf("BufferOverflows = %d, want 0", snapshot.BufferOverflows)
	}
}

// TestETagMiddlewareOverflowWarns pins the degradation signal: a body past
// the buffer streams without an ETag, the counter ticks once, and the log
// hook receives the warning with the limit that was exceeded.
func TestETagMiddlewareOverflowWarns(t *testing.T) {
	stats := NewCacheCounters()

	var (
		warnedMsg  string
		warnedArgs []any
	)

	handler := ETagMiddleware(stats, func(msg string, args ...any) {
		warnedMsg = msg
		warnedArgs = args
	})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("a"), (1<<20)+16))
	}))

	overflow := httptest.NewRecorder()
	handler.ServeHTTP(overflow, httptestRequest(t, "/"))

	if overflow.Code != http.StatusOK {
		t.Fatalf("overflow response status = %d, want 200", overflow.Code)
	}

	if overflow.Header().Get("ETag") != "" {
		t.Error("overflow response carries an ETag; want untagged streaming")
	}

	snapshot := stats.Snapshot()

	if snapshot.BufferOverflows != 1 {
		t.Errorf("BufferOverflows = %d, want 1", snapshot.BufferOverflows)
	}

	if snapshot.ETagGenerated != 0 {
		t.Errorf("ETagGenerated = %d, want 0 (overflowed bodies get no tag)", snapshot.ETagGenerated)
	}

	if warnedMsg == "" {
		t.Fatal("overflow did not warn")
	}

	if len(warnedArgs) != 2 || warnedArgs[0] != "limit_bytes" || warnedArgs[1] != 1<<20 {
		t.Errorf("overflow warning args = %v, want [limit_bytes %d] (the configured limit)", warnedArgs, 1<<20)
	}
}

// failingAfterHeaderRecorder fails every body Write once the header has
// committed — the client-gone-mid-flush shape net/http cannot report.
type failingAfterHeaderRecorder struct {
	*httptest.ResponseRecorder

	committed bool
}

func (f *failingAfterHeaderRecorder) WriteHeader(code int) {
	f.committed = true
	f.ResponseRecorder.WriteHeader(code)
}

func (f *failingAfterHeaderRecorder) Write(p []byte) (int, error) {
	if f.committed {
		return 0, errClientVanished
	}

	return f.ResponseRecorder.Write(p)
}

// TestETagMiddlewareWriteErrorCounts pins the OnError wiring: a body write
// that fails after the header committed is unreportable through net/http —
// the writeErrors counter (surfaced on /api/ops and the ops page) is the
// only witness, and the log hook receives the warning.
func TestETagMiddlewareWriteErrorCounts(t *testing.T) {
	stats := NewCacheCounters()

	var loggedMsg string

	handler := ETagMiddleware(stats, func(msg string, _ ...any) {
		loggedMsg = msg
	})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("etagged body"))
	}))

	rec := &failingAfterHeaderRecorder{ResponseRecorder: httptest.NewRecorder()}
	handler.ServeHTTP(rec, httptestRequest(t, "/"))

	snapshot := stats.Snapshot()

	if snapshot.WriteErrors != 1 {
		t.Errorf("WriteErrors = %d, want 1 (the post-commit flush failed)", snapshot.WriteErrors)
	}

	if loggedMsg == "" {
		t.Error("write failure did not log")
	}
}

// TestSkipBodyCaching locks the ETag Skip policy: the two exports and the
// recording proxy stream unbounded (the body buffer must never engage),
// and the staleness fragment plus freshness probe embed an age that changes
// on every response, so a body-hash tag could never revalidate.
func TestSkipBodyCaching(t *testing.T) {
	cases := []struct {
		path string
		skip bool
	}{
		{"/", false},
		{"/dashboard", false},
		{"/frag/dashboard", false},
		{"/search", false},
		{"/calls/telnyx-conversation/conv-a", false},
		{"/app.css", false},
		{"/static/htmx.min.js", false},
		{"/favicon.svg", false},
		{"/api/ops", false},
		{"/frag/staleness", true},
		{"/api/freshness", true},
		{"/api/export.jsonl", true},
		{"/api/export.csv", true},
		{"/calls/telnyx-conversation/conv-a/recording", true},
	}

	for _, tc := range cases {
		r := httptestRequest(t, tc.path)

		if got := skipBodyCaching(r); got != tc.skip {
			t.Errorf("skipBodyCaching(%q) = %v, want %v", tc.path, got, tc.skip)
		}
	}
}

func httptestRequest(t *testing.T, path string) *http.Request {
	t.Helper()

	return httptest.NewRequest(http.MethodGet, path, nil)
}

// TestSkipBodyCachingCoversTheRouteTable pins the skip predicate against
// ROUTE-TABLE drift (plan P10.4, the U2 hazard): every pattern Register
// mounts that streams unbounded (export/recording) or embeds a
// per-response age (staleness/freshness) MUST satisfy skipBodyCaching —
// a new streaming route without a skip rule would be body-hashed by the
// ETag middleware (buffering a stream or minting a 304 that can never
// revalidate). The test parses the mount string literals out of
// server.go, so a refactor away from literal patterns fails loudly
// instead of passing vacuously.
func TestSkipBodyCachingCoversTheRouteTable(t *testing.T) {
	source, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatalf("read server.go: %v", err)
	}

	patternMatches := routePattern.FindAllStringSubmatch(string(source), -1)
	// 23 literal patterns (22 app routes + robots.txt); the four static
	// assets are map-keyed and ride the /endpoints listing test instead.
	if len(patternMatches) != 23 {
		t.Fatalf(
			"route-table parse found %d literal patterns, want 23: Register no longer declares them as literal mount patterns; rework this guard",
			len(patternMatches),
		)
	}

	wildcard := regexp.MustCompile(`\{[^}]+\}`)
	streamingShape := func(pattern string) bool {
		path, isRoute := strings.CutPrefix(pattern, "GET ")
		if !isRoute {
			return false
		}

		path = wildcard.ReplaceAllString(path, "x")

		return strings.HasPrefix(path, "/recordings/file/") ||
			strings.HasPrefix(path, "/api/export.") ||
			strings.HasSuffix(path, "/recording") ||
			path == "/frag/staleness" ||
			path == "/api/freshness" ||
			path == "/frag/pbx-health" ||
			path == "/api/pbx-health"
	}

	streaming := 0

	for _, match := range patternMatches {
		pattern := match[1]
		if !streamingShape(pattern) {
			continue
		}

		path, _ := strings.CutPrefix(pattern, "GET ")
		path = wildcard.ReplaceAllString(path, "x")
		streaming++

		r := httptestRequest(t, path)
		if !skipBodyCaching(r) {
			t.Errorf(
				"route %q streams or carries per-response age but skipBodyCaching(%q) = false — add it to the skip predicate",
				pattern,
				path,
			)
		}
	}

	if streaming != 8 {
		t.Errorf(
			"parsed %d streaming/age routes, want 8 (staleness, freshness, 2 PBX health, 2 exports, recording, recordings file) — the route table changed; review the skip predicate",
			streaming,
		)
	}
}

// TestCacheRatioTextHonestStates pins the hit-ratio display guard (plan
// T13): the not-yet state reads as n/a, the library's documented
// SkipIfPresent caveat (304s on adopted handler tags can push the ratio
// above 1) renders as an explicit surprise instead of a lying percent,
// and the normal window keeps the format dialect's exact bytes.
func TestCacheRatioTextHonestStates(t *testing.T) {
	tests := []struct {
		name  string
		stats CacheStats
		want  string
	}{
		{"nothing resolved yet", CacheStats{}, "n/a — no tags resolved yet"},
		{"normal window keeps dialect", CacheStats{ETagGenerated: 2, NotModified: 1, HitRatio: 0.5}, "50.0%"},
		{
			name:  "adopted tags render the surprise",
			stats: CacheStats{ETagGenerated: 1, NotModified: 2, HitRatio: 2},
			want:  ">100% — adopted handler tags",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := cacheRatioText(tc.stats); got != tc.want {
				t.Errorf("cacheRatioText(%+v) = %q, want %q", tc.stats, got, tc.want)
			}
		})
	}
}
