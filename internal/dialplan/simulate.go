package dialplan

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	errorfamily "github.com/larsartmann/go-error-family"
)

const (
	// MaxTransferDepth bounds how many transfers one simulated call follows
	// before the chain is reported as too deep.
	MaxTransferDepth = 8

	maxDestinationLength = 20

	destinationField = "destination_number"

	// dialledPlaceholder stands in for a bridge number the dialplan routes
	// through a regular-expression capture.
	dialledPlaceholder = "<dialed>"

	noExtensionMatched = "no extension matched"
	normalClearing     = "normal_clearing"

	transferContextIndex = 2

	notFound = -1
)

// Request is one dry-run: the dialled number, the state a real call would
// carry, and the instant its time conditions are evaluated at.
type Request struct {
	Destination string
	// Context is the entry context; empty picks the realistic one (see
	// Dialplan.EntryContext).
	Context string
	// Variables are the channel variables the call starts with.
	Variables map[string]string
	// At is the evaluation instant on the PBX's wall clock; only its date,
	// hour and minute are read. The zero value means now.
	At time.Time
	// IVRInput is the digit a caller presses at the first IVR menu ("" =
	// none).
	IVRInput string
}

// Result is where a dry-run ends: the last hop the call reached, every
// extension that applied, the steps reported on the way, the outcome, and
// the channel variables after the run (a set action's last write wins, like
// the engine's queued actions).
type Result struct {
	Destination       string            `json:"destination"`
	Context           string            `json:"context"`
	Time              string            `json:"time"`
	MatchedExtensions []string          `json:"matched_extensions"`
	Trace             []TraceEntry      `json:"trace"`
	Outcome           Outcome           `json:"outcome"`
	Variables         map[string]string `json:"variables"`
}

// DefaultTollAllow presets the channel variable the generated dialplan's
// toll-allowance conditions read when the caller sets none, matching what
// a real call carries.
const DefaultTollAllow = "domestic,local,international"

// SimulateInput is one operator's description of a dry-run as typed on any
// surface (the simulate verb, the /simulate page): the time as text (empty
// is now), the context by name (empty is the realistic one), the channel
// variables the call starts with, and the digit fed to the first IVR menu.
type SimulateInput struct {
	Destination string
	Context     string
	When        string
	Variables   map[string]string
	IVRInput    string
	// NoDefaultVariables leaves toll_allow unset when Variables names it
	// none; otherwise DefaultTollAllow is preset, as on a real call.
	NoDefaultVariables bool
}

// Request validates an input and turns it into the engine's request. A
// time of the wrong shape and a context the dialplan does not hold are
// operator input errors (lens.dialplan.bad_time, lens.dialplan.bad_context);
// the input's variable map is never written to.
func (d *Dialplan) Request(input SimulateInput) (Request, error) {
	variables := maps.Clone(input.Variables)
	if variables == nil {
		variables = map[string]string{}
	}

	if !input.NoDefaultVariables {
		if _, has := variables["toll_allow"]; !has {
			variables["toll_allow"] = DefaultTollAllow
		}
	}

	at := time.Now().UTC()

	if input.When != "" {
		parsed, err := ParseWhen(input.When)
		if err != nil {
			return Request{}, err
		}

		at = parsed
	}

	entryContext := input.Context
	if entryContext == "" {
		entryContext = d.EntryContext(input.Destination)
	}

	// An unknown context is an input mistake the operator must fix, so it
	// fails loudly instead of rendering a refused run.
	if !slices.Contains(d.Contexts(), entryContext) {
		return Request{}, errorfamily.NewRejection("lens.dialplan.bad_context", "unknown context "+entryContext).
			WithContext("context", entryContext).
			WithContext("contexts", strings.Join(d.Contexts(), ", "))
	}

	return Request{
		Destination: input.Destination,
		Context:     entryContext,
		Variables:   variables,
		At:          at,
		IVRInput:    input.IVRInput,
	}, nil
}

// Simulate runs one call through the dialplan. A destination outside the
// dialable alphabet (digits, +, * or #) is an input error.
func (d *Dialplan) Simulate(request Request) (*Result, error) {
	if !isDialable(request.Destination) {
		return nil, errorfamily.NewRejection(
			codeBadDestination, "destination must be 1 to 20 characters: digits, +, * or #",
		)
	}

	at := request.At
	if at.IsZero() {
		at = time.Now()
	}

	entry := hop{destination: request.Destination, context: request.Context}
	if entry.context == "" {
		entry.context = d.EntryContext(request.Destination)
	}

	variables := maps.Clone(request.Variables)
	if variables == nil {
		variables = map[string]string{}
	}

	walked := &call{
		dialplan:  d,
		variables: variables,
		at:        at,
		ivrInput:  request.IVRInput,
		last:      entry,
		matched:   []string{},
		trace:     []TraceEntry{},
	}
	if err := walked.walk(entry); err != nil {
		return nil, err
	}

	return walked.result(), nil
}

// hop is the destination and context a call is being routed through.
type hop struct {
	destination string
	context     string
}

// call is one simulated call's mutable state; every action interpreter
// method reads and writes it.
type call struct {
	dialplan  *Dialplan
	variables map[string]string
	at        time.Time
	ivrInput  string

	// transfers is the number of hops the call has taken so far.
	transfers int
	last      hop
	matched   []string
	trace     []TraceEntry
	// outcome is nil until an action ends the call.
	outcome Outcome
	// next is the transfer the current extension handed the call to; nil
	// while the call stays in its context.
	next *hop
}

// settled reports whether the walk must leave the current extension: a
// transfer took the call on, or an action ended it.
func (c *call) settled() bool {
	return c.next != nil || c.outcome != nil
}

// walk routes the call hop by hop: each hop runs the first extension whose
// actions apply, a transfer starts the next hop, and anything else ends
// the walk. A context the dialplan does not declare is a routing fact to
// report, not an input error.
func (c *call) walk(entry hop) error {
	current := entry

	for c.outcome == nil {
		c.last = current

		extensions, known := c.dialplan.contexts[current.context]
		if !known {
			c.outcome = OutcomeError{Detail: "unknown context " + current.context}

			break
		}

		c.next = nil
		if err := c.hunt(extensions, current.destination); err != nil {
			return err
		}

		if c.next == nil {
			if c.outcome == nil {
				c.outcome = OutcomeUnallocated{Detail: noExtensionMatched}
			}

			break
		}

		c.transfers++
		current = *c.next
	}

	return nil
}

// hunt applies the extensions of one context in order and stops at the
// first whose actions transfer the call or end it. An extension whose
// actions leave the call untouched lets the hunt go on.
func (c *call) hunt(extensions []extension, destination string) error {
	for _, entry := range extensions {
		actions, err := entry.match(destination, c.variables, c.at)
		if err != nil {
			return err
		}

		if len(actions) == 0 {
			continue
		}

		c.matched = append(c.matched, entry.name)

		if err := c.perform(actions); err != nil {
			return err
		}

		if c.settled() {
			return nil
		}
	}

	return nil
}

// perform runs an extension's collected actions in order and stops at the
// first that transfers the call or ends it.
func (c *call) perform(actions []action) error {
	for _, step := range actions {
		if err := c.apply(step); err != nil {
			return err
		}

		if c.settled() {
			return nil
		}
	}

	return nil
}

// apply interprets one action: a transfer hands the call on, a set changes
// a channel variable, a curl records a webhook step, and anything else
// settles the call.
func (c *call) apply(step action) error {
	switch step.application {
	case "transfer":
		c.transfer(step.data)
	case "set":
		name, value, _ := strings.Cut(step.data, "=")
		c.variables[name] = expandVariables(value, c.variables)
	case "curl":
		c.trace = append(c.trace, TraceCurl{Target: firstWord(step.data)})
	default:
		return c.settle(step)
	}

	return nil
}

// settle interprets the application that ends the walk. Applications that
// leave the call untouched (answer, sleep, recording) end nothing; park is
// reported because nothing after it runs on the caller's leg.
func (c *call) settle(step action) error {
	if step.isTransparent() {
		return nil
	}

	switch step.application {
	case "bridge":
		c.outcome = OutcomeBridge{Targets: bridgeTargets(step.data)}
	case "voicemail":
		outcome, err := voicemailOutcome(step.data)
		if err != nil {
			return err
		}

		c.outcome = outcome
	case "rxfax":
		c.outcome = OutcomeFax{File: step.data}
	case "ivr":
		c.outcome = ivrOutcome(step.data, c.ivrInput)
	case "hangup":
		c.outcome = OutcomeHangup{Cause: hangupCause(step.data)}
	case "echo":
		c.outcome = OutcomeEcho{}
	case "conference":
		c.outcome = OutcomeConference{Room: conferenceRoom(step.data)}
	case "park":
		c.trace = append(c.trace, TracePark{})
		c.outcome = OutcomeParked{}
	default:
		return errorfamily.NewCorruption(
			codeUnsupported, "unsupported dialplan application "+strconv.Quote(step.application),
		)
	}

	return nil
}

// transfer reads "destination XML context" and records the step. The
// context is the dialplan's default unless the action names a declared
// one. Past the depth bound the chain is reported instead of followed.
func (c *call) transfer(data string) {
	parts := strings.Fields(data)
	if len(parts) == 0 {
		c.outcome = OutcomeError{Detail: "a transfer action names no destination"}

		return
	}

	next := hop{destination: parts[0], context: defaultContext}
	if len(parts) > transferContextIndex {
		if _, declared := c.dialplan.contexts[parts[transferContextIndex]]; declared {
			next.context = parts[transferContextIndex]
		}
	}

	c.trace = append(c.trace, TraceTransfer{
		Data: data,
		Note: fmt.Sprintf("transfer -> %s (context %s)", next.destination, next.context),
	})

	if c.transfers >= MaxTransferDepth {
		c.outcome = OutcomeError{Detail: "transfer chain too deep"}

		return
	}

	c.next = new(next)
}

// bridgeTargets reads a bridge's data: "|" separates serial gateway
// failover and "," the legs rung at once.
func bridgeTargets(data string) []Target {
	targets := []Target{}

	for group := range strings.SplitSeq(data, "|") {
		for member := range strings.SplitSeq(group, ",") {
			switch member = strings.TrimSpace(member); {
			case strings.HasPrefix(member, "user/"):
				targets = append(targets, TargetExtension{Number: strings.TrimPrefix(member, "user/")})
			case strings.HasPrefix(member, "sofia/gateway/"):
				targets = append(targets, pstnTarget(member))
			case member != "":
				targets = append(targets, TargetRaw{DialString: member})
			}
		}
	}

	return targets
}

// pstnTarget reads "sofia/gateway/<gateway>/<number>".
func pstnTarget(member string) TargetPSTN {
	gateway, number, _ := strings.Cut(strings.TrimPrefix(member, "sofia/gateway/"), "/")
	if strings.Contains(number, "$") {
		number = dialledPlaceholder
	}

	return TargetPSTN{Gateway: gateway, Number: number}
}

// voicemailOutcome reads "profile domain <box>" (deposit) or "check
// profile domain"; the box is the trailing number, when there is one.
func voicemailOutcome(data string) (OutcomeVoicemail, error) {
	parts := strings.Fields(data)
	if len(parts) == 0 {
		return OutcomeVoicemail{}, errorfamily.NewCorruption(codeUnsupported, "a voicemail action names no profile")
	}

	outcome := OutcomeVoicemail{Mode: parts[0]}

	if last := parts[len(parts)-1]; isDigits(last) {
		outcome.Box = new(last)
	}

	return outcome, nil
}

// ivrOutcome reads the menu name and reports the fed digit; the menu's
// entries live in ivr.conf.xml, outside the dialplan, so the walk cannot
// follow them.
func ivrOutcome(data, ivrInput string) OutcomeIVR {
	outcome := OutcomeIVR{Menu: strings.TrimSpace(data)}
	if ivrInput == "" {
		return outcome
	}

	key, _, _ := strings.Cut(ivrInput, ",")

	outcome.Input = new(key)

	return outcome
}

func hangupCause(data string) string {
	if data == "" {
		return normalClearing
	}

	return data
}

// conferenceRoom reads the room out of "<room>+<pin>@<profile>".
func conferenceRoom(data string) string {
	room, _, _ := strings.Cut(data, "@")
	room, _, _ = strings.Cut(room, "+")

	return room
}

func firstWord(data string) string {
	if parts := strings.Fields(data); len(parts) > 0 {
		return parts[0]
	}

	return ""
}

// expandVariables replaces ${name} references with the call's channel
// variables, expanding an unset name to the empty string as the engine does
// when it executes a set action.
func expandVariables(text string, variables map[string]string) string {
	const opening, closing = "${", "}"

	var expanded strings.Builder

	for {
		start := strings.Index(text, opening)
		if start == -1 {
			break
		}

		nameStart := start + len(opening)
		nameEnd := strings.Index(text[nameStart:], closing)

		if nameEnd == notFound {
			expanded.WriteString(text)

			return expanded.String()
		}

		if nameEnd == 0 {
			expanded.WriteString(text[:nameStart])
			text = text[nameStart:]

			continue
		}

		expanded.WriteString(text[:start])
		expanded.WriteString(variables[text[nameStart:nameStart+nameEnd]])
		text = text[nameStart+nameEnd+len(closing):]
	}

	expanded.WriteString(text)

	return expanded.String()
}

func (c *call) result() *Result {
	return &Result{
		Destination:       c.last.destination,
		Context:           c.last.context,
		Time:              FormatWhen(c.at),
		MatchedExtensions: c.matched,
		Trace:             c.trace,
		Outcome:           c.outcome,
		Variables:         c.variables,
	}
}

// WriteJSON renders the result as indented JSON.
func (r *Result) WriteJSON(out io.Writer) error {
	return json.MarshalEncode(jsontext.NewEncoder(out, jsontext.WithIndent("  ")), r)
}

func isDialable(destination string) bool {
	if destination == "" || len(destination) > maxDestinationLength {
		return false
	}

	for _, char := range destination {
		if !strings.ContainsRune("0123456789+*#", char) {
			return false
		}
	}

	return true
}
