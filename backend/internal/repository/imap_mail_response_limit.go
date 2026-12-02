package repository

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"strings"
	"unicode/utf8"

	"github.com/emersion/go-imap"
)

const imapMailMaxProtocolLine = 64 << 10

// validatedMailConn checks complete responses before exposing their original bytes
// to go-imap's client parser. Its separate parser has a literal allocation limit
// from the first greeting onwards, which the client does not expose publicly.
// Only consumed bytes are recorded: bufio's read-ahead never bypasses validation.
type validatedMailConn struct {
	net.Conn
	input   *imapMailResponseReader
	parser  *imap.Reader
	pending []byte
	failed  error
}

func newValidatedMailConn(conn net.Conn) *validatedMailConn {
	limited := &limitedMailConn{Conn: conn}
	limited.remaining.Store(mailReceiveMaxBytes)
	input := &imapMailResponseReader{source: bufio.NewReader(limited)}
	parser := imap.NewReader(input)
	parser.MaxLiteralSize = mailReceiveMaxBody + 1
	return &validatedMailConn{Conn: conn, input: input, parser: parser}
}

func (c *validatedMailConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if c.failed != nil {
		return 0, c.failed
	}
	if len(c.pending) == 0 {
		c.input.recorded.Reset()
		if _, err := imap.ReadResp(c.parser); err != nil {
			if err == io.EOF && c.input.recorded.Len() == 0 {
				c.failed = io.EOF
				return 0, io.EOF
			}
			c.failed = fmt.Errorf("IMAP response validation failed: %w", err)
			_ = c.Conn.Close()
			return 0, c.failed
		}
		c.pending = c.input.recorded.Bytes()
	}
	n := copy(p, c.pending)
	c.pending = c.pending[n:]
	return n, nil
}

// ReadRune/ReadString consume protocol syntax and enforce its line bound. Read
// is used by the native parser only for already-size-checked literal payloads,
// so MIME newlines and brace-like text never become protocol syntax here.
type imapMailResponseReader struct {
	source       *bufio.Reader
	recorded     bytes.Buffer
	lineBytes    int
	previousLine int
	lastRuneSize int
	canUnread    bool
	failed       error
}

func (r *imapMailResponseReader) Read(p []byte) (int, error) {
	if r.failed != nil {
		return 0, r.failed
	}
	r.canUnread = false
	n, err := r.source.Read(p)
	_, _ = r.recorded.Write(p[:n])
	return n, err
}

func (r *imapMailResponseReader) ReadRune() (rune, int, error) {
	if r.failed != nil {
		return 0, 0, r.failed
	}
	prefix, err := r.source.Peek(1)
	if err != nil {
		return 0, 0, err
	}
	first := prefix[0]
	value, size, err := r.source.ReadRune()
	if err != nil {
		return value, size, err
	}
	r.previousLine = r.lineBytes
	r.lineBytes += size
	if r.lineBytes > imapMailMaxProtocolLine {
		r.failed = fmt.Errorf("IMAP protocol line size limit exceeded")
		return 0, 0, r.failed
	}
	if value == '\n' {
		r.lineBytes = 0
	}
	if size == 1 {
		_ = r.recorded.WriteByte(first)
	} else {
		_, _ = r.recorded.Write(utf8.AppendRune(nil, value))
	}
	r.lastRuneSize = size
	r.canUnread = true
	return value, size, nil
}

func (r *imapMailResponseReader) UnreadRune() error {
	if r.failed != nil {
		return r.failed
	}
	if !r.canUnread {
		return fmt.Errorf("IMAP protocol reader has no rune to unread")
	}
	if err := r.source.UnreadRune(); err != nil {
		return err
	}
	r.recorded.Truncate(r.recorded.Len() - r.lastRuneSize)
	r.lineBytes = r.previousLine
	r.canUnread = false
	return nil
}

func (r *imapMailResponseReader) ReadString(delim byte) (string, error) {
	var text strings.Builder
	for {
		value, _, err := r.ReadRune()
		if err != nil {
			return text.String(), err
		}
		text.WriteRune(value)
		if value == rune(delim) {
			return text.String(), nil
		}
	}
}

var _ io.Reader = (*validatedMailConn)(nil)
