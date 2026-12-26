package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/larsartmann/pbx-lens/internal/pbxhealth"
	"github.com/larsartmann/templ-components/utils/golden"
)

// fixedHealth is a test source handing out one report; probes, when set,
// counts every Report call (the ops page must make none).
type fixedHealth struct {
	report *pbxhealth.Report
	probes *int
}

// Configured marks the source as wired.
func (h fixedHealth) Configured() bool {
	return true
}

// Report hands out the report and counts the call.
func (h fixedHealth) Report(context.Context) *pbxhealth.Report {
	if h.probes != nil {
		*h.probes++
	}

	return h.report
}

// healthFixture is a report holding every card state the fragment can
// show, so one render covers the whole vocabulary.
func healthFixture() *pbxhealth.Report {
	minusThree := -3

	return &pbxhealth.Report{
		OK: false,
		Checks: pbxhealth.Checks{
			SofiaProfiles: pbxhealth.Card{
				State:    pbxhealth.StateOK,
				Profiles: pbxhealth.StateList{{Name: "internal", State: "RUNNING"}},
			},
			Gateways: pbxhealth.Card{
				State:    pbxhealth.StateDegraded,
				Gateways: pbxhealth.StateList{{Name: "demo-gw", State: "FAIL_WAIT"}},
			},
			Units: pbxhealth.Card{
				State:  pbxhealth.StateUnavailable,
				Error:  pbxhealth.ProbeFailed,
				Reason: pbxhealth.ReasonConnect,
			},
			Certificate: pbxhealth.Card{
				State:         pbxhealth.StateExpired,
				NotAfter:      "2026-10-01T00:00:00Z",
				DaysRemaining: &minusThree,
			},
		},
	}
}

// wiredHealth is a source handing out the fixture.
func wiredHealth() fixedHealth {
	return fixedHealth{report: healthFixture()}
}

// TestPBXHealthJSONKeepsPythonsKeys pins the machine contract: a monitor
// written against the Python operator's health view reads the Go answer
// unchanged (keys, order, {} for an empty list), and the answer is never
// stored.
func TestPBXHealthJSONKeepsPythonsKeys(t *testing.T) {
	mux := newTestServerWith(t, Options{PBXHealth: wiredHealth()})

	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/pbx-health", nil))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", recorder.Code, recorder.Body.String())
	}

	if got := recorder.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}

	want := `{"ok":false,"checks":{"sofia_profiles":{"state":"ok","profiles":{"internal":"RUNNING"}},` +
		`"gateways":{"state":"degraded","gateways":{"demo-gw":"FAIL_WAIT"}},` +
		`"units":{"state":"unavailable","error":"probe failed","reason":"connect"},` +
		`"certificate":{"state":"expired","not_after":"2026-10-01T00:00:00Z","days_remaining":-3}}}` + "\n"

	if got := recorder.Body.String(); got != want {
		t.Errorf("JSON body mismatch\n got %s\nwant %s", got, want)
	}
}

// TestPBXHealthRoutesRefuseAnUnconfiguredBoot: without a probe both routes
// say how to switch the view on, the machine way and the plain way, and
// the ops page embeds no region that would poll them for nothing.
func TestPBXHealthRoutesRefuseAnUnconfiguredBoot(t *testing.T) {
	mux := newTestServerWith(t, Options{})

	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/pbx-health", nil))

	if recorder.Code != http.StatusServiceUnavailable {
		t.Errorf("JSON status = %d, want 503", recorder.Code)
	}

	body := recorder.Body.String()
	if !strings.Contains(body, `"error":"`+pbxHealthUnconfigured) ||
		!strings.Contains(body, `"code":"lens.web.pbx_health_unconfigured"`) {
		t.Errorf("JSON body must carry the way out and the code:\n%s", body)
	}

	fragment := httptest.NewRecorder()
	mux.ServeHTTP(fragment, httptest.NewRequest(http.MethodGet, "/frag/pbx-health", nil))

	if fragment.Code != http.StatusServiceUnavailable {
		t.Errorf("fragment status = %d, want 503", fragment.Code)
	}

	if got := fragment.Body.String(); got != pbxHealthUnconfigured+"\n" {
		t.Errorf("fragment body = %q, want the way out", got)
	}

	status, page := getBody(t, mux, "/ops")
	if status != http.StatusOK {
		t.Fatalf("GET /ops status = %d, want 200", status)
	}

	if strings.Contains(page, "/frag/pbx-health") {
		t.Errorf("an unconfigured boot must embed no PBX health region:\n%s", page)
	}
}

// TestPBXHealthFragmentRendersEveryCardState: the fragment is the polled
// region again (so htmx replaces it on every answer) and names every
// state, row, failure and expiry the report holds.
func TestPBXHealthFragmentRendersEveryCardState(t *testing.T) {
	mux := newTestServerWith(t, Options{PBXHealth: wiredHealth()})

	status, body := getBody(t, mux, "/frag/pbx-health")
	if status != http.StatusOK {
		t.Fatalf("GET /frag/pbx-health status = %d, want 200", status)
	}

	for _, text := range []string{
		`hx-get="/frag/pbx-health"`,
		"every 15s",
		"PBX health",
		">degraded<",
		"Sofia profiles",
		"Gateways",
		"Units",
		"Certificate",
		"internal",
		"RUNNING",
		"demo-gw",
		"FAIL_WAIT",
		"Probe failed (connect)",
		"the event socket did not accept the connection",
		"Expired on 2026-10-01 (3 days past expiry)",
	} {
		if !strings.Contains(body, text) {
			t.Errorf("fragment must contain %q", text)
		}
	}

	golden.Assert(t, "frag_pbx_health", scrubVolatileTime(body))
}

// TestPBXHealthFragmentExplainsEmptyAndAdvisoryCards: an empty list is a
// fact with its own sentence, and an advisory certificate warns in words.
func TestPBXHealthFragmentExplainsEmptyAndAdvisoryCards(t *testing.T) {
	seven := 7
	report := &pbxhealth.Report{
		OK: false,
		Checks: pbxhealth.Checks{
			SofiaProfiles: pbxhealth.Card{State: pbxhealth.StateDegraded, Profiles: pbxhealth.StateList{}},
			Gateways:      pbxhealth.Card{State: pbxhealth.StateEmpty, Gateways: pbxhealth.StateList{}},
			Units:         pbxhealth.Card{State: pbxhealth.StateOK, Units: pbxhealth.StateList{}},
			Certificate: pbxhealth.Card{
				State:         pbxhealth.StateExpiring,
				NotAfter:      "2026-10-20T12:00:00+02:00",
				DaysRemaining: &seven,
			},
		},
	}

	mux := newTestServerWith(t, Options{PBXHealth: fixedHealth{report: report}})

	_, body := getBody(t, mux, "/frag/pbx-health")

	for _, text := range []string{
		"No gateway is configured.",
		"No unit is watched.",
		"Expires soon, on 2026-10-20 (7 days left)",
		">empty<",
		">expiring<",
	} {
		if !strings.Contains(body, text) {
			t.Errorf("fragment must contain %q", text)
		}
	}
}

// TestOpsPageEmbedsTheHealthRegionWithoutProbing: a wired boot embeds the
// eager region with its placeholder, and rendering the page never runs the
// probe (the fragment does, after the browser loads).
func TestOpsPageEmbedsTheHealthRegionWithoutProbing(t *testing.T) {
	probes := 0
	mux := newTestServerWith(t, Options{
		PBXHealth: fixedHealth{report: healthFixture(), probes: &probes},
	})

	status, body := getBody(t, mux, "/ops")
	if status != http.StatusOK {
		t.Fatalf("GET /ops status = %d, want 200", status)
	}

	for _, text := range []string{`hx-get="/frag/pbx-health"`, "PBX health is loading."} {
		if !strings.Contains(body, text) {
			t.Errorf("ops page must contain %q", text)
		}
	}

	if probes != 0 {
		t.Errorf("rendering /ops ran the probe %d times, want 0", probes)
	}

	golden.Assert(t, "page_ops_health", scrubVolatileTime(body))
}

// TestPBXHealthCertificateTexts pins the certificate card's sentences,
// including the singular day and the unreadable file.
func TestPBXHealthCertificateTexts(t *testing.T) {
	one := 1
	unknown := 0

	tests := []struct {
		name string
		card pbxhealth.Card
		want string
	}{
		{
			name: "not configured",
			card: pbxhealth.Card{State: pbxhealth.StateUnavailable},
			want: "No certificate is configured.",
		},
		{
			name: "unreadable",
			card: pbxhealth.Card{
				State:  pbxhealth.StateUnavailable,
				Error:  pbxhealth.ProbeFailed,
				Reason: pbxhealth.ReasonUnreadable,
			},
			want: "The certificate file could not be read; check the path serve was given.",
		},
		{
			name: "ok with one day left",
			card: pbxhealth.Card{
				State:         pbxhealth.StateOK,
				NotAfter:      "2026-10-14T23:59:59Z",
				DaysRemaining: &one,
			},
			want: "Expires on 2026-10-14 (1 day left).",
		},
		{
			name: "ok",
			card: pbxhealth.Card{
				State:         pbxhealth.StateOK,
				NotAfter:      "2026-10-12T09:00:00+02:00",
				DaysRemaining: &unknown,
			},
			want: "Expires on 2026-10-12 (0 days left).",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := pbxCertificateText(test.card); got != test.want {
				t.Errorf("certificate text = %q, want %q", got, test.want)
			}
		})
	}
}

// TestPBXHealthFailureLinesNameTheReason: every reason code reads as its
// own sentence half, in one line that also says where the cause is written.
func TestPBXHealthFailureLinesNameTheReason(t *testing.T) {
	reasons := []string{
		pbxhealth.ReasonConnect,
		pbxhealth.ReasonTimeout,
		pbxhealth.ReasonAuth,
		pbxhealth.ReasonRefused,
		pbxhealth.ReasonExec,
		pbxhealth.ReasonUnreadable,
		pbxhealth.ReasonProtocol,
	}

	halves := map[string]string{}

	for _, reason := range reasons {
		line := pbxFailureText(pbxhealth.Card{
			State:  pbxhealth.StateUnavailable,
			Error:  pbxhealth.ProbeFailed,
			Reason: reason,
		})

		want := "Probe failed (" + reason + "): " + pbxReasonText(reason) +
			". The cause is in the serve logs (search for \"pbx health probe failed\")."
		if line != want {
			t.Errorf("reason %q reads %q, want %q", reason, line, want)
		}

		halves[pbxReasonText(reason)] = reason
	}

	if len(halves) != len(reasons) {
		t.Errorf("%d reasons share %d sentence halves; each needs its own", len(reasons), len(halves))
	}
}
