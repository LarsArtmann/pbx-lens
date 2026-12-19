// Package pbxhealthtest serves captured FreeSWITCH event-socket exchanges to tests of the pbxhealth probes.
//
// A test peer never invents a wire frame: it replays only the bytes a real
// FreeSWITCH sent in a capture. Capture: FreeSWITCH 1.11.1 event socket,
// loopback 127.0.0.1:18021, 2026-12-03 (copied from the telephony stack's
// tests/fixtures/esl-auth-exchange.json).
package pbxhealthtest

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// capture is the parsed fixture document.
type capture struct {
	Capture   string     `json:"capture"`
	Date      string     `json:"date"`
	Method    string     `json:"method"`
	Greeting  string     `json:"greeting"`
	Exchanges []exchange `json:"exchanges"`
}

// exchange is one captured command and its reply frames.
type exchange struct {
	Command string   `json:"command"`
	Replies []string `json:"replies"`
}

// CapturePeer replays a captured exchange over a TCP socket. A command the
// capture does not hold is recorded as unexpected and the connection is
// closed; Cleanup fails the test for any command the test never took.
type CapturePeer struct {
	listener   net.Listener
	greeting   string
	replies    map[string]string
	unexpected []string

	// unexpectedMu guards unexpected. The replies map and the greeting are
	// written before the serving goroutine starts and only read afterwards,
	// so they need no lock.
	unexpectedMu sync.Mutex
}

// StartCapture starts the captured peer on 127.0.0.1:0 and returns its address.
func StartCapture(t *testing.T, fixture string) (string, *CapturePeer) {
	t.Helper()

	doc := loadCapture(t, fixture)

	peer := &CapturePeer{
		greeting: doc.Greeting,
		replies:  make(map[string]string, len(doc.Exchanges)),
	}

	for _, ex := range doc.Exchanges {
		peer.replies[ex.Command] = ex.Replies[0]
	}

	var listenConfig net.ListenConfig

	listener, err := listenConfig.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	peer.listener = listener

	go peer.serve()

	t.Cleanup(func() {
		_ = listener.Close()

		peer.unexpectedMu.Lock()

		left := len(peer.unexpected)
		refused := append([]string(nil), peer.unexpected...)

		peer.unexpectedMu.Unlock()

		if left > 0 {
			t.Errorf("peer received commands the capture does not hold: %v", refused)
		}
	})

	return listener.Addr().String(), peer
}

// loadCapture reads and validates the fixture next to this source file.
func loadCapture(t *testing.T, fixture string) capture {
	t.Helper()

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatalf("cannot locate testdata directory")
	}

	path := filepath.Join(filepath.Dir(thisFile), "testdata", fixture)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s: %v", fixture, err)
	}

	var doc capture
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("%s: %v", fixture, err)
	}

	for key, value := range map[string]string{"capture": doc.Capture, "date": doc.Date, "method": doc.Method} {
		if value == "" {
			t.Fatalf("%s: capture provenance lacks %q", fixture, key)
		}
	}

	return doc
}

// serve accepts connections until the listener closes.
func (p *CapturePeer) serve() {
	for {
		conn, err := p.listener.Accept()
		if err != nil {
			return
		}

		p.handle(conn)
	}
}

// handle serves one connection with the captured exchange.
func (p *CapturePeer) handle(conn net.Conn) {
	defer conn.Close()

	if _, err := conn.Write([]byte(p.greeting)); err != nil {
		return
	}

	reader := bufio.NewReader(conn)

	for {
		command, ok := readCommand(reader)
		if !ok {
			return
		}

		frame, found := p.replies[normalize(command)]
		if !found {
			p.unexpectedMu.Lock()
			p.unexpected = append(p.unexpected, command)
			p.unexpectedMu.Unlock()

			return
		}

		if !writeReply(conn, frame) {
			return
		}
	}
}

// readCommand reads lines until an empty line and joins them with "\n".
func readCommand(reader *bufio.Reader) (string, bool) {
	var lines []string

	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return "", false
		}

		line = strings.TrimSuffix(line, "\n")

		if line == "" {
			break
		}

		lines = append(lines, line)
	}

	return strings.Join(lines, "\n"), true
}

// normalize collapses whitespace like the capture's command_of.
func normalize(text string) string {
	if strings.Contains(text, "\n") {
		return strings.TrimSpace(text)
	}

	return strings.Join(strings.Fields(text), " ")
}

// writeReply writes the captured frame, terminated for api bodies.
func writeReply(conn net.Conn, frame string) bool {
	if strings.HasPrefix(frame, "Content-Type: api/response") {
		frame += "\n\n"
	}

	_, err := conn.Write([]byte(frame))

	return err == nil
}

// Has reports whether the capture holds the command.
func (p *CapturePeer) Has(command string) bool {
	_, found := p.replies[normalize(command)]

	return found
}

// ReplyBody returns the captured api/response body of the command.
func (p *CapturePeer) ReplyBody(command string) string {
	frame := p.replies[normalize(command)]

	if _, body, found := strings.Cut(frame, "\n\n"); found {
		return body
	}

	return frame
}

// TakeUnexpectedCommands returns a copy of the refused commands and clears
// the record: Cleanup then only fails the test for commands never taken.
func (p *CapturePeer) TakeUnexpectedCommands() []string {
	p.unexpectedMu.Lock()

	taken := append([]string(nil), p.unexpected...)

	p.unexpected = nil

	p.unexpectedMu.Unlock()

	return taken
}
