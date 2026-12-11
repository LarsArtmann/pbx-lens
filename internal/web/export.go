package web

import (
	"context"
	"encoding/csv"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	errorfamily "github.com/larsartmann/go-error-family"
	"github.com/larsartmann/pbx-lens/internal/calls"
	"github.com/larsartmann/pbx-lens/internal/query"
)

// exportHeader is the CSV header in emission order. The column names reuse
// the JSONL field names; the JSONL rows are the full view and additionally
// carry transcript, mos, and content_hash, which CSV omits to stay flat.
func exportHeader() []string {
	return []string{
		"kind", "native_id", "started_at", "from_number", "to_number",
		"direction", "duration_secs", "is_ai", "hangup_cause", "recording_ref",
		"cost_micros", "cost_currency", "insight_summary", "transcript_excerpt",
	}
}

// beginExportResponse is the shared preamble of both export formats: the
// request gate, the X-Pii-Mode response header, and the format's own
// Content-Type/Disposition pair. A false return already wrote the error
// response.
func (s *server) beginExportResponse(
	w http.ResponseWriter,
	r *http.Request,
	contentType string,
	disposition string,
) (query.ListCallsQuery, PIIMode, bool) {
	filters, pii, ok := s.beginExport(w, r)
	if !ok {
		return filters, pii, false
	}

	w.Header().Set("X-Pii-Mode", piiHeaderValue(pii))
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", disposition)

	return filters, pii, true
}

// exportJSONL streams the filtered call index as newline-delimited JSON
// (D5). One JSON object per line, newest first, so any consumer can tail or
// pipe it.
func (s *server) exportJSONL(w http.ResponseWriter, r *http.Request) {
	filters, pii, ok := s.beginExportResponse(
		w,
		r,
		"application/x-ndjson; charset=utf-8",
		`attachment; filename="pbx-lens-calls.jsonl"`,
	)
	if !ok {
		return
	}

	markFirstPage := newFirstPageMetric(r.Context())

	var rowsWritten bool

	err := s.streamExport(r.Context(), filters, func(view calls.CallView) error {
		rowsWritten = true

		markFirstPage.mark()
		applyPII(pii, &view)

		line, err := json.Marshal(view)
		if err != nil {
			return err
		}

		_, err = w.Write(append(line, '\n'))

		return err
	})

	markFirstPage.mark()

	if !rowsWritten {
		w.WriteHeader(http.StatusOK) // zero-row stream: nothing else commits the timing header
	}

	if err != nil {
		// The body may already be streaming, so the only honest moves are a
		// terminal marker line in the file (machine-readable) and the log.
		marker, merr := json.Marshal(exportErrorMarker(err))
		if merr == nil {
			marker = append(marker, '\n')
			_, _ = w.Write(marker) //nolint:gosec // JSON-encoded ndjson attachment; never rendered as HTML
		}

		errorfamily.LogErrorContext(r.Context(), err, s.slogger())
	}
}

// exportCSV streams the filtered call index as CSV (D5).
func (s *server) exportCSV(w http.ResponseWriter, r *http.Request) {
	filters, pii, ok := s.beginExportResponse(
		w,
		r,
		"text/csv; charset=utf-8",
		`attachment; filename="pbx-lens-calls.csv"`,
	)
	if !ok {
		return
	}

	markFirstPage := newFirstPageMetric(r.Context())

	writer := csv.NewWriter(w)

	if err := writer.Write(exportHeader()); err != nil {
		return
	}

	var rowsWritten bool

	err := s.streamExport(r.Context(), filters, func(view calls.CallView) error {
		rowsWritten = true

		markFirstPage.mark()
		applyPII(pii, &view)

		return writer.Write(exportRecord(view))
	})

	markFirstPage.mark()

	if !rowsWritten {
		w.WriteHeader(http.StatusOK) // zero-row stream: nothing else commits the timing header
	}

	if err != nil {
		// The body may already be streaming, so the only honest moves are a
		// terminal marker row in the file (visible in any spreadsheet) and
		// the log.
		_ = writer.Write(exportErrorRow(err))

		errorfamily.LogErrorContext(r.Context(), err, s.slogger())
	}

	writer.Flush()
}

// exportIncompleteCode is the marker code the export endpoints emit when a
// stream cannot make progress; exportErrorRow/exportErrorMarker render it
// into the artifact so a truncated download announces itself (plan T10).
const exportIncompleteCode = "EXPORT_INCOMPLETE"

// exportErrorRow renders a stream failure as one terminal CSV row.
func exportErrorRow(err error) []string {
	return []string{"# " + exportIncompleteCode, errorfamily.Code(err), err.Error()}
}

// exportErrorMarker renders a stream failure as one terminal JSONL object.
// Family context (errorfamily.WithContext keys, e.g. call_id) rides along
// so a truncated download says WHERE it stopped, not just that it did.
func exportErrorMarker(err error) exportError {
	marker := exportError{ExportIncomplete: exportIncompleteCode, Code: errorfamily.Code(err), Message: err.Error()}

	if contextual, ok := errors.AsType[errorfamily.Contextual](err); ok {
		marker.Context = contextual.ErrorContext()
	}

	return marker
}

type exportError struct {
	ExportIncomplete string            `json:"export_incomplete"`
	Code             string            `json:"code"`
	Message          string            `json:"message"`
	Context          map[string]string `json:"context,omitempty"`
}

// streamExport walks an export's rows through the query layer with THIS
// server's page size (Options.ExportBatchSize). Both formats reach the
// stream here, so they always page alike.
func (s *server) streamExport(
	ctx context.Context,
	filters query.ListCallsQuery,
	fn func(calls.CallView) error,
) error {
	return query.StreamExportCalls(ctx, s.sys, filters, fn, query.WithBatchSize(s.exportBatchSize))
}

// beginExport parses the shared filters and the pii mode; it writes the
// error response itself and reports whether the caller may proceed.
func (s *server) beginExport(w http.ResponseWriter, r *http.Request) (query.ListCallsQuery, PIIMode, bool) {
	filters, err := parseFilters(r)
	if err != nil {
		s.writeIndexError(w, r, err, http.StatusBadRequest, badFilterMsg, true)

		return query.ListCallsQuery{}, PIIModePlain, false
	}

	pii := PIIMode(r.URL.Query().Get("pii"))
	switch pii {
	case PIIModePlain, PIIModeHash:
	default:
		http.Error(
			w,
			fmt.Sprintf(
				"unknown pii mode %q: the only supported mode is pii=%s",
				string(pii),
				PIIModeHash,
			),
			http.StatusBadRequest,
		)

		return query.ListCallsQuery{}, PIIModePlain, false
	}

	return filters, pii, true
}

// PIIMode selects how participant numbers leave the server in an export.
type PIIMode string

const (
	// PIIModePlain is the unset default: numbers export exactly as stored
	// (the index stores raw numbers by design — see DOMAIN_LANGUAGE.md).
	// The response header renders it explicitly as "plain" so a dump can
	// never masquerade as hashed.
	PIIModePlain PIIMode = ""
	// PIIModeHash is the participant-hash-only export mode (T23): numbers
	// render as sha256:<16 hex chars> (or [redacted] when unparseable).
	// Transcripts, excerpts, and insight summaries stay RAW in this mode —
	// see the export field-coverage matrix in FEATURES.md; pii=hash bounds
	// participant identity, not free text.
	PIIModeHash PIIMode = "hash"
)

// piiHeaderValue renders the X-PII-Mode response value: the empty default
// mode is spelled out, so every export announces exactly what left.
func piiHeaderValue(pii PIIMode) string {
	if pii == PIIModePlain {
		return "plain"
	}

	return string(pii)
}

// piiRedacted is the honest marker for a party that was never a parseable
// number: real CDRs carry unknown or garbled parties, and free text must not
// pass through a PII-limited export pretending to be a number.
const piiRedacted = "[redacted]"

func piiParticipant(number string) string {
	if calls.E164(number).Valid() {
		return "sha256:" + string(calls.E164(number).Hash())
	}

	return piiRedacted
}

// applyPII rewrites one view in place for the chosen export mode. Hash mode
// covers participant numbers only; free text (transcript, excerpt,
// insight summary) is disclosed raw by the export matrix — the operator
// picks pii=hash knowing exactly what it covers.
func applyPII(pii PIIMode, view *calls.CallView) {
	if pii != PIIModeHash {
		return
	}

	view.FromNumber = piiParticipant(view.FromNumber)
	view.ToNumber = piiParticipant(view.ToNumber)
}

// exportRecord flattens one view into the CSV column order.
func exportRecord(view calls.CallView) []string {
	return []string{
		string(view.Kind),
		string(view.NativeID),
		view.StartedAt.UTC().Format(time.RFC3339),
		view.FromNumber,
		view.ToNumber,
		string(view.Direction),
		strconv.Itoa(view.DurationSecs),
		strconv.FormatBool(view.IsAI),
		view.HangupCause,
		view.RecordingRef,
		strconv.FormatInt(view.CostMicros, 10),
		view.CostCurrency,
		view.InsightSummary,
		view.TranscriptExcerpt,
	}
}
