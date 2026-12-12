package dialplan

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Ported from the stack's tests/test_dialplan_sim.py (retired with the
// Python operator app): the same fixture, the same instants, the same
// verdicts, so the simulator's contract survives its move into Go.

const (
	whenInWindow    = "2026-03-02T10:00" // Monday 10:00
	whenOutOfWindow = "2026-03-02T20:00" // Monday 20:00

	fixtureDialplan = `<document type="freeswitch/xml">
  <section name="dialplan">
    <context name="default">
      <extension name="plain-desk">
        <condition field="destination_number" expression="^100$">
          <action application="answer" data=""/>
          <action application="bridge" data="user/desk100"/>
        </condition>
      </extension>
      <extension name="office-hours">
        <condition field="destination_number" expression="^200$"/>
        <condition hour="9-17" wday="2-6">
          <action application="bridge" data="user/desk200"/>
        </condition>
      </extension>
      <extension name="after-hours">
        <condition field="destination_number" expression="^200$">
          <action application="transfer" data="300 XML default"/>
        </condition>
      </extension>
      <extension name="voicemail-300">
        <condition field="destination_number" expression="^300$">
          <action application="voicemail" data="default $${domain} 300"/>
        </condition>
      </extension>
      <extension name="did-regex">
        <condition field="destination_number" expression="^4930(\d{6})$">
          <action application="bridge" data="sofia/gateway/itsp/$1"/>
        </condition>
      </extension>
      <extension name="toll-gate">
        <condition field="destination_number" expression="^900$"/>
        <condition field="${toll_allow}" expression="international">
          <action application="set" data="call_prefix=INTL"/>
          <action application="bridge" data="sofia/gateway/itsp/900"/>
        </condition>
      </extension>
      <extension name="ring-hook">
        <condition field="destination_number" expression="^500$">
          <action application="curl"
                  data="http://127.0.0.1:8073/ring content-type application/json post"/>
          <action application="bridge" data="user/desk500"/>
        </condition>
      </extension>
      <extension name="curl-only">
        <condition field="destination_number" expression="^501$">
          <action application="curl" data="http://127.0.0.1:8073/ring"/>
        </condition>
      </extension>
      <extension name="agent-park">
        <condition field="destination_number" expression="^600$">
          <action application="park" data=""/>
          <action application="transfer" data="300 XML default"/>
        </condition>
      </extension>
      <extension name="reception-ivr">
        <condition field="destination_number" expression="^700$">
          <action application="answer" data=""/>
          <action application="ivr" data="reception"/>
        </condition>
      </extension>
    </context>
  </section>
</document>
`
)

var mondayTen = time.Date(2026, time.March, 2, 10, 0, 0, 0, time.UTC)

// loadDialplan writes the files as a dialplan directory and loads it.
func loadDialplan(t *testing.T, files map[string]string) *Dialplan {
	t.Helper()

	dir := t.TempDir()
	for name, document := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(document), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	plan, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	return plan
}

func loadFixture(t *testing.T) *Dialplan {
	t.Helper()

	return loadDialplan(t, map[string]string{"default.xml": fixtureDialplan})
}

// simulateAt dials destination at a wall-clock instant ("" = the default
// Monday morning) with the given channel variables.
func simulateAt(t *testing.T, plan *Dialplan, destination, when string, variables map[string]string) *Result {
	t.Helper()

	request := Request{Destination: destination, Variables: variables, At: mondayTen}

	if when != "" {
		at, err := ParseWhen(when)
		if err != nil {
			t.Fatalf("ParseWhen(%q): %v", when, err)
		}

		request.At = at
	}

	result, err := plan.Simulate(request)
	if err != nil {
		t.Fatalf("Simulate(%q): %v", destination, err)
	}

	return result
}

// assertMatched compares the matched extensions and the trace with empty
// and absent treated alike: the JSON contract renders both as [].
func assertMatched(t *testing.T, result *Result, want ...string) {
	t.Helper()

	if !reflect.DeepEqual(nonEmpty(result.MatchedExtensions), nonEmpty(want)) {
		t.Errorf("matched extensions = %v, want %v", result.MatchedExtensions, want)
	}
}

func assertOutcome(t *testing.T, result *Result, want Outcome) {
	t.Helper()

	if !reflect.DeepEqual(result.Outcome, want) {
		t.Errorf("outcome = %#v, want %#v", result.Outcome, want)
	}
}

func assertTrace(t *testing.T, result *Result, want ...TraceEntry) {
	t.Helper()

	if !reflect.DeepEqual(nonEmpty(result.Trace), nonEmpty(want)) {
		t.Errorf("trace = %#v, want %#v", result.Trace, want)
	}
}

func nonEmpty[S ~[]E, E any](values S) S {
	if values == nil {
		return S{}
	}

	return values
}

func bridgeTo(targets ...Target) OutcomeBridge {
	return OutcomeBridge{Targets: targets}
}

func TestSimulatePlainExtensionMatchesAndBridges(t *testing.T) {
	result := simulateAt(t, loadFixture(t), "100", whenInWindow, nil)

	assertMatched(t, result, "plain-desk")
	assertOutcome(t, result, bridgeTo(TargetExtension{Number: "desk100"}))
}

func TestSimulateTimeWindowMatchesInWindow(t *testing.T) {
	result := simulateAt(t, loadFixture(t), "200", whenInWindow, nil)

	assertMatched(t, result, "office-hours")
	assertOutcome(t, result, bridgeTo(TargetExtension{Number: "desk200"}))
}

func TestSimulateTimeWindowOutOfWindowDivertsToAfterHours(t *testing.T) {
	result := simulateAt(t, loadFixture(t), "200", whenOutOfWindow, nil)

	assertMatched(t, result, "after-hours", "voicemail-300")
	assertOutcome(t, result, OutcomeVoicemail{Mode: "default", Box: new("300")})

	if result.Destination != "300" || result.Context != "default" {
		t.Errorf("last hop = %s in %s, want 300 in default", result.Destination, result.Context)
	}

	if want := "2026-03-02T20:00 wday=2"; result.Time != want {
		t.Errorf("time = %q, want %q", result.Time, want)
	}
}

func TestSimulateRegexDestinationCapturesGatewayNumber(t *testing.T) {
	result := simulateAt(t, loadFixture(t), "4930123456", whenInWindow, nil)

	assertMatched(t, result, "did-regex")
	assertOutcome(t, result, bridgeTo(TargetPSTN{Gateway: "itsp", Number: "<dialed>"}))
}

func TestSimulateVariableConditionGatesTheBridge(t *testing.T) {
	plan := loadFixture(t)

	allowed := simulateAt(t, plan, "900", whenInWindow, map[string]string{"toll_allow": "domestic,local,international"})

	assertMatched(t, allowed, "toll-gate")

	if allowed.Variables["call_prefix"] != "INTL" {
		t.Errorf("call_prefix = %q, want INTL", allowed.Variables["call_prefix"])
	}

	denied := simulateAt(t, plan, "900", whenInWindow, map[string]string{"toll_allow": "domestic,local"})

	assertMatched(t, denied)
	assertOutcome(t, denied, OutcomeUnallocated{Detail: "no extension matched"})
}

func TestSimulateUnmatchedDestinationsAreUnallocated(t *testing.T) {
	plan := loadFixture(t)

	// The dialable alphabet also admits feature codes and a leading plus.
	for _, destination := range []string{"999", "*97", "+4930123456", "#"} {
		result := simulateAt(t, plan, destination, whenInWindow, nil)
		assertOutcome(t, result, OutcomeUnallocated{Detail: "no extension matched"})
	}
}

func TestSimulateIVRInputIsReportedOnTheMenuStep(t *testing.T) {
	result, err := loadFixture(t).Simulate(Request{Destination: "700", At: mondayTen, IVRInput: "1,2"})
	if err != nil {
		t.Fatalf("Simulate: %v", err)
	}

	assertMatched(t, result, "reception-ivr")
	assertOutcome(t, result, OutcomeIVR{Menu: "reception", Input: new("1")})
}

func TestSimulateCurlIsAWebhookStepAndExecutionContinues(t *testing.T) {
	result := simulateAt(t, loadFixture(t), "500", whenInWindow, nil)

	assertTrace(t, result, TraceCurl{Target: "http://127.0.0.1:8073/ring"})
	assertOutcome(t, result, bridgeTo(TargetExtension{Number: "desk500"}))
}

func TestSimulateCurlOnlyExtensionStillTerminates(t *testing.T) {
	result := simulateAt(t, loadFixture(t), "501", whenInWindow, nil)

	assertMatched(t, result, "curl-only")
	assertTrace(t, result, TraceCurl{Target: "http://127.0.0.1:8073/ring"})
	assertOutcome(t, result, OutcomeUnallocated{Detail: "no extension matched"})
}

func TestSimulateParkEndsTheWalk(t *testing.T) {
	result := simulateAt(t, loadFixture(t), "600", whenInWindow, nil)

	// The transfer after park must not run: voicemail-300 never applies.
	assertMatched(t, result, "agent-park")
	assertTrace(t, result, TracePark{})
	assertOutcome(t, result, OutcomeParked{})
}

func TestParseWhenRejectsImpossibleInstantsAsInputErrors(t *testing.T) {
	for _, when := range []string{
		"2026-02-30T10:00", "2026-13-01T10:00", "2026-02-28 25:99", "not-a-date",
		"2026-3-02T10:00", "2026-03-02T1:00", " 2026-03-02T10:00", "2026-03-02T10:00 ",
	} {
		_, err := ParseWhen(when)
		if !IsInputError(err) || !strings.Contains(err.Error(), "YYYY-MM-DD HH:MM") {
			t.Errorf("ParseWhen(%q) = %v, want an input error naming YYYY-MM-DD HH:MM", when, err)
		}
	}
}

func TestSimulateRejectsUndialableDestinationsAsInputErrors(t *testing.T) {
	plan := loadFixture(t)

	for _, destination := range []string{"", "abc", "49 30", strings.Repeat("1", 21), "100;rm", "1\u0661"} {
		_, err := plan.Simulate(Request{Destination: destination})
		if !IsInputError(err) {
			t.Errorf("Simulate(%q) = %v, want an input error", destination, err)
		}
	}
}

func TestSimulateUnknownContextIsAnOutcomeNotAnInputError(t *testing.T) {
	result, err := loadFixture(t).Simulate(Request{Destination: "100", Context: "nosuch", At: mondayTen})
	if err != nil {
		t.Fatalf("Simulate: %v", err)
	}

	assertOutcome(t, result, OutcomeError{Detail: "unknown context nosuch"})
}
