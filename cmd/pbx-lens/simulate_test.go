// Testdata provenance: testdata/dialplan is the dialplan the telephony
// stack's dialplan-sim check renders (flake/checks.nix in
// github.com/LarsArtmann/nix-international-telephony, the simFixture value
// through flake.lib.telephony.mkFreeSwitchConfig), extracted byte for byte
// from the check derivation's store paths on 2026-12-12.
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	errorfamily "github.com/larsartmann/go-error-family"
	"github.com/larsartmann/pbx-lens/internal/dialplan"
)

// simTime is the instant every fixed-clock lane is evaluated at: a Tuesday
// (wday 3), so the workday lanes route to the ring group.
const simTime = "2026-11-10T09:30"

// runSimulateOrDie runs the verb against the stack fixture and returns what
// it printed; a rejection means the verb broke, not the assertion.
func runSimulateOrDie(t *testing.T, args []string) string {
	t.Helper()

	var out strings.Builder
	if err := runSimulate(args, &out); err != nil {
		t.Fatalf("runSimulate %v: %v", args, err)
	}

	return out.String()
}

// assertSubstringsInOrder checks the report carries every fragment in the
// given order; used for lanes whose header carries the wall clock.
func assertSubstringsInOrder(t *testing.T, out string, fragments []string) {
	t.Helper()

	offset := 0
	for _, fragment := range fragments {
		index := strings.Index(out[offset:], fragment)
		if index < 0 {
			t.Errorf("report does not contain %q after offset %d:\n%s", fragment, offset, out)

			return
		}

		offset += index + len(fragment)
	}
}

// assertEndsWith checks the report's tail verbatim, the greppable ending the
// stack's check reads.
func assertEndsWith(t *testing.T, out string, want string) {
	t.Helper()

	if !strings.HasSuffix(out, want) {
		t.Errorf("report does not end with %q:\n%s", want, out)
	}
}

// simulateJSON runs a JSON lane and returns the raw bytes written.
func simulateJSON(t *testing.T, args []string) string {
	t.Helper()

	return runSimulateOrDie(t, append([]string{"-json"}, args...))
}

func TestSimulateStackLanesRingGroupAndEcho(t *testing.T) {
	lanes := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "ring group on a workday morning",
			args: []string{"-dest", "2000", "-when", simTime, "testdata/dialplan"},
			want: "call to 2000 at 2026-11-10T09:30 wday=3\n" +
				"  extension ring_group_2000\n" +
				"  => ring 1000\n" +
				"  => ring 1001\n",
		},
		{
			name: "echo test on a workday morning",
			args: []string{"-dest", "9196", "-when", simTime, "testdata/dialplan"},
			want: "call to 9196 at 2026-11-10T09:30 wday=3\n" +
				"  extension echo_test\n" +
				"  => echo test\n",
		},
		{
			name: "ring group at night falls through to the echo test",
			args: []string{"-dest", "2000", "-when", "2026-11-10T21:30", "testdata/dialplan"},
			want: "call to 9196 at 2026-11-10T21:30 wday=3\n" +
				"  extension ring_group_2000\n" +
				"  extension echo_test\n" +
				"  - transfer 9196 XML default  (transfer -> 9196 (context default))\n" +
				"  => echo test\n",
		},
	}

	for _, lane := range lanes {
		t.Run(lane.name, func(t *testing.T) {
			if got := runSimulateOrDie(t, lane.args); got != lane.want {
				t.Errorf("report =\n%s\nwant:\n%s", got, lane.want)
			}
		})
	}
}

func TestSimulateStackLanePublicDIDLandsInTheRingGroup(t *testing.T) {
	// The public context hands the DID to the default context, so the report
	// shows both hops and the ring group's legs.
	want := "call to 2000 at 2026-11-10T09:30 wday=3\n" +
		"  extension public_did_demo\n" +
		"  extension ring_group_2000\n" +
		"  - transfer 2000 XML default  (transfer -> 2000 (context default))\n" +
		"  => ring 1000\n" +
		"  => ring 1001\n"

	got := runSimulateOrDie(t, []string{"-dest", "441632960961", "-when", simTime, "testdata/dialplan"})
	if got != want {
		t.Errorf("report =\n%s\nwant:\n%s", got, want)
	}
}

func TestSimulateStackLanePSTNRoutesThroughCallerIDRules(t *testing.T) {
	// The German mobile walks the caller-id ladder in document order and
	// leaves through the demo gateway; the first line carries the wall clock
	// so only the route is pinned.
	want := []string{
		"  extension pstn_defaults",
		"  extension caller_id_route_4",
		"  extension caller_id_route_49",
		"  extension pstn_international",
		"  => PSTN <dialed> via demo",
	}

	got := runSimulateOrDie(t, []string{"-dest", "4915112345678", "testdata/dialplan"})
	assertSubstringsInOrder(t, got, want)
}

func TestSimulateStackLanePSTNDeniedWithoutTollAllowance(t *testing.T) {
	// Without the default toll_allow preset and with a domestic-only grant
	// the international route is refused.
	got := runSimulateOrDie(t, []string{
		"-dest", "4915112345678", "-no-default-vars", "-var", "toll_allow=domestic,local",
		"testdata/dialplan",
	})

	assertEndsWith(t, got, "  extension pstn_denied\n  => hangup (call_rejected)\n")
}

func TestSimulateStackLaneIVRFeedsThePressedDigit(t *testing.T) {
	got := runSimulateOrDie(t, []string{"-dest", "4000", "-ivr-input", "2", "testdata/dialplan"})

	assertEndsWith(t, got, "  extension ivr_main\n  => IVR menu main (input: 2)\n")
}

func TestSimulateStackLaneConference(t *testing.T) {
	got := runSimulateOrDie(t, []string{"-dest", "3000", "testdata/dialplan"})

	assertEndsWith(t, got, "  extension conference_room\n  => conference room\n")
}

func TestSimulateJSONLanePSTNCarriesGatewayAndCallerID(t *testing.T) {
	got := simulateJSON(t, []string{
		"-dest", "4915112345678", "-var", "outbound_caller_id_number=441632960961",
		"testdata/dialplan",
	})

	want := []string{
		`"matched_extensions": [`,
		`"pstn_defaults"`,
		`"caller_id_route_4"`,
		`"caller_id_route_49"`,
		`"pstn_international"`,
		`"type": "pstn"`,
		`"gateway": "demo"`,
		`"number": "<dialed>"`,
		`"effective_caller_id_number": "496920085788"`,
	}

	assertSubstringsInOrder(t, got, want)
}

func TestSimulateJSONLaneSwissNumberSkipsTheGermanRoute(t *testing.T) {
	got := simulateJSON(t, []string{
		"-dest", "41441234567", "-var", "outbound_caller_id_number=441632960961",
		"testdata/dialplan",
	})

	for _, fragment := range []string{`"caller_id_route_4"`, `"effective_caller_id_number": "441632960000"`} {
		if !strings.Contains(got, fragment) {
			t.Errorf("JSON report does not contain %q:\n%s", fragment, got)
		}
	}

	if strings.Contains(got, "caller_id_route_49") {
		t.Errorf("JSON report must not match the German route for a Swiss number:\n%s", got)
	}
}

func TestSimulateJSONLaneUSTollPassesTheUKCallerIDThrough(t *testing.T) {
	// Neither the +1 prefix nor the caller-id number matches a route, so the
	// dialed number leaves unchanged with the operator's presentation.
	got := simulateJSON(t, []string{
		"-dest", "12125550100", "-var", "outbound_caller_id_number=441632960961",
		"testdata/dialplan",
	})

	assertSubstringsInOrder(t, got, []string{`"number": "<dialed>"`, `"effective_caller_id_number": "441632960961"`})

	if strings.Contains(got, "caller_id_route") {
		t.Errorf("JSON report must not match a caller-id route for a US toll number:\n%s", got)
	}
}

// renderedLine renders a hand-built result through the text renderer and
// returns the report.
func renderedLine(t *testing.T, result *dialplan.Result) string {
	t.Helper()

	var builder strings.Builder
	writeSimulationText(&builder, result)

	return builder.String()
}

func TestSimulateTextRendersEveryOutcomeEnding(t *testing.T) {
	box := "1000"
	input := "2"

	lanes := []struct {
		name    string
		outcome dialplan.Outcome
		want    string
	}{
		{
			name:    "voicemail with a box",
			outcome: dialplan.OutcomeVoicemail{Mode: "default", Box: &box},
			want:    "  => voicemail (default, box 1000)\n",
		},
		{
			name:    "voicemail without a box",
			outcome: dialplan.OutcomeVoicemail{Mode: "check", Box: nil},
			want:    "  => voicemail (check, box no box)\n",
		},
		{"IVR with an input", dialplan.OutcomeIVR{Menu: "main", Input: &input}, "  => IVR menu main (input: 2)\n"},
		{"IVR without an input", dialplan.OutcomeIVR{Menu: "main", Input: nil}, "  => IVR menu main (input: none)\n"},
		{"echo", dialplan.OutcomeEcho{}, "  => echo test\n"},
		{"hangup", dialplan.OutcomeHangup{Cause: "CALL_REJECTED"}, "  => hangup (CALL_REJECTED)\n"},
		{"conference", dialplan.OutcomeConference{Room: "room"}, "  => conference room\n"},
		{"parked", dialplan.OutcomeParked{}, "  => parked\n"},
		{"fax", dialplan.OutcomeFax{File: "/tmp/fax.tif"}, "  => fax /tmp/fax.tif\n"},
		{
			name:    "unallocated",
			outcome: dialplan.OutcomeUnallocated{Detail: "no route for 9999"},
			want:    "  => unallocated (no route for 9999)\n",
		},
		{"error", dialplan.OutcomeError{Detail: "transfer chain too deep"}, "  => error (transfer chain too deep)\n"},
	}

	for _, lane := range lanes {
		t.Run(lane.name, func(t *testing.T) {
			result := &dialplan.Result{
				Destination: "2000",
				Time:        simTime,
				Outcome:     lane.outcome,
				Variables:   map[string]string{},
			}
			assertEndsWith(t, renderedLine(t, result), lane.want)
		})
	}
}

func TestSimulateTextRendersEveryBridgeTarget(t *testing.T) {
	lanes := []struct {
		name    string
		targets []dialplan.Target
		want    string
	}{
		{"extension", []dialplan.Target{dialplan.TargetExtension{Number: "1000"}}, "  => ring 1000\n"},
		{
			name:    "pstn",
			targets: []dialplan.Target{dialplan.TargetPSTN{Gateway: "demo", Number: "4915112345678"}},
			want:    "  => PSTN 4915112345678 via demo\n",
		},
		{"raw", []dialplan.Target{dialplan.TargetRaw{DialString: "user/1000@domain"}}, "  => user/1000@domain\n"},
	}

	for _, lane := range lanes {
		t.Run(lane.name, func(t *testing.T) {
			result := &dialplan.Result{
				Destination: "2000",
				Time:        simTime,
				Outcome:     dialplan.OutcomeBridge{Targets: lane.targets},
				Variables:   map[string]string{},
			}

			assertEndsWith(t, renderedLine(t, result), lane.want)
		})
	}
}

func TestSimulateTextRendersEveryTraceEntry(t *testing.T) {
	// A trace step is never the report's last line: the ending follows it,
	// so each lane pins the whole report.
	lanes := []struct {
		name  string
		trace []dialplan.TraceEntry
		want  string
	}{
		{
			name:  "transfer with a note",
			trace: []dialplan.TraceEntry{dialplan.TraceTransfer{Data: "9196 XML default", Note: "note"}},
			want: "call to 2000 at 2026-11-10T09:30\n" +
				"  - transfer 9196 XML default  (note)\n" +
				"  => parked\n",
		},
		{
			name:  "transfer without a note",
			trace: []dialplan.TraceEntry{dialplan.TraceTransfer{Data: "9196 XML default"}},
			want: "call to 2000 at 2026-11-10T09:30\n" +
				"  - transfer 9196 XML default\n" +
				"  => parked\n",
		},
		{
			name:  "curl",
			trace: []dialplan.TraceEntry{dialplan.TraceCurl{Target: "https://example.test/hook"}},
			want: "call to 2000 at 2026-11-10T09:30\n" +
				"  - curl https://example.test/hook\n" +
				"  => parked\n",
		},
		{
			name:  "park",
			trace: []dialplan.TraceEntry{dialplan.TracePark{}},
			want: "call to 2000 at 2026-11-10T09:30\n" +
				"  - park\n" +
				"  => parked\n",
		},
	}

	for _, lane := range lanes {
		t.Run(lane.name, func(t *testing.T) {
			result := &dialplan.Result{
				Destination: "2000",
				Time:        simTime,
				Trace:       lane.trace,
				Outcome:     dialplan.OutcomeParked{},
				Variables:   map[string]string{},
			}

			if got := renderedLine(t, result); got != lane.want {
				t.Errorf("report =\n%s\nwant:\n%s", got, lane.want)
			}
		})
	}
}

func TestSimulateJSONEndsWithOneNewline(t *testing.T) {
	var out strings.Builder

	result := &dialplan.Result{
		Destination:       "2000",
		Time:              simTime,
		MatchedExtensions: []string{"echo_test"},
		Outcome:           dialplan.OutcomeEcho{},
		Variables:         map[string]string{},
	}

	if err := writeSimulationJSON(&out, result); err != nil {
		t.Fatalf("writeSimulationJSON: %v", err)
	}

	got := out.String()
	if !strings.HasPrefix(got, "{") {
		t.Errorf("JSON report must start with {:\n%s", got)
	}

	if !strings.HasSuffix(got, "\n") || strings.HasSuffix(got, "\n\n") {
		t.Errorf("JSON report must end with exactly one newline:\n%s", got)
	}
}

// assertRejection runs the verb expecting a classified failure with the
// given code and no output at all.
func assertRejection(t *testing.T, args []string, code string) {
	t.Helper()

	var out strings.Builder

	err := runSimulate(args, &out)
	if errorfamily.Code(err) != code {
		t.Fatalf("runSimulate %v: err = %v, want %s", args, err, code)
	}

	if got := out.String(); got != "" {
		t.Errorf("a refused simulate wrote %q, want nothing", got)
	}
}

func TestSimulateRejectsBadInput(t *testing.T) {
	lanes := []struct {
		name string
		args []string
		code string
	}{
		{"no destination", []string{}, "lens.cli.missing_dest"},
		{"destination without a directory", []string{"-dest", "1000"}, "lens.cli.bad_args"},
		{"two directories", []string{"-dest", "1000", "testdata/dialplan", "testdata/dialplan"}, "lens.cli.bad_args"},
		{"unknown context", []string{"-dest", "1000", "-context", "nope", "testdata/dialplan"}, "lens.cli.bad_context"},
		{
			name: "impossible time",
			args: []string{"-dest", "1000", "-when", "2026-13-99T99:99", "testdata/dialplan"},
			code: "lens.dialplan.bad_time",
		},
		{"non-dialable destination", []string{"-dest", "abc", "testdata/dialplan"}, "lens.dialplan.bad_destination"},
		{"missing directory", []string{"-dest", "1000", "/nonexistent"}, "lens.dialplan.invalid"},
	}

	for _, lane := range lanes {
		t.Run(lane.name, func(t *testing.T) {
			assertRejection(t, lane.args, lane.code)
		})
	}

	// The context rejection names the requested and the available contexts,
	// so the operator can pick one without re-running the verb.
	var out strings.Builder

	err := runSimulate([]string{"-dest", "1000", "-context", "nope", "testdata/dialplan"}, &out)

	ctx, hasCtx := err.(interface{ ErrorContext() map[string]string })
	if !hasCtx {
		t.Fatalf("bad_context error exposes no context map: %v", err)
	}

	got := ctx.ErrorContext()
	if got["context"] != "nope" || got["contexts"] != "default, public" {
		t.Errorf("bad_context context = %v, want context=nope contexts=default, public", got)
	}
}

// rejectDialplan runs the verb against a dialplan directory the test
// builds, expecting the given rejection code.
func rejectDialplan(t *testing.T, files map[string]string, code string) {
	t.Helper()

	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	assertRejection(t, []string{"-dest", "1000", dir}, code)
}

func TestSimulateRejectsUnreadableDialplans(t *testing.T) {
	t.Run("empty directory", func(t *testing.T) {
		assertRejection(t, []string{"-dest", "1000", t.TempDir()}, "lens.dialplan.invalid")
	})

	t.Run("malformed XML", func(t *testing.T) {
		rejectDialplan(t, map[string]string{
			"broken.xml": `<context name="default"><extension name="x"><condition>`,
		}, "lens.dialplan.invalid")
	})

	t.Run("unmodelled application", func(t *testing.T) {
		rejectDialplan(t, map[string]string{
			"bleep.xml": `<context name="default"><extension name="x"><condition>` +
				`<action application="bleep"/></condition></extension></context>`,
		}, "lens.dialplan.unsupported")
	})
}
