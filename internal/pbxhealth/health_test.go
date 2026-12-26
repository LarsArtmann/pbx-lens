package pbxhealth

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json/v2"
	"encoding/pem"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/larsartmann/pbx-lens/internal/pbxhealth/pbxhealthtest"
)

// capturedPassword is the password of the captured exchange.
const capturedPassword = "ClueCon"

// Stub (no wire capture): models a sofia status table with one running
// profile and one registered gateway, shaped like the captured table.
const scriptedStatusWithGateway = "=========================\n" +
	"internal\tprofile\tsip:mod_sofia@127.0.0.1:5060\tRUNNING (0)\n" +
	"demo-gw\tgateway\tsip:demo@provider.example\tREGED\n" +
	"=========================\n"

// Stub (no wire capture): models a sofia status table with only a running
// profile and no gateway row.
const scriptedStatusProfileOnly = "=========================\n" +
	"internal\tprofile\tsip:mod_sofia@127.0.0.1:5060\tRUNNING (0)\n" +
	"=========================\n"

// Stub (no wire capture): models the per-gateway detail reply of a gateway
// registered at its registrar.
const scriptedGatewayRegistered = "Gateway: demo-gw\nState:\t\tREGED\n"

// Stub (no wire capture): models the per-gateway detail reply of a gateway
// stuck waiting after a failed registration.
const scriptedGatewayFailWait = "Gateway: demo-gw\nState: FAIL_WAIT\n"

// Stub (no wire capture): models a real systemctl answering for three units
// in one probe: active, failed with the real exit code of a failed unit, and
// unknown with no output and the exit code of an unknown unit.
const scriptedUnitStates = `case "$2" in
a.service) echo active; exit 0;;
b.service) echo failed; exit 3;;
c.service) exit 1;;
esac
`

// Stub (no wire capture): models a real systemctl answering active for the
// unit named in its second argument.
const scriptedUnitActive = "echo active\nexit 0\n"

// commandLog records every api command a stub server received.
type commandLog struct {
	mutex    sync.Mutex
	commands []string
}

// add records one command.
func (l *commandLog) add(command string) {
	l.mutex.Lock()
	defer l.mutex.Unlock()

	l.commands = append(l.commands, command)
}

// Count reports how often the stub received the command.
func (l *commandLog) Count(command string) int {
	l.mutex.Lock()
	defer l.mutex.Unlock()

	count := 0

	for _, received := range l.commands {
		if received == command {
			count++
		}
	}

	return count
}

// TestProbeReportsTheCapturedPbx proves the captured exchange grades into a
// healthy report with one running profile, no gateways and no units.
func TestProbeReportsTheCapturedPbx(t *testing.T) {
	addr, _ := pbxhealthtest.StartCapture(t, captureFixture)

	config := Config{Host: hostOf(t, addr), Port: portOf(t, addr), Password: capturedPassword}

	report := Probe(context.Background(), config)

	got, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}

	want := `{"ok":true,"checks":{"sofia_profiles":{"state":"ok","profiles":{"internal":"RUNNING"}},` +
		`"gateways":{"state":"empty","gateways":{}},"units":{"state":"ok","units":{}},` +
		`"certificate":{"state":"unavailable"}}}`

	if string(got) != want {
		t.Errorf("report = %s, want %s", got, want)
	}
}

// TestProbeGradesGateways proves the shared status table names the gateways
// and the per-gateway reply grades the card, with the status command asked
// exactly once across both cards.
func TestProbeGradesGateways(t *testing.T) {
	addr, log := scriptedESL(t, map[string]string{
		"sofia status":                 scriptedStatusWithGateway,
		"sofia status gateway demo-gw": scriptedGatewayRegistered,
	})

	config := Config{Host: hostOf(t, addr), Port: portOf(t, addr), Password: stubPassword}

	report := Probe(context.Background(), config)

	got, err := json.Marshal(report.Checks.Gateways)
	if err != nil {
		t.Fatalf("marshal gateways card: %v", err)
	}

	if string(got) != `{"state":"ok","gateways":{"demo-gw":"REGED"}}` {
		t.Errorf("gateways card = %s, want the ok card", got)
	}

	if !report.OK {
		t.Errorf("report is not healthy, want healthy")
	}

	if count := log.Count("sofia status"); count != 1 {
		t.Errorf("sofia status asked %d times, want 1", count)
	}

	if count := log.Count("sofia status gateway demo-gw"); count != 1 {
		t.Errorf("sofia status gateway demo-gw asked %d times, want 1", count)
	}

	failAddr, _ := scriptedESL(t, map[string]string{
		"sofia status":                 scriptedStatusWithGateway,
		"sofia status gateway demo-gw": scriptedGatewayFailWait,
	})

	failConfig := Config{Host: hostOf(t, failAddr), Port: portOf(t, failAddr), Password: stubPassword}

	failReport := Probe(context.Background(), failConfig)

	failGot, err := json.Marshal(failReport.Checks.Gateways)
	if err != nil {
		t.Fatalf("marshal gateways card: %v", err)
	}

	if string(failGot) != `{"state":"degraded","gateways":{"demo-gw":"FAIL_WAIT"}}` {
		t.Errorf("gateways card = %s, want the degraded card", failGot)
	}

	if failReport.OK {
		t.Errorf("report is healthy, want not healthy")
	}
}

// TestProbeReportsADeadSocketOnce proves a refused connection marks both
// socket cards unavailable with the connect reason and is logged once.
func TestProbeReportsADeadSocketOnce(t *testing.T) {
	// Stub (no wire capture): none; the address is a listener closed before
	// the probe, modelling an unreachable event socket.
	var listenConfig net.ListenConfig

	listener, err := listenConfig.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	addr := listener.Addr().String()

	if err := listener.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}

	// Stub (no wire capture): models a real systemctl answering active.
	fakeSystemctl(t, scriptedUnitActive)

	logger, buffer := capturedLogger(t)

	config := Config{
		Host:     hostOf(t, addr),
		Port:     portOf(t, addr),
		Password: stubPassword,
		Units:    []string{"a.service"},
		Logger:   logger,
	}

	report := Probe(context.Background(), config)

	got, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}

	want := `{"ok":false,"checks":{"sofia_profiles":{"state":"unavailable","error":"probe failed","reason":"connect"},` +
		`"gateways":{"state":"unavailable","error":"probe failed","reason":"connect"},` +
		`"units":{"state":"ok","units":{"a.service":"active"}},"certificate":{"state":"unavailable"}}}`

	if string(got) != want {
		t.Errorf("report = %s, want %s", got, want)
	}

	lines := strings.Count(buffer.String(), "pbx health probe failed")
	if lines != 1 {
		t.Errorf("log holds %d probe failures, want 1: %s", lines, buffer.String())
	}

	if !strings.Contains(buffer.String(), "card=sofia_profiles") {
		t.Errorf("log line lacks the sofia_profiles card: %s", buffer.String())
	}
}

// TestProbeReportsARefusedPassword proves a rejected password marks both
// socket cards unavailable with the auth reason.
func TestProbeReportsARefusedPassword(t *testing.T) {
	addr, _ := pbxhealthtest.StartCapture(t, captureFixture)

	logger, _ := capturedLogger(t)

	config := Config{Host: hostOf(t, addr), Port: portOf(t, addr), Password: "wrongpass", Logger: logger}

	report := Probe(context.Background(), config)

	card := report.Checks.SofiaProfiles
	if card.State != StateUnavailable || card.Reason != ReasonAuth {
		t.Errorf("profiles card = %s/%s, want unavailable/auth", card.State, card.Reason)
	}

	gatewayCard := report.Checks.Gateways
	if gatewayCard.State != StateUnavailable || gatewayCard.Reason != ReasonAuth {
		t.Errorf("gateways card = %s/%s, want unavailable/auth", gatewayCard.State, gatewayCard.Reason)
	}
}

// TestProbeReadsUnitStates proves the unit card grades the systemctl stdout
// instead of the exit code: active, failed and unknown in one card, active
// alone in an ok card.
func TestProbeReadsUnitStates(t *testing.T) {
	fakeSystemctl(t, scriptedUnitStates)

	config := Config{Units: []string{"a.service", "b.service", "c.service"}}

	card := config.units(context.Background())

	got, err := json.Marshal(card)
	if err != nil {
		t.Fatalf("marshal units card: %v", err)
	}

	want := `{"state":"degraded","units":{"a.service":"active","b.service":"failed","c.service":"unknown"}}`

	if string(got) != want {
		t.Errorf("units card = %s, want %s", got, want)
	}

	healthyConfig := Config{Units: []string{"a.service"}}

	healthyCard := healthyConfig.units(context.Background())

	healthyGot, err := json.Marshal(healthyCard)
	if err != nil {
		t.Fatalf("marshal units card: %v", err)
	}

	if string(healthyGot) != `{"state":"ok","units":{"a.service":"active"}}` {
		t.Errorf("units card = %s, want the ok card", healthyGot)
	}
}

// TestProbeFailsWhenSystemctlIsMissing proves a PATH without systemctl
// marks the units card unavailable with the exec reason.
func TestProbeFailsWhenSystemctlIsMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	logger, _ := capturedLogger(t)

	config := Config{Units: []string{"a.service"}, Logger: logger}

	card := config.units(context.Background())

	got, err := json.Marshal(card)
	if err != nil {
		t.Fatalf("marshal units card: %v", err)
	}

	if string(got) != `{"state":"unavailable","error":"probe failed","reason":"exec"}` {
		t.Errorf("units card = %s, want the exec unavailable card", got)
	}
}

// TestProbeGradesTheCertificate proves the certificate card grades the
// remaining lifetime of the configured PEM file.
func TestProbeGradesTheCertificate(t *testing.T) {
	distant := time.Now().UTC().Add(400 * 24 * time.Hour)

	card := Config{CertFile: selfSignedCert(t, distant)}.certificate()

	if card.State != StateOK {
		t.Errorf("state = %s, want ok", card.State)
	}

	if card.NotAfter != distant.Format(time.RFC3339) {
		t.Errorf("not_after = %s, want %s", card.NotAfter, distant.Format(time.RFC3339))
	}

	if card.DaysRemaining == nil || (*card.DaysRemaining != 399 && *card.DaysRemaining != 400) {
		t.Errorf("days_remaining = %v, want 399 or 400", card.DaysRemaining)
	}

	soon := time.Now().UTC().Add(7 * 24 * time.Hour)

	soonCard := Config{CertFile: selfSignedCert(t, soon)}.certificate()

	if soonCard.State != StateExpiring {
		t.Errorf("state = %s, want expiring", soonCard.State)
	}

	past := time.Now().UTC().Add(-12 * time.Hour)

	pastCard := Config{CertFile: selfSignedCert(t, past)}.certificate()

	if pastCard.State != StateExpired {
		t.Errorf("state = %s, want expired", pastCard.State)
	}

	if pastCard.DaysRemaining == nil || *pastCard.DaysRemaining != -1 {
		t.Errorf("days_remaining = %v, want -1", pastCard.DaysRemaining)
	}

	logger, _ := capturedLogger(t)

	missingCard := Config{CertFile: filepath.Join(t.TempDir(), "absent.pem"), Logger: logger}.certificate()

	missingGot, err := json.Marshal(missingCard)
	if err != nil {
		t.Fatalf("marshal certificate card: %v", err)
	}

	if string(missingGot) != `{"state":"unavailable","error":"probe failed","reason":"unreadable"}` {
		t.Errorf("certificate card = %s, want the unreadable card", missingGot)
	}

	emptyGot, err := json.Marshal(Config{}.certificate())
	if err != nil {
		t.Fatalf("marshal certificate card: %v", err)
	}

	if string(emptyGot) != `{"state":"unavailable"}` {
		t.Errorf("certificate card = %s, want the bare unavailable card", emptyGot)
	}
}

// TestProbeHonoursAnEarlierDeadline proves a deadline on the context bounds
// the whole probe and marks both socket cards with the timeout reason.
func TestProbeHonoursAnEarlierDeadline(t *testing.T) {
	addr := startStubNeverAnsweringAuth(t)

	logger, _ := capturedLogger(t)

	config := Config{Host: hostOf(t, addr), Port: portOf(t, addr), Password: stubPassword, Logger: logger}

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	started := time.Now()

	report := Probe(ctx, config)

	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Errorf("probe took %s, want an answer within 2s", elapsed)
	}

	card := report.Checks.SofiaProfiles
	if card.State != StateUnavailable || card.Reason != ReasonTimeout {
		t.Errorf("profiles card = %s/%s, want unavailable/timeout", card.State, card.Reason)
	}

	gatewayCard := report.Checks.Gateways
	if gatewayCard.State != StateUnavailable || gatewayCard.Reason != ReasonTimeout {
		t.Errorf("gateways card = %s/%s, want unavailable/timeout", gatewayCard.State, gatewayCard.Reason)
	}
}

// TestMonitorCachesOneReport proves the monitor probes once per TTL and
// collapses concurrent callers into one probe.
func TestMonitorCachesOneReport(t *testing.T) {
	addr, log := scriptedESL(t, map[string]string{"sofia status": scriptedStatusProfileOnly})

	config := Config{Host: hostOf(t, addr), Port: portOf(t, addr), Password: stubPassword}

	monitor := NewMonitor(config)
	monitor.ttl = time.Hour

	ctx := context.Background()

	monitor.Report(ctx)
	monitor.Report(ctx)

	if count := log.Count("sofia status"); count != 1 {
		t.Errorf("sofia status asked %d times, want 1", count)
	}

	monitor.at = time.Now().Add(-2 * time.Hour)

	monitor.Report(ctx)

	if count := log.Count("sofia status"); count != 2 {
		t.Errorf("sofia status asked %d times, want 2 after an expired cache", count)
	}

	fresh := NewMonitor(config)

	var wg sync.WaitGroup

	for range 10 {
		wg.Go(func() {
			fresh.Report(ctx)
		})
	}

	wg.Wait()

	if count := log.Count("sofia status"); count != 3 {
		t.Errorf("sofia status asked %d times, want 3 with concurrent callers sharing one probe", count)
	}
}

// TestMonitorNeedsAPassword proves Configured follows the password.
func TestMonitorNeedsAPassword(t *testing.T) {
	if NewMonitor(Config{}).Configured() {
		t.Errorf("an empty config is configured, want not configured")
	}

	if !NewMonitor(Config{Password: stubPassword}).Configured() {
		t.Errorf("a passworded config is not configured, want configured")
	}
}

// scriptedESL runs a stub event socket that greets and authenticates like
// the capture and answers every api command with a stub body; a command
// without a body gets the connection closed. It serves connections until the
// listener is closed in t.Cleanup.
func scriptedESL(t *testing.T, bodies map[string]string) (string, *commandLog) {
	t.Helper()

	var listenConfig net.ListenConfig

	listener, err := listenConfig.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	t.Cleanup(func() { _ = listener.Close() })

	log := &commandLog{}

	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}

			serveScripted(conn, log, bodies)
		}
	}()

	return listener.Addr().String(), log
}

// Stub (no wire capture): the reply bodies are free-form FreeSWITCH table
// text, while the greeting, the accepted auth reply and the api/response
// header shape are the captured ones.
func serveScripted(conn net.Conn, log *commandLog, bodies map[string]string) {
	defer conn.Close()

	writeAll(conn, capturedGreeting)

	if !readLinePair(conn) {
		return
	}

	writeAll(conn, capturedAcceptedAuth)

	command, ok := readStubCommand(conn)
	if !ok {
		return
	}

	log.add(command)

	body, found := bodies[command]
	if !found {
		return
	}

	payload := body + "\n"

	writeAll(conn, "Content-Type: api/response\nContent-Length: "+strconv.Itoa(len(payload))+"\n\n"+payload)
}

// readStubCommand reads one blank-line-terminated client command and returns
// the api command name without the leading "api " prefix, reporting whether
// the client completed the command.
func readStubCommand(conn net.Conn) (string, bool) {
	var buf []byte

	var chunk [256]byte

	for !strings.Contains(string(buf), "\n\n") {
		n, err := conn.Read(chunk[:])
		if err != nil {
			return "", false
		}

		buf = append(buf, chunk[:n]...)
	}

	line, _, _ := strings.Cut(string(buf), "\n")

	return strings.TrimPrefix(line, "api "), true
}

// fakeSystemctl installs a shell script named systemctl on the PATH for the
// duration of the test; the probe runs it with the unit as the second
// argument.
func fakeSystemctl(t *testing.T, script string) {
	t.Helper()

	dir := t.TempDir()

	path := filepath.Join(dir, "systemctl")

	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatalf("write systemctl: %v", err)
	}

	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// selfSignedCert generates a self-signed certificate expiring at notAfter,
// writes it as PEM into a temp directory and returns the file path.
func selfSignedCert(t *testing.T, notAfter time.Time) string {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     notAfter,
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}

	path := filepath.Join(t.TempDir(), "cert.pem")

	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatalf("write certificate: %v", err)
	}

	return path
}

// capturedLogger returns a text logger writing into a buffer the test reads.
func capturedLogger(t *testing.T) (*slog.Logger, *bytes.Buffer) {
	t.Helper()

	buffer := &bytes.Buffer{}

	return slog.New(slog.NewTextHandler(buffer, nil)), buffer
}
