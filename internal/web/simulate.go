package web

import (
	"net/http"
	"net/url"
	"strings"

	errorfamily "github.com/larsartmann/go-error-family"
	"github.com/larsartmann/pbx-lens/internal/dialplan"
)

// simulateOff says how to switch the dialplan simulator on; it is the
// whole public answer when no dialplan directory was wired.
const simulateOff = "the dialplan simulator is off: restart serve with -dialplan-dir"

// simulateForm is what the operator typed, echoed back on every answer so
// a correction never costs a retyped form.
type simulateForm struct {
	Destination string
	Context     string
	When        string
	// Variables is the textarea: one NAME=VALUE per line.
	Variables string
	IVRInput  string
	AsJSON    bool
}

// simulateView is one answer of the simulate page.
type simulateView struct {
	form     simulateForm
	contexts []string
	// problem is the operator-input mistake that stopped the run, in one
	// sentence with the way out; empty when the run happened.
	problem string
	// report is the rendered result: the simulate verb's text, or JSON
	// when the form asked for it. Empty before the first run.
	report string
	// asJSON says which of the two the report is.
	asJSON bool
}

// simulatePage answers /simulate: the form alone before the first run, the
// form with the result under it after one. The dialplan is loaded per
// request, so a redeployed directory needs no restart; nothing is dialled
// and nothing is changed.
func (s *server) simulatePage(w http.ResponseWriter, r *http.Request) {
	if s.dialplanDir == "" {
		http.Error(w, simulateOff, http.StatusServiceUnavailable)

		return
	}

	plan, err := dialplan.Load(s.dialplanDir)
	if err != nil {
		s.writeIndexError(
			w,
			r,
			err,
			http.StatusInternalServerError,
			"loading the dialplan failed; check the directory serve was given",
			false,
		)

		return
	}

	view := newSimulateView(plan, r.URL.Query())
	if !view.submitted() {
		render(w, r, simulateRoute(nonce(r), csrfToken(r), s.authEnabled, view))

		return
	}

	if view.form.Destination == "" {
		view.problem = "Type the number to dial first."
	} else {
		view.answer(plan)
	}

	render(w, r, simulateRoute(nonce(r), csrfToken(r), s.authEnabled, view))
}

// newSimulateView reads the submitted form out of the query and keeps the
// dialplan's contexts for the select.
func newSimulateView(plan *dialplan.Dialplan, query url.Values) simulateView {
	return simulateView{
		form: simulateForm{
			Destination: strings.TrimSpace(query.Get("dest")),
			Context:     strings.TrimSpace(query.Get("context")),
			When:        strings.TrimSpace(query.Get("when")),
			Variables:   query.Get("vars"),
			IVRInput:    strings.TrimSpace(query.Get("ivr")),
			AsJSON:      query.Get("json") == "on",
		},
		contexts: plan.Contexts(),
	}
}

// submitted reports whether the query carries any simulate field: the
// plain page and a submitted form differ in what an empty destination
// means.
func (v *simulateView) submitted() bool {
	return v.form.Destination != "" || v.form.Context != "" || v.form.When != "" ||
		v.form.Variables != "" || v.form.IVRInput != "" || v.form.AsJSON
}

// answer dry-runs the call and fills the report, or the problem that
// stopped it short.
func (v *simulateView) answer(plan *dialplan.Dialplan) {
	variables, problem := parseSimulateVariables(v.form.Variables)
	if problem != "" {
		v.problem = problem

		return
	}

	request, err := plan.Request(dialplan.SimulateInput{
		Destination: v.form.Destination,
		Context:     v.form.Context,
		When:        v.form.When,
		Variables:   variables,
		IVRInput:    v.form.IVRInput,
	})
	if err != nil {
		v.problem = simulateProblemText(err)

		return
	}

	result, err := plan.Simulate(request)
	if err != nil {
		v.problem = simulateProblemText(err)

		return
	}

	v.report = renderSimulation(result, v.form.AsJSON)
	v.asJSON = v.form.AsJSON
}

// parseSimulateVariables reads the textarea: one NAME=VALUE per line, blank
// lines ignored. A line without an equals sign comes back as the problem.
func parseSimulateVariables(text string) (map[string]string, string) {
	variables := map[string]string{}

	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		name, value, found := strings.Cut(line, "=")
		if !found {
			return variables, "Each channel variable is one NAME=VALUE line; this one has no equals sign: " + line
		}

		variables[strings.TrimSpace(name)] = value
	}

	return variables, ""
}

// simulateProblemText turns a refusal into the sentence the operator reads
// under the form: what was wrong about the input and how to write it. The
// error's own text stays in the logs' reach, never on the page.
func simulateProblemText(err error) string {
	switch errorfamily.Code(err) {
	case "lens.dialplan.bad_time":
		return "The time has the wrong shape: write it as YYYY-MM-DD HH:MM, for example 2026-11-10 09:30."
	case "lens.dialplan.bad_context":
		return "The dialplan does not hold this context; pick one of its contexts or leave the field empty."
	case "lens.dialplan.bad_destination":
		return "The destination is not a dialable number: use digits, +, * or #."
	default:
		return "The simulator could not run this call (" + errorfamily.Code(err) +
			"); the cause is in the serve logs."
	}
}

// renderSimulation renders a result the way the simulate verb does: the
// operator's text, or indented JSON ending in exactly one newline.
func renderSimulation(result *dialplan.Result, asJSON bool) string {
	if !asJSON {
		return dialplan.Report(result)
	}

	var buffer strings.Builder
	if err := result.WriteJSON(&buffer); err != nil {
		return "writing the JSON report failed: " + err.Error()
	}

	return strings.TrimRight(buffer.String(), "\n") + "\n"
}
