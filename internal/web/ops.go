package web

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	errorfamily "github.com/larsartmann/go-error-family"
	servertiming "github.com/larsartmann/httputil/server_timing"
	"github.com/larsartmann/pbx-lens/internal/identity"
	"github.com/larsartmann/pbx-lens/internal/query"
	"github.com/larsartmann/pbx-lens/internal/retention"
	"github.com/larsartmann/templ-components/utils/format"
)

// opsSnapshot is the typed read of the ops counters the /ops page renders.
// The JSON endpoint (/api/ops) keeps serving the wire map unchanged; the
// page decodes the SAME composition, so the human view and the machine
// view can never disagree. Poller is nil when no poller payload exists;
// Cache is nil when the cache counters are unwired; both nil means the
// page renders its honest "nothing wired" state (the JSON twin answers
// 503 with the same guidance).
type opsSnapshot struct {
	Poller *opsPoller
	Cache  *CacheStats
	// Identity is the native-login card (plan P08): enabled/RPID/users/
	// sessions + the audit action ring. Nil on an auth-free boot — the
	// card is absent, not zeroed.
	Identity *identity.IdentityOps
	// Retention is the age-posture card: always present — "off" is a fact
	// the operator should see, not an absence to guess at.
	Retention retentionSnapshot
	// Coverage is the per-source index coverage (plan P17): what each source
	// actually delivered and how fresh its newest row is. Nil when the walk
	// failed — the card then says so instead of showing a fake empty table.
	// CoverageNow is the clock the ages were computed against (frozen in
	// tests, so the card stays deterministic).
	Coverage    []query.CoverageRow
	CoverageNow time.Time
	// PBXHealth says a health probe is wired, so the page embeds its polled
	// region above the index cards (an unwired boot shows no region).
	PBXHealth bool
	Wired     bool
}

// opsScanFailure names one failed ops scan in the /api/ops payload: which
// scan failed and the family code its error carried. The JSON twin answers
// 503 while the sections that stayed healthy keep serving — a monitor must
// never mistake a silent partial payload for health, and the code is the
// grep-able fact (the same strings the logs carry).
type opsScanFailure struct {
	Scan string `json:"scan"`
	Code string `json:"code"`
}

// retentionSnapshot is the /ops retention card's view: the configured
// window, whether it is active, and how many indexed calls currently
// violate it (the would-retire count a purge would act on).
type retentionSnapshot struct {
	MaxAge time.Duration
	Active bool
	// OverAge is the live would-retire count; CountKnown is false when the
	// scan failed (the card then says so instead of showing a fake zero).
	OverAge    int
	CountKnown bool
	// Oldest is the oldest view still indexed (the P16 "oldest unretired
	// view") and OldestAge its age against now; OldestKnown is false for
	// an empty index or a failed scan. PurgeLag is how far that oldest
	// view sits PAST the window — the time-dimension answer the count
	// lacks (a purge timer that silently stopped shows up here as a
	// growing lag, not as a slowly climbing count). Nonzero only when
	// Active && OldestKnown; retention off means nothing is ever due.
	Oldest      time.Time
	OldestAge   time.Duration
	OldestKnown bool
	// OldestEmpty records that the oldest-view scan SUCCEEDED and found
	// zero rows — the empty-index case, which the card words as "nothing
	// is due". It is distinct from a FAILED scan, which honestly stays
	// "unknown": without this bit an empty index borrows the
	// scan-failure word.
	OldestEmpty bool
	PurgeLag    time.Duration
	// failures records scan-level errors for the JSON twin's 503-honest
	// contract; the page path ignores it (the cards already say so).
	failures []opsScanFailure
}

// opsPoller is the decoded poller section: per-source counters plus the
// pass-health verdict. AgeKnown/StaleKnown are false when the payload
// predates the verdict keys — the page then renders "unknown" instead of
// inventing a healthy answer.
type opsPoller struct {
	Sources    []opsSourceRow
	LastPass   time.Time
	Age        time.Duration
	AgeKnown   bool
	Stale      bool
	StaleKnown bool
}

// opsSourceRow is one source's latest-pass counters, named for rendering.
type opsSourceRow struct {
	Name      string
	Offered   int
	Recorded  int
	Corrected int
	Rejected  []string
}

// opsWirePoller mirrors the /api/ops poller wire keys. Age and Stale are
// pointers so an ABSENT verdict (older producer, custom embed) stays
// distinguishable from a false one.
type opsWirePoller struct {
	Sources            map[string]opsWireSource `json:"sources"`
	LastPass           time.Time                `json:"last_pass"`
	LastPassAgeSeconds *float64                 `json:"last_pass_age_seconds"`
	Stale              *bool                    `json:"stale"`
}

// opsWireSource mirrors one source's wire counters.
type opsWireSource struct {
	Offered   int      `json:"offered"`
	Recorded  int      `json:"recorded"`
	Corrected int      `json:"corrected"`
	Rejected  []string `json:"rejected"`
}

// collectOps gathers and decodes every counter section for the page.
func (s *server) collectOps(ctx context.Context) opsSnapshot {
	snap := opsSnapshot{
		Wired:     s.ops != nil || s.cache != nil,
		PBXHealth: s.pbxHealth != nil && s.pbxHealth.Configured(),
		Retention: s.collectRetention(ctx),
	}

	if s.identity != nil {
		snap.Identity = new(s.identity.OpsSnapshot(ctx))
	}

	if s.ops != nil {
		snap.Poller = decodeOpsPoller(s.ops())
	}

	if s.cache != nil {
		cache := s.cache.Snapshot()
		snap.Cache = &cache
	}

	coverage, err := query.IngestCoverageQuery(ctx, s.sys, s.now())
	if err != nil {
		s.logf("ingest coverage walk failed: %v", err)
	} else {
		snap.Coverage = coverage
		snap.CoverageNow = s.now()
	}

	return snap
}

// scanCode extracts the family code from a wrapped scan error; the empty
// fallback keeps the wire shape stable even for an unwrapped cause.
func scanCode(err error) string {
	if code := errorfamily.Code(err); code != "" {
		return code
	}

	return "unclassified"
}

// collectRetention gathers the age-posture facts: the oldest view still
// indexed (always — the reach of the index is a fact even when keeping
// everything) and, under an active window, the would-retire count and the
// purge lag it implies. The scans are the same bounded reads the purge's
// own -dry-run uses — read-only over the disposable index, never over a
// source.
func (s *server) collectRetention(ctx context.Context) retentionSnapshot {
	snap := retentionSnapshot{MaxAge: s.retention, Active: s.retention > 0}

	now := s.now()

	// The deferred stop is an ORDERING CONTRACT, not convenience: the
	// Server-Timing header flushes at the ops JSON's first body write, so
	// the retention metric survives only while this function fully returns
	// before opsHandler marshals and writes the payload. Streaming the
	// JSON — or any body write before this returns — silently drops the
	// metric; TestOpsAPICarriesRetentionTiming pins the contract e2e.
	stop := servertiming.MeasureServerTiming(ctx, "retention")
	defer stop()

	oldest, ok, err := retention.OldestView(ctx, s.sys)
	if err != nil {
		s.logf("retention oldest-view scan failed: %v", err)
		snap.failures = append(snap.failures, opsScanFailure{Scan: "retention-oldest", Code: scanCode(err)})
	} else if ok {
		snap.Oldest = oldest.StartedAt
		snap.OldestAge = now.Sub(oldest.StartedAt)
		snap.OldestKnown = true
	} else {
		snap.OldestEmpty = true
	}

	if !snap.Active {
		return snap
	}

	policy := retention.Policy{MaxAge: s.retention}

	views, err := retention.OldViews(ctx, s.sys, policy, now)
	if err != nil {
		s.logf("retention over-age count failed: %v", err)
		snap.failures = append(snap.failures, opsScanFailure{Scan: "retention-over-age", Code: scanCode(err)})

		return snap
	}

	snap.OverAge = len(views)
	snap.CountKnown = true

	if lag := snap.OldestAge - snap.MaxAge; snap.OldestKnown && lag > 0 {
		snap.PurgeLag = lag
	}

	return snap
}

// retentionWire mirrors the /api/ops "retention" section (plan P16
// remainder): the age-posture SLO facts as durations in seconds. A null
// means unknown or not applicable — never a fake zero: over_age is null
// when the scan failed, oldest_age_seconds when the index has no rows,
// purge_lag_seconds when retention is off (nothing is ever due) or the
// oldest view is unknown. max_age_seconds 0 with active false is the
// keep-everything posture, served as a fact the operator should see.
type retentionWire struct {
	MaxAgeSeconds    float64  `json:"max_age_seconds"`
	Active           bool     `json:"active"`
	OverAge          *int     `json:"over_age"`
	OldestAgeSeconds *float64 `json:"oldest_age_seconds"`
	PurgeLagSeconds  *float64 `json:"purge_lag_seconds"`
}

// retentionWireView maps the page-path snapshot onto the wire section; the
// two surfaces read the SAME scans, so the human card and the machine
// section cannot disagree. The failures ride along for the JSON twin's
// 503-honest contract.
func (s *server) retentionWireView(ctx context.Context) (*retentionWire, []opsScanFailure) {
	snap := s.collectRetention(ctx)

	wire := retentionWire{
		MaxAgeSeconds: snap.MaxAge.Seconds(),
		Active:        snap.Active,
	}

	if snap.CountKnown {
		over := snap.OverAge
		wire.OverAge = &over
	}

	if snap.OldestKnown {
		age := snap.OldestAge.Seconds()
		wire.OldestAgeSeconds = &age

		if snap.Active {
			lag := snap.PurgeLag.Seconds()
			wire.PurgeLagSeconds = &lag
		}
	}

	return &wire, snap.failures
}

// decodeOpsPoller round-trips the poller payload through its wire shape.
// The wire format is the contract (opsHandler serves exactly these keys),
// so decoding it — not reaching into the cli package's concrete types —
// keeps web decoupled from cli while the page renders the real thing.
// An undecodable payload yields a nil poller with Wired already true; the
// page then renders only the sections it understands.
func decodeOpsPoller(poller any) *opsPoller {
	raw, err := json.Marshal(poller)
	if err != nil {
		return nil
	}

	var wire opsWirePoller
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil
	}

	decoded := &opsPoller{LastPass: wire.LastPass}

	names := make([]string, 0, len(wire.Sources))
	for name := range wire.Sources {
		names = append(names, name)
	}

	slices.Sort(names)

	for _, name := range names {
		src := wire.Sources[name]
		decoded.Sources = append(decoded.Sources, opsSourceRow{
			Name:      name,
			Offered:   src.Offered,
			Recorded:  src.Recorded,
			Corrected: src.Corrected,
			Rejected:  src.Rejected,
		})
	}

	if wire.LastPassAgeSeconds != nil {
		decoded.Age = time.Duration(*wire.LastPassAgeSeconds * float64(time.Second))
		decoded.AgeKnown = true
	}

	if wire.Stale != nil {
		decoded.Stale = *wire.Stale
		decoded.StaleKnown = true
	}

	return decoded
}

// opsPage serves the human /ops page: the same counters /api/ops serves,
// rendered for a glance instead of a scrape.
func (s *server) opsPage(w http.ResponseWriter, r *http.Request) {
	render(w, r, opsRoute(nonce(r), csrfToken(r), s.authEnabled, s.collectOps(r.Context())))
}

// totalRejected sums a source row's rejection reasons for the table cell.
func (row opsSourceRow) totalRejected() int {
	return len(row.Rejected)
}

// ageText renders the pass age honestly: the sentinel (-1s = never ran)
// and unknown verdicts say so instead of rounding to "0s".
func (p opsPoller) ageText() string {
	switch {
	case !p.AgeKnown:
		return "unknown"
	case p.Age < 0:
		return "never"
	default:
		return format.CompactDuration(p.Age) + " ago"
	}
}

// verdictText is the one-glance pass-health answer.
func (p opsPoller) verdictText() string {
	switch {
	case !p.StaleKnown:
		return "unknown"
	case p.Stale:
		return "stale"
	default:
		return "healthy"
	}
}

// rejectedList caps the reasons rendered under the sources table so one
// noisy source cannot flood the page; the count in the table stays exact.
const rejectedListMax = 5

func (p opsPoller) rejectedText() string {
	reasons := make([]string, 0)

	for _, row := range p.Sources {
		reasons = append(reasons, row.Rejected...)
	}

	if len(reasons) == 0 {
		return ""
	}

	shown := reasons
	if len(reasons) > rejectedListMax {
		shown = reasons[:rejectedListMax]
	}

	out := "Rejected: " + joinReasons(shown)
	if rest := len(reasons) - len(shown); rest > 0 {
		out += " · " + strconv.Itoa(rest) + " more"
	}

	return out
}

func joinReasons(reasons []string) string {
	return strings.Join(reasons, " · ")
}

// cacheRatioText renders the ETag hit ratio honestly (plan T13): before
// any tag is resolved the ratio is not a zero but a not-yet; above 1 it is
// arithmetic evidence that 304s fired on handler-provided tags the
// generator never counted (the library's documented SkipIfPresent caveat
// — pbx-lens handlers set none today, so >1 means something changed).
func cacheRatioText(stats CacheStats) string {
	switch {
	case stats.ETagGenerated == 0 && stats.NotModified == 0:
		return "n/a — no tags resolved yet"
	case stats.HitRatio > 1:
		return ">100% — adopted handler tags"
	default:
		return format.Percent(stats.HitRatio)
	}
}
