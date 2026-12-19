package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	errorfamily "github.com/larsartmann/go-error-family"
)

// simulateMessageCase is one real simulate failure and the console text
// it must produce.
type simulateMessageCase struct {
	name string
	args []string
	code string
	exit int
	what string
	// names are further strings the text must carry: the held contexts
	// behind a refused one.
	names []string
}

// TestSimulateErrorsTellTheOperatorWhatToDo renders the REAL errors the
// simulate verb raises through the same renderer fatalCode uses. The
// library's fallback ("Check your input and try again") is wrong advice for
// a wrong dialplan; every code must carry its own What/Why/Fix template,
// end in the -h escape line, and leave no placeholder unfilled. The exit
// codes follow sysexits: operator input and an unloadable directory exit
// 1; a construct the simulator does not model is dialplan corruption and
// exits 65.
func TestSimulateErrorsTellTheOperatorWhatToDo(t *testing.T) {
	registerCLITemplates()

	cases := simulateMessageCases(unmodelledDialplanDir(t))

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			err := simulateError(t, test.args)

			text, exit := renderSimulateError(t, err)

			assertSimulateMessage(t, test, err, text, exit)
		})
	}
}

// simulateMessageCases lists every code the simulate verb can raise, each
// with the arguments that raise it for real (the directory is the package's
// testdata/dialplan except for the unmodelled one, built by the caller).
func simulateMessageCases(unmodelledDir string) []simulateMessageCase {
	return []simulateMessageCase{
		{
			name: "missing -dest",
			args: []string{},
			code: "lens.cli.missing_dest",
			exit: 1,
			what: "The dialled number is missing from the command line.",
		},
		{
			name: "no dialplan directory",
			args: []string{"-dest", "1000"},
			code: "lens.cli.bad_args",
			exit: 1,
			what: "The dialplan directory is missing from the command line, or several were named.",
		},
		{
			name:  "unknown context",
			args:  []string{"-dest", "1000", "-context", "nope", "testdata/dialplan"},
			code:  "lens.dialplan.bad_context",
			exit:  1,
			what:  "The -context value names a context the dialplan does not hold: nope.",
			names: []string{"default, public"},
		},
		{
			name: "impossible -when",
			args: []string{"-dest", "1000", "-when", "2026-13-99T99:99", "testdata/dialplan"},
			code: "lens.dialplan.bad_time",
			exit: 1,
			what: "The -when value has the wrong shape.",
		},
		{
			name: "non-dialable destination",
			args: []string{"-dest", "abc", "testdata/dialplan"},
			code: "lens.dialplan.bad_destination",
			exit: 1,
			what: "The destination is not a dialable number.",
		},
		{
			name: "missing directory",
			args: []string{"-dest", "1000", "/nonexistent"},
			code: "lens.dialplan.invalid",
			exit: 1,
			what: "The dialplan directory could not be loaded.",
		},
		{
			name: "unmodelled application",
			args: []string{"-dest", "1000", unmodelledDir},
			code: "lens.dialplan.unsupported",
			exit: 65,
			what: "The dialplan uses a construct the simulator refuses to interpret.",
		},
	}
}

// assertSimulateMessage checks one rendered simulate error against its case.
func assertSimulateMessage(t *testing.T, test simulateMessageCase, err error, text string, exit int) {
	t.Helper()

	if code := errorfamily.Code(err); code != test.code {
		t.Errorf("error code = %q, want %q", code, test.code)
	}

	if exit != test.exit {
		t.Errorf("exit code = %d, want %d", exit, test.exit)
	}

	if !strings.HasPrefix(text, test.what) {
		t.Errorf("console text does not start with the What line %q:\n%s", test.what, text)
	}

	if strings.Contains(text, "Check your input and try again") {
		t.Errorf("console text fell back to the family default:\n%s", text)
	}

	if strings.ContainsAny(text, "{}") {
		t.Errorf("console text carries an unfilled placeholder:\n%s", text)
	}

	if !strings.HasSuffix(text, simulateHelpLine) {
		t.Errorf("console text does not end with %q:\n%s", simulateHelpLine, text)
	}

	for _, name := range test.names {
		if !strings.Contains(text, name) {
			t.Errorf("console text must name %q:\n%s", name, text)
		}
	}
}

// unmodelledDialplanDir builds a temp dialplan directory whose one
// application the simulator does not model; its loader error is the real
// lens.dialplan.unsupported raise.
func unmodelledDialplanDir(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	bleep := filepath.Join(dir, "bleep.xml")

	dialplan := `<context name="default"><extension name="x"><condition>` +
		`<action application="bleep"/></condition></extension></context>`
	if err := os.WriteFile(bleep, []byte(dialplan), 0o600); err != nil {
		t.Fatalf("seed the unmodelled dialplan: %v", err)
	}

	return dir
}

// simulateError runs the verb expecting a failure, returning the real error;
// a success means the verb broke, not the assertion.
func simulateError(t *testing.T, args []string) error {
	t.Helper()

	var out strings.Builder

	err := runSimulate(args, &out)
	if err == nil {
		t.Fatalf("runSimulate %v must fail", args)
	}

	return err
}

// renderSimulateError renders an error the way the CLI does and returns the
// printed text without its closing newline plus the exit code the CLI
// would use.
func renderSimulateError(t *testing.T, err error) (string, int) {
	t.Helper()

	var console bytes.Buffer

	code := errorfamily.HandleErrorWithConfig(
		err,
		errorfamily.HandleConfig{Output: &console},
	)

	return strings.TrimRight(console.String(), "\n"), code
}
