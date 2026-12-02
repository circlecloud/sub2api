package repository

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/emersion/go-imap"
	imapclient "github.com/emersion/go-imap/client"
	_ "github.com/emersion/go-message/charset"
	messagemail "github.com/emersion/go-message/mail"
)

type imapMailAuth struct{ username, password, accessToken string }

type imapMailReceiver struct {
	// Only tests replace the dialer. Production always uses verified TLS.
	dial func(context.Context, string, *tls.Config) (net.Conn, error)
}

type imapMailSession struct {
	client *imapclient.Client
	conn   net.Conn
	stop   func() bool
}

type limitedMailConn struct {
	net.Conn
	remaining atomic.Int64
}

func (c *limitedMailConn) Read(p []byte) (int, error) {
	remaining := c.remaining.Load()
	if remaining <= 0 {
		return 0, fmt.Errorf("IMAP response size limit exceeded")
	}
	if int64(len(p)) > remaining {
		p = p[:remaining]
	}
	n, err := c.Conn.Read(p)
	c.remaining.Add(-int64(n))
	return n, err
}

func newIMAPMailReceiver() *imapMailReceiver {
	return &imapMailReceiver{dial: func(ctx context.Context, address string, config *tls.Config) (net.Conn, error) {
		dialer := tls.Dialer{NetDialer: &net.Dialer{Timeout: 10 * time.Second}, Config: config}
		return dialer.DialContext(ctx, "tcp", address)
	}}
}

func passwordMailAuth(mailbox *service.MailCodeMailbox) imapMailAuth {
	username := mailCredential(mailbox, "username")
	if username == "" {
		username = mailbox.Email
	}
	password, _ := mailbox.Credentials["password"].(string)
	return imapMailAuth{username: username, password: password}
}

func (r *imapMailReceiver) connect(ctx context.Context, cfg mailReceiveConfig) (*imapMailSession, error) {
	conn, err := r.dial(ctx, cfg.address(), &tls.Config{ServerName: cfg.host, MinVersion: tls.VersionTLS12})
	if err != nil {
		return nil, mailReceiveError(ctx, "IMAP TLS connection", err)
	}
	deadline := time.Now().Add(cfg.timeout)
	if outer, ok := ctx.Deadline(); ok && outer.Before(deadline) {
		deadline = outer
	}
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return nil, mailReceiveError(ctx, "IMAP deadline", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	client, err := imapclient.New(newValidatedMailConn(conn))
	if err != nil {
		stop()
		_ = conn.Close()
		return nil, mailReceiveError(ctx, "IMAP greeting", err)
	}
	client.ErrorLog = log.New(io.Discard, "", 0)
	client.Timeout = time.Until(deadline)
	return &imapMailSession{client: client, conn: conn, stop: stop}, nil
}

func (s *imapMailSession) close() {
	s.stop()
	// Closing the transport neither expunges nor mutates the selected mailbox.
	_ = s.conn.Close()
}

func (s *imapMailSession) authenticate(ctx context.Context, auth imapMailAuth) error {
	var err error
	if auth.accessToken != "" {
		err = s.client.Authenticate(&mailXOAUTH2Client{username: auth.username, token: auth.accessToken})
	} else {
		err = s.client.Login(auth.username, auth.password)
	}
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, imapclient.ErrLoginDisabled) || imapAuthenticationRejected(err) {
		return terminalMailError("mail_auth_failed", "邮箱认证失败，请检查或更新收件凭据")
	}
	return mailReceiveError(ctx, "IMAP authentication", err)
}

func imapAuthenticationRejected(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	for _, phrase := range []string{"authenticationfailed", "authentication failed", "authenticate failed", "invalid credentials", "login failed", "logon failure", "invalid user", "wrong password", "authentication unsuccessful", "login denied"} {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}

type mailXOAUTH2Client struct{ username, token string }

func (c *mailXOAUTH2Client) Start() (string, []byte, error) {
	return "XOAUTH2", []byte("user=" + c.username + "\x01auth=Bearer " + c.token + "\x01\x01"), nil
}
func (c *mailXOAUTH2Client) Next(challenge []byte) ([]byte, error) { return []byte{}, nil }

func (r *imapMailReceiver) testPublic(ctx context.Context, cfg mailReceiveConfig) error {
	session, err := r.connect(ctx, cfg)
	if err != nil {
		return err
	}
	defer session.close()
	return nil
}

func (r *imapMailReceiver) testMailbox(ctx context.Context, cfg mailReceiveConfig, auth imapMailAuth) error {
	session, err := r.connect(ctx, cfg)
	if err != nil {
		return err
	}
	defer session.close()
	if err := session.authenticate(ctx, auth); err != nil {
		return err
	}
	_, err = session.client.Select("INBOX", true)
	if err != nil {
		return mailReceiveError(ctx, "IMAP read-only mailbox check", err)
	}
	return nil
}

func (r *imapMailReceiver) list(ctx context.Context, provider *service.MailCodeProvider, mailbox *service.MailCodeMailbox, cfg mailReceiveConfig, auth imapMailAuth, protocol string, since time.Time) ([]service.MailCodeMessage, error) {
	session, err := r.connect(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer session.close()
	if err := session.authenticate(ctx, auth); err != nil {
		return nil, err
	}
	folders, err := session.folders(ctx)
	if err != nil {
		return nil, err
	}
	messages := make([]service.MailCodeMessage, 0)
	for _, folder := range folders {
		status, err := session.client.Select(folder, true)
		if err != nil {
			return nil, mailReceiveError(ctx, "IMAP read-only folder selection", err)
		}
		if status.UidValidity == 0 {
			return nil, fmt.Errorf("IMAP server omitted UIDVALIDITY")
		}
		if status.Messages == 0 {
			continue
		}
		if status.UidNext <= 1 {
			return nil, fmt.Errorf("IMAP server omitted UIDNEXT")
		}
		uidRange := new(imap.SeqSet)
		uidRange.AddRange(1, status.UidNext-1)
		criteria := imap.NewSearchCriteria()
		criteria.Uid = uidRange
		if !since.IsZero() {
			criteria.Since = inbucketCodeSinceWithLookback(since).Add(-24 * time.Hour)
		}
		uids, err := session.client.UidSearch(criteria)
		if err != nil {
			return nil, mailReceiveError(ctx, "IMAP UID search", err)
		}
		sort.Slice(uids, func(i, j int) bool { return uids[i] > uids[j] })
		if len(uids) > mailReceiveMaxMessages {
			uids = uids[:mailReceiveMaxMessages]
		}
		if len(uids) == 0 {
			continue
		}
		locator := mailMessageLocator{ProviderID: provider.ID, MailboxID: mailbox.ID, Address: strings.ToLower(mailbox.Mailbox), Protocol: protocol, Host: cfg.address(), Folder: folder, UIDValidity: status.UidValidity}
		found, err := session.fetch(ctx, uids, locator, false)
		if err != nil {
			return nil, err
		}
		messages = append(messages, found...)
	}
	sort.SliceStable(messages, func(i, j int) bool {
		return inbucketMessageSummaryIsNewer(messages[i].MailCodeMessageSummary, messages[j].MailCodeMessageSummary)
	})
	if len(messages) > mailReceiveMaxMessages {
		messages = messages[:mailReceiveMaxMessages]
	}
	return messages, nil
}

func (r *imapMailReceiver) get(ctx context.Context, provider *service.MailCodeProvider, mailbox *service.MailCodeMailbox, cfg mailReceiveConfig, auth imapMailAuth, locator mailMessageLocator) (*service.MailCodeMessage, error) {
	if locator.Host != cfg.address() {
		return nil, invalidMailLocator()
	}
	session, err := r.connect(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer session.close()
	if err := session.authenticate(ctx, auth); err != nil {
		return nil, err
	}
	folders, err := session.folders(ctx)
	if err != nil {
		return nil, err
	}
	allowed := false
	for _, folder := range folders {
		if folder == locator.Folder {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, invalidMailLocator()
	}
	status, err := session.client.Select(locator.Folder, true)
	if err != nil {
		return nil, mailReceiveError(ctx, "IMAP read-only folder selection", err)
	}
	if status.UidValidity != locator.UIDValidity {
		return nil, terminalMailError("mail_message_expired", "邮箱内容已变更，请重新加载邮件列表")
	}
	metadata, err := session.fetch(ctx, []uint32{locator.UID}, locator, false)
	if err != nil {
		return nil, err
	}
	if len(metadata) != 1 {
		return nil, fmt.Errorf("IMAP message no longer exists")
	}
	if metadata[0].Size > mailReceiveMaxBody {
		return nil, errMailMessageTooLarge
	}
	messages, err := session.fetch(ctx, []uint32{locator.UID}, locator, true)
	if err != nil {
		return nil, err
	}
	if len(messages) != 1 {
		return nil, fmt.Errorf("IMAP message no longer exists")
	}
	return &messages[0], nil
}

func (s *imapMailSession) folders(ctx context.Context) ([]string, error) {
	ch := make(chan *imap.MailboxInfo, 16)
	done := make(chan error, 1)
	go func() { done <- s.client.List("", "*", ch) }()
	folders := []string{"INBOX"}
	count := 0
	for folder := range ch {
		count++
		if count > 1000 {
			continue
		}
		if folder == nil || strings.EqualFold(folder.Name, "INBOX") || !imapJunkFolder(folder) {
			continue
		}
		if len(folders) < 8 {
			folders = append(folders, folder.Name)
		}
	}
	if err := <-done; err != nil {
		return nil, mailReceiveError(ctx, "IMAP folder discovery", err)
	}
	if count > 1000 {
		return nil, fmt.Errorf("IMAP folder count limit exceeded")
	}
	return folders, nil
}

func imapJunkFolder(folder *imap.MailboxInfo) bool {
	junk := false
	for _, attribute := range folder.Attributes {
		if strings.EqualFold(attribute, "\\Noselect") {
			return false
		}
		if strings.EqualFold(attribute, "\\Junk") {
			junk = true
		}
	}
	if junk {
		return true
	}
	name := folder.Name
	if folder.Delimiter != "" {
		parts := strings.Split(name, folder.Delimiter)
		name = parts[len(parts)-1]
	}
	switch strings.ToLower(name) {
	case "junk", "spam", "junk email", "junk e-mail", "垃圾邮件", "垃圾郵件":
		return true
	}
	return false
}

func (s *imapMailSession) fetch(ctx context.Context, uids []uint32, locator mailMessageLocator, includeBody bool) ([]service.MailCodeMessage, error) {
	uidset := new(imap.SeqSet)
	allowed := make(map[uint32]bool, len(uids))
	for _, uid := range uids {
		if uid > 0 {
			uidset.AddNum(uid)
			allowed[uid] = true
		}
	}
	section := &imap.BodySectionName{Peek: true, Partial: []int{0, mailReceiveMaxBody + 1}}
	items := []imap.FetchItem{imap.FetchUid, imap.FetchFlags, imap.FetchInternalDate, imap.FetchRFC822Size, imap.FetchEnvelope}
	if includeBody {
		items = append(items, section.FetchItem())
	}
	ch := make(chan *imap.Message, 4)
	done := make(chan error, 1)
	go func() { done <- s.client.UidFetch(uidset, items, ch) }()
	messages := make([]service.MailCodeMessage, 0, len(uids))
	var readErr error
	for raw := range ch {
		if readErr != nil {
			continue
		}
		if raw == nil || !allowed[raw.Uid] {
			readErr = fmt.Errorf("IMAP returned an unexpected UID")
			continue
		}
		delete(allowed, raw.Uid)
		message := &service.MailCodeMessage{}
		messageSize := int64(raw.Size)
		if includeBody {
			if raw.Size > mailReceiveMaxBody {
				readErr = errMailMessageTooLarge
				continue
			}
			body := raw.GetBody(section)
			if body == nil {
				readErr = fmt.Errorf("IMAP message body is unavailable")
				continue
			}
			data, err := io.ReadAll(io.LimitReader(body, mailReceiveMaxBody+1))
			if err != nil {
				readErr = mailReceiveError(ctx, "IMAP body read", err)
				continue
			}
			if len(data) > mailReceiveMaxBody {
				readErr = errMailMessageTooLarge
				continue
			}
			if int64(len(data)) > messageSize {
				messageSize = int64(len(data))
			}
			message, err = parseMailMIME(data)
			if err != nil {
				readErr = err
				continue
			}
		} else {
			if raw.Envelope == nil {
				readErr = fmt.Errorf("IMAP message envelope is unavailable")
				continue
			}
			message.Subject = raw.Envelope.Subject
			var from []string
			for _, address := range raw.Envelope.From {
				if address != nil {
					from = append(from, address.Address())
				}
			}
			message.From = strings.Join(from, ", ")
			for _, address := range raw.Envelope.To {
				if address != nil {
					message.To = append(message.To, address.Address())
				}
			}
			if !raw.Envelope.Date.IsZero() {
				date := raw.Envelope.Date
				message.Date = &date
			}
		}
		locator.UID = raw.Uid
		message.ID = encodeMailLocator(locator)
		message.Size = messageSize
		if !raw.InternalDate.IsZero() {
			date := raw.InternalDate
			message.Date = &date
		}
		for _, flag := range raw.Flags {
			if strings.EqualFold(flag, imap.SeenFlag) {
				message.Seen = true
			}
		}
		messages = append(messages, *message)
	}
	if err := <-done; err != nil {
		return nil, mailReceiveError(ctx, "IMAP UID body fetch", err)
	}
	if readErr != nil {
		return nil, readErr
	}
	return messages, nil
}

func parseMailMIME(data []byte) (*service.MailCodeMessage, error) {
	reader, err := messagemail.CreateReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode MIME message failed")
	}
	defer reader.Close()
	message := &service.MailCodeMessage{}
	message.Subject, _ = reader.Header.Subject()
	if addresses, err := reader.Header.AddressList("From"); err == nil {
		values := make([]string, 0, len(addresses))
		for _, address := range addresses {
			values = append(values, address.String())
		}
		message.From = strings.Join(values, ", ")
	}
	if addresses, err := reader.Header.AddressList("To"); err == nil {
		for _, address := range addresses {
			message.To = append(message.To, address.Address)
		}
	}
	if date, err := reader.Header.Date(); err == nil && !date.IsZero() {
		message.Date = &date
	}
	total := 0
	for count := 0; ; count++ {
		if count >= 100 {
			return nil, fmt.Errorf("MIME part count limit exceeded")
		}
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("decode MIME part failed")
		}
		inline, ok := part.Header.(*messagemail.InlineHeader)
		if !ok {
			continue
		}
		contentType, _, err := inline.ContentType()
		if err != nil {
			return nil, fmt.Errorf("invalid MIME content type")
		}
		if contentType != "text/plain" && contentType != "text/html" {
			continue
		}
		content, err := io.ReadAll(io.LimitReader(part.Body, int64(mailReceiveMaxBody-total+1)))
		if err != nil {
			return nil, fmt.Errorf("decode MIME body failed")
		}
		total += len(content)
		if total > mailReceiveMaxBody {
			return nil, fmt.Errorf("decoded MIME body exceeds size limit")
		}
		if contentType == "text/html" {
			if message.HTML != "" {
				message.HTML += "\n"
			}
			message.HTML += string(content)
		} else {
			if message.Text != "" {
				message.Text += "\n"
			}
			message.Text += string(content)
		}
	}
	return message, nil
}
