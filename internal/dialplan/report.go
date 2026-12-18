package dialplan

import (
	"fmt"
	"strings"
)

// Report renders one simulation result as the operator's text report: the
// call line, every extension that matched, the trace in order and the
// ending. The simulate verb prints it verbatim and the /simulate page
// shows the same text, so both surfaces always tell the same story.
func Report(result *Result) string {
	var builder strings.Builder

	fmt.Fprintf(&builder, "call to %s at %s\n", result.Destination, result.Time)

	for _, name := range result.MatchedExtensions {
		fmt.Fprintf(&builder, "  extension %s\n", name)
	}

	for _, entry := range result.Trace {
		writeTraceEntry(&builder, entry)
	}

	writeOutcome(&builder, result.Outcome)

	return builder.String()
}

// writeTraceEntry renders one in-order step the engine took on the leg.
func writeTraceEntry(builder *strings.Builder, entry TraceEntry) {
	switch step := entry.(type) {
	case TraceTransfer:
		line := "  - transfer " + step.Data
		if step.Note != "" {
			line += "  (" + step.Note + ")"
		}

		fmt.Fprintf(builder, "%s\n", line)
	case TraceCurl:
		fmt.Fprintf(builder, "  - curl %s\n", step.Target)
	case TracePark:
		fmt.Fprint(builder, "  - park\n")
	}
}

// valueOr keeps nil pointer fields out of the renderers so each case stays
// under the complexity budget without changing what gets printed.
func valueOr(value *string, fallback string) string {
	if value != nil {
		return *value
	}

	return fallback
}

// writeOutcome renders the ending the simulated call reached.
func writeOutcome(builder *strings.Builder, outcome Outcome) {
	switch ending := outcome.(type) {
	case OutcomeBridge:
		for _, target := range ending.Targets {
			writeTarget(builder, target)
		}
	case OutcomeVoicemail:
		fmt.Fprintf(builder, "  => voicemail (%s, box %s)\n", ending.Mode, valueOr(ending.Box, "no box"))
	case OutcomeIVR:
		fmt.Fprintf(builder, "  => IVR menu %s (input: %s)\n", ending.Menu, valueOr(ending.Input, "none"))
	case OutcomeEcho:
		fmt.Fprint(builder, "  => echo test\n")
	case OutcomeHangup:
		fmt.Fprintf(builder, "  => hangup (%s)\n", ending.Cause)
	case OutcomeConference:
		fmt.Fprintf(builder, "  => conference %s\n", ending.Room)
	case OutcomeParked:
		fmt.Fprint(builder, "  => parked\n")
	case OutcomeFax:
		fmt.Fprintf(builder, "  => fax %s\n", ending.File)
	case OutcomeUnallocated:
		fmt.Fprintf(builder, "  => unallocated (%s)\n", ending.Detail)
	case OutcomeError:
		fmt.Fprintf(builder, "  => error (%s)\n", ending.Detail)
	}
}

// writeTarget renders one leg a bridge rings.
func writeTarget(builder *strings.Builder, target Target) {
	switch leg := target.(type) {
	case TargetExtension:
		fmt.Fprintf(builder, "  => ring %s\n", leg.Number)
	case TargetPSTN:
		fmt.Fprintf(builder, "  => PSTN %s via %s\n", leg.Number, leg.Gateway)
	case TargetRaw:
		fmt.Fprintf(builder, "  => %s\n", leg.DialString)
	}
}
