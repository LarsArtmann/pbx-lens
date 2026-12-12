package dialplan

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The semantics the Python simulator did not have or did not pin: the
// engine-faithful anti-action and partial-collection rules, break
// attributes, honest refusals, the transfer bound, and the JSON contract
// every consumer (the CLI, the /simulate page, the stack's dialplan-sim
// check) reads.

func wrap(contextXML string) string {
	return `<document type="freeswitch/xml"><section name="dialplan">` + contextXML + `</section></document>`
}

// inDefault wraps extensions in the default context of a document.
func inDefault(extensions string) string {
	return wrap(`<context name="default">` + extensions + `</context>`)
}

// dialing builds the one-extension dialplan that runs actions for number
// 100 and simulates a call to it.
func dialing(t *testing.T, actions string, variables map[string]string) *Result {
	t.Helper()

	plan := loadDialplan(t, map[string]string{"default.xml": inDefault(`<extension name="under-test">
		<condition field="destination_number" expression="^100$">` + actions + `</condition>
	</extension>`)})

	result, err := plan.Simulate(Request{Destination: "100", At: mondayTen, Variables: variables})
	if err != nil {
		t.Fatalf("Simulate: %v", err)
	}

	return result
}

func TestLoadMergesContextsInNameOrder(t *testing.T) {
	plan := loadDialplan(t, map[string]string{
		"a.xml": wrap(`<context name="default"><extension name="from-a"/></context>`),
		"b.xml": wrap(
			`<context name="default"><extension name="from-b"/></context>` +
				`<context name="public"><extension name="did"/></context>`,
		),
	})

	if want := []string{"default", "public"}; !reflect.DeepEqual(plan.Contexts(), want) {
		t.Errorf("contexts = %v, want %v", plan.Contexts(), want)
	}

	// b.xml declares the default context again and replaces it whole.
	result := simulateAt(t, plan, "100", "", nil)

	assertMatched(t, result)
}

func TestLoadRefusesADirectoryWithoutDialplan(t *testing.T) {
	for _, dir := range []string{t.TempDir(), filepath.Join(t.TempDir(), "missing")} {
		_, err := Load(dir)
		if !IsInputError(err) {
			t.Errorf("Load(%q) = %v, want an input error", dir, err)
		}
	}
}

func TestParseRefusesAContextWithoutAName(t *testing.T) {
	_, err := Parse(strings.NewReader(wrap(`<context><extension name="orphan"/></context>`)))
	if err == nil || IsInputError(err) || !strings.Contains(err.Error(), "has no name") {
		t.Errorf("Parse = %v, want a dialplan error naming the missing context name", err)
	}
}

func TestParseRejectsMalformedXML(t *testing.T) {
	_, err := Parse(strings.NewReader(`<context name="default"><extension name="cut-off">`))
	if err == nil {
		t.Fatal("Parse accepted a truncated document")
	}
}

func TestInboundDIDsAndEntryContext(t *testing.T) {
	plan := loadDialplan(t, map[string]string{"public.xml": wrap(`
		<context name="public">
			<extension name="public_did">
				<condition field="destination_number" expression="^\+?441632960961$">
					<action application="transfer" data="2000 XML default"/>
				</condition>
			</extension>
			<extension name="public_fax">
				<condition field="destination_number" expression="^441632960962$"/>
			</extension>
			<extension name="public_catch_all">
				<condition field="destination_number" expression="^.*$"/>
			</extension>
		</context>`)})

	if want := []string{"441632960961", "441632960962"}; !reflect.DeepEqual(plan.InboundDIDs(), want) {
		t.Errorf("inbound DIDs = %v, want %v", plan.InboundDIDs(), want)
	}

	for destination, want := range map[string]string{
		"441632960961":    publicContext,
		"+441632960961":   publicContext,
		"*97":             defaultContext,
		"#":               defaultContext,
		"4416329609999":   defaultContext,
		"4416329609":      defaultContext,
		"44163296096":     defaultContext,
		"4416329609611":   defaultContext,
		"x441632960961":   defaultContext,
		"441632960961abc": defaultContext,
	} {
		if got := plan.EntryContext(destination); got != want {
			t.Errorf("EntryContext(%q) = %s, want %s", destination, got, want)
		}
	}
}

func TestSimulateAntiActionsRunWhenTheirConditionFails(t *testing.T) {
	plan := loadDialplan(t, map[string]string{"default.xml": inDefault(`<extension name="hours">
		<condition field="destination_number" expression="^100$"/>
		<condition hour="9-17">
			<action application="bridge" data="user/desk"/>
			<anti-action application="transfer" data="300 XML default"/>
		</condition>
	</extension>`)})

	inWindow := simulateAt(t, plan, "100", whenInWindow, nil)

	assertMatched(t, inWindow, "hours")
	assertOutcome(t, inWindow, bridgeTo(TargetExtension{Number: "desk"}))

	outside := simulateAt(t, plan, "100", whenOutOfWindow, nil)

	assertMatched(t, outside, "hours")
	assertTrace(t, outside, TraceTransfer{Data: "300 XML default", Note: "transfer -> 300 (context default)"})
	assertOutcome(t, outside, OutcomeUnallocated{Detail: noExtensionMatched})
}

func TestSimulateKeepsActionsCollectedBeforeAFailingCondition(t *testing.T) {
	plan := loadDialplan(t, map[string]string{"default.xml": inDefault(`<extension name="partial">
		<condition field="destination_number" expression="^101$">
			<action application="set" data="flag=1"/>
		</condition>
		<condition hour="9-17">
			<action application="bridge" data="user/desk"/>
		</condition>
	</extension>
	<extension name="fallback">
		<condition field="destination_number" expression="^10[0-9]$">
			<action application="voicemail" data="default $${domain} 999"/>
		</condition>
	</extension>`)})

	result := simulateAt(t, plan, "101", whenOutOfWindow, nil)

	// The engine applies the extension with the actions it had collected;
	// a transparent remainder lets the walk go on to the next extension.
	assertMatched(t, result, "partial", "fallback")
	assertOutcome(t, result, OutcomeVoicemail{Mode: "default", Box: new("999")})

	if result.Variables["flag"] != "1" {
		t.Errorf("flag = %q, want 1", result.Variables["flag"])
	}
}

func TestSimulateBreakRules(t *testing.T) {
	tests := []struct {
		name        string
		attr        string
		inWindow    Outcome
		outOfWindow Outcome
		matchedOut  []string
	}{
		{
			name: "default on-false", attr: "", inWindow: OutcomeEcho{},
			outOfWindow: OutcomeUnallocated{Detail: noExtensionMatched}, matchedOut: []string{},
		},
		{
			name: "on-false", attr: `break="on-false"`, inWindow: OutcomeEcho{},
			outOfWindow: OutcomeUnallocated{Detail: noExtensionMatched}, matchedOut: []string{},
		},
		{
			name: "on-true", attr: `break="on-true"`, inWindow: OutcomeEcho{},
			outOfWindow: OutcomeHangup{Cause: "ALLOTTED_TIMEOUT"}, matchedOut: []string{"rules"},
		},
		{
			name: "on-true ignores case like the engine", attr: `break="ON-TRUE"`, inWindow: OutcomeEcho{},
			outOfWindow: OutcomeHangup{Cause: "ALLOTTED_TIMEOUT"}, matchedOut: []string{"rules"},
		},
		{
			name: "always", attr: `break="always"`, inWindow: OutcomeEcho{},
			outOfWindow: OutcomeUnallocated{Detail: noExtensionMatched}, matchedOut: []string{},
		},
		{
			name: "never", attr: `break="never"`, inWindow: OutcomeEcho{},
			outOfWindow: OutcomeHangup{Cause: "ALLOTTED_TIMEOUT"}, matchedOut: []string{"rules"},
		},
		{
			name: "an unknown value continues like never", attr: `break="sometimes"`, inWindow: OutcomeEcho{},
			outOfWindow: OutcomeHangup{Cause: "ALLOTTED_TIMEOUT"}, matchedOut: []string{"rules"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			plan := loadDialplan(t, map[string]string{"default.xml": inDefault(`<extension name="rules">
				<condition field="destination_number" expression="^100$"/>
				<condition hour="9-17" ` + test.attr + `>
					<action application="echo"/>
				</condition>
				<condition>
					<action application="hangup" data="ALLOTTED_TIMEOUT"/>
				</condition>
			</extension>`)})

			assertOutcome(t, simulateAt(t, plan, "100", whenInWindow, nil), test.inWindow)

			outside := simulateAt(t, plan, "100", whenOutOfWindow, nil)
			assertOutcome(t, outside, test.outOfWindow)
			assertMatched(t, outside, test.matchedOut...)
		})
	}
}

func TestSimulateRefusesWhatItCannotModel(t *testing.T) {
	tests := []struct {
		name      string
		condition string
		needle    string
	}{
		{name: "an unmodelled time attribute", condition: `<condition year="2026"/>`, needle: `"year"`},
		{name: "an unreadable time range", condition: `<condition hour=">9"/>`, needle: `">9"`},
		{
			name:      "an expression that is not a regular expression",
			condition: `<condition field="destination_number" expression="^100($"/>`, needle: "regular expression",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			plan := loadDialplan(t, map[string]string{"default.xml": inDefault(`<extension name="refused">
				<condition field="destination_number" expression="^100$"/>
				` + test.condition + `
			</extension>`)})

			_, err := plan.Simulate(Request{Destination: "100", At: mondayTen})
			if err == nil || IsInputError(err) || !strings.Contains(err.Error(), test.needle) {
				t.Errorf("Simulate = %v, want a dialplan error containing %s", err, test.needle)
			}
		})
	}
}

func TestSimulateConditionWithoutASubjectNeverPasses(t *testing.T) {
	tests := []struct {
		name      string
		condition string
	}{
		{name: "an unset variable", condition: `<condition field="${not_set}" expression="."/>`},
		{name: "an unset bare variable name", condition: `<condition field="also_absent" expression="."/>`},
		{name: "an empty field", condition: `<condition field="" expression="."/>`},
		{name: "no expression", condition: `<condition field="destination_number"/>`},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			plan := loadDialplan(t, map[string]string{"default.xml": inDefault(`<extension name="gated">
				<condition field="destination_number" expression="^100$"/>
				` + test.condition + `
				<action application="echo"/>
			</extension>`)})

			assertMatched(t, simulateAt(t, plan, "100", "", nil))
		})
	}

	// Control: the same shape passes once its variable is set.
	plan := loadDialplan(t, map[string]string{"default.xml": inDefault(`<extension name="gated">
		<condition field="destination_number" expression="^100$"/>
		<condition field="${present}" expression=".">
			<action application="echo"/>
		</condition>
	</extension>`)})

	assertOutcome(t, simulateAt(t, plan, "100", "", map[string]string{"present": "yes"}), OutcomeEcho{})
}

func TestSimulateIgnoresWhatTheCallNeverReaches(t *testing.T) {
	plan := loadDialplan(t, map[string]string{"default.xml": inDefault(`<extension name="fine">
		<condition field="destination_number" expression="^100$">
			<action application="echo"/>
		</condition>
	</extension>
	<extension name="unreachable">
		<condition field="destination_number" expression="^999$" year="2026">
			<action application="lua" data="x"/>
		</condition>
	</extension>`)})

	assertOutcome(t, simulateAt(t, plan, "100", "", nil), OutcomeEcho{})
}

func TestSimulateTransferChainTooDeep(t *testing.T) {
	plan := loadDialplan(t, map[string]string{"default.xml": inDefault(`<extension name="to-2">
		<condition field="destination_number" expression="^1$">
			<action application="transfer" data="2 XML default"/>
		</condition>
	</extension>
	<extension name="to-1">
		<condition field="destination_number" expression="^2$">
			<action application="transfer" data="1 XML default"/>
		</condition>
	</extension>`)})

	result := simulateAt(t, plan, "1", "", nil)

	assertOutcome(t, result, OutcomeError{Detail: "transfer chain too deep"})

	if len(result.Trace) != MaxTransferDepth+1 || len(result.MatchedExtensions) != MaxTransferDepth+1 {
		t.Errorf("trace = %d steps, matched = %d extensions, want %d each",
			len(result.Trace), len(result.MatchedExtensions), MaxTransferDepth+1)
	}
}

func TestSimulateTransferWithoutDataIsReported(t *testing.T) {
	result := dialing(t, `<action application="transfer" data="  "/>`, nil)

	assertOutcome(t, result, OutcomeError{Detail: "a transfer action names no destination"})
}

func TestSimulateReadsActionData(t *testing.T) {
	tests := []struct {
		name      string
		actions   string
		variables map[string]string
		outcome   Outcome
		trace     []TraceEntry
		variable  string
	}{
		{
			name:    "a voicemail check names no box",
			actions: `<action application="voicemail" data="check default $${domain}"/>`,
			outcome: OutcomeVoicemail{Mode: "check"},
		},
		{
			name:    "a hangup without a cause clears normally",
			actions: `<action application="hangup" data=""/>`, outcome: OutcomeHangup{Cause: "normal_clearing"},
		},
		{
			name:    "a hangup with a cause",
			actions: `<action application="hangup" data="call_rejected"/>`,
			outcome: OutcomeHangup{Cause: "call_rejected"},
		},
		{
			name:    "a conference room loses pin and profile",
			actions: `<action application="conference" data="room+1234@default"/>`,
			outcome: OutcomeConference{Room: "room"},
		},
		{
			name:    "a numeric conference room",
			actions: `<action application="conference" data="4000@default"/>`, outcome: OutcomeConference{Room: "4000"},
		},
		{
			name:    "a fax receive",
			actions: `<action application="rxfax" data="/tmp/fax.tif"/>`, outcome: OutcomeFax{File: "/tmp/fax.tif"},
		},
		{
			name:    "a bridge reads extensions, gateways and raw dial strings",
			actions: `<action application="bridge" data="user/a, user/b|sofia/gateway/g1/123,sofia/gateway/g2/$1| loopback/x "/>`,
			outcome: bridgeTo(
				TargetExtension{Number: "a"}, TargetExtension{Number: "b"},
				TargetPSTN{Gateway: "g1", Number: "123"}, TargetPSTN{Gateway: "g2", Number: "<dialed>"},
				TargetRaw{DialString: "loopback/x"},
			),
		},
		{
			name:    "an IVR without fed input",
			actions: `<action application="ivr" data="  reception "/>`, outcome: OutcomeIVR{Menu: "reception"},
		},
		{
			name:    "transparent applications leave the call alone",
			actions: `<action application="record_session" data="/x.wav"/><action application="sleep" data="1000"/><action application="echo"/>`,
			outcome: OutcomeEcho{},
		},
		{
			name:      "a set expands variables, unset ones to nothing",
			actions:   `<action application="set" data="a=${b}-${c}"/><action application="echo"/>`,
			variables: map[string]string{"b": "x"}, outcome: OutcomeEcho{}, variable: "x-",
		},
		{
			name:    "a park records its step",
			actions: `<action application="park" data=""/>`, outcome: OutcomeParked{}, trace: []TraceEntry{TracePark{}},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := dialing(t, test.actions, test.variables)

			assertOutcome(t, result, test.outcome)
			assertTrace(t, result, test.trace...)

			if test.variable != "" && result.Variables["a"] != test.variable {
				t.Errorf("a = %q, want %q", result.Variables["a"], test.variable)
			}
		})
	}
}

func TestSimulateUnsupportedApplicationIsADialplanError(t *testing.T) {
	plan := loadDialplan(t, map[string]string{"default.xml": inDefault(`<extension name="custom">
		<condition field="destination_number" expression="^100$">
			<action application="lua" data="x"/>
		</condition>
	</extension>`)})

	_, err := plan.Simulate(Request{Destination: "100", At: mondayTen})
	if err == nil || IsInputError(err) || !strings.Contains(err.Error(), `"lua"`) {
		t.Errorf("Simulate = %v, want a dialplan error naming lua", err)
	}
}

func TestSimulateFollowsATransferIntoADeclaredContext(t *testing.T) {
	plan := loadDialplan(t, map[string]string{"default.xml": wrap(
		`<context name="default"><extension name="public-hop">
			<condition field="destination_number" expression="^100$">
				<action application="transfer" data="9196 XML public"/>
			</condition>
		</extension></context>` +
			`<context name="public"><extension name="echo-there">
			<condition field="destination_number" expression="^9196$"><action application="echo"/></condition>
		</extension></context>`,
	)})

	result := simulateAt(t, plan, "100", "", nil)

	assertMatched(t, result, "public-hop", "echo-there")
	assertOutcome(t, result, OutcomeEcho{})

	if result.Context != "public" || result.Destination != "9196" {
		t.Errorf("last hop = %s in %s, want 9196 in public", result.Destination, result.Context)
	}
}

func TestSimulateLeavesTheCallersVariablesAlone(t *testing.T) {
	plan := loadFixture(t)
	variables := map[string]string{"toll_allow": "domestic,local,international"}

	result, err := plan.Simulate(Request{Destination: "900", At: mondayTen, Variables: variables})
	if err != nil {
		t.Fatalf("Simulate: %v", err)
	}

	if result.Variables["call_prefix"] != "INTL" {
		t.Fatalf("call_prefix = %q, want INTL", result.Variables["call_prefix"])
	}

	if _, mutated := variables["call_prefix"]; mutated {
		t.Error("Simulate wrote into the caller's variable map")
	}
}

func TestSimulateDefaultsTheInstantToNow(t *testing.T) {
	result, err := loadFixture(t).Simulate(Request{Destination: "100"})
	if err != nil {
		t.Fatalf("Simulate: %v", err)
	}

	if want := FormatWhen(time.Now()); result.Time != want {
		t.Errorf("time = %q, want the current wall clock %q", result.Time, want)
	}
}

func TestFormatWhenNumbersTheWeekdayLikeTheEngine(t *testing.T) {
	// 2026-03-01 is a Sunday and 2026-03-07 a Saturday.
	tests := []struct {
		day  int
		wday int
	}{
		{day: 1, wday: 1}, {day: 2, wday: 2}, {day: 6, wday: 6}, {day: 7, wday: 7},
	}

	for _, test := range tests {
		at := time.Date(2026, time.March, test.day, 23, 5, 0, 0, time.UTC)

		want := fmt.Sprintf("2026-03-%02dT23:05 wday=%d", test.day, test.wday)
		if got := FormatWhen(at); got != want {
			t.Errorf("FormatWhen = %q, want %q", got, want)
		}
	}
}

func TestParseWhenAcceptsBothSeparatorsAndBounds(t *testing.T) {
	for when, want := range map[string]string{
		whenInWindow:       "2026-03-02T10:00 wday=2",
		"2026-03-02 10:00": "2026-03-02T10:00 wday=2",
		"2026-12-31T23:59": "2026-12-31T23:59 wday=5",
		"2024-02-29T00:00": "2024-02-29T00:00 wday=5",
		"2027-01-01T00:00": "2027-01-01T00:00 wday=6",
	} {
		at, err := ParseWhen(when)
		if err != nil {
			t.Errorf("ParseWhen(%q): %v", when, err)

			continue
		}

		if got := FormatWhen(at); got != want {
			t.Errorf("FormatWhen(ParseWhen(%q)) = %q, want %q", when, got, want)
		}
	}
}

func TestTimeRanges(t *testing.T) {
	at, err := ParseWhen("2026-03-02T10:30")
	if err != nil {
		t.Fatalf("ParseWhen: %v", err)
	}

	tests := []struct {
		spec   string
		inside bool
	}{
		{spec: "10", inside: true},
		{spec: "9-17", inside: true},
		{spec: "9,10,11", inside: true},
		{spec: " 10 , 20 ", inside: true},
		{spec: "9-10", inside: true},
		{spec: "10-10", inside: true},
		{spec: "10,", inside: true},
		{spec: "11", inside: false},
		{spec: "11-20", inside: false},
		{spec: ",", inside: false},
		{spec: "", inside: false},
	}

	for _, test := range tests {
		inside, err := rangeContains(timeRange{field: fieldHour, spec: test.spec}, at)
		if err != nil || inside != test.inside {
			t.Errorf("hour %q contains 10:30 = %v, %v, want %v", test.spec, inside, err, test.inside)
		}
	}

	if inside, err := rangeContains(timeRange{field: fieldMonthDay, spec: "1"}, at); err != nil || inside {
		t.Errorf("mday 1 contains March 2nd = %v, %v, want false", inside, err)
	}

	if inside, err := rangeContains(timeRange{field: fieldMonth, spec: "3"}, at); err != nil || !inside {
		t.Errorf("mon 3 contains March = %v, %v, want true", inside, err)
	}

	if inside, err := rangeContains(timeRange{field: fieldMinute, spec: "30"}, at); err != nil || !inside {
		t.Errorf("minute 30 contains :30 = %v, %v, want true", inside, err)
	}
}

func TestResultJSONMatchesTheDocumentedShape(t *testing.T) {
	var out strings.Builder

	if err := simulateAt(t, loadFixture(t), "100", whenInWindow, nil).WriteJSON(&out); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}

	want := `{
  "destination": "100",
  "context": "default",
  "time": "2026-03-02T10:00 wday=2",
  "matched_extensions": [
    "plain-desk"
  ],
  "trace": [],
  "outcome": {
    "type": "bridge",
    "targets": [
      {
        "type": "extension",
        "target": "desk100"
      }
    ]
  },
  "variables": {}
}
`

	if out.String() != want {
		t.Errorf("JSON =\n%s\nwant\n%s", out.String(), want)
	}
}

func TestResultJSONKeepsTraceStepsNullsAndCapturePlaceholders(t *testing.T) {
	var out strings.Builder

	if err := simulateAt(t, loadFixture(t), "200", whenOutOfWindow, nil).WriteJSON(&out); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}

	for _, needle := range []string{
		`"application": "transfer",`, `"data": "300 XML default",`,
		`"note": "transfer -> 300 (context default)"`,
		`"type": "voicemail",`, `"mode": "default",`, `"box": "300"`,
	} {
		if !strings.Contains(out.String(), needle) {
			t.Errorf("JSON lacks %s:\n%s", needle, out.String())
		}
	}

	out.Reset()

	if err := simulateAt(t, loadFixture(t), "4930123456", whenInWindow, nil).WriteJSON(&out); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}

	if !strings.Contains(out.String(), `"number": "<dialed>"`) {
		t.Errorf("JSON escapes the dialled-number placeholder:\n%s", out.String())
	}

	out.Reset()

	if err := dialing(
		t,
		`<action application="voicemail" data="check default $${domain}"/>`,
		nil,
	).WriteJSON(&out); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}

	if !strings.Contains(out.String(), `"box": null`) {
		t.Errorf("JSON lacks the null box:\n%s", out.String())
	}
}

func TestExpandVariables(t *testing.T) {
	variables := map[string]string{"b": "x"}

	for text, want := range map[string]string{
		"a":                  "a",
		"${b}":               "x",
		"${unset}":           "",
		"${b}-${unset}":      "x-",
		"'$${hold}':":        "'$':",
		"${}":                "${}",
		"${b":                "${b",
		"a${b}${}c${unset}d": "ax${}cd",
	} {
		if got := expandVariables(text, variables); got != want {
			t.Errorf("expandVariables(%q) = %q, want %q", text, got, want)
		}
	}
}
