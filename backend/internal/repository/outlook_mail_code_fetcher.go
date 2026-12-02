package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type outlookGraphAddress struct {
	EmailAddress struct {
		Name    string `json:"name"`
		Address string `json:"address"`
	} `json:"emailAddress"`
}

type outlookGraphMessage struct {
	ID       string                `json:"id"`
	Subject  string                `json:"subject"`
	From     outlookGraphAddress   `json:"from"`
	To       []outlookGraphAddress `json:"toRecipients"`
	Received time.Time             `json:"receivedDateTime"`
	IsRead   bool                  `json:"isRead"`
	Body     struct {
		ContentType string `json:"contentType"`
		Content     string `json:"content"`
	} `json:"body"`
}

const outlookGraphMessageFields = "id,subject,from,toRecipients,receivedDateTime,isRead,body"

func (r *outlookMailReceiver) list(ctx context.Context, provider *service.MailCodeProvider, mailbox *service.MailCodeMailbox, cfg mailReceiveConfig, since time.Time) ([]service.MailCodeMessage, error) {
	messages, err := r.graphList(ctx, provider, mailbox, cfg, since)
	if err == nil || !outlookCanUseIMAP(err) {
		return messages, err
	}
	return r.imapList(ctx, provider, mailbox, cfg, since)
}

func (r *outlookMailReceiver) get(ctx context.Context, provider *service.MailCodeProvider, mailbox *service.MailCodeMailbox, cfg mailReceiveConfig, locator mailMessageLocator) (*service.MailCodeMessage, error) {
	if locator.Protocol == "graph" {
		target := r.graphBaseURL + "/me/messages/" + url.PathEscape(locator.GraphID) + "?$select=" + url.QueryEscape(outlookGraphMessageFields)
		payload, err := r.graphRequest(ctx, provider, mailbox, cfg, target)
		if err != nil {
			return nil, err
		}
		var raw outlookGraphMessage
		if json.Unmarshal(payload, &raw) != nil || raw.ID == "" || raw.ID != locator.GraphID {
			return nil, fmt.Errorf("Microsoft Graph returned an invalid message")
		}
		return graphMailMessage(provider, mailbox, raw)
	}
	if locator.Protocol != "outlook-imap" || !outlookAllowedIMAPAddress(locator.Host) {
		return nil, invalidMailLocator()
	}
	cfg.host = strings.TrimSuffix(locator.Host, ":993")
	cfg.port = 993
	for attempt := 0; attempt < 2; attempt++ {
		token, err := r.accessToken(ctx, provider, mailbox, cfg, outlookIMAPResource, attempt > 0)
		if err != nil {
			return nil, err
		}
		message, err := r.imap.get(ctx, provider, token.mailbox, cfg, imapMailAuth{username: token.mailbox.Email, accessToken: token.value}, locator)
		if attempt == 0 && service.IsTerminalMailCodeError(err) && isMailAuthenticationError(err) {
			continue
		}
		return message, err
	}
	return nil, terminalMailError("mail_auth_failed", "Outlook IMAP 认证失败，请更新邮箱凭据")
}

func (r *outlookMailReceiver) graphList(ctx context.Context, provider *service.MailCodeProvider, mailbox *service.MailCodeMailbox, cfg mailReceiveConfig, since time.Time) ([]service.MailCodeMessage, error) {
	messages := make([]service.MailCodeMessage, 0)
	seen := make(map[string]bool)
	totalBytes := 0
	for _, folder := range []string{"inbox", "junkemail"} {
		query := url.Values{"$top": {"50"}, "$select": {outlookGraphMessageFields}, "$orderby": {"receivedDateTime desc"}}
		if !since.IsZero() {
			query.Set("$filter", "receivedDateTime ge "+inbucketCodeSinceWithLookback(since).UTC().Format(time.RFC3339))
		}
		base := r.graphBaseURL + "/me/mailFolders/" + folder + "/messages"
		next := base + "?" + query.Encode()
		visited := make(map[string]bool)
		folderCount := 0
		for page := 0; next != ""; page++ {
			if page >= 10 || visited[next] {
				return nil, fmt.Errorf("Microsoft Graph pagination limit exceeded")
			}
			visited[next] = true
			payload, err := r.graphRequest(ctx, provider, mailbox, cfg, next)
			if err != nil {
				if folder == "junkemail" && page == 0 && isGraphFolderMissing(err) {
					break
				}
				return nil, err
			}
			totalBytes += len(payload)
			if totalBytes > mailReceiveMaxBytes {
				return nil, fmt.Errorf("Microsoft Graph mailbox size limit exceeded")
			}
			var response struct {
				Value []outlookGraphMessage `json:"value"`
				Next  string                `json:"@odata.nextLink"`
			}
			if json.Unmarshal(payload, &response) != nil || response.Value == nil {
				return nil, fmt.Errorf("Microsoft Graph returned an invalid message list")
			}
			for _, raw := range response.Value {
				if raw.ID == "" {
					return nil, fmt.Errorf("Microsoft Graph returned an invalid message ID")
				}
				if seen[raw.ID] {
					continue
				}
				seen[raw.ID] = true
				message, err := graphMailMessage(provider, mailbox, raw)
				if err != nil {
					return nil, err
				}
				messages = append(messages, *message)
				folderCount++
				if folderCount >= mailReceiveMaxMessages {
					break
				}
			}
			if folderCount >= mailReceiveMaxMessages {
				break
			}
			next = response.Next
			if next != "" {
				nextURL, err := url.Parse(next)
				baseURL, _ := url.Parse(base)
				if err != nil || !trustedMailURL(nextURL, baseURL) || nextURL.Path != baseURL.Path {
					return nil, fmt.Errorf("Microsoft Graph pagination URL rejected")
				}
			}
		}
	}
	sort.SliceStable(messages, func(i, j int) bool {
		return inbucketMessageSummaryIsNewer(messages[i].MailCodeMessageSummary, messages[j].MailCodeMessageSummary)
	})
	if len(messages) > mailReceiveMaxMessages {
		messages = messages[:mailReceiveMaxMessages]
	}
	return messages, nil
}

func graphMailMessage(provider *service.MailCodeProvider, mailbox *service.MailCodeMailbox, raw outlookGraphMessage) (*service.MailCodeMessage, error) {
	if len(raw.Body.Content) > mailReceiveMaxBody || len(raw.ID) > 2048 {
		return nil, fmt.Errorf("Microsoft Graph message exceeds size limit")
	}
	locator := mailMessageLocator{ProviderID: provider.ID, MailboxID: mailbox.ID, Address: strings.ToLower(mailbox.Mailbox), Protocol: "graph", GraphID: raw.ID}
	message := &service.MailCodeMessage{MailCodeMessageSummary: service.MailCodeMessageSummary{ID: encodeMailLocator(locator), Subject: raw.Subject, From: raw.From.EmailAddress.Address, Seen: raw.IsRead, Size: int64(len(raw.Body.Content))}}
	if !raw.Received.IsZero() {
		date := raw.Received
		message.Date = &date
	}
	for _, recipient := range raw.To {
		message.To = append(message.To, recipient.EmailAddress.Address)
	}
	if strings.EqualFold(raw.Body.ContentType, "html") {
		message.HTML = raw.Body.Content
	} else {
		message.Text = raw.Body.Content
	}
	return message, nil
}

type graphMailError struct {
	status int
	code   string
}

func (e *graphMailError) Error() string {
	return fmt.Sprintf("Microsoft Graph mail request failed (status %d)", e.status)
}
func isGraphFolderMissing(err error) bool {
	e, ok := err.(*graphMailError)
	return ok && e.status == http.StatusNotFound && (e.code == "ErrorItemNotFound" || e.code == "ResourceNotFound")
}

func (r *outlookMailReceiver) graphRequest(ctx context.Context, provider *service.MailCodeProvider, mailbox *service.MailCodeMailbox, cfg mailReceiveConfig, target string) ([]byte, error) {
	for attempt := 0; attempt < 2; attempt++ {
		token, err := r.accessToken(ctx, provider, mailbox, cfg, outlookGraphResource, attempt > 0)
		if err != nil {
			return nil, err
		}
		payload, status, err := r.request(ctx, cfg, http.MethodGet, target, nil, token.value, true)
		if err != nil {
			return nil, err
		}
		if status >= 200 && status < 300 {
			return payload, nil
		}
		if status == http.StatusUnauthorized {
			if attempt == 0 {
				continue
			}
			return nil, terminalMailError("mail_auth_failed", "Outlook Graph 认证失败，请更新邮箱凭据")
		}
		var response struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(payload, &response)
		switch response.Error.Code {
		case "ErrorAccessDenied", "Authorization_RequestDenied", "AccessDenied", "MailboxNotEnabledForRESTAPI", "ErrorMailboxNotEnabledForRESTAPI", "ErrorInvalidUser":
			if status == http.StatusForbidden || status == http.StatusBadRequest || status == http.StatusNotFound {
				return nil, &outlookCompatibilityError{}
			}
		}
		return nil, &graphMailError{status: status, code: response.Error.Code}
	}
	return nil, terminalMailError("mail_auth_failed", "Outlook Graph 认证失败，请更新邮箱凭据")
}

func outlookAllowedIMAPAddress(address string) bool {
	return address == "outlook.office365.com:993" || address == "outlook.live.com:993"
}

func (r *outlookMailReceiver) imapList(ctx context.Context, provider *service.MailCodeProvider, mailbox *service.MailCodeMailbox, cfg mailReceiveConfig, since time.Time) ([]service.MailCodeMessage, error) {
	cfg.host, cfg.port = outlookIMAPHost, 993
	for attempt := 0; attempt < 2; attempt++ {
		token, err := r.accessToken(ctx, provider, mailbox, cfg, outlookIMAPResource, attempt > 0)
		if err != nil {
			return nil, err
		}
		messages, err := r.imap.list(ctx, provider, token.mailbox, cfg, imapMailAuth{username: token.mailbox.Email, accessToken: token.value}, "outlook-imap", since)
		if attempt == 0 && isMailAuthenticationError(err) {
			continue
		}
		return messages, err
	}
	return nil, terminalMailError("mail_auth_failed", "Outlook IMAP 认证失败，请更新邮箱凭据")
}

func isMailAuthenticationError(err error) bool {
	return service.IsTerminalMailCodeError(err) && infraerrors.Reason(err) == "mail_auth_failed"
}

func (r *outlookMailReceiver) testPublic(ctx context.Context, cfg mailReceiveConfig) error {
	_, status, err := r.request(ctx, cfg, http.MethodGet, r.graphBaseURL+"/me?$select=id", nil, "", true)
	if err != nil {
		return err
	}
	if status >= 200 && status < 400 || status == http.StatusUnauthorized || status == http.StatusForbidden {
		return nil
	}
	return fmt.Errorf("Microsoft Graph connection check failed (status %d)", status)
}

func (r *outlookMailReceiver) testMailbox(ctx context.Context, provider *service.MailCodeProvider, mailbox *service.MailCodeMailbox, cfg mailReceiveConfig) error {
	_, err := r.graphRequest(ctx, provider, mailbox, cfg, r.graphBaseURL+"/me/mailFolders/inbox?$select=id")
	if err == nil || !outlookCanUseIMAP(err) {
		return err
	}
	cfg.host, cfg.port = outlookIMAPHost, 993
	token, err := r.accessToken(ctx, provider, mailbox, cfg, outlookIMAPResource, false)
	if err != nil {
		return err
	}
	return r.imap.testMailbox(ctx, cfg, imapMailAuth{username: token.mailbox.Email, accessToken: token.value})
}
