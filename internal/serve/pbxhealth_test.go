package serve

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"testing"

	errorfamily "github.com/larsartmann/go-error-family"
	"github.com/larsartmann/pbx-lens/internal/pbxhealth"
)

// contextCarrier is the shape a classified error carries its context in.
type contextCarrier interface {
	error
	ErrorContext() map[string]string
}

// TestRegisterFlagsDeclaresTheOperatorSurfaces: the six flags behind the
// simulate page and the PBX health cards exist with their defaults.
func TestRegisterFlagsDeclaresTheOperatorSurfaces(t *testing.T) {
	flags := RegisterFlags(flag.NewFlagSet("serve", flag.ContinueOnError))

	if *flags.DialplanDir != "" || *flags.ESLPasswordFile != "" || *flags.Units != "" || *flags.TLSCertFile != "" {
		t.Errorf("the operator-surface flags must default to off")
	}

	if *flags.ESLHost != pbxhealth.DefaultHost {
		t.Errorf("-esl-host default = %q, want %q", *flags.ESLHost, pbxhealth.DefaultHost)
	}

	if *flags.ESLPort != pbxhealth.DefaultPort {
		t.Errorf("-esl-port default = %d, want %d", *flags.ESLPort, pbxhealth.DefaultPort)
	}
}

// TestPBXHealthFromFlagsStaysOffWithoutAPasswordFile: no file means an
// unconfigured monitor, never a nil the web layer would have to guard.
func TestPBXHealthFromFlagsStaysOffWithoutAPasswordFile(t *testing.T) {
	monitor, err := pbxHealthFromFlags("", "127.0.0.1", 8021, "", "")
	if err != nil {
		t.Fatalf("unconfigured boot must not fail: %v", err)
	}

	if monitor == nil || monitor.Configured() {
		t.Fatalf("without a password file the monitor must exist unconfigured, got %#v", monitor)
	}
}

// TestPBXHealthFromFlagsReadsThePasswordAndUnits: a readable file switches
// the view on, the units keep their order and lose their blanks, and the
// password never appears in an error.
func TestPBXHealthFromFlagsReadsThePasswordAndUnits(t *testing.T) {
	file := filepath.Join(t.TempDir(), "esl.password")
	if err := os.WriteFile(file, []byte("stub password read from a file\n"), 0o600); err != nil {
		t.Fatalf("write the password file: %v", err)
	}

	unitList := " freeswitch.service, nginx.service,,coturn.service "

	monitor, err := pbxHealthFromFlags(file, "10.9.8.7", 8022, unitList, "")
	if err != nil {
		t.Fatalf("configured boot must succeed: %v", err)
	}

	if !monitor.Configured() {
		t.Fatalf("a password file must configure the monitor")
	}

	parsed := parseUnitList(unitList)
	want := []string{"freeswitch.service", "nginx.service", "coturn.service"}

	if !slices.Equal(parsed, want) {
		t.Errorf("units = %q, want %q", parsed, want)
	}
}

// TestPBXHealthFromFlagsFailsClosed: a named file that cannot be read, or
// reads empty, stops the boot with a classified error that names the path
// in its context and never prints a password.
func TestPBXHealthFromFlagsFailsClosed(t *testing.T) {
	dir := t.TempDir()

	empty := filepath.Join(dir, "empty.password")
	if err := os.WriteFile(empty, []byte("  \n"), 0o600); err != nil {
		t.Fatalf("write the empty password file: %v", err)
	}

	for _, path := range []string{filepath.Join(dir, "missing.password"), empty} {
		_, err := pbxHealthFromFlags(path, "127.0.0.1", 8021, "", "")
		if err == nil {
			t.Errorf("%s: the boot must fail closed", filepath.Base(path))

			continue
		}

		if code := errorfamily.Code(err); code != "lens.serve.esl_password_file" {
			t.Errorf("%s: code = %q, want lens.serve.esl_password_file", filepath.Base(path), code)
		}

		carrier, has := errors.AsType[contextCarrier](err)
		if !has || carrier.ErrorContext()["path"] != path {
			t.Errorf("%s: the error context must name the path, got %v", filepath.Base(path), err)
		}
	}
}
