package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/larsartmann/pbx-lens/internal/query"
)

// TestListFilterRejectionShipsSafeText pins the bad-filter contract of the
// list page and its polled staleness region: every parseFilters rejection
// answers 400 through the family writer, so the body carries only the
// crafted line. The raw error text (family, code, and the caller's own
// value) never reaches the client; the server log gets it instead.
func TestListFilterRejectionShipsSafeText(t *testing.T) {
	var logged [][]any

	mux := newTestServerWith(t, Options{Log: func(msg string, args ...any) {
		logged = append(logged, append([]any{msg}, args...))
	}})

	routes := []string{"/", "/frag/staleness"}
	filters := []string{
		"direction=sideways",
		"ai=maybe",
		"from=not-a-date",
		"number=" + strings.Repeat("1", query.MaxNumberFilterLen+1),
	}

	for _, route := range routes {
		for _, filter := range filters {
			path := route + "?" + filter

			_, err := parseFilters(httptest.NewRequest(http.MethodGet, path, nil))
			if err == nil {
				t.Fatalf("GET %s: parseFilters accepted the filter, so the case pins nothing", path)
			}

			raw := err.Error()
			logged = nil

			status, body := getBody(t, mux, path)
			if status != http.StatusBadRequest {
				t.Errorf("GET %s status = %d, want 400 (body: %s)", path, status, body)
			}

			if strings.Contains(body, raw) {
				t.Errorf("GET %s body leaks the raw error: %q", path, body)
			}

			if !strings.Contains(body, "invalid call-list filter") {
				t.Errorf("GET %s body lost the crafted message: %q", path, body)
			}

			if len(logged) != 1 || logged[0][0] != raw {
				t.Errorf("GET %s logged %v, want one record carrying the raw error", path, logged)
			}
		}
	}
}
