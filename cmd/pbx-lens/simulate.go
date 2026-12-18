package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	errorfamily "github.com/larsartmann/go-error-family"
	"github.com/larsartmann/pbx-lens/internal/dialplan"
)

// defaultTollAllow presets the channel variable the generated dialplan's
// toll-allowance conditions read, matching what a real call carries.
const defaultTollAllow = "domestic,local,international"

// simulate dry-runs one call through a generated dialplan directory.
// An unknown or unsupported entry context is an operator input error and
// fails with lens.cli.bad_context and a non-zero exit.
func simulate(args []string) {
	if err := runSimulate(args, os.Stdout); err != nil {
		fatal(err)
	}
}

func runSimulate(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("simulate", flag.ExitOnError)
	dest := fs.String("dest", "", "dialled number (required)")
	context := fs.String("context", "", "entry context (default: public for inbound DIDs, default otherwise)")
	when := fs.String("when", "", `evaluation time "YYYY-MM-DDTHH:MM" (default: now)`)
	variables := map[string]string{}

	fs.Func("var", "channel variable NAME=VALUE (repeatable)", func(spec string) error {
		name, value, _ := strings.Cut(spec, "=")
		variables[name] = value

		return nil
	})
	ivrInput := fs.String("ivr-input", "", "digits to feed the first IVR menu")
	asJSON := fs.Bool("json", false, "print the machine-readable result instead of text")
	noDefaultVars := fs.Bool("no-default-vars", false, "do not preset the directory default toll_allow")
	_ = fs.Parse(args)

	if *dest == "" {
		return errorfamily.NewRejection("lens.cli.missing_dest", "simulate needs -dest <number>")
	}

	if fs.NArg() != 1 {
		return errorfamily.NewRejection("lens.cli.bad_args", "simulate needs exactly one dialplan directory")
	}

	plan, err := dialplan.Load(fs.Arg(0))
	if err != nil {
		return err
	}

	if !*noDefaultVars {
		if _, has := variables["toll_allow"]; !has {
			variables["toll_allow"] = defaultTollAllow
		}
	}

	at := time.Now().UTC()
	if *when != "" {
		at, err = dialplan.ParseWhen(*when)
		if err != nil {
			return err
		}
	}

	entryContext := *context
	if entryContext == "" {
		entryContext = plan.EntryContext(*dest)
	}

	// An unknown context is an input mistake the operator must fix, so it has
	// to fail loudly instead of rendering a refused run.
	if !slices.Contains(plan.Contexts(), entryContext) {
		return errorfamily.NewRejection("lens.cli.bad_context", "unknown context "+entryContext).
			WithContext("context", entryContext).
			WithContext("contexts", strings.Join(plan.Contexts(), ", "))
	}

	result, err := plan.Simulate(dialplan.Request{
		Destination: *dest,
		Context:     entryContext,
		Variables:   variables,
		At:          at,
		IVRInput:    *ivrInput,
	})
	if err != nil {
		return err
	}

	if *asJSON {
		return writeSimulationJSON(out, result)
	}

	var text strings.Builder
	writeSimulationText(&text, result)

	_, err = fmt.Fprint(out, text.String())

	return err
}

// writeSimulationJSON renders the result as indented JSON with exactly one
// trailing newline.
func writeSimulationJSON(out io.Writer, result *dialplan.Result) error {
	var buffer strings.Builder
	if err := result.WriteJSON(&buffer); err != nil {
		return err
	}

	rendered := strings.TrimRight(buffer.String(), "\n") + "\n"

	_, err := fmt.Fprint(out, rendered)

	return err
}

// writeSimulationText renders the human-readable report the checks grep.
func writeSimulationText(builder *strings.Builder, result *dialplan.Result) {
	fmt.Fprintf(builder, "call to %s at %s\n", result.Destination, result.Time)

	for _, name := range result.MatchedExtensions {
		fmt.Fprintf(builder, "  extension %s\n", name)
	}

	for _, entry := range result.Trace {
		writeTraceEntry(builder, entry)
	}

	writeOutcome(builder, result.Outcome)
}

// writeTraceEntry renders one in-order step the engine took on the leg.
func writeTraceEntry(builder *strings.Builder, entry dialplan.TraceEntry) {
	switch step := entry.(type) {
	case dialplan.TraceTransfer:
		line := "  - transfer " + step.Data
		if step.Note != "" {
			line += "  (" + step.Note + ")"
		}

		fmt.Fprintf(builder, "%s\n", line)
	case dialplan.TraceCurl:
		fmt.Fprintf(builder, "  - curl %s\n", step.Target)
	case dialplan.TracePark:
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
func writeOutcome(builder *strings.Builder, outcome dialplan.Outcome) {
	switch ending := outcome.(type) {
	case dialplan.OutcomeBridge:
		for _, target := range ending.Targets {
			writeTarget(builder, target)
		}
	case dialplan.OutcomeVoicemail:
		fmt.Fprintf(builder, "  => voicemail (%s, box %s)\n", ending.Mode, valueOr(ending.Box, "no box"))
	case dialplan.OutcomeIVR:
		fmt.Fprintf(builder, "  => IVR menu %s (input: %s)\n", ending.Menu, valueOr(ending.Input, "none"))
	case dialplan.OutcomeEcho:
		fmt.Fprint(builder, "  => echo test\n")
	case dialplan.OutcomeHangup:
		fmt.Fprintf(builder, "  => hangup (%s)\n", ending.Cause)
	case dialplan.OutcomeConference:
		fmt.Fprintf(builder, "  => conference %s\n", ending.Room)
	case dialplan.OutcomeParked:
		fmt.Fprint(builder, "  => parked\n")
	case dialplan.OutcomeFax:
		fmt.Fprintf(builder, "  => fax %s\n", ending.File)
	case dialplan.OutcomeUnallocated:
		fmt.Fprintf(builder, "  => unallocated (%s)\n", ending.Detail)
	case dialplan.OutcomeError:
		fmt.Fprintf(builder, "  => error (%s)\n", ending.Detail)
	}
}

// writeTarget renders one leg a bridge rings.
func writeTarget(builder *strings.Builder, target dialplan.Target) {
	switch leg := target.(type) {
	case dialplan.TargetExtension:
		fmt.Fprintf(builder, "  => ring %s\n", leg.Number)
	case dialplan.TargetPSTN:
		fmt.Fprintf(builder, "  => PSTN %s via %s\n", leg.Number, leg.Gateway)
	case dialplan.TargetRaw:
		fmt.Fprintf(builder, "  => %s\n", leg.DialString)
	}
}
