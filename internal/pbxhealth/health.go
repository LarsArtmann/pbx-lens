package pbxhealth

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	// ReportTimeout bounds one whole report when the caller gives no
	// earlier deadline, so the dashboard always gets an answer in time.
	ReportTimeout = 10 * time.Second

	// UnitTimeout bounds one systemctl call, because a hung systemd must
	// not delay the units card beyond the report budget.
	UnitTimeout = 5 * time.Second

	// CacheTTL is how long a report is reused, so rapid dashboard polls
	// do not open a connection and a subprocess per request.
	CacheTTL = 3 * time.Second

	// ExpiryWarnWindow is the remaining lifetime from when on a
	// certificate counts as expiring rather than ok.
	ExpiryWarnWindow = 14 * 24 * time.Hour

	// hoursPerDay converts a certificate lifetime into whole days.
	hoursPerDay = 24
)

// Card state words.
const (
	// StateOK marks a check that answered and found everything healthy.
	StateOK = "ok"

	// StateDegraded marks a check that answered but found something not
	// fully healthy.
	StateDegraded = "degraded"

	// StateUnavailable marks a check that could not run to an answer.
	StateUnavailable = "unavailable"

	// StateEmpty appears only on the gateways card and means the probe
	// ran and found no gateway, which is healthy.
	StateEmpty = "empty"

	// StateExpiring appears only on the certificate card and means the
	// certificate expires within ExpiryWarnWindow.
	StateExpiring = "expiring"

	// StateExpired appears only on the certificate card and means the
	// certificate is no longer valid.
	StateExpired = "expired"
)

// ProbeFailed is the public text of every failed probe; the cause goes to
// the log, never to the answer.
const ProbeFailed = "probe failed"

// Reason codes written next to ProbeFailed.
const (
	// ReasonConnect marks a failed socket connect, send or close.
	ReasonConnect = "connect"

	// ReasonTimeout marks a probe that missed its deadline.
	ReasonTimeout = "timeout"

	// ReasonAuth marks a rejected event-socket password.
	ReasonAuth = "auth"

	// ReasonRefused marks a command the event socket refused.
	ReasonRefused = "refused"

	// ReasonProtocol marks a reply the client could not parse.
	ReasonProtocol = "protocol"

	// ReasonExec marks a systemctl call that could not run or finish.
	ReasonExec = "exec"

	// ReasonUnreadable marks a certificate file that could not be read
	// or parsed.
	ReasonUnreadable = "unreadable"
)

// ErrUnitProbe reports that a unit state could not be read because
// systemctl could not run or did not finish in time.
var ErrUnitProbe = errors.New("systemctl did not answer")

// Config carries everything the health probes need.
type Config struct {
	// Host and Port locate the event socket; empty and non-positive take
	// esl.go's defaults.
	Host string
	Port int

	// Password is the event-socket password; empty leaves the health
	// view unconfigured. No error text ever contains it.
	Password string

	// Units are the systemd units watched, in this order.
	Units []string

	// CertFile is the PEM file whose first certificate the certificate
	// card reads; empty leaves the card unavailable.
	CertFile string

	// Logger receives the fixed text of every failed probe; nil means
	// slog.Default().
	Logger *slog.Logger
}

// Configured reports whether the socket probes have a password to
// authenticate with.
func (c Config) Configured() bool {
	return c.Password != ""
}

// Report is one health report; OK is the headline the dashboard pill
// shows, Checks holds the four cards in JSON order.
type Report struct {
	OK     bool   `json:"ok"`
	Checks Checks `json:"checks"`
}

// Checks holds the four cards; the field order is Python's JSON key order.
type Checks struct {
	SofiaProfiles Card `json:"sofia_profiles"`
	Gateways      Card `json:"gateways"`
	Units         Card `json:"units"`
	Certificate   Card `json:"certificate"`
}

// Card is one dashboard card. omitzero is deliberate: a nil list is left
// out because the probe failed, while an empty non-nil list prints as {}
// because the probe ran and found nothing.
type Card struct {
	State         string    `json:"state"`
	Profiles      StateList `json:"profiles,omitzero"`
	Gateways      StateList `json:"gateways,omitzero"`
	Units         StateList `json:"units,omitzero"`
	NotAfter      string    `json:"not_after,omitzero"`
	DaysRemaining *int      `json:"days_remaining,omitzero"`
	Error         string    `json:"error,omitzero"`
	Reason        string    `json:"reason,omitzero"`
}

// Probe runs the four checks one after another under one deadline and
// returns the report. A failing check never fails the report: its card
// reads unavailable.
func Probe(ctx context.Context, config Config) *Report {
	ctx, cancel := capDeadline(ctx, ReportTimeout)
	defer cancel()

	reply, statusErr := config.sofiaStatus(ctx)

	card := config.profiles(reply, statusErr)

	checks := Checks{
		SofiaProfiles: card,
		Gateways:      config.gateways(ctx, reply, statusErr),
		Units:         config.units(ctx),
		Certificate:   config.certificate(),
	}

	return &Report{OK: headline(checks), Checks: checks}
}

// headline decides the pill: only an ok profiles card, an ok or empty
// gateways card and an ok units card make the report healthy; the
// certificate card is advisory.
func headline(checks Checks) bool {
	if checks.SofiaProfiles.State != StateOK {
		return false
	}

	if checks.Gateways.State != StateOK && checks.Gateways.State != StateEmpty {
		return false
	}

	return checks.Units.State == StateOK
}

// sofiaStatus runs the one shared sofia status command both socket cards
// are graded from, so a dead socket is probed and logged once.
func (c Config) sofiaStatus(ctx context.Context) (string, error) {
	client := NewESLClient(c.Host, c.Port, c.Password)

	return client.API(ctx, "sofia status")
}

// profiles grades every profile state of the shared status reply.
func (c Config) profiles(reply string, err error) Card {
	if err != nil {
		return c.failedCard("sofia_profiles", reasonOf(err), err)
	}

	profiles := ProfileStates(reply)
	for _, entry := range profiles {
		if entry.State != runningState {
			return Card{State: StateDegraded, Profiles: profiles}
		}
	}

	if len(profiles) == 0 {
		return Card{State: StateDegraded, Profiles: profiles}
	}

	return Card{State: StateOK, Profiles: profiles}
}

// gateways grades every gateway: ok when each is REGED or NOREG, empty
// when the status reply lists none, degraded otherwise, unavailable when
// any command fails. The per-gateway query runs per name.
func (c Config) gateways(ctx context.Context, reply string, statusErr error) Card {
	if statusErr != nil {
		return unavailableCard(reasonOf(statusErr))
	}

	client := NewESLClient(c.Host, c.Port, c.Password)

	names := GatewayNames(reply)
	gateways := make(StateList, 0, len(names))

	for _, name := range names {
		gatewayReply, err := client.API(ctx, "sofia status gateway "+name)
		if err != nil {
			return c.failedCard("gateways", reasonOf(err), err)
		}

		gateways = append(gateways, StateEntry{Name: name, State: GatewayState(gatewayReply)})
	}

	if len(names) == 0 {
		return Card{State: StateEmpty, Gateways: gateways}
	}

	for _, gateway := range gateways {
		if gateway.State != "REGED" && gateway.State != "NOREG" {
			return Card{State: StateDegraded, Gateways: gateways}
		}
	}

	return Card{State: StateOK, Gateways: gateways}
}

// units runs systemctl is-active for every configured unit and grades the
// card ok only when each state is exactly active.
func (c Config) units(ctx context.Context) Card {
	states := make(StateList, 0, len(c.Units))

	for _, unit := range c.Units {
		state, err := c.unitState(ctx, unit)
		if err != nil {
			return c.failedCard("units", ReasonExec, err)
		}

		states = append(states, StateEntry{Name: unit, State: state})
	}

	for _, entry := range states {
		if entry.State != "active" {
			return Card{State: StateDegraded, Units: states}
		}
	}

	return Card{State: StateOK, Units: states}
}

// unitState runs one systemctl is-active as a subprocess with a fixed
// argument list; the exit code is ignored, an empty stdout reads unknown.
func (c Config) unitState(ctx context.Context, unit string) (string, error) {
	bounded, cancel := context.WithTimeout(ctx, UnitTimeout)
	defer cancel()

	//nolint:gosec // the unit name comes from deployment configuration, not user input
	command := exec.CommandContext(bounded, "systemctl", "is-active", unit)

	stdout, err := command.Output()
	if err != nil {
		// A live context with an ExitError is the answer of a not-active
		// unit, so it is data; anything else is the probe itself failing.
		if bounded.Err() != nil {
			return "", fmt.Errorf("%w: %w", ErrUnitProbe, bounded.Err())
		}

		if !isExitError(err) {
			return "", fmt.Errorf("%w: %w", ErrUnitProbe, err)
		}
	}

	state := strings.TrimSpace(string(stdout))
	if state == "" {
		return "unknown", nil
	}

	return state, nil
}

// certificate reads the configured PEM file and grades its first
// certificate; the card is advisory and never changes the headline.
func (c Config) certificate() Card {
	if c.CertFile == "" {
		return Card{State: StateUnavailable}
	}

	cert, err := readCertificate(c.CertFile)
	if err != nil {
		return c.failedCard("certificate", ReasonUnreadable, err)
	}

	notAfter := cert.NotAfter.UTC()
	remaining := time.Until(notAfter)
	days := int(math.Floor(remaining.Hours() / hoursPerDay))

	card := Card{
		State:         StateOK,
		NotAfter:      notAfter.Format(time.RFC3339),
		DaysRemaining: &days,
	}

	switch {
	case remaining <= 0:
		card.State = StateExpired
	case remaining <= ExpiryWarnWindow:
		card.State = StateExpiring
	}

	return card
}

// errCertUnreadable marks a certificate file that could not be read or
// parsed; the card only ever shows the unreadable reason.
var errCertUnreadable = errors.New("certificate file unreadable")

// readCertificate reads a PEM file and parses its first certificate.
func readCertificate(path string) (*x509.Certificate, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", errCertUnreadable, path, err)
	}

	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("%w: %s: no certificate PEM block", errCertUnreadable, path)
	}

	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", errCertUnreadable, path, err)
	}

	return cert, nil
}

// isExitError reports whether err is the non-zero exit of a subprocess.
func isExitError(err error) bool {
	_, ok := errors.AsType[*exec.ExitError](err)

	return ok
}

// failedCard builds the unavailable card of a failed probe and logs the
// fixed error text under the card's JSON key.
func (c Config) failedCard(key, reason string, err error) Card {
	logger := c.Logger
	if logger == nil {
		logger = slog.Default()
	}

	logger.Warn("pbx health probe failed",
		slog.String("card", key),
		slog.String("reason", reason),
		slog.String("error", err.Error()),
	)

	return Card{State: StateUnavailable, Error: ProbeFailed, Reason: reason}
}

// unavailableCard builds the unavailable card of an already logged shared
// failure, so the gateways card shows the reason without logging twice.
func unavailableCard(reason string) Card {
	return Card{State: StateUnavailable, Error: ProbeFailed, Reason: reason}
}

// isRefusalError reports whether err is the socket refusing a command.
func isRefusalError(err error) bool {
	_, ok := errors.AsType[*RefusalError](err)

	return ok
}

// reasonOf maps a client error to its reason code, checked in order of
// specificity.
func reasonOf(err error) string {
	switch {
	case errors.Is(err, ErrAuthRefused):
		return ReasonAuth
	case errors.Is(err, ErrTimedOut):
		return ReasonTimeout
	case isRefusalError(err):
		return ReasonRefused
	case errors.Is(err, ErrConnFailed):
		return ReasonConnect
	default:
		return ReasonProtocol
	}
}

// Monitor reuses one report for CacheTTL and collapses concurrent callers
// into one probe. The returned report is shared between callers and must
// be treated as read-only.
type Monitor struct {
	config Config
	ttl    time.Duration

	mutex  sync.Mutex
	report *Report
	at     time.Time
}

// NewMonitor builds a monitor that caches each report for CacheTTL.
func NewMonitor(config Config) *Monitor {
	return &Monitor{config: config, ttl: CacheTTL}
}

// Configured reports whether the socket probes have a password.
func (m *Monitor) Configured() bool {
	return m.config.Configured()
}

// Report returns the cached report when it is younger than the TTL and
// probes again otherwise; concurrent callers share one probe.
func (m *Monitor) Report(ctx context.Context) *Report {
	m.mutex.Lock()
	defer m.mutex.Unlock()

	if m.report == nil || time.Since(m.at) > m.ttl {
		m.report = Probe(ctx, m.config)
		m.at = time.Now()
	}

	return m.report
}
