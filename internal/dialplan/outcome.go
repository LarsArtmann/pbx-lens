package dialplan

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
)

// Outcome is where a simulated call ends; the concrete type is the kind of
// ending, and every kind serialises as a JSON object whose first member is
// that kind ("type").

type Outcome interface {
	isOutcome()
}

// OutcomeBridge rings one or more legs; the call ends when they answer.

type OutcomeBridge struct {
	Targets []Target
}

// OutcomeVoicemail is a call the voicemail application takes: Mode is the
// profile ("default" to deposit, "check" to listen) and Box the mailbox, or
// nil when the action named none.

type OutcomeVoicemail struct {
	Mode string
	Box  *string
}

// OutcomeFax is a call that receives a fax into File.

type OutcomeFax struct {
	File string
}

// OutcomeIVR is a call parked in a menu; Input is the digit the caller
// presses at it, or nil when none was fed.

type OutcomeIVR struct {
	Menu  string
	Input *string
}

// OutcomeHangup is a call the dialplan rejects with a cause.

type OutcomeHangup struct {
	Cause string
}

// OutcomeEcho is a call the echo test answers.

type OutcomeEcho struct{}

// OutcomeConference is a call joining a room.

type OutcomeConference struct {
	Room string
}

// OutcomeParked is a call the dialplan parks for another party to pick up;
// nothing after the park runs on the caller's leg.

type OutcomeParked struct{}

// OutcomeUnallocated is a number the dialplan has no route for.

type OutcomeUnallocated struct {
	Detail string
}

// OutcomeError is a call the simulator could not settle (an unknown context,
// a transfer chain past the depth bound).

type OutcomeError struct {
	Detail string
}

type Target interface {
	isTarget()
}

// TargetExtension is an internal extension ("user/<number>").

type TargetExtension struct {
	Number string
}

// TargetPSTN is an outbound leg through a gateway; Number is the dialled
// number when the dialplan routed it through a regular-expression capture.

type TargetPSTN struct {
	Gateway string
	Number  string
}

// TargetRaw is a dial string in a form the simulator does not read.

type TargetRaw struct {
	DialString string
}

type TraceEntry interface {
	isTraceEntry()
}

// TraceTransfer hands the call to another extension and context.

type TraceTransfer struct {
	Data string
	Note string
}

// TraceCurl posts to a webhook (the ring-while-closed hook) and continues.

type TraceCurl struct {
	Target string
}

// TracePark parks the call.

type TracePark struct{}

func (OutcomeBridge) isOutcome() {}

func (OutcomeVoicemail) isOutcome() {}

func (OutcomeFax) isOutcome() {}

func (OutcomeIVR) isOutcome() {}

func (OutcomeHangup) isOutcome() {}

func (OutcomeEcho) isOutcome() {}

func (OutcomeConference) isOutcome() {}

func (OutcomeParked) isOutcome() {}

func (OutcomeUnallocated) isOutcome() {}

func (OutcomeError) isOutcome() {}

// Target is one leg a bridge rings.

func (TargetExtension) isTarget() {}

func (TargetPSTN) isTarget() {}

func (TargetRaw) isTarget() {}

// TraceEntry is a step the engine takes on the caller's leg that the
// simulator reports in order without ending the call.

func (TraceTransfer) isTraceEntry() {}

func (TraceCurl) isTraceEntry() {}

func (TracePark) isTraceEntry() {}

func (o OutcomeBridge) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Type    string   `json:"type"`
		Targets []Target `json:"targets"`
	}{Type: "bridge", Targets: o.Targets})
}

func (o OutcomeVoicemail) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Type string  `json:"type"`
		Mode string  `json:"mode"`
		Box  *string `json:"box"`
	}{Type: "voicemail", Mode: o.Mode, Box: o.Box})
}

func (o OutcomeFax) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Type string `json:"type"`
		File string `json:"file"`
	}{Type: "fax", File: o.File})
}

func (o OutcomeIVR) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Type  string  `json:"type"`
		Menu  string  `json:"menu"`
		Input *string `json:"input,omitzero"`
	}{Type: "ivr", Menu: o.Menu, Input: o.Input})
}

func (o OutcomeHangup) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Type  string `json:"type"`
		Cause string `json:"cause"`
	}{Type: "hangup", Cause: o.Cause})
}

func (OutcomeEcho) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Type string `json:"type"`
	}{Type: "echo"})
}

func (o OutcomeConference) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Type string `json:"type"`
		Room string `json:"room"`
	}{Type: "conference", Room: o.Room})
}

func (OutcomeParked) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Type string `json:"type"`
	}{Type: "parked"})
}

func (o OutcomeUnallocated) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Type   string `json:"type"`
		Detail string `json:"detail"`
	}{Type: "unallocated", Detail: o.Detail})
}

func (o OutcomeError) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Type   string `json:"type"`
		Detail string `json:"detail"`
	}{Type: "error", Detail: o.Detail})
}

func (t TargetExtension) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Type   string `json:"type"`
		Number string `json:"target"`
	}{Type: "extension", Number: t.Number})
}

func (t TargetPSTN) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Type    string `json:"type"`
		Gateway string `json:"gateway"`
		Number  string `json:"number"`
	}{Type: "pstn", Gateway: t.Gateway, Number: t.Number})
}

func (t TargetRaw) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Type       string `json:"type"`
		DialString string `json:"dial_string"`
	}{Type: "raw", DialString: t.DialString})
}

func (t TraceTransfer) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Type     string `json:"application"`
		Data     string `json:"data"`
		Transfer string `json:"note"`
	}{Type: "transfer", Data: t.Data, Transfer: t.Note})
}

func (t TraceCurl) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Type     string `json:"application"`
		Endpoint string `json:"target"`
		Effect   string `json:"effect"`
	}{Type: "curl", Endpoint: t.Target, Effect: "webhook"})
}

func (TracePark) MarshalJSONTo(enc *jsontext.Encoder) error {
	return json.MarshalEncode(enc, struct {
		Type   string `json:"application"`
		Effect string `json:"effect"`
	}{Type: "park", Effect: "parked"})
}
