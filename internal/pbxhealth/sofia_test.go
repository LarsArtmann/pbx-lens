package pbxhealth

import (
	"encoding/json"
	"testing"

	"github.com/larsartmann/pbx-lens/internal/pbxhealth/pbxhealthtest"
)

// TestProfileStatesReadsTheCapturedReply pins the profile parser to the
// captured sofia status reply and proves the summary line below the table
// never becomes a profile named 1 in state aliases.
func TestProfileStatesReadsTheCapturedReply(t *testing.T) {
	_, peer := pbxhealthtest.StartCapture(t, "esl-auth-exchange.json")

	states := ProfileStates(peer.ReplyBody("api sofia status"))

	if len(states) != 1 {
		t.Fatalf("len(states) = %d, want 1", len(states))
	}

	if states[0].Name != "internal" {
		t.Errorf("states[0].Name = %q, want internal", states[0].Name)
	}

	if states[0].State != "RUNNING" {
		t.Errorf("states[0].State = %q, want RUNNING", states[0].State)
	}

	for _, entry := range states {
		if entry.Name == "1" {
			t.Errorf("summary line became a profile named 1 in state %q", entry.State)
		}
	}
}

// TestProfileStatesKeepsReplyOrderAndTheFirstStateToken proves the parser
// keeps the reply order of the profile rows and takes only the first token
// of a state such as RUNNING (0).
//
// Stub (no wire capture): a sofia status reply with two profile rows, one
// external in RUNNING (0) and one internal in FAIL_WAIT, transcribed from
// the test-stub section C of pbxhealth-spec.md.
func TestProfileStatesKeepsReplyOrderAndTheFirstStateToken(t *testing.T) {
	reply := "===========================\n" +
		"external      profile  5060  RUNNING (0)\n" +
		"internal      profile  5060  FAIL_WAIT\n" +
		"===========================\n" +
		"2 profiles 0 aliases\n"

	states := ProfileStates(reply)

	if len(states) != 2 {
		t.Fatalf("len(states) = %d, want 2", len(states))
	}

	if states[0] != (StateEntry{Name: "external", State: "RUNNING"}) {
		t.Errorf("states[0] = %v, want external RUNNING", states[0])
	}

	if states[1] != (StateEntry{Name: "internal", State: "FAIL_WAIT"}) {
		t.Errorf("states[1] = %v, want internal FAIL_WAIT", states[1])
	}
}

// TestProfileStatesHandlesRepliesWithoutATable proves a reply without a
// table still yields a usable, non-nil empty list.
//
// Stub (no wire capture): an empty body and a body of prose only, the two
// degenerate sofia status answers modelled in the test-stub section C of
// pbxhealth-spec.md.
func TestProfileStatesHandlesRepliesWithoutATable(t *testing.T) {
	if states := ProfileStates(""); states == nil {
		t.Errorf("ProfileStates(\"\") = nil, want a non-nil empty list")
	}

	if states := ProfileStates("Invalid Gateway!\n"); states == nil {
		t.Errorf("reply without rule lines gave nil, want a non-nil empty list")
	} else if len(states) != 0 {
		t.Errorf("reply without rule lines gave %d entries, want 0", len(states))
	}
}

// TestGatewayNamesFindsRowsByTokenPosition proves gateway rows are found by
// token position, so tab-separated and space-separated rows behave the same
// and the reply order of several rows is kept.
//
// Stub (no wire capture): sofia status replies with gateway rows, one
// TAB-separated, one space-separated, one with two rows, transcribed from
// the test-stub section C of pbxhealth-spec.md.
func TestGatewayNamesFindsRowsByTokenPosition(t *testing.T) {
	tabRow := "===========================\n" +
		"demo-gw\tgateway\tsip:demo@example.org\tREGED\n" +
		"===========================\n"

	if names := GatewayNames(tabRow); len(names) != 1 || names[0] != "demo-gw" {
		t.Errorf("GatewayNames(tab row) = %v, want [demo-gw]", names)
	}

	spaceRow := "===========================\n" +
		"demo-gw gateway sip:demo@example.org REGED\n" +
		"===========================\n"

	if names := GatewayNames(spaceRow); len(names) != 1 || names[0] != "demo-gw" {
		t.Errorf("GatewayNames(space row) = %v, want [demo-gw]", names)
	}

	twoRows := "===========================\n" +
		"demo-gw\tgateway\tsip:demo@example.org\tREGED\n" +
		"backup-gw\tgateway\tsip:backup@example.org\tNOREG\n" +
		"===========================\n"

	names := GatewayNames(twoRows)
	if len(names) != 2 || names[0] != "demo-gw" || names[1] != "backup-gw" {
		t.Errorf("GatewayNames(two rows) = %v, want [demo-gw backup-gw]", names)
	}

	_, peer := pbxhealthtest.StartCapture(t, "esl-auth-exchange.json")

	captured := GatewayNames(peer.ReplyBody("api sofia status"))
	if captured == nil {
		t.Errorf("GatewayNames(captured reply) = nil, want a non-nil empty slice")
	}

	if len(captured) != 0 {
		t.Errorf("GatewayNames(captured reply) = %v, want no gateway row", captured)
	}
}

// TestGatewayStateReadsTheFirstState proves the gateway state parser reads
// the first State line and falls back to UNKNOWN for replies without a
// whitespace-terminated state.
//
// Stub (no wire capture): bodies of sofia status gateway <name> for a
// gateway that exists, transcribed from the test-stub section C of
// pbxhealth-spec.md; only Invalid Gateway! is captured.
func TestGatewayStateReadsTheFirstState(t *testing.T) {
	if got := GatewayState("State: REGED\n"); got != "REGED" {
		t.Errorf("GatewayState(State: REGED) = %q, want REGED", got)
	}

	if got := GatewayState("State:\t\tFAIL_WAIT\n"); got != "FAIL_WAIT" {
		t.Errorf("GatewayState(State with tabs) = %q, want FAIL_WAIT", got)
	}

	if got := GatewayState("Ping-Status:\tUNKNOWN\nState:\t\tNOREG\n"); got != "NOREG" {
		t.Errorf("GatewayState(reply with Ping-Status first) = %q, want NOREG", got)
	}

	if got := GatewayState("State: REGED\nState: NOREG\n"); got != "REGED" {
		t.Errorf("GatewayState(reply with two State lines) = %q, want the first REGED", got)
	}

	if got := GatewayState("Invalid Gateway!\n"); got != "UNKNOWN" {
		t.Errorf("GatewayState(Invalid Gateway!) = %q, want UNKNOWN", got)
	}

	if got := GatewayState("State:REGED\n"); got != "UNKNOWN" {
		t.Errorf("GatewayState(State:REGED without whitespace) = %q, want UNKNOWN", got)
	}

	if got := GatewayState("State:\n"); got != "UNKNOWN" {
		t.Errorf("GatewayState(State: without a state) = %q, want UNKNOWN", got)
	}

	if got := GatewayState(""); got != "UNKNOWN" {
		t.Errorf("GatewayState(empty string) = %q, want UNKNOWN", got)
	}

	_, peer := pbxhealthtest.StartCapture(t, "esl-auth-exchange.json")

	if got := GatewayState(peer.ReplyBody("api sofia status gateway nope")); got != "UNKNOWN" {
		t.Errorf("GatewayState(captured Invalid Gateway!) = %q, want UNKNOWN", got)
	}
}

// wrappingHost is a JSON object with one StateList field, so the test can
// prove encoding/json/v2 honours MarshalJSONTo on a struct field.
type wrappingHost struct {
	Profiles StateList `json:"profiles"`
}

// TestStateListMarshalsAnOrderedObject proves MarshalJSONTo writes the list
// as a JSON object in reply order, including on a struct field.
func TestStateListMarshalsAnOrderedObject(t *testing.T) {
	list := StateList{{Name: "internal", State: "RUNNING"}, {Name: "1", State: "aliases"}}

	encoded, err := json.Marshal(list)
	if err != nil {
		t.Fatalf("marshal list: %v", err)
	}

	if string(encoded) != `{"internal":"RUNNING","1":"aliases"}` {
		t.Errorf("marshal list = %s, want the entries in reply order", encoded)
	}

	emptyEncoded, err := json.Marshal(StateList{})
	if err != nil {
		t.Fatalf("marshal empty list: %v", err)
	}

	if string(emptyEncoded) != `{}` {
		t.Errorf("marshal empty list = %s, want {}", emptyEncoded)
	}

	hostEncoded, err := json.Marshal(wrappingHost{Profiles: StateList{{Name: "internal", State: "RUNNING"}}})
	if err != nil {
		t.Fatalf("marshal host: %v", err)
	}

	if string(hostEncoded) != `{"profiles":{"internal":"RUNNING"}}` {
		t.Errorf("marshal host = %s, want the StateList field to honour MarshalJSONTo", hostEncoded)
	}
}

// TestProfileStatesKeepsOneEntryPerProfileName proves a profile FreeSWITCH
// lists once per binding becomes one entry, in first-row order.
//
// Capture: `fs_cli -x 'sofia status'` inside the telephony stack's lens VM
// suite on 2026-12-19 (FreeSWITCH 1.11.1); the internal profile answers on
// its SIP port and again on its TLS port.
func TestProfileStatesKeepsOneEntryPerProfileName(t *testing.T) {
	reply := "                     Name      Type                                       Data      State\n" +
		"=================================================================================================\n" +
		"                 external   profile               sip:mod_sofia@10.0.2.15:5080      RUNNING (0)\n" +
		"                 internal   profile               sip:mod_sofia@10.0.2.15:5060      RUNNING (0)\n" +
		"                 internal   profile               sip:mod_sofia@10.0.2.15:5061      RUNNING (0) (TLS)\n" +
		"=================================================================================================\n" +
		"2 profiles 0 aliases\n"

	states := ProfileStates(reply)

	if len(states) != 2 {
		t.Fatalf("len(states) = %d, want 2, one per profile name", len(states))
	}

	if states[0] != (StateEntry{Name: "external", State: "RUNNING"}) {
		t.Errorf("states[0] = %v, want external RUNNING", states[0])
	}

	if states[1] != (StateEntry{Name: "internal", State: "RUNNING"}) {
		t.Errorf("states[1] = %v, want internal RUNNING", states[1])
	}
}

// TestProfileStatesLetsTheUnhappiestBindingWin proves that when the rows of
// one profile disagree the entry carries the state that is not RUNNING, so
// the card reads degraded instead of hiding a dead binding.
//
// Stub (no wire capture): the captured reply above with the TLS binding of
// the internal profile in FAIL_WAIT.
func TestProfileStatesLetsTheUnhappiestBindingWin(t *testing.T) {
	reply := "=================================================================================================\n" +
		"                 internal   profile               sip:mod_sofia@10.0.2.15:5060      RUNNING (0)\n" +
		"                 internal   profile               sip:mod_sofia@10.0.2.15:5061      FAIL_WAIT (0) (TLS)\n" +
		"=================================================================================================\n"

	states := ProfileStates(reply)

	if len(states) != 1 {
		t.Fatalf("len(states) = %d, want 1", len(states))
	}

	if states[0] != (StateEntry{Name: "internal", State: "FAIL_WAIT"}) {
		t.Errorf("states[0] = %v, want internal FAIL_WAIT", states[0])
	}
}

// TestStateListMarshalsEveryNameOnce proves a repeated name never becomes
// a duplicate member, which encoding/json/v2 refuses: the later entry is
// written under a numbered name and the whole encode succeeds.
func TestStateListMarshalsEveryNameOnce(t *testing.T) {
	list := StateList{
		{Name: "internal", State: "RUNNING"},
		{Name: "external", State: "RUNNING"},
		{Name: "internal", State: "FAIL_WAIT"},
	}

	encoded, err := json.Marshal(list)
	if err != nil {
		t.Fatalf("marshal list with a repeated name: %v", err)
	}

	if string(encoded) != `{"internal":"RUNNING","external":"RUNNING","internal (2)":"FAIL_WAIT"}` {
		t.Errorf("marshal list = %s, want the repeated name under a numbered member", encoded)
	}
}
