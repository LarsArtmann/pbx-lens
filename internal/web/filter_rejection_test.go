package web

import (
	"encoding/json/v2"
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

// TestExportFilterRejectionShipsSafeJSON pins the bad-filter contract of the
// two export routes: every parseFilters rejection answers 400 through the
// family writer's JSON shape, on the CSV route as well. A CSV export serves
// JSON here on purpose, and it differs from a mid-stream failure (which ends
// the artifact with a marker row): the filter is parsed before any format
// header or row is written, so there is no CSV document to extend, and a
// rejected export must not be offered as a download. Both are /api routes,
// fetched by scripts that need one machine-readable answer whatever format
// they asked for. As on the list page, the body carries only crafted text
// (the shared filter line plus the server-chosen family and code); the raw
// error, with the caller's own value, goes to the server log instead.
func TestExportFilterRejectionShipsSafeJSON(t *testing.T) {
	var logged [][]any

	mux := newTestServerWith(t, Options{Log: func(msg string, args ...any) {
		logged = append(logged, append([]any{msg}, args...))
	}})

	routes := []struct {
		format string
		path   string
	}{
		{format: "jsonl", path: "/api/export.jsonl"},
		{format: "csv", path: "/api/export.csv"},
	}
	filters := []struct {
		param string
		code  string
	}{
		{param: "direction=sideways", code: "lens.web.bad_direction"},
		{param: "ai=maybe", code: "lens.web.bad_ai"},
		{param: "from=not-a-date", code: "lens.web.bad_date"},
		{param: "number=" + strings.Repeat("1", query.MaxNumberFilterLen+1), code: "lens.web.bad_number"},
	}

	for _, route := range routes {
		for _, filter := range filters {
			path := route.path + "?" + filter.param

			_, err := parseFilters(httptest.NewRequest(http.MethodGet, path, nil))
			if err == nil {
				t.Fatalf("GET %s: parseFilters accepted the filter, so the case pins nothing", path)
			}

			logged = nil

			assertExportFilterRejection(t, mux, path, route.format, filter.code, err.Error())
			assertOneLogRecord(t, path, &logged, err.Error())
		}
	}
}

// assertExportFilterRejection fetches one rejected export and pins the
// response: 400, the JSON error shape with only crafted text, no download
// offered.
func assertExportFilterRejection(t *testing.T, mux *http.ServeMux, path, format, code, raw string) {
	t.Helper()

	status, body, header := getWithHeaders(t, mux, path)
	if status != http.StatusBadRequest {
		t.Errorf("GET %s status = %d, want 400 (body: %s)", path, status, body)
	}

	if strings.Contains(body, raw) {
		t.Errorf("GET %s body leaks the raw error: %q", path, body)
	}

	var rejection struct {
		Error  string `json:"error"`
		Family string `json:"family"`
		Code   string `json:"code"`
	}

	if unmarshalErr := json.Unmarshal([]byte(body), &rejection); unmarshalErr != nil {
		t.Errorf("GET %s body is not the JSON error shape: %v (body: %q)", path, unmarshalErr, body)

		return
	}

	if rejection.Error != badFilterMsg {
		t.Errorf("GET %s error = %q, want exactly the crafted message", path, rejection.Error)
	}

	if rejection.Family != "rejection" || rejection.Code != code {
		t.Errorf("GET %s family/code = %q/%q, want rejection/%s", path, rejection.Family, rejection.Code, code)
	}

	if contentType := header.Get("Content-Type"); !strings.HasPrefix(contentType, "application/json") {
		t.Errorf("GET %s Content-Type = %q, want application/json: a rejected %s export is an error, not an artifact",
			path, contentType, format)
	}

	if disposition := header.Get("Content-Disposition"); disposition != "" {
		t.Errorf("GET %s offers a rejected export as a download: %q", path, disposition)
	}
}

// assertOneLogRecord pins that the raw error reached the server log exactly
// once: the caller's own value is diagnostics, never a response body.
func assertOneLogRecord(t *testing.T, path string, logged *[][]any, raw string) {
	t.Helper()

	if len(*logged) != 1 || (*logged)[0][0] != raw {
		t.Errorf("GET %s logged %v, want one record carrying the raw error", path, *logged)
	}
}
