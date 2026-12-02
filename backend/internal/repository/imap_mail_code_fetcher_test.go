package repository

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/emersion/go-imap"
	"github.com/stretchr/testify/require"
)

type fakeReceiveIMAPMessage struct {
	uid     uint32
	subject string
	from    string
	body    string
	size    uint32
}

type fakeReceiveIMAP struct {
	listener     net.Listener
	roots        *x509.CertPool
	mu           sync.Mutex
	commands     []string
	connections  map[net.Conn]bool
	uidValidity  uint32
	junk         bool
	junkError    bool
	empty        bool
	authError    bool
	hangFetch    bool
	fetchStarted chan struct{}
	once         sync.Once
	messages     []fakeReceiveIMAPMessage
}

func startReceiveIMAP(t *testing.T) *fakeReceiveIMAP {
	t.Helper()
	certificateServer := httptest.NewTLSServer(http.NotFoundHandler())
	tlsConfig := certificateServer.TLS.Clone()
	roots := x509.NewCertPool()
	roots.AddCert(certificateServer.Certificate())
	certificateServer.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := &fakeReceiveIMAP{listener: tls.NewListener(listener, tlsConfig), roots: roots, uidValidity: 88, connections: make(map[net.Conn]bool), fetchStarted: make(chan struct{})}
	go func() {
		for {
			connection, err := server.listener.Accept()
			if err != nil {
				return
			}
			server.mu.Lock()
			server.connections[connection] = true
			server.mu.Unlock()
			go server.serve(connection)
		}
	}()
	t.Cleanup(func() {
		_ = server.listener.Close()
		server.mu.Lock()
		defer server.mu.Unlock()
		for connection := range server.connections {
			_ = connection.Close()
		}
	})
	return server
}

func (s *fakeReceiveIMAP) serve(connection net.Conn) {
	defer func() { _ = connection.Close(); s.mu.Lock(); delete(s.connections, connection); s.mu.Unlock() }()
	_, _ = io.WriteString(connection, "* OK [CAPABILITY IMAP4rev1 AUTH=XOAUTH2 SASL-IR] local test\r\n")
	reader := bufio.NewReader(connection)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimSpace(line)
		parts := strings.SplitN(line, " ", 3)
		if len(parts) < 2 {
			return
		}
		tag, command := parts[0], strings.ToUpper(parts[1])
		s.mu.Lock()
		s.commands = append(s.commands, line)
		empty, authError, junk, junkError, hangFetch, validity := s.empty, s.authError, s.junk, s.junkError, s.hangFetch, s.uidValidity
		messages := append([]fakeReceiveIMAPMessage(nil), s.messages...)
		s.mu.Unlock()
		if messages == nil {
			messages = []fakeReceiveIMAPMessage{{uid: 42, subject: "OpenAI verification code", body: "From: OpenAI <noreply@openai.com>\r\nTo: box+tag@example.com\r\nSubject: OpenAI verification code\r\nMIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=local-test\r\n\r\n--local-test\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nOpenAI verification code: 123456\r\n--local-test\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<p>OpenAI verification code: <b>123456</b></p>\r\n--local-test--\r\n"}}
		}
		switch command {
		case "CAPABILITY":
			_, _ = fmt.Fprintf(connection, "* CAPABILITY IMAP4rev1 AUTH=XOAUTH2 SASL-IR\r\n%s OK capability\r\n", tag)
		case "LOGIN", "AUTHENTICATE":
			if authError {
				_, _ = fmt.Fprintf(connection, "%s NO authentication failed secret-password secret-token\r\n", tag)
			} else {
				_, _ = fmt.Fprintf(connection, "%s OK authenticated\r\n", tag)
			}
		case "LIST":
			_, _ = io.WriteString(connection, "* LIST () \"/\" \"INBOX\"\r\n")
			if junk {
				_, _ = io.WriteString(connection, "* LIST (\\Junk) \"/\" \"Junk Email\"\r\n")
			}
			_, _ = fmt.Fprintf(connection, "%s OK list\r\n", tag)
		case "EXAMINE":
			if junkError && strings.Contains(line, "Junk") {
				_, _ = fmt.Fprintf(connection, "%s NO folder read denied\r\n", tag)
				continue
			}
			count := len(messages)
			if empty {
				count = 0
			}
			_, _ = fmt.Fprintf(connection, "* FLAGS (\\Seen)\r\n* %d EXISTS\r\n* OK [UIDVALIDITY %d] stable\r\n* OK [UIDNEXT 100] next\r\n%s OK [READ-ONLY] examined\r\n", count, validity, tag)
		case "UID":
			if strings.Contains(line, " SEARCH ") {
				_, _ = io.WriteString(connection, "* SEARCH")
				for _, message := range messages {
					_, _ = fmt.Fprintf(connection, " %d", message.uid)
				}
				_, _ = fmt.Fprintf(connection, "\r\n%s OK search\r\n", tag)
				continue
			}
			if !strings.Contains(line, " FETCH ") {
				_, _ = fmt.Fprintf(connection, "%s BAD unsupported UID command\r\n", tag)
				continue
			}
			if hangFetch {
				s.once.Do(func() { close(s.fetchStarted) })
				_, _ = io.Copy(io.Discard, reader)
				return
			}
			fields := strings.Fields(line)
			if len(fields) < 4 {
				return
			}
			uids, err := imap.ParseSeqSet(fields[3])
			if err != nil {
				return
			}
			for index, message := range messages {
				if !uids.Contains(message.uid) {
					continue
				}
				size := message.size
				if size == 0 {
					size = uint32(len(message.body))
				}
				from := message.from
				if from == "" {
					from = "noreply@openai.com"
				}
				fromParts := strings.SplitN(from, "@", 2)
				if len(fromParts) != 2 {
					return
				}
				envelope := fmt.Sprintf(`("Sat, 24 Oct 2026 12:00:00 +0000" %q ((NIL NIL %q %q)) NIL NIL ((NIL NIL "box+tag" "example.com")) NIL NIL NIL "message-id")`, message.subject, fromParts[0], fromParts[1])
				_, _ = fmt.Fprintf(connection, "* %d FETCH (UID %d FLAGS () INTERNALDATE \"24-Oct-2026 12:00:00 +0000\" RFC822.SIZE %d ENVELOPE %s", index+1, message.uid, size, envelope)
				if strings.Contains(line, "BODY.PEEK") {
					body := message.body
					if len(body) > mailReceiveMaxBody+1 {
						body = body[:mailReceiveMaxBody+1]
					}
					_, _ = fmt.Fprintf(connection, " BODY[]<0> {%d}\r\n%s", len(body), body)
				}
				_, _ = io.WriteString(connection, ")\r\n")
			}
			_, _ = fmt.Fprintf(connection, "%s OK fetch\r\n", tag)
		default:
			_, _ = fmt.Fprintf(connection, "%s BAD read-only test server\r\n", tag)
		}
	}
}

func (s *fakeReceiveIMAP) receiver() *imapMailReceiver {
	receiver := newIMAPMailReceiver()
	receiver.dial = func(ctx context.Context, _ string, config *tls.Config) (net.Conn, error) {
		copyConfig := config.Clone()
		copyConfig.RootCAs = s.roots
		copyConfig.ServerName = "example.com"
		dialer := &tls.Dialer{Config: copyConfig}
		return dialer.DialContext(ctx, "tcp", s.listener.Addr().String())
	}
	return receiver
}

func receiveIMAPProvider(server *fakeReceiveIMAP) *service.MailCodeProvider {
	provider := receiveProvider(service.MailCodeProviderTypeIMAP)
	host, port, _ := net.SplitHostPort(server.listener.Addr().String())
	provider.Config["host"] = host
	provider.Config["port"], _ = strconv.Atoi(port)
	return provider
}

func TestIMAPMailReceiverReadOnlyUIDAndMIME(t *testing.T) {
	server := startReceiveIMAP(t)
	server.junk = true
	repo := newReceiveMailboxRepo(service.MailCodeProviderTypeIMAP)
	fetcher := NewMailCodeFetcher(repo).(*mailCodeFetcher)
	fetcher.imap = server.receiver()
	provider := receiveIMAPProvider(server)
	messages, err := fetcher.ListMessages(context.Background(), provider, "box+tag@example.com")
	require.NoError(t, err)
	require.Len(t, messages, 2)
	require.Equal(t, "OpenAI verification code", messages[0].Subject)
	server.mu.Lock()
	listCommands := strings.Join(server.commands, "\n")
	server.mu.Unlock()
	require.Contains(t, listCommands, "ENVELOPE")
	require.NotContains(t, listCommands, "BODY.PEEK")
	message, err := fetcher.GetMessage(context.Background(), provider, "box+tag@example.com", messages[0].ID)
	require.NoError(t, err)
	require.Contains(t, message.Text, "123456")
	require.Contains(t, message.HTML, "<b>123456</b>")
	require.False(t, message.Seen)
	locator, err := decodeMailLocator(message.ID, provider, repo.mailboxes[1])
	require.NoError(t, err)
	require.Equal(t, uint32(42), locator.UID)
	require.Equal(t, uint32(88), locator.UIDValidity)
	server.mu.Lock()
	commands := append([]string(nil), server.commands...)
	server.mu.Unlock()
	joined := strings.Join(commands, "\n")
	require.Contains(t, joined, "EXAMINE")
	require.Contains(t, joined, "UID SEARCH")
	require.Contains(t, joined, "UID FETCH")
	require.Contains(t, joined, "BODY.PEEK[]<0.")
	require.Contains(t, joined, `" password "`)
	for _, forbidden := range []string{" SELECT ", " STORE ", "EXPUNGE", " CLOSE", " BODY[]"} {
		require.NotContains(t, joined, forbidden)
	}
	server.mu.Lock()
	server.uidValidity = 89
	server.mu.Unlock()
	_, err = fetcher.GetMessage(context.Background(), provider, "box+tag@example.com", messages[0].ID)
	require.True(t, service.IsTerminalMailCodeError(err))
}

func TestIMAPMailReceiverLargeAttachmentsDoNotBlockOTP(t *testing.T) {
	for _, protocol := range []string{"imap", "outlook-imap"} {
		t.Run(protocol, func(t *testing.T) {
			server := startReceiveIMAP(t)
			server.messages = []fakeReceiveIMAPMessage{
				{uid: 99, subject: "Monthly newsletter", from: "news@example.org", size: mailReceiveMaxBody + 100, body: "large attachment is not downloaded"},
				{uid: 98, subject: "OpenAI verification code", size: mailReceiveMaxBody + 100, body: "oversized candidate is not downloaded"},
				{uid: 97, subject: "OpenAI verification code", size: 1, body: strings.Repeat("x", mailReceiveMaxBody+10)},
				{uid: 42, subject: "OpenAI verification code", body: "From: noreply@openai.com\r\nTo: box+tag@example.com\r\nSubject: OpenAI verification code\r\nContent-Type: text/plain\r\n\r\nOpenAI verification code: 654321"},
			}
			repo := newReceiveMailboxRepo(service.MailCodeProviderTypeIMAP)
			fetcher := NewMailCodeFetcher(repo).(*mailCodeFetcher)
			fetcher.imap = server.receiver()
			provider := receiveIMAPProvider(server)
			if protocol == "outlook-imap" {
				repo = newReceiveMailboxRepo(service.MailCodeProviderTypeOutlook)
				oauth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
					if request.URL.Path == "/imap-token" {
						_, _ = io.WriteString(w, `{"access_token":"imap-access","expires_in":3600}`)
						return
					}
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"error":"invalid_scope"}`)
				}))
				defer oauth.Close()
				fetcher = localOutlookFetcher(repo, oauth)
				fetcher.outlook.imap = server.receiver()
				provider = receiveProvider(service.MailCodeProviderTypeOutlook)
			}
			messages, err := fetcher.ListMessages(context.Background(), provider, "box+tag@example.com")
			require.NoError(t, err)
			require.Len(t, messages, 4)
			server.mu.Lock()
			metadataCommands := strings.Join(server.commands, "\n")
			server.mu.Unlock()
			require.NotContains(t, metadataCommands, "BODY.PEEK")
			_, err = fetcher.GetMessage(context.Background(), provider, "box+tag@example.com", messages[0].ID)
			require.ErrorIs(t, err, errMailMessageTooLarge)
			result, err := fetcher.WaitForOpenAICode(context.Background(), provider, "box+tag@example.com", time.Date(2026, 10, 24, 11, 59, 0, 0, time.UTC))
			require.NoError(t, err)
			require.Equal(t, "654321", result.Code)
			require.False(t, result.Message.Seen)
			server.mu.Lock()
			commands := append([]string(nil), server.commands...)
			server.mu.Unlock()
			bodyRequests := 0
			for _, command := range commands {
				if !strings.Contains(command, "BODY.PEEK") {
					continue
				}
				bodyRequests++
				require.NotContains(t, command, "FETCH 99 ")
				require.NotContains(t, command, "FETCH 98 ")
			}
			require.Equal(t, 2, bodyRequests, "only the bounded candidate and the valid OTP need bodies")
		})
	}
}

func TestIMAPMailReceiverEmptyMailboxAndFolderErrors(t *testing.T) {
	server := startReceiveIMAP(t)
	server.empty = true
	repo := newReceiveMailboxRepo(service.MailCodeProviderTypeIMAP)
	fetcher := NewMailCodeFetcher(repo).(*mailCodeFetcher)
	fetcher.imap = server.receiver()
	provider := receiveIMAPProvider(server)
	require.NoError(t, fetcher.TestMailbox(context.Background(), provider, "box+tag@example.com"))
	messages, err := fetcher.ListMessages(context.Background(), provider, "box+tag@example.com")
	require.NoError(t, err)
	require.Empty(t, messages)
	server.mu.Lock()
	server.junk = true
	server.junkError = true
	server.mu.Unlock()
	_, err = fetcher.ListMessages(context.Background(), provider, "box+tag@example.com")
	require.Error(t, err)
	require.Contains(t, err.Error(), "folder selection")
}

func TestIMAPMailReceiverAuthenticationErrorsAreTerminalAndRedacted(t *testing.T) {
	server := startReceiveIMAP(t)
	server.authError = true
	repo := newReceiveMailboxRepo(service.MailCodeProviderTypeIMAP)
	fetcher := NewMailCodeFetcher(repo).(*mailCodeFetcher)
	fetcher.imap = server.receiver()
	err := fetcher.TestMailbox(context.Background(), receiveIMAPProvider(server), "box+tag@example.com")
	require.True(t, service.IsTerminalMailCodeError(err))
	require.NotContains(t, err.Error(), "secret-password")
	require.NotContains(t, err.Error(), "secret-token")
}

func TestIMAPMailReceiverCancellationClosesConnection(t *testing.T) {
	server := startReceiveIMAP(t)
	server.hangFetch = true
	repo := newReceiveMailboxRepo(service.MailCodeProviderTypeIMAP)
	fetcher := NewMailCodeFetcher(repo).(*mailCodeFetcher)
	fetcher.imap = server.receiver()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := fetcher.ListMessages(ctx, receiveIMAPProvider(server), "box+tag@example.com")
		done <- err
	}()
	select {
	case <-server.fetchStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("fetch did not start")
	}
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(3 * time.Second):
		t.Fatal("cancel did not close the IMAP connection")
	}
}

func TestIMAPMailReceiverRejectsUntrustedTLS(t *testing.T) {
	server := startReceiveIMAP(t)
	provider := receiveIMAPProvider(server)
	cfg, err := parseMailReceiveConfig(provider)
	require.NoError(t, err)
	err = newIMAPMailReceiver().testPublic(context.Background(), cfg)
	require.Error(t, err)
}

func TestParseMailMIMECharsetAndLimits(t *testing.T) {
	message, err := parseMailMIME([]byte("Subject: =?ISO-8859-1?Q?V=E9rification?=\r\nContent-Type: text/plain; charset=iso-8859-1\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\nCode: 123456 caf=E9"))
	require.NoError(t, err)
	require.Equal(t, "Vérification", message.Subject)
	require.Contains(t, message.Text, "café")
	_, err = parseMailMIME([]byte("Content-Type: text/plain\r\n\r\n" + strings.Repeat("x", mailReceiveMaxBody+1)))
	require.Error(t, err)
}
