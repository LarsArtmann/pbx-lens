// Package pbxhealth reports the health of the FreeSWITCH PBX (sofia profiles,
// gateways, systemd units, the TLS certificate) to the operator dashboard.
package pbxhealth

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultHost and DefaultPort are the event-socket defaults.
	DefaultHost = "127.0.0.1"
	DefaultPort = 8021

	// maxHeaderBytes bounds a header block so a runaway server cannot
	// exhaust memory.
	maxHeaderBytes = 65536

	// maxRefusalReply bounds the quoted answer in a RefusalError.
	maxRefusalReply = 200

	// OperationTimeout bounds one api command when the caller gives no
	// earlier deadline.
	OperationTimeout = 8 * time.Second
)

// Fixed error texts. None of them ever contains the password.
const (
	errNoReplyText  = "<no Reply-Text>"
	authContentType = "auth/request"
	apiContentType  = "api/response"
	refusalPrefix   = "-"
)

// Sentinel errors returned by the client.
var (
	// ErrConnFailed is returned when the socket fails to connect, send or
	// close for a reason other than a timeout.
	ErrConnFailed = errors.New("event socket connection failed")
	// ErrTimedOut is returned when a socket operation misses its deadline.
	ErrTimedOut = errors.New("event socket timed out")
	// ErrClosedEarly is returned when the server ends the connection before a
	// complete frame arrives.
	ErrClosedEarly = errors.New("event socket closed the connection early")
	// ErrHeaderTooLarge is returned when a header block exceeds 65536 bytes.
	ErrHeaderTooLarge = errors.New("event socket header too large")
	// ErrNotAuthRequest is returned when the first frame is not an auth request.
	ErrNotAuthRequest = errors.New("event socket did not request authentication")
	// ErrNoAPIResponse is returned when an api answer has the wrong Content-Type.
	ErrNoAPIResponse = errors.New("event socket sent no api response")
	// ErrNoContentLength is returned when the Content-Length is missing or invalid.
	ErrNoContentLength = errors.New("event socket reply has no valid content length")
	// ErrAuthRefused is returned when the server rejects the password; it wraps
	// the Reply-Text value.
	ErrAuthRefused = errors.New("event socket refused authentication")
)

// RefusalError is the event socket refusing a command; Reply carries the
// first 200 runes of its answer.
type RefusalError struct {
	Reply string
}

// Error describes the refusal.
func (r *RefusalError) Error() string {
	return "event socket refused the command: " + r.Reply
}

// ESLClient runs one command per connection against the event socket.
type ESLClient struct {
	address  string
	password string
}

// NewESLClient builds a client for the event socket at host:port; an empty
// host and a non-positive port fall back to the defaults.
func NewESLClient(host string, port int, password string) *ESLClient {
	if host == "" {
		host = DefaultHost
	}

	if port <= 0 {
		port = DefaultPort
	}

	return &ESLClient{address: net.JoinHostPort(host, strconv.Itoa(port)), password: password}
}

// API runs one api command on a fresh connection and returns the reply body
// verbatim, trailing newline included. When ctx has no deadline, or one later
// than now plus OperationTimeout, the exchange is bounded by
// OperationTimeout; an earlier deadline on ctx wins.
func (c *ESLClient) API(ctx context.Context, command string) (string, error) {
	ctx, cancel := capDeadline(ctx, OperationTimeout)
	defer cancel()

	conn, err := c.dial(ctx)
	if err != nil {
		return "", err
	}

	// A close failure must never fail an exchange whose body was read.
	defer func() { _ = conn.Close() }()

	return c.exchange(conn, command)
}

// capDeadline caps the deadline at timeout from now unless ctx already
// carries an earlier one; the returned cancel is always safe to call.
func capDeadline(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(time.Now().Add(timeout)) {
		return ctx, func() {}
	}

	return context.WithTimeout(ctx, timeout)
}

// dial opens the TCP connection, honoring the context deadline if it has one.
func (c *ESLClient) dial(ctx context.Context) (net.Conn, error) {
	var dialer net.Dialer

	conn, err := dialer.DialContext(ctx, "tcp", c.address)
	if err != nil {
		return nil, classifyConnError(err)
	}

	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			_ = conn.Close()

			return nil, classifyConnError(err)
		}
	}

	return conn, nil
}

// exchange authenticates and then runs the command, returning the reply body.
func (c *ESLClient) exchange(conn net.Conn, command string) (string, error) {
	reader := bufio.NewReader(conn)

	if err := c.authenticate(conn, reader); err != nil {
		return "", err
	}

	if _, err := fmt.Fprintf(conn, "api %s\n\n", command); err != nil {
		return "", classifyConnError(err)
	}

	headers, err := readHeader(reader)
	if err != nil {
		return "", err
	}

	if headers["Content-Type"] != apiContentType {
		return "", ErrNoAPIResponse
	}

	return readBody(reader, headers["Content-Length"])
}

// authenticate answers the server's auth request.
func (c *ESLClient) authenticate(conn net.Conn, reader *bufio.Reader) error {
	headers, err := readHeader(reader)
	if err != nil {
		return err
	}

	if headers["Content-Type"] != authContentType {
		return ErrNotAuthRequest
	}

	if _, err := fmt.Fprintf(conn, "auth %s\n\n", c.password); err != nil {
		return classifyConnError(err)
	}

	reply, err := readHeader(reader)
	if err != nil {
		return err
	}

	return checkAuthReply(reply)
}

// checkAuthReply verifies the server accepted the password.
func checkAuthReply(headers map[string]string) error {
	replyText, ok := headers["Reply-Text"]
	if !ok {
		replyText = errNoReplyText
	}

	if !strings.HasPrefix(replyText, "+OK") {
		return fmt.Errorf("%w: %s", ErrAuthRefused, replyText)
	}

	return nil
}

// readHeader reads LF- or CRLF-separated header lines until an empty line,
// counting bytes against the size limit; a repeated name keeps the later value.
func readHeader(reader *bufio.Reader) (map[string]string, error) {
	block, err := readHeaderBlock(reader)
	if err != nil {
		return nil, err
	}

	headers := map[string]string{}

	for rawLine := range strings.SplitSeq(block, "\n") {
		line := strings.TrimSuffix(rawLine, "\r")
		if line == "" {
			continue
		}

		name, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}

		headers[strings.TrimSpace(name)] = strings.TrimSpace(value)
	}

	return headers, nil
}

// readHeaderBlock collects the raw header block, checking the size limit as
// bytes arrive so a flood without line breaks cannot grow. A chunk arriving
// after the blank line belongs to the body, so the block is cut at the first
// terminator and the rest is left buffered for readBody.
func readHeaderBlock(reader *bufio.Reader) (string, error) {
	var block []byte

	for {
		// Peek(1) blocks until the socket delivers at least one byte without
		// consuming it, so a deadline miss or a close surfaces here.
		if _, err := reader.Peek(1); err != nil {
			return "", classifyReadError(err)
		}

		before := len(block)

		buffered, err := reader.Peek(reader.Buffered())
		if err != nil {
			return "", classifyReadError(err)
		}

		block = append(block, buffered...)

		if len(block) > maxHeaderBytes {
			return "", ErrHeaderTooLarge
		}

		if end := headerBlockEnd(block); end >= 0 {
			if _, err := reader.Discard(end - before); err != nil {
				return "", classifyReadError(err)
			}

			return string(block[:end]), nil
		}

		if _, err := reader.Discard(len(buffered)); err != nil {
			return "", classifyReadError(err)
		}
	}
}

// headerBlockEnd returns the index just past the blank line ending a header
// block, or -1 while the block is still incomplete.
func headerBlockEnd(block []byte) int {
	lfIndex := strings.Index(string(block), "\n\n")
	crlfIndex := strings.Index(string(block), "\r\n\r\n")

	switch {
	case lfIndex >= 0 && (crlfIndex < 0 || lfIndex < crlfIndex):
		return lfIndex + len("\n\n")
	case crlfIndex >= 0:
		return crlfIndex + len("\r\n\r\n")
	default:
		return -1
	}
}

// readBody reads exactly Content-Length body bytes and checks for a refusal.
func readBody(reader *bufio.Reader, length string) (string, error) {
	size, err := parseContentLength(length)
	if err != nil {
		return "", err
	}

	var body strings.Builder

	if _, err := io.CopyN(&body, reader, int64(size)); err != nil {
		return "", classifyReadError(err)
	}

	text := body.String()

	if isRefusal(text) {
		reply := []rune(strings.TrimSpace(text))
		if len(reply) > maxRefusalReply {
			reply = reply[:maxRefusalReply]
		}

		return "", &RefusalError{Reply: string(reply)}
	}

	return text, nil
}

// parseContentLength converts a digits-only Content-Length value.
func parseContentLength(value string) (int, error) {
	if value == "" || strings.ContainsFunc(value, func(r rune) bool { return r < '0' || r > '9' }) {
		return 0, ErrNoContentLength
	}

	size, err := strconv.Atoi(value)
	if err != nil {
		return 0, ErrNoContentLength
	}

	return size, nil
}

// isRefusal reports whether the body is the server refusing the command.
func isRefusal(body string) bool {
	trimmed := strings.TrimSpace(body)

	return strings.HasPrefix(trimmed, refusalPrefix+"ERR") ||
		strings.HasPrefix(trimmed, refusalPrefix+"ERROR") ||
		strings.HasPrefix(trimmed, refusalPrefix+"USAGE")
}

// classifyConnError sorts a socket error into timed out or connection failed.
func classifyConnError(err error) error {
	if isTimeout(err) {
		return fmt.Errorf("%w: %w", ErrTimedOut, err)
	}

	return fmt.Errorf("%w: %w", ErrConnFailed, err)
}

// classifyReadError adds the closed-early case for read failures.
func classifyReadError(err error) error {
	if isTimeout(err) {
		return classifyConnError(err)
	}

	if errors.Is(err, io.EOF) {
		return ErrClosedEarly
	}

	return classifyConnError(err)
}

// isTimeout reports whether the error is a context or socket deadline.
func isTimeout(err error) bool {
	if netErr, ok := errors.AsType[net.Error](err); ok && netErr.Timeout() {
		return true
	}

	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded)
}
