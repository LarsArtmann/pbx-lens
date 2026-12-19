package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/larsartmann/templ-components/navigation"
	"github.com/larsartmann/templ-components/utils/format"
)

// recordingsWav is the body of the seeded WAV: nine bytes, so a 0-3 range
// and an out-of-range request are both unambiguous.
const recordingsWav = "WAVEAUDIO"

// seedRecordingsTree writes a small recordings tree: one call WAV, one
// inbound fax under fax/, one transcript under transcripts/, a text file
// and a dot-prefixed name the listing must skip. It returns the root.
func seedRecordingsTree(t *testing.T) string {
	t.Helper()

	root := t.TempDir()
	files := map[string]string{
		"call-1_1000.wav":          recordingsWav,
		"fax/inbound.tif":          "TIFF",
		"transcripts/call-1.jsonl": `{"turn":"hello"}`,
		"notes.txt":                "operator notes",
		".hidden":                  "not listed",
	}

	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatalf("MkdirAll %s: %v", name, err)
		}

		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("WriteFile %s: %v", name, err)
		}
	}

	return root
}

func recordingsMux(t *testing.T, root string) *http.ServeMux {
	t.Helper()

	return newTestServerWith(t, Options{Recordings: RecordingOptions{RecordingsDir: root}})
}

// getRecordings issues one GET with the extra headers and returns status,
// headers and body.
func getRecordings(
	t *testing.T,
	mux *http.ServeMux,
	path string,
	headers map[string]string,
) (int, http.Header, string) {
	t.Helper()

	request := httptest.NewRequest(http.MethodGet, path, nil)
	for name, value := range headers {
		request.Header.Set(name, value)
	}

	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)

	response := recorder.Result()

	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read body of %s: %v", path, err)
	}

	return response.StatusCode, response.Header, string(body)
}

func TestRecordingsBrowserListsRootThenSubdirectory(t *testing.T) {
	mux := recordingsMux(t, seedRecordingsTree(t))

	status, _, body := getRecordings(t, mux, "/recordings", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /recordings status = %d, want 200; body:\n%s", status, body)
	}

	for _, want := range []string{
		`href="/recordings?d=fax"`,
		`href="/recordings?d=transcripts"`,
		"fax/",
		`href="/recordings/file/call-1_1000.wav"`,
		`href="/recordings/file/notes.txt"`,
		format.Bytes(int64(len(recordingsWav))),
		`<audio`,
		`aria-current="page"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("root listing lacks %q", want)
		}
	}

	for _, unwanted := range []string{".hidden", "WAVEAUDIO", "inbound.tif"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("root listing must not carry %q", unwanted)
		}
	}

	// The subdirectory lists its files and the way back up.
	status, _, body = getRecordings(t, mux, "/recordings?d=fax", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /recordings?d=fax status = %d, want 200", status)
	}

	if !strings.Contains(body, `href="/recordings/file/fax/inbound.tif"`) {
		t.Errorf("fax listing lacks the TIFF link:\n%s", body)
	}

	if strings.Contains(body, "call-1_1000.wav") {
		t.Errorf("fax listing must not list the root's WAV")
	}

	// A trailing slash is the canonical page's permanent redirect; an empty
	// ?d= is the root.
	status, _, _ = getRecordings(t, mux, "/recordings/", nil)
	if status != http.StatusMovedPermanently {
		t.Errorf("GET /recordings/ status = %d, want 301 to /recordings", status)
	}

	status, _, body = getRecordings(t, mux, "/recordings?d=", nil)
	if status != http.StatusOK || !strings.Contains(body, "call-1_1000.wav") {
		t.Errorf("GET /recordings?d= status = %d, want 200 with the root listing", status)
	}
}

func TestRecordingsBrowserRefusesPathsOutsideTheTree(t *testing.T) {
	root := seedRecordingsTree(t)

	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("OUTSIDE"), 0o600); err != nil {
		t.Fatalf("WriteFile outside: %v", err)
	}

	// A link INSIDE the tree that resolves outside it.
	if err := os.Symlink(outside, filepath.Join(root, "escape.wav")); err != nil {
		t.Fatalf("Symlink escape: %v", err)
	}

	// A link inside the tree that resolves inside it.
	if err := os.Symlink("call-1_1000.wav", filepath.Join(root, "alias.wav")); err != nil {
		t.Fatalf("Symlink alias: %v", err)
	}

	mux := recordingsMux(t, root)

	for _, query := range []string{
		"?d=..",
		"?d=../",
		"?d=../../etc",
		"?d=/etc",
		"?d=nope",
		"?d=notes.txt",
		"?d=.",
	} {
		status, _, _ := getRecordings(t, mux, "/recordings"+query, nil)
		if status != http.StatusNotFound {
			t.Errorf("GET /recordings%s status = %d, want 404", query, status)
		}
	}

	// The dot-prefixed directory form is covered by the loop above; a double
	// slash is not a plain name either.
	if status, _, _ := getRecordings(t, mux, "/recordings?d="+"fax//inbound.tif", nil); status != http.StatusNotFound {
		t.Errorf("GET /recordings?d=fax//inbound.tif status = %d, want 404", status)
	}

	for _, path := range []string{
		"/recordings/file/../notes.txt",
		"/recordings/file/..%2Fnotes.txt",
		"/recordings/file/nope.wav",
		"/recordings/file/fax",
		"/recordings/file/escape.wav",
	} {
		status, _, body := getRecordings(t, mux, path, nil)
		if status == http.StatusOK {
			t.Errorf("GET %s status = 200, want a refusal; body starts %q", path, firstRunes(body, 40))
		}

		if strings.Contains(body, "OUTSIDE") ||
			strings.Contains(body, "operator notes") && strings.Contains(path, "..") {
			t.Errorf("GET %s leaked file content", path)
		}
	}

	// A link that resolves inside the tree is served.
	status, _, body := getRecordings(t, mux, "/recordings/file/alias.wav", nil)
	if status != http.StatusOK || body != recordingsWav {
		t.Errorf("GET /recordings/file/alias.wav status = %d body %q, want 200 %q", status, body, recordingsWav)
	}
}

func TestRecordingsFileStreamsWithRanges(t *testing.T) {
	mux := recordingsMux(t, seedRecordingsTree(t))

	status, header, body := getRecordings(t, mux, "/recordings/file/call-1_1000.wav", nil)
	if status != http.StatusOK || body != recordingsWav {
		t.Fatalf("GET wav status = %d body %q", status, body)
	}

	if got := header.Get("Content-Type"); got != "audio/wav" {
		t.Errorf("Content-Type = %q, want audio/wav", got)
	}

	if got := header.Get("Cache-Control"); got != recordingsCacheControl {
		t.Errorf("Cache-Control = %q, want %q", got, recordingsCacheControl)
	}

	if got := header.Get("Accept-Ranges"); got != "bytes" {
		t.Errorf("Accept-Ranges = %q, want bytes", got)
	}

	status, header, body = getRecordings(
		t,
		mux,
		"/recordings/file/call-1_1000.wav",
		map[string]string{"Range": "bytes=0-3"},
	)
	if status != http.StatusPartialContent || body != "WAVE" {
		t.Errorf("range 0-3 status = %d body %q, want 206 WAVE", status, body)
	}

	if got := header.Get("Content-Range"); got != "bytes 0-3/9" {
		t.Errorf("Content-Range = %q, want bytes 0-3/9", got)
	}

	status, _, _ = getRecordings(
		t,
		mux,
		"/recordings/file/call-1_1000.wav",
		map[string]string{"Range": "bytes=900-999"},
	)
	if status != http.StatusRequestedRangeNotSatisfiable {
		t.Errorf("out-of-range status = %d, want 416", status)
	}

	cases := map[string]string{
		"/recordings/file/fax/inbound.tif":          "image/tiff",
		"/recordings/file/transcripts/call-1.jsonl": "text/plain; charset=utf-8",
	}

	for path, wantType := range cases {
		status, header, _ := getRecordings(t, mux, path, nil)
		if status != http.StatusOK {
			t.Errorf("GET %s status = %d, want 200", path, status)

			continue
		}

		if got := header.Get("Content-Type"); got != wantType {
			t.Errorf("GET %s Content-Type = %q, want %q", path, got, wantType)
		}
	}
}

func TestRecordingsBrowserUnwiredAnswers503(t *testing.T) {
	mux := newTestServerWith(t, Options{})

	for _, path := range []string{"/recordings", "/recordings/file/call-1.wav"} {
		status, _, body := getRecordings(t, mux, path, nil)
		if status != http.StatusServiceUnavailable || !strings.Contains(body, "-recordings-dir") {
			t.Errorf("GET %s status = %d body %q, want 503 naming -recordings-dir", path, status, body)
		}
	}
}

func TestRecordingsCrumbs(t *testing.T) {
	got := recordingsCrumbs("")
	if len(got) != 1 || !got[0].Active || got[0].Href != "/recordings" {
		t.Fatalf("root crumbs = %+v, want one active root crumb", got)
	}

	got = recordingsCrumbs("fax/2026")
	want := []navigation.BreadcrumbItem{
		{Text: "Recordings", Href: "/recordings"},
		{Text: "fax", Href: "/recordings?d=fax"},
		{Text: "2026", Href: "/recordings?d=fax%2F2026", Active: true},
	}

	if len(got) != len(want) {
		t.Fatalf("crumbs = %+v, want %+v", got, want)
	}

	for index := range want {
		if got[index] != want[index] {
			t.Errorf("crumb %d = %+v, want %+v", index, got[index], want[index])
		}
	}
}

func TestRecordingsFileHrefEscapesEverySegment(t *testing.T) {
	cases := map[string]string{
		"a.wav":            "/recordings/file/a.wav",
		"fax/a b.tif":      "/recordings/file/fax/a%20b.tif",
		"x/a+b#c.wav":      "/recordings/file/x/a+b%23c.wav",
		"deep/one/two.wav": "/recordings/file/deep/one/two.wav",
	}

	for rel, want := range cases {
		if got := recordingsFileHref(rel); got != want {
			t.Errorf("recordingsFileHref(%q) = %q, want %q", rel, got, want)
		}
	}
}

func TestRecordingsRelJoinsWithoutDoublingSlashes(t *testing.T) {
	cases := map[[2]string]string{
		{"", "a"}:         "a",
		{"fax", "a"}:      "fax/a",
		{"fax/", "a"}:     "fax/a",
		{"fax/2026", "a"}: "fax/2026/a",
	}

	for input, want := range cases {
		if got := recordingsRel(input[0], input[1]); got != want {
			t.Errorf("recordingsRel(%q, %q) = %q, want %q", input[0], input[1], got, want)
		}
	}
}

// firstRunes is the first n runes of body, for failure messages.
func firstRunes(body string, n int) string {
	runes := []rune(body)
	if len(runes) > n {
		runes = runes[:n]
	}

	return string(runes)
}
