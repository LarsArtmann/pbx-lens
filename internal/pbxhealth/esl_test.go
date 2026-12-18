package pbxhealth

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/larsartmann/pbx-lens/internal/pbxhealth/pbxhealthtest"
)

// captureFixture is the captured wire exchange the peer replays.
const captureFixture = "esl-auth-exchange.json"

// capturedGreeting is the greeting frame of the capture, verbatim.
const capturedGreeting = "Content-Type: auth/request\n\n"

// capturedAcceptedAuth is the captured reply to a correct password, verbatim.
const capturedAcceptedAuth = "Content-Type: command/reply\nReply-Text: +OK accepted\n\n"

// stubPassword is the distinctive password failing tests against stub servers use.
const stubPassword = "stub password that must stay out of errors"

// TestNewESLClientAppliesTheDefaults proves an empty host and a non-positive
// port fall back to 127.0.0.1:8021.
func TestNewESLClientAppliesTheDefaults(t *testing.T) {
	client := NewESLClient("", 0, "any password")

	if client.address != "127.0.0.1:8021" {
		t.Errorf("address = %q, want 127.0.0.1:8021", client.address)
	}
}

// TestAPIReturnsTheCapturedStatusBody proves the api status reply body is
// returned verbatim: 336 bytes ending in exactly one newline.
func TestAPIReturnsTheCapturedStatusBody(t *testing.T) {
	addr, peer := pbxhealthtest.StartCapture(t, captureFixture)

	body, err := captureClient(t, addr, "ClueCon").API(context.Background(), "status")
	if err != nil {
		t.Fatalf("api status: %v", err)
	}

	want := peer.ReplyBody("api status")
	if body != want {
		t.Errorf("body = %q, want %q", body, want)
	}

	if len(body) != 336 {
		t.Errorf("len(body) = %d, want 336", len(body))
	}

	if !strings.HasSuffix(body, "\n") || strings.HasSuffix(body, "\n\n") {
		t.Errorf("body does not end in exactly one newline: %q", body)
	}
}

// TestAPIReturnsTheCapturedSofiaStatus proves the sofia status reply body is
// returned verbatim and carries the profile state.
func TestAPIReturnsTheCapturedSofiaStatus(t *testing.T) {
	addr, peer := pbxhealthtest.StartCapture(t, captureFixture)

	body, err := captureClient(t, addr, "ClueCon").API(context.Background(), "sofia status")
	if err != nil {
		t.Fatalf("api sofia status: %v", err)
	}

	if body != peer.ReplyBody("api sofia status") {
		t.Errorf("body = %q, want the captured body %q", body, peer.ReplyBody("api sofia status"))
	}

	if !strings.Contains(body, "RUNNING (2)") {
		t.Errorf("body lacks RUNNING (2): %q", body)
	}
}

// TestAPIReportsACapturedCommandRefusal proves a refused command surfaces as
// a RefusalError carrying the server's reply.
func TestAPIReportsACapturedCommandRefusal(t *testing.T) {
	addr, _ := pbxhealthtest.StartCapture(t, captureFixture)

	_, err := captureClient(t, addr, "ClueCon").API(context.Background(), "nonsense_command")
	if err == nil {
		t.Fatalf("nonsense_command returned no error")
	}

	refusal, ok := errors.AsType[*RefusalError](err)
	if !ok {
		t.Fatalf("error is a %T, want *RefusalError: %v", err, err)
	}

	if refusal.Reply != "-ERR nonsense_command Command not found!" {
		t.Errorf("Reply = %q", refusal.Reply)
	}

	want := "event socket refused the command: -ERR nonsense_command Command not found!"
	if refusal.Error() != want {
		t.Errorf("Error() = %q, want %q", refusal.Error(), want)
	}
}

// TestAPIReportsACapturedAuthenticationRefusal proves a rejected password
// surfaces as ErrAuthRefused carrying the server's reply text.
func TestAPIReportsACapturedAuthenticationRefusal(t *testing.T) {
	addr, _ := pbxhealthtest.StartCapture(t, captureFixture)

	_, err := captureClient(t, addr, "wrongpass").API(context.Background(), "status")
	if !errors.Is(err, ErrAuthRefused) {
		t.Fatalf("error = %v, want ErrAuthRefused", err)
	}

	assertNoPasswordLeak(t, "wrongpass", err)

	want := "event socket refused authentication: -ERR command not found"
	if err.Error() != want {
		t.Errorf("Error() = %q, want %q", err.Error(), want)
	}
}

// TestAPIReportsNoAuthRequest proves the client rejects a server that opens
// with something other than the auth request.
func TestAPIReportsNoAuthRequest(t *testing.T) {
	addr := startStubOpeningWithAuthReply(t)

	_, err := NewESLClient(hostOf(t, addr), portOf(t, addr), stubPassword).API(context.Background(), "status")
	if !errors.Is(err, ErrNotAuthRequest) {
		t.Fatalf("error = %v, want ErrNotAuthRequest", err)
	}

	assertNoPasswordLeak(t, stubPassword, err)
}

// TestAPIReportsNoAPIResponse proves the client rejects a command/reply frame
// where an api/response was expected.
func TestAPIReportsNoAPIResponse(t *testing.T) {
	addr := startStubAnsweringWithCommandReply(t)

	_, err := NewESLClient(hostOf(t, addr), portOf(t, addr), stubPassword).API(context.Background(), "status")
	if !errors.Is(err, ErrNoAPIResponse) {
		t.Fatalf("error = %v, want ErrNoAPIResponse", err)
	}

	assertNoPasswordLeak(t, stubPassword, err)
}

// TestAPIReportsAMissingContentLength proves the client rejects an
// api/response header without a Content-Length.
func TestAPIReportsAMissingContentLength(t *testing.T) {
	addr := startStubAnsweringWithoutContentLength(t)

	_, err := NewESLClient(hostOf(t, addr), portOf(t, addr), stubPassword).API(context.Background(), "status")
	if !errors.Is(err, ErrNoContentLength) {
		t.Fatalf("error = %v, want ErrNoContentLength", err)
	}

	assertNoPasswordLeak(t, stubPassword, err)
}

// TestAPIReportsAnOversizedHeader proves the client aborts when a header
// block exceeds 65536 bytes without a blank line.
func TestAPIReportsAnOversizedHeader(t *testing.T) {
	addr := startStubFloodingTheHeader(t)

	_, err := NewESLClient(hostOf(t, addr), portOf(t, addr), stubPassword).API(context.Background(), "status")
	if !errors.Is(err, ErrHeaderTooLarge) {
		t.Fatalf("error = %v, want ErrHeaderTooLarge", err)
	}

	assertNoPasswordLeak(t, stubPassword, err)
}

// TestAPIReportsAClosedGreeting proves the client reports a server that
// closes the connection right after accepting.
func TestAPIReportsAClosedGreeting(t *testing.T) {
	addr := startStubClosingAtOnce(t)

	_, err := NewESLClient(hostOf(t, addr), portOf(t, addr), stubPassword).API(context.Background(), "status")
	if !errors.Is(err, ErrClosedEarly) {
		t.Fatalf("error = %v, want ErrClosedEarly", err)
	}

	assertNoPasswordLeak(t, stubPassword, err)
}

// TestAPIReportsABodyCutShort proves the client reports a server that ends
// the connection before the promised body bytes arrive.
func TestAPIReportsABodyCutShort(t *testing.T) {
	addr := startStubCuttingTheBodyShort(t)

	_, err := NewESLClient(hostOf(t, addr), portOf(t, addr), stubPassword).API(context.Background(), "status")
	if !errors.Is(err, ErrClosedEarly) {
		t.Fatalf("error = %v, want ErrClosedEarly", err)
	}

	assertNoPasswordLeak(t, stubPassword, err)
}

// TestAPIReportsATimeout proves the client reports a server that never
// answers the auth command, bounded by the context deadline.
func TestAPIReportsATimeout(t *testing.T) {
	addr := startStubNeverAnsweringAuth(t)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	_, err := NewESLClient(hostOf(t, addr), portOf(t, addr), stubPassword).API(ctx, "status")
	if !errors.Is(err, ErrTimedOut) {
		t.Fatalf("error = %v, want ErrTimedOut", err)
	}

	assertNoPasswordLeak(t, stubPassword, err)
}

// TestAPIReportsAConnectionFailure proves the client reports an address that
// refuses the connection.
func TestAPIReportsAConnectionFailure(t *testing.T) {
	var listenConfig net.ListenConfig

	listener, err := listenConfig.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	addr := listener.Addr().String()

	if err := listener.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}

	_, callErr := NewESLClient(hostOf(t, addr), portOf(t, addr), stubPassword).API(context.Background(), "status")
	if !errors.Is(callErr, ErrConnFailed) {
		t.Fatalf("error = %v, want ErrConnFailed", callErr)
	}

	assertNoPasswordLeak(t, stubPassword, callErr)
}

// captureClient builds a client for the address the capture peer returned.
func captureClient(t *testing.T, addr string, password string) *ESLClient {
	t.Helper()

	return NewESLClient(hostOf(t, addr), portOf(t, addr), password)
}

// assertNoPasswordLeak fails the test when an error text carries the password.
func assertNoPasswordLeak(t *testing.T, password string, err error) {
	t.Helper()

	if err != nil && strings.Contains(err.Error(), password) {
		t.Errorf("error text carries the password: %q", err.Error())
	}
}

// hostOf splits the host out of a listener address.
func hostOf(t *testing.T, addr string) string {
	t.Helper()

	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("split %q: %v", addr, err)
	}

	return host
}

// portOf splits the port out of a listener address.
func portOf(t *testing.T, addr string) int {
	t.Helper()

	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("split %q: %v", addr, err)
	}

	number, err := strconv.Atoi(port)
	if err != nil {
		t.Fatalf("port %q: %v", port, err)
	}

	return number
}

// startStub runs one stub listener on 127.0.0.1:0 and serves a single
// connection with serve; the listener is closed in t.Cleanup.
func startStub(t *testing.T, serve func(conn net.Conn)) string {
	t.Helper()

	var listenConfig net.ListenConfig

	listener, err := listenConfig.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}

		serve(conn)
	}()

	return listener.Addr().String()
}

// Stub (no wire capture): models a FreeSWITCH that skips the greeting and
// opens with the accepted-auth reply frame from the capture instead.
func startStubOpeningWithAuthReply(t *testing.T) string {
	t.Helper()

	return startStub(t, func(conn net.Conn) {
		defer conn.Close()

		writeAll(conn, capturedAcceptedAuth)

		drainUntilEOF(conn)
	})
}

// Stub (no wire capture): models a FreeSWITCH that answers the api command
// with a command/reply frame instead of an api/response.
func startStubAnsweringWithCommandReply(t *testing.T) string {
	t.Helper()

	return startStub(t, func(conn net.Conn) {
		defer conn.Close()

		writeAll(conn, capturedGreeting)

		if !readLinePair(conn) {
			return
		}

		writeAll(conn, capturedAcceptedAuth)

		if !readLinePair(conn) {
			return
		}

		writeAll(conn, "Content-Type: command/reply\nReply-Text: +OK status listed\n\n")

		drainUntilEOF(conn)
	})
}

// Stub (no wire capture): models a FreeSWITCH that answers the api command
// with an api/response header carrying no Content-Length.
func startStubAnsweringWithoutContentLength(t *testing.T) string {
	t.Helper()

	return startStub(t, func(conn net.Conn) {
		defer conn.Close()

		writeAll(conn, capturedGreeting)

		if !readLinePair(conn) {
			return
		}

		writeAll(conn, capturedAcceptedAuth)

		if !readLinePair(conn) {
			return
		}

		writeAll(conn, "Content-Type: api/response\n\n")

		drainUntilEOF(conn)
	})
}

// Stub (no wire capture): models a FreeSWITCH that floods the connection
// with header bytes and never sends the blank line ending the block.
func startStubFloodingTheHeader(t *testing.T) string {
	t.Helper()

	return startStub(t, func(conn net.Conn) {
		defer conn.Close()

		if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return
		}

		writeAll(conn, strings.Repeat("x", 70000))

		drainUntilEOF(conn)
	})
}

// Stub (no wire capture): models a FreeSWITCH that accepts the connection
// and closes it without sending anything.
func startStubClosingAtOnce(t *testing.T) string {
	t.Helper()

	return startStub(t, func(conn net.Conn) {
		_ = conn.Close()
	})
}

// Stub (no wire capture): models a FreeSWITCH that sends an api/response
// promising ten body bytes but closes after only four of them.
func startStubCuttingTheBodyShort(t *testing.T) string {
	t.Helper()

	return startStub(t, func(conn net.Conn) {
		defer conn.Close()

		writeAll(conn, capturedGreeting)

		if !readLinePair(conn) {
			return
		}

		writeAll(conn, capturedAcceptedAuth)

		if !readLinePair(conn) {
			return
		}

		writeAll(conn, "Content-Type: api/response\nContent-Length: 10\n\n")

		writeAll(conn, "abcd")
	})
}

// Stub (no wire capture): models a FreeSWITCH that sends the greeting and
// then never answers the auth command.
func startStubNeverAnsweringAuth(t *testing.T) string {
	t.Helper()

	return startStub(t, func(conn net.Conn) {
		defer conn.Close()

		writeAll(conn, capturedGreeting)

		drainUntilEOF(conn)
	})
}

// readLinePair reads the command line and its blank terminator, reporting
// whether the client sent a complete command before closing.
func readLinePair(conn net.Conn) bool {
	var buf []byte

	var chunk [256]byte

	for !strings.Contains(string(buf), "\n\n") {
		n, err := conn.Read(chunk[:])
		if err != nil {
			return false
		}

		buf = append(buf, chunk[:n]...)
	}

	return true
}

// writeAll writes the whole frame; a write after the client closed is
// ignored because the exchange outcome is already decided.
func writeAll(conn net.Conn, frame string) {
	_, _ = conn.Write([]byte(frame))
}

// drainUntilEOF reads and discards until the client closes the connection so
// the handler goroutine ends once the exchange is over.
func drainUntilEOF(conn net.Conn) {
	var chunk [512]byte

	for {
		if _, err := conn.Read(chunk[:]); err != nil {
			return
		}
	}
}
