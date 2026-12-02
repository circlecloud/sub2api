package repository

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func readValidatedIMAPFixture(t *testing.T, fixture string, wireLimit int64) ([]byte, error) {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	require.NoError(t, client.SetDeadline(time.Now().Add(3*time.Second)))
	go func() { defer server.Close(); _, _ = io.WriteString(server, fixture) }()
	validated := newValidatedMailConn(client)
	if wireLimit > 0 {
		limited := &limitedMailConn{Conn: client}
		limited.remaining.Store(wireLimit)
		validated.input.source = bufio.NewReader(limited)
	}
	return io.ReadAll(validated)
}

func TestIMAPResponseValidationBoundsEveryLiteral(t *testing.T) {
	for _, tc := range []struct{ name, response string }{
		{"oversized", fmt.Sprintf("* 1 FETCH (BODY[] {%d}\r\n", mailReceiveMaxBody+2)},
		{"large-declaration", "* 1 FETCH (BODY[] {1073741824}\r\n"},
		{"nested", "* X ((NIL ({1073741824}\r\n"},
		{"overflow", "* X {18446744073709551616}\r\n"},
		{"non-sync", "* X {1073741824+}\r\n"},
		{"truncated", "* X {5}\r\nabc"},
		{"long-line", "* OK " + strings.Repeat("x", imapMailMaxProtocolLine) + "\r\n"},
		{"long-length", "* X {" + strings.Repeat("9", imapMailMaxProtocolLine) + "}\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := readValidatedIMAPFixture(t, tc.response, 0)
			require.Error(t, err)
			require.Empty(t, data, "no byte of an unvalidated response may reach the client parser")
		})
	}
}

func TestIMAPResponseValidationDoesNotForwardReadAhead(t *testing.T) {
	first := "* OK [CAPABILITY IMAP4rev1] greeting\r\n"
	// Both responses are sent in one write and fit into the upstream buffer.
	// Recording a TeeReader below bufio would leak the second declaration.
	data, err := readValidatedIMAPFixture(t, first+"* 1 FETCH (BODY[] {1073741824}\r\n", 0)
	require.Error(t, err)
	require.Equal(t, first, string(data))
}

func TestIMAPResponseValidationPreservesLiteralAndQuotedBytes(t *testing.T) {
	body := "body text\r\n{1073741824}\r\n(NIL) \\\" end"
	response := fmt.Sprintf("* X (({3}\r\nabc) (\"quoted {1073741824}\" {%d}\r\n%s))\r\n", len(body), body)
	response += "* OK invalid-utf8-\xff preserved\r\n"
	data, err := readValidatedIMAPFixture(t, response, 0)
	require.NoError(t, err)
	require.Equal(t, response, string(data))
	boundary := strings.Repeat("x", mailReceiveMaxBody+1)
	response = fmt.Sprintf("* X {%d}\r\n%s\r\n", len(boundary), boundary)
	data, err = readValidatedIMAPFixture(t, response, 0)
	require.NoError(t, err)
	require.Equal(t, response, string(data))
}

func TestIMAPResponseValidationRetainsTotalWireBudget(t *testing.T) {
	first := "* OK first\r\n"
	data, err := readValidatedIMAPFixture(t, first+"* OK "+strings.Repeat("x", 128)+"\r\n", 64)
	require.Error(t, err)
	require.Equal(t, first, string(data))
}

func TestIMAPGreetingLiteralIsLimitedBeforeClientConstruction(t *testing.T) {
	client, server := net.Pipe()
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	go func() { defer server.Close(); _, _ = io.WriteString(server, "* OK [ALERT {1073741824}\r\n") }()
	receiver := newIMAPMailReceiver()
	receiver.dial = func(context.Context, string, *tls.Config) (net.Conn, error) { return client, nil }
	cfg := mailReceiveConfig{host: "imap.example.com", port: 993, timeout: time.Second}
	started := time.Now()
	_, err := receiver.connect(context.Background(), cfg)
	require.Error(t, err)
	require.Less(t, time.Since(started), time.Second)
}
