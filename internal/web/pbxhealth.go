package web

import (
	"context"
	"encoding/json/v2"
	"net/http"

	errorfamily "github.com/larsartmann/go-error-family"
	"github.com/larsartmann/pbx-lens/internal/pbxhealth"
)

// PBXHealthSource is the health view the web layer reads: the pbxhealth
// Monitor in production, and in tests anything that says whether it is
// configured and hands out a report.
type PBXHealthSource interface {
	Configured() bool
	Report(ctx context.Context) *pbxhealth.Report
}

// pbxHealthUnconfigured says how to switch the PBX health view on; it is
// the whole public answer when no probe was wired.
const pbxHealthUnconfigured = "pbx health is off: restart serve with -esl-password-file"

// pbxHealthJSON answers /api/pbx-health with one health report in Python's
// key order, so a monitor written against the Python operator keeps
// reading. The answer is live state: never stored, never revalidated.
func (s *server) pbxHealthJSON(w http.ResponseWriter, r *http.Request) {
	report, ok := s.pbxHealthReport(r)
	if !ok {
		s.refusePBXHealth(w, r)

		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")

	if err := json.MarshalWrite(w, report); err != nil {
		s.logf("writing the pbx health report failed", "error", err)

		return
	}

	_, _ = w.Write([]byte("\n"))
}

// pbxHealthFragment answers /frag/pbx-health: the polled region carrying
// the fresh report, so htmx replaces the region on every answer.
func (s *server) pbxHealthFragment(w http.ResponseWriter, r *http.Request) {
	report, ok := s.pbxHealthReport(r)
	if !ok {
		http.Error(w, pbxHealthUnconfigured, http.StatusServiceUnavailable)

		return
	}

	render(w, r, pbxHealthRegion(report))
}

// pbxHealthReport answers the current report, or false when the health view
// is not configured: no source was wired, or the source answered nothing.
func (s *server) pbxHealthReport(r *http.Request) (*pbxhealth.Report, bool) {
	if s.pbxHealth == nil || !s.pbxHealth.Configured() {
		return nil, false
	}

	report := s.pbxHealth.Report(r.Context())

	return report, report != nil
}

// refusePBxHealth answers an unconfigured health view the machine way: a
// 503 whose body carries the classified cause and the way out.
func (s *server) refusePBXHealth(w http.ResponseWriter, r *http.Request) {
	s.writeIndexError(
		w,
		r,
		errorfamily.NewInfrastructure("lens.web.pbx_health_unconfigured", pbxHealthUnconfigured),
		http.StatusServiceUnavailable,
		pbxHealthUnconfigured,
		true,
	)
}
