package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/larsartmann/templ-components/utils/golden"
)

// simulateDialplanDir is the simulate verb's pinned dialplan fixture (the
// stack's demo lanes), resolved from this package's directory.
func simulateDialplanDir() string {
	return filepath.Join("..", "..", "cmd", "pbx-lens", "testdata", "dialplan")
}

// simulateGet runs one /simulate answer and returns status and body.
func simulateGet(t *testing.T, mux http.Handler, query url.Values) (int, string) {
	t.Helper()

	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/simulate?"+query.Encode(), nil))

	return recorder.Code, recorder.Body.String()
}

// TestSimulatePageIsOffWithoutADialplanDirectory: an unwired boot answers
// 503 with the way out, on the page and in the endpoints listing alike.
func TestSimulatePageIsOffWithoutADialplanDirectory(t *testing.T) {
	mux := newTestServerWith(t, Options{})

	status, body := simulateGet(t, mux, url.Values{})

	if status != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", status)
	}

	if body != simulateOff+"\n" {
		t.Errorf("body = %q, want the way out", body)
	}
}

// TestSimulatePageShowsTheFormFirst: before any run the page holds the
// form with the dialplan's contexts and no result.
func TestSimulatePageShowsTheFormFirst(t *testing.T) {
	mux := newTestServerWith(t, Options{DialplanDir: simulateDialplanDir()})

	status, body := simulateGet(t, mux, url.Values{})
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}

	for _, text := range []string{
		`action="/simulate"`,
		`name="dest"`,
		`name="context"`,
		`name="when"`,
		`name="vars"`,
		`name="ivr"`,
		`name="json"`,
		`value="on"`,
		"Automatic, as a real call enters",
		`value="default"`,
		`value="public"`,
		"Simulate",
	} {
		if !strings.Contains(body, text) {
			t.Errorf("the form must contain %q", text)
		}
	}

	if strings.Contains(body, "Result") {
		t.Errorf("the first page must not show a result:\n%s", body)
	}

	golden.Assert(t, "page_simulate", scrubVolatileTime(body))
}

// TestSimulatePageReportsTheLanes: the page prints the simulate verb's own
// report for the stack's routing lanes, and echoes the form.
func TestSimulatePageReportsTheLanes(t *testing.T) {
	mux := newTestServerWith(t, Options{DialplanDir: simulateDialplanDir()})

	lanes := []struct {
		name  string
		query url.Values
		want  []string
	}{
		{
			name:  "ring group in hours",
			query: url.Values{"dest": {"2000"}, "when": {"2026-11-10T09:30"}},
			want:  []string{"call to 2000 at 2026-11-10T09:30", "=&gt; ring 1000", "=&gt; ring 1001"},
		},
		{
			name:  "after hours transfers to the echo test",
			query: url.Values{"dest": {"2000"}, "when": {"2026-11-10T21:30"}},
			want:  []string{"- transfer 9196 XML default", "=&gt; echo test"},
		},
		{
			name:  "a refused international call",
			query: url.Values{"dest": {"4915112345678"}, "vars": {"toll_allow=domestic,local"}},
			want:  []string{"=&gt; hangup (call_rejected)"},
		},
		{
			name:  "an IVR digit",
			query: url.Values{"dest": {"4000"}, "ivr": {"2"}},
			want:  []string{"=&gt; IVR menu main (input: 2)"},
		},
	}

	for _, lane := range lanes {
		t.Run(lane.name, func(t *testing.T) {
			status, body := simulateGet(t, mux, lane.query)
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200", status)
			}

			for _, text := range lane.want {
				if !strings.Contains(body, text) {
					t.Errorf("the result must contain %q", text)
				}
			}

			if strings.Contains(body, "The call was not simulated") {
				t.Errorf("a valid lane must not show a problem:\n%s", body)
			}
		})
	}
}

// TestSimulatePageEchoesTheFormAndRendersJSON: what the operator typed
// comes back in the fields, and the JSON choice shows the machine result.
func TestSimulatePageEchoesTheFormAndRendersJSON(t *testing.T) {
	mux := newTestServerWith(t, Options{DialplanDir: simulateDialplanDir()})

	query := url.Values{
		"dest": {"9196"},
		"when": {"2026-11-10T09:30"},
		"vars": {"toll_allow=domestic,local\n"},
		"json": {"on"},
	}

	status, body := simulateGet(t, mux, query)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}

	golden.Assert(t, "page_simulate_json", scrubVolatileTime(body))

	for _, text := range []string{
		`value="9196"`,
		`value="2026-11-10T09:30"`,
		"toll_allow=domestic,local",
		`checked`,
		`&#34;outcome&#34;: {`,
		`&#34;type&#34;: &#34;echo&#34;`,
		`&#34;destination&#34;: &#34;9196&#34;`,
	} {
		if !strings.Contains(body, text) {
			t.Errorf("the page must contain %q", text)
		}
	}

	if strings.Contains(body, "=&gt; echo test") {
		t.Errorf("the JSON choice must not also print the text report:\n%s", body)
	}

	golden.Assert(t, "page_simulate_result", scrubVolatileTime(simulateEchoPage(t, mux)))
}

// simulateEchoPage fetches the text-report answer the golden pins.
func simulateEchoPage(t *testing.T, mux http.Handler) string {
	t.Helper()

	status, body := simulateGet(t, mux, url.Values{"dest": {"9196"}, "when": {"2026-11-10T09:30"}})
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}

	return body
}

// TestSimulatePageExplainsInputMistakes: every operator-input refusal is a
// sentence under the form, with the typed values kept, never a stack page.
func TestSimulatePageExplainsInputMistakes(t *testing.T) {
	mux := newTestServerWith(t, Options{DialplanDir: simulateDialplanDir()})

	mistakes := []struct {
		name  string
		query url.Values
		want  string
	}{
		{
			name:  "no destination",
			query: url.Values{"when": {"2026-11-10T09:30"}},
			want:  "Type the number to dial first.",
		},
		{
			name:  "not a number",
			query: url.Values{"dest": {"abc"}},
			want:  "The destination is not a dialable number: use digits, +, * or #.",
		},
		{
			name:  "impossible time",
			query: url.Values{"dest": {"1000"}, "when": {"2026-13-99T99:99"}},
			want:  "The time has the wrong shape: write it as YYYY-MM-DD HH:MM",
		},
		{
			name:  "unknown context",
			query: url.Values{"dest": {"1000"}, "context": {"nope"}},
			want:  "The dialplan does not hold this context; pick one of its contexts or leave the field empty.",
		},
		{
			name:  "a variable without an equals sign",
			query: url.Values{"dest": {"1000"}, "vars": {"toll_allow=local\nbroken"}},
			want:  "Each channel variable is one NAME=VALUE line; this one has no equals sign: broken",
		},
	}

	for _, mistake := range mistakes {
		t.Run(mistake.name, func(t *testing.T) {
			status, body := simulateGet(t, mux, mistake.query)
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200", status)
			}

			if !strings.Contains(body, mistake.want) {
				t.Errorf("the page must explain %q", mistake.want)
			}

			if strings.Contains(body, "Result") {
				t.Errorf("a refused run must not show a result:\n%s", body)
			}

			if !strings.Contains(body, "The call was not simulated") {
				t.Errorf("the problem must be titled:\n%s", body)
			}
		})
	}
}
