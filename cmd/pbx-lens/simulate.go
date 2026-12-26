package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	errorfamily "github.com/larsartmann/go-error-family"
	"github.com/larsartmann/pbx-lens/internal/dialplan"
)

// simulate dry-runs one call through a generated dialplan directory.
// An unknown or unsupported entry context is an operator input error and
// fails with lens.dialplan.bad_context and a non-zero exit.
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

	request, err := plan.Request(dialplan.SimulateInput{
		Destination:        *dest,
		Context:            *context,
		When:               *when,
		Variables:          variables,
		IVRInput:           *ivrInput,
		NoDefaultVariables: *noDefaultVars,
	})
	if err != nil {
		return err
	}

	result, err := plan.Simulate(request)
	if err != nil {
		return err
	}

	if *asJSON {
		return writeSimulationJSON(out, result)
	}

	_, err = fmt.Fprint(out, dialplan.Report(result))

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
