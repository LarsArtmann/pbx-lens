// Package dialplan dry-runs a generated FreeSWITCH dialplan offline: it
// answers "what happens to a call to X at time T" (which extensions match,
// which actions run, where the call ends up) without a running PBX.
//
// The semantics mirror mod_dialplan_xml's parse-time evaluation. A whole
// extension is decided before any action runs: its conditions are walked in
// document order, a passing condition contributes its actions and a failing
// one its anti-actions, and the break rule decides whether the walk stops
// there (on-false is the default, on-true stops after a pass). The first
// extension whose collected actions settle the call wins.
//
// Two error classes ride every surface. An input error is the operator's to
// fix (an impossible date, a bad destination) and is a Rejection in
// error-family terms; everything else means the simulator cannot model the
// dialplan it was handed. IsInputError tells them apart.
package dialplan

import (
	"encoding/xml"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	errorfamily "github.com/larsartmann/go-error-family"
)

// Error codes. bad_destination and bad_time are input errors; invalid and
// unsupported mean the dialplan itself is unreadable or beyond the simulator.
const (
	codeBadDestination = "lens.dialplan.bad_destination"
	codeBadWhen        = "lens.dialplan.bad_time"
	codeInvalid        = "lens.dialplan.invalid"
	codeUnsupported    = "lens.dialplan.unsupported"
)

const (
	dialplanFileSuffix = ".xml"

	defaultContext = "default"
	publicContext  = "public"

	unnamedExtension = "<unnamed>"
)

// IsInputError reports whether err is an operator-fixable input problem (a
// bad destination or an impossible date) rather than a dialplan the
// simulator cannot model.
func IsInputError(err error) bool {
	classified, ok := errors.AsType[errorfamily.Classified](err)

	return ok && classified.ErrorFamily() == errorfamily.Rejection
}

// Dialplan is a loaded FreeSWITCH dialplan: every context with its
// extensions in document order. A context that a later file declares again
// replaces the earlier one whole, exactly as FreeSWITCH merges dialplan
// directories.
type Dialplan struct {
	contexts map[string][]extension
}

// Load reads every *.xml dialplan file under dir (name-sorted, the order of
// FreeSWITCH's own directory walk) and merges their contexts.
func Load(dir string) (*Dialplan, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, errorfamily.WrapRejection(err, codeInvalid, "cannot read the dialplan directory "+dir)
	}

	paths := dialplanFiles(dir, entries)
	if len(paths) == 0 {
		return nil, errorfamily.NewRejection(codeInvalid, "no dialplan XML found under "+dir)
	}

	merged := &Dialplan{contexts: map[string][]extension{}}

	for _, path := range paths {
		loaded, err := loadFile(path)
		if err != nil {
			return nil, err
		}

		maps.Copy(merged.contexts, loaded.contexts)
	}

	return merged, nil
}

func dialplanFiles(dir string, entries []os.DirEntry) []string {
	paths := make([]string, 0, len(entries))

	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), dialplanFileSuffix) {
			paths = append(paths, filepath.Join(dir, entry.Name()))
		}
	}

	return paths
}

func loadFile(path string) (*Dialplan, error) {
	document, err := os.ReadFile(path)
	if err != nil {
		return nil, errorfamily.WrapInfrastructure(
			err,
			codeInvalid,
			"reading a dialplan file failed: "+filepath.Base(path),
		)
	}

	loaded, err := Parse(strings.NewReader(string(document)))
	if err != nil {
		return nil, errorfamily.WrapCorruption(err, codeInvalid, filepath.Base(path))
	}

	return loaded, nil
}

// Parse reads one dialplan document and returns its contexts. A context
// without a name is a broken dialplan, not an empty one.
func Parse(reader io.Reader) (*Dialplan, error) {
	decoder := xml.NewDecoder(reader)
	parsed := &Dialplan{contexts: map[string][]extension{}}

	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, errorfamily.WrapCorruption(err, codeInvalid, "parsing the dialplan XML failed")
		}

		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "context" {
			continue
		}

		if err := parseContext(decoder, start, parsed); err != nil {
			return nil, err
		}
	}

	return parsed, nil
}

func parseContext(decoder *xml.Decoder, start xml.StartElement, into *Dialplan) error {
	var raw xmlContext
	if err := decoder.DecodeElement(&raw, &start); err != nil {
		return errorfamily.WrapCorruption(err, codeInvalid, "parsing a dialplan context failed")
	}

	if raw.Name == "" {
		return errorfamily.NewCorruption(codeInvalid, "a dialplan context has no name")
	}

	built, err := buildExtensions(raw.Extensions)
	if err != nil {
		return err
	}

	into.contexts[raw.Name] = built

	return nil
}

// Contexts lists the context names, sorted.
func (d *Dialplan) Contexts() []string {
	return slices.Sorted(maps.Keys(d.contexts))
}

// InboundDIDs lists the numbers the public context serves as direct inward
// dialling, read off its conditions' expressions, sorted.
func (d *Dialplan) InboundDIDs() []string {
	dids := []string{}

	for _, entry := range d.contexts[publicContext] {
		for _, cond := range entry.conditions {
			if did, ok := didFromExpression(cond.expression()); ok {
				dids = append(dids, did)
			}
		}
	}

	slices.Sort(dids)

	return slices.Compact(dids)
}

// EntryContext picks the realistic entry context for a dialed number: the
// numbers the public context serves as direct inward dialling arrive on the
// trunk (public); a feature code, and anything else, is what an internal
// phone dials (default).
func (d *Dialplan) EntryContext(destination string) string {
	if strings.ContainsAny(destination, "*#") {
		return defaultContext
	}

	if slices.Contains(d.InboundDIDs(), strings.TrimLeft(destination, "+")) {
		return publicContext
	}

	return defaultContext
}

type extension struct {
	name       string
	conditions []condition
}

// condition is one <condition> element: what it tests, when its verdict
// stops the extension's walk, and the actions each verdict contributes.
type condition struct {
	test        test
	stop        stopRule
	actions     []action
	antiActions []action
}

func (c condition) expression() string {
	if field, ok := c.test.(*fieldTest); ok {
		return field.expression
	}

	return ""
}

// match returns the actions a call to destination collects from this
// extension; none means the extension does not apply to the call.
func (e extension) match(destination string, variables map[string]string, at time.Time) ([]action, error) {
	collected := []action{}

	for _, cond := range e.conditions {
		passed, err := cond.test.matches(destination, variables, at)
		if err != nil {
			return nil, err
		}

		if passed {
			collected = append(collected, cond.actions...)
		} else {
			collected = append(collected, cond.antiActions...)
		}

		if cond.stop.stops(passed) {
			break
		}
	}

	return collected, nil
}

// test decides whether a condition passes.
type test interface {
	matches(destination string, variables map[string]string, at time.Time) (bool, error)
}

// fieldTest is a field + expression condition: a regular expression over
// the dialled number ("destination_number") or a channel variable. Without
// an expression, or when the variable is not set, it never passes.
type fieldTest struct {
	name       string
	expression string
	match      *regexp.Regexp
	matchErr   error
}

func newFieldTest(field, expression string, hasExpression bool) *fieldTest {
	built := &fieldTest{name: strings.Trim(field, "${}"), expression: expression}

	if !hasExpression {
		return built
	}

	built.match, built.matchErr = regexp.Compile(expression)

	return built
}

func (f *fieldTest) matches(destination string, variables map[string]string, _ time.Time) (bool, error) {
	if f.matchErr != nil {
		return false, errorfamily.WrapCorruption(
			f.matchErr,
			codeUnsupported,
			"dialplan expression "+strconv.Quote(f.expression)+" is not a regular expression",
		)
	}

	subject, set := variables[f.name]
	if f.name == destinationField {
		subject, set = destination, true
	}

	if !set || f.match == nil {
		return false, nil
	}

	return f.match.MatchString(subject), nil
}

// timeTest is an attribute time condition: every range must contain the
// evaluation instant. One that carries an engine attribute the simulator
// does not evaluate is refused, never guessed.
type timeTest struct {
	ranges     []timeRange
	unmodelled []string
}

// timeRange is one date-time attribute with its range specification.
type timeRange struct {
	field timeField
	spec  string
}

func (t timeTest) matches(_ string, _ map[string]string, at time.Time) (bool, error) {
	if len(t.unmodelled) > 0 {
		return false, errorfamily.NewCorruption(
			codeUnsupported,
			"time condition attribute "+strconv.Quote(t.unmodelled[0])+" is not modelled by the simulator",
		)
	}

	for _, span := range t.ranges {
		inside, err := rangeContains(span, at)
		if err != nil {
			return false, err
		}

		if !inside {
			return false, nil
		}
	}

	return true, nil
}

type stopRule uint8

const (
	stopOnMiss stopRule = iota
	stopOnHit
	stopAlways
	stopNever
)

// parseStopRule reads the break attribute: on-false is the engine's
// default, and an unknown value continues like "never" (the engine compares
// the value without case).
func parseStopRule(value string) stopRule {
	switch strings.ToLower(value) {
	case "", "on-false":
		return stopOnMiss
	case "on-true":
		return stopOnHit
	case "always":
		return stopAlways
	default:
		return stopNever
	}
}

func (r stopRule) stops(passed bool) bool {
	switch r {
	case stopOnHit:
		return passed
	case stopAlways:
		return true
	case stopNever:
		return false
	case stopOnMiss:
		return !passed
	default:
		return !passed
	}
}

type action struct {
	application string
	data        string
}

func (a action) isTransparent() bool {
	switch a.application {
	case "answer", "sleep", "pre_answer", "ring_ready", "record_session":
		return true
	default:
		return false
	}
}

type xmlContext struct {
	Name       string         `xml:"name,attr"`
	Extensions []xmlExtension `xml:"extension"`
}

type xmlExtension struct {
	Name       string         `xml:"name,attr"`
	Conditions []xmlCondition `xml:"condition"`
}

type xmlCondition struct {
	Attrs      []xml.Attr     `xml:",any,attr"`
	Actions    []xmlAction    `xml:"action"`
	AntiAction []xmlAction    `xml:"anti-action"`
	Conditions []xmlCondition `xml:"condition"`
}

type xmlAction struct {
	Application string `xml:"application,attr"`
	Data        string `xml:"data,attr"`
}

func buildExtensions(extensions []xmlExtension) ([]extension, error) {
	built := make([]extension, 0, len(extensions))

	for _, raw := range extensions {
		conditions, err := buildConditions(raw.Conditions)
		if err != nil {
			return nil, err
		}

		name := raw.Name
		if name == "" {
			name = unnamedExtension
		}

		built = append(built, extension{name: name, conditions: conditions})
	}

	return built, nil
}

// buildConditions flattens a condition tree into document order: each
// condition, then the conditions nested inside it. The generator nests its
// time conditions one level inside the destination condition, and the engine
// evaluates them in document order, which flattening reproduces.
func buildConditions(conditions []xmlCondition) ([]condition, error) {
	built := make([]condition, 0, len(conditions))

	for _, raw := range conditions {
		nested, err := buildConditions(raw.Conditions)
		if err != nil {
			return nil, err
		}

		built = append(built, buildCondition(raw))
		built = append(built, nested...)
	}

	return built, nil
}

// buildCondition reads one condition. A field makes a regex condition over
// the number or a variable (the engine ignores time attributes beside it);
// otherwise the time ranges apply, and a condition with neither always
// passes.
func buildCondition(raw xmlCondition) condition {
	built := condition{
		stop:        parseStopRule(lookupAttr(raw.Attrs, "break")),
		actions:     buildActions(raw.Actions),
		antiActions: buildActions(raw.AntiAction),
	}

	field, hasField := findAttr(raw.Attrs, "field")
	if hasField {
		expression, hasExpression := findAttr(raw.Attrs, "expression")
		built.test = newFieldTest(field, expression, hasExpression)

		return built
	}

	built.test = buildTimeTest(raw.Attrs)

	return built
}

func buildTimeTest(attrs []xml.Attr) timeTest {
	built := timeTest{}

	for _, attr := range attrs {
		field, ranged := timeFieldOf(attr.Name.Local)

		switch {
		case ranged:
			built.ranges = append(built.ranges, timeRange{field: field, spec: attr.Value})
		case isUnmodelledTimeAttr(attr.Name.Local):
			built.unmodelled = append(built.unmodelled, attr.Name.Local)
		}
	}

	return built
}

func buildActions(raw []xmlAction) []action {
	built := make([]action, 0, len(raw))

	for _, entry := range raw {
		built = append(built, action{application: entry.Application, data: entry.Data})
	}

	return built
}

func findAttr(attrs []xml.Attr, name string) (string, bool) {
	for _, attr := range attrs {
		if attr.Name.Space == "" && attr.Name.Local == name {
			return attr.Value, true
		}
	}

	return "", false
}

func lookupAttr(attrs []xml.Attr, name string) string {
	value, _ := findAttr(attrs, name)

	return value
}

// didFromExpression extracts the plain number from a generator expression
// like ^\+?<digits>$; anything else is not a direct inward dialling number.
func didFromExpression(expression string) (string, bool) {
	body := strings.TrimSuffix(strings.TrimPrefix(expression, "^"), "$")

	switch {
	case strings.HasPrefix(body, "\\+?"):
		body = body[3:]
	case strings.HasPrefix(body, "+?"):
		body = body[2:]
	}

	if !isDigits(body) {
		return "", false
	}

	return body, true
}

func isDigits(value string) bool {
	if value == "" {
		return false
	}

	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}

	return true
}
