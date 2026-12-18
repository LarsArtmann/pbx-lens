package pbxhealth

import (
	"encoding/json/jsontext"
	"strings"
)

// ruleLine reports whether a line consists solely of "=" characters with at
// least four of them, so the parser can find the table body between rules.
func ruleLine(line string) bool {
	const minRuleLength = 4

	if len(line) < minRuleLength {
		return false
	}

	return strings.Trim(line, "=") == ""
}

// tableRows returns the lines between the first and the second rule line of
// the reply, so the summary line below the table is never parsed as a row.
func tableRows(reply string) []string {
	lines := strings.Split(reply, "\n")
	start := -1

	for i, line := range lines {
		if !ruleLine(line) {
			continue
		}

		if start < 0 {
			start = i

			continue
		}

		return lines[start+1 : i]
	}

	return nil
}

// StateEntry is one name and the state word its server reported.
type StateEntry struct {
	Name  string
	State string
}

// StateList is an ordered name-to-state list that keeps the server's order.
type StateList []StateEntry

// MarshalJSONTo writes the list as a JSON object preserving the server's
// order, which a map would lose.
func (list StateList) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := encoder.WriteToken(jsontext.BeginObject); err != nil {
		return err
	}

	for _, entry := range list {
		if err := encoder.WriteToken(jsontext.String(entry.Name)); err != nil {
			return err
		}

		if err := encoder.WriteToken(jsontext.String(entry.State)); err != nil {
			return err
		}
	}

	return encoder.WriteToken(jsontext.EndObject)
}

// ProfileStates parses the profile rows of a sofia status reply. It only
// reads the rows between the first and the second rule line, which avoids
// the summary-line defect of the Python parser that reported the trailing
// "1 profile 0 aliases" line as a profile named 1 in state aliases.
func ProfileStates(reply string) StateList {
	states := StateList{}

	for _, line := range tableRows(reply) {
		tokens := strings.Fields(line)
		if len(tokens) < 4 || tokens[1] != "profile" {
			continue
		}

		fields := strings.Fields(tokens[3])
		if len(fields) == 0 {
			continue
		}

		states = append(states, StateEntry{Name: tokens[0], State: fields[0]})
	}

	return states
}

// GatewayNames lists the gateways of a sofia status reply in reply order,
// detected by token position so tab-separated and space-separated rows
// behave the same, unlike the Python substring check.
func GatewayNames(reply string) []string {
	names := []string{}

	for _, line := range tableRows(reply) {
		tokens := strings.Fields(line)
		if len(tokens) >= 2 && tokens[1] == "gateway" {
			names = append(names, tokens[0])
		}
	}

	return names
}

// isASCIISpace reports whether a byte is one of the whitespace characters
// the Python \s class matches, including the vertical tab.
func isASCIISpace(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n', '\f', '\v':
		return true
	}

	return false
}

// GatewayState reads the state out of the reply to sofia status gateway
// <name> and falls back to UNKNOWN, because a reply without a state (such
// as "Invalid Gateway!") must still yield a card state.
func GatewayState(reply string) string {
	_, state, found := strings.Cut(reply, "State:")
	if !found {
		return "UNKNOWN"
	}

	// Only a whitespace byte right after the colon starts a state, as the
	// Python regex State:\s+(\S+) demands.
	if state == "" || !isASCIISpace(state[0]) {
		return "UNKNOWN"
	}

	tokens := strings.Fields(state)
	if len(tokens) == 0 {
		return "UNKNOWN"
	}

	return tokens[0]
}
