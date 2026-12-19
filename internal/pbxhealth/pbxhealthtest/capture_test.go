// Capture: FreeSWITCH 1.11.1 event socket, loopback 127.0.0.1:18021,
// 2026-12-03 (copied from the telephony stack's
// tests/fixtures/esl-auth-exchange.json).
package pbxhealthtest

import (
	"errors"
	"io"
	"net"
	"strings"
	"testing"
)

// readBlock reads until the buffer holds a blank-line-terminated block.
func readBlock(t *testing.T, conn net.Conn) string {
	t.Helper()

	var buf []byte

	var chunk [1024]byte

	for !strings.HasSuffix(string(buf), "\n\n") {
		n, err := conn.Read(chunk[:])
		if err != nil {
			t.Fatalf("read: %v", err)
		}

		buf = append(buf, chunk[:n]...)
	}

	return string(buf)
}

// TestCapturePeerReplaysTheCapturedAuthExchange walks the captured auth exchange.
func TestCapturePeerReplaysTheCapturedAuthExchange(t *testing.T) {
	addr, peer := StartCapture(t, "esl-auth-exchange.json")

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}

	defer conn.Close()

	greeting := readBlock(t, conn)
	if greeting != "Content-Type: auth/request\n\n" {
		t.Errorf("greeting = %q", greeting)
	}

	if _, err := conn.Write([]byte("auth ClueCon\n\n")); err != nil {
		t.Fatalf("write auth: %v", err)
	}

	reply := readBlock(t, conn)
	if reply != "Content-Type: command/reply\nReply-Text: +OK accepted\n\n" {
		t.Errorf("auth reply = %q", reply)
	}

	if _, err := conn.Write([]byte("api sofia status\n\n")); err != nil {
		t.Fatalf("write api: %v", err)
	}

	apiReply := readBlock(t, conn)
	if !strings.Contains(apiReply, "RUNNING (2)") {
		t.Errorf("sofia reply lacks RUNNING (2): %q", apiReply)
	}

	if !strings.Contains(apiReply, "Content-Length: 388") {
		t.Errorf("sofia reply Content-Length != 388: %q", apiReply)
	}

	body := peer.ReplyBody("api sofia status")
	if !strings.HasPrefix(body, "                     Name") {
		t.Errorf("captured body starts %q", body[:20])
	}
}

// TestCapturePeerRefusesAnUncapturedCommand proves the refusal of an
// uncaptured command: the peer writes nothing and closes the connection,
// and the refused command is recorded until a test takes it. Taking the
// record here keeps the Cleanup registered by StartCapture from failing
// this test, while the assertions still prove the refusal.
func TestCapturePeerRefusesAnUncapturedCommand(t *testing.T) {
	addr, peer := StartCapture(t, "esl-auth-exchange.json")

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}

	defer conn.Close()

	readBlock(t, conn)

	if _, err := conn.Write([]byte("api make coffee\n\n")); err != nil {
		t.Fatalf("write: %v", err)
	}

	var buf [64]byte

	_, readErr := conn.Read(buf[:])
	if readErr == nil {
		t.Errorf("peer answered an uncaptured command instead of closing")
	} else if !errors.Is(readErr, io.EOF) {
		t.Logf("read error: %v", readErr)
	}

	got := peer.TakeUnexpectedCommands()
	if len(got) != 1 || got[0] != "api make coffee" {
		t.Errorf("unexpected commands = %v", got)
	}

	if peer.Has("api make coffee") {
		t.Errorf("Has reports an uncaptured command")
	}
}
