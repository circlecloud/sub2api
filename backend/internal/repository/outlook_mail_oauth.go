package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"golang.org/x/sync/singleflight"
)

const (
	outlookGraphResource = "graph"
	outlookIMAPResource  = "imap"
	outlookGraphTokenURL = "https://login.microsoftonline.com/common/oauth2/v2.0/token"
	outlookIMAPTokenURL  = "https://login.microsoftonline.com/consumers/oauth2/v2.0/token"
	outlookGraphBaseURL  = "https://graph.microsoft.com/v1.0"
	outlookIMAPHost      = "outlook.office365.com"
)

type outlookAccessToken struct {
	value       string
	expires     time.Time
	fingerprint string
	mailbox     *service.MailCodeMailbox
}

type outlookMailReceiver struct {
	mailboxes     service.MailCodeMailboxRepository
	imap          *imapMailReceiver
	graphBaseURL  string
	graphTokenURL string
	imapTokenURL  string
	// Tests inject an HTTP client, never alternate endpoints via provider config.
	httpClient *http.Client
	mu         sync.Mutex
	tokens     map[string]outlookAccessToken
	refresh    singleflight.Group
}

type outlookCompatibilityError struct{}

func (*outlookCompatibilityError) Error() string {
	return "Microsoft Graph is not available for this mailbox authorization"
}
func outlookCanUseIMAP(err error) bool {
	var compatibility *outlookCompatibilityError
	return errors.As(err, &compatibility)
}

func newOutlookMailReceiver(mailboxes service.MailCodeMailboxRepository, imap *imapMailReceiver) *outlookMailReceiver {
	return &outlookMailReceiver{mailboxes: mailboxes, imap: imap, graphBaseURL: outlookGraphBaseURL, graphTokenURL: outlookGraphTokenURL, imapTokenURL: outlookIMAPTokenURL, tokens: make(map[string]outlookAccessToken)}
}

func outlookCredentialsFingerprint(mailbox *service.MailCodeMailbox) string {
	digest := sha256.Sum256([]byte(mailCredential(mailbox, "client_id") + "\x00" + mailCredential(mailbox, "refresh_token")))
	return hex.EncodeToString(digest[:])
}

func outlookTokenKey(providerID, mailboxID int64, resource string) string {
	return strconv.FormatInt(providerID, 10) + ":" + strconv.FormatInt(mailboxID, 10) + ":" + resource
}

func (r *outlookMailReceiver) currentMailbox(ctx context.Context, provider *service.MailCodeProvider, mailbox *service.MailCodeMailbox) (*service.MailCodeMailbox, error) {
	current, err := r.mailboxes.GetByProviderAndID(ctx, provider.ID, mailbox.ID)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, terminalMailError("mailbox_unavailable", "邮箱不存在或不可用")
	}
	if err := validateReceiveMailbox(provider, current, mailbox.Mailbox); err != nil {
		return nil, err
	}
	return current, nil
}

func (r *outlookMailReceiver) cachedToken(key, fingerprint string) (outlookAccessToken, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	token, exists := r.tokens[key]
	return token, exists && token.fingerprint == fingerprint && time.Until(token.expires) > 30*time.Second
}

func (r *outlookMailReceiver) accessToken(ctx context.Context, provider *service.MailCodeProvider, mailbox *service.MailCodeMailbox, cfg mailReceiveConfig, resource string, force bool) (outlookAccessToken, error) {
	key := outlookTokenKey(provider.ID, mailbox.ID, resource)
	current, err := r.currentMailbox(ctx, provider, mailbox)
	if err != nil {
		return outlookAccessToken{}, err
	}
	fingerprint := outlookCredentialsFingerprint(current)
	if force {
		r.mu.Lock()
		delete(r.tokens, key)
		r.mu.Unlock()
	} else if token, ok := r.cachedToken(key, fingerprint); ok {
		token.mailbox = current
		return token, nil
	}
	result := r.refresh.DoChan(key, func() (any, error) {
		// Refresh belongs to the shared mailbox/resource operation, not the
		// first waiter. Each caller still observes its own cancellation below.
		refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.timeout)
		defer cancel()
		for attempt := 0; attempt < 3; attempt++ {
			current, err := r.currentMailbox(refreshCtx, provider, mailbox)
			if err != nil {
				return nil, err
			}
			fingerprint := outlookCredentialsFingerprint(current)
			if token, ok := r.cachedToken(key, fingerprint); ok {
				token.mailbox = current
				return token, nil
			}
			token, newRefreshToken, err := r.refreshToken(refreshCtx, current, cfg, resource)
			if err != nil {
				// Another resource refresh or an administrator edit can replace
				// the refresh token while this request is in flight.
				if service.IsTerminalMailCodeError(err) {
					latest, reloadErr := r.currentMailbox(refreshCtx, provider, current)
					if reloadErr != nil {
						return nil, reloadErr
					}
					if outlookCredentialsFingerprint(latest) != fingerprint {
						continue
					}
				}
				return nil, err
			}
			if newRefreshToken != "" && newRefreshToken != mailCredential(current, "refresh_token") {
				writer, ok := r.mailboxes.(service.MailCodeMailboxCredentialsRepository)
				if !ok {
					return nil, fmt.Errorf("mailbox credential persistence is unavailable")
				}
				updated, err := writer.UpdateOutlookRefreshToken(refreshCtx, provider.ID, current.ID, mailCredential(current, "client_id"), mailCredential(current, "refresh_token"), newRefreshToken)
				if err != nil {
					return nil, mailReceiveError(refreshCtx, "save refreshed mailbox authorization", err)
				}
				if !updated {
					continue
				}
				// Copy before changing a map supplied by the repository.
				copyMailbox := *current
				copyMailbox.Credentials = make(map[string]any, len(current.Credentials))
				for field, value := range current.Credentials {
					copyMailbox.Credentials[field] = value
				}
				copyMailbox.Credentials["refresh_token"] = newRefreshToken
				current = &copyMailbox
			}
			latest, err := r.currentMailbox(refreshCtx, provider, current)
			if err != nil {
				return nil, err
			}
			if outlookCredentialsFingerprint(latest) != outlookCredentialsFingerprint(current) {
				continue
			}
			token.fingerprint = outlookCredentialsFingerprint(latest)
			token.mailbox = latest
			r.mu.Lock()
			if r.tokens == nil {
				r.tokens = make(map[string]outlookAccessToken)
			}
			for existing, value := range r.tokens {
				if !value.expires.After(time.Now()) {
					delete(r.tokens, existing)
				}
			}
			if len(r.tokens) >= 1024 {
				for existing := range r.tokens {
					delete(r.tokens, existing)
					break
				}
			}
			r.tokens[key] = token
			r.mu.Unlock()
			return token, nil
		}
		return nil, fmt.Errorf("mailbox authorization changed during refresh; try again")
	})
	select {
	case <-ctx.Done():
		return outlookAccessToken{}, ctx.Err()
	case completed := <-result:
		if completed.Err != nil {
			return outlookAccessToken{}, completed.Err
		}
		token := completed.Val.(outlookAccessToken)
		// A waiter may have joined a refresh started before a concurrent edit.
		latest, err := r.currentMailbox(ctx, provider, mailbox)
		if err != nil {
			return outlookAccessToken{}, err
		}
		if token.fingerprint != outlookCredentialsFingerprint(latest) {
			return outlookAccessToken{}, fmt.Errorf("mailbox authorization changed during refresh; try again")
		}
		token.mailbox = latest
		return token, nil
	}
}

func (r *outlookMailReceiver) refreshToken(ctx context.Context, mailbox *service.MailCodeMailbox, cfg mailReceiveConfig, resource string) (outlookAccessToken, string, error) {
	target := r.graphTokenURL
	scope := "https://graph.microsoft.com/.default"
	if resource == outlookIMAPResource {
		target = r.imapTokenURL
		scope = "https://outlook.office.com/IMAP.AccessAsUser.All offline_access"
	}
	form := url.Values{"client_id": {mailCredential(mailbox, "client_id")}, "refresh_token": {mailCredential(mailbox, "refresh_token")}, "grant_type": {"refresh_token"}, "scope": {scope}}
	payload, status, err := r.request(ctx, cfg, http.MethodPost, target, []byte(form.Encode()), "", false)
	if err != nil {
		return outlookAccessToken{}, "", err
	}
	var response struct {
		AccessToken  string      `json:"access_token"`
		RefreshToken string      `json:"refresh_token"`
		ExpiresIn    json.Number `json:"expires_in"`
		Error        string      `json:"error"`
	}
	if json.Unmarshal(payload, &response) != nil {
		return outlookAccessToken{}, "", fmt.Errorf("Microsoft OAuth returned an invalid response")
	}
	if status < 200 || status >= 300 || response.Error != "" {
		switch response.Error {
		case "invalid_grant", "invalid_client", "unauthorized_client", "interaction_required", "login_required":
			return outlookAccessToken{}, "", terminalMailError("mail_auth_failed", "Outlook 授权已失效，请更新邮箱凭据")
		case "invalid_scope", "invalid_resource", "consent_required":
			if resource == outlookGraphResource {
				return outlookAccessToken{}, "", &outlookCompatibilityError{}
			}
			return outlookAccessToken{}, "", terminalMailError("mail_auth_failed", "Outlook 授权不具备 IMAP 收件权限")
		}
		return outlookAccessToken{}, "", fmt.Errorf("Microsoft OAuth request failed (status %d)", status)
	}
	seconds, err := strconv.ParseInt(string(response.ExpiresIn), 10, 64)
	if err != nil || seconds <= 0 || seconds > 24*60*60 || strings.TrimSpace(response.AccessToken) == "" || len(response.AccessToken) > 64<<10 || len(response.RefreshToken) > 64<<10 {
		return outlookAccessToken{}, "", fmt.Errorf("Microsoft OAuth returned invalid token data")
	}
	return outlookAccessToken{value: response.AccessToken, expires: time.Now().Add(time.Duration(seconds) * time.Second)}, strings.TrimSpace(response.RefreshToken), nil
}

func (r *outlookMailReceiver) client(cfg mailReceiveConfig, origin *url.URL) (*http.Client, error) {
	shared := r.httpClient
	if shared == nil {
		var err error
		shared, err = httpclient.GetClient(httpclient.Options{Timeout: cfg.timeout, ResponseHeaderTimeout: cfg.timeout, ValidateResolvedIP: true})
		if err != nil {
			return nil, fmt.Errorf("mail HTTP client configuration failed")
		}
	}
	copied := *shared
	copied.Timeout = cfg.timeout
	copied.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 || !trustedMailURL(req.URL, origin) {
			return fmt.Errorf("mail HTTP redirect rejected")
		}
		return nil
	}
	return &copied, nil
}

func trustedMailURL(target, origin *url.URL) bool {
	return target != nil && origin != nil && target.Scheme == origin.Scheme && strings.EqualFold(target.Host, origin.Host) && target.User == nil && target.Fragment == ""
}

func (r *outlookMailReceiver) request(ctx context.Context, cfg mailReceiveConfig, method, target string, body []byte, accessToken string, graph bool) ([]byte, int, error) {
	originValue := r.graphTokenURL
	if graph {
		originValue = r.graphBaseURL
	} else if target == r.imapTokenURL {
		originValue = r.imapTokenURL
	}
	origin, err := url.Parse(originValue)
	if err != nil {
		return nil, 0, fmt.Errorf("mail HTTP origin is invalid")
	}
	targetURL, err := url.Parse(target)
	if err != nil || !trustedMailURL(targetURL, origin) {
		return nil, 0, fmt.Errorf("mail HTTP endpoint rejected")
	}
	client, err := r.client(cfg, origin)
	if err != nil {
		return nil, 0, err
	}
	for attempt := 0; attempt < 3; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, target, strings.NewReader(string(body)))
		if err != nil {
			return nil, 0, fmt.Errorf("mail HTTP request is invalid")
		}
		req.Header.Set("Accept", "application/json")
		if graph {
			req.Header.Set("Prefer", `IdType="ImmutableId", outlook.body-content-type="html"`)
		}
		if accessToken != "" {
			req.Header.Set("Authorization", "Bearer "+accessToken)
		}
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		response, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, 0, ctx.Err()
			}
			if attempt < 2 && mailHTTPRetryableNetwork(err) {
				if err := waitMailRetry(ctx, time.Duration(attempt+1)*200*time.Millisecond); err != nil {
					return nil, 0, err
				}
				continue
			}
			return nil, 0, mailReceiveError(ctx, "Microsoft mail HTTP request", err)
		}
		payload, readErr := io.ReadAll(io.LimitReader(response.Body, mailReceiveMaxBytes/2+1))
		_ = response.Body.Close()
		if readErr != nil {
			return nil, response.StatusCode, mailReceiveError(ctx, "Microsoft mail response", readErr)
		}
		if len(payload) > mailReceiveMaxBytes/2 {
			return nil, response.StatusCode, fmt.Errorf("Microsoft mail response exceeds size limit")
		}
		if response.StatusCode == http.StatusTooManyRequests || response.StatusCode == http.StatusBadGateway || response.StatusCode == http.StatusServiceUnavailable || response.StatusCode == http.StatusGatewayTimeout {
			if attempt < 2 {
				delay := time.Duration(attempt+1) * 200 * time.Millisecond
				if seconds, err := strconv.Atoi(response.Header.Get("Retry-After")); err == nil && seconds > 0 {
					delay = time.Duration(seconds) * time.Second
					if delay > 5*time.Second {
						delay = 5 * time.Second
					}
				}
				if err := waitMailRetry(ctx, delay); err != nil {
					return nil, 0, err
				}
				continue
			}
			return nil, response.StatusCode, fmt.Errorf("Microsoft mail service temporarily unavailable (status %d)", response.StatusCode)
		}
		return payload, response.StatusCode, nil
	}
	return nil, 0, fmt.Errorf("Microsoft mail retry limit exceeded")
}

func mailHTTPRetryableNetwork(err error) bool {
	var network interface{ Timeout() bool }
	if errors.As(err, &network) && network.Timeout() {
		return true
	}
	var operation *net.OpError
	return errors.As(err, &operation) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}
