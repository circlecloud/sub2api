package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

const (
	inbucketDefaultTimeoutSeconds      = 30
	inbucketDefaultPollIntervalSeconds = 2
	inbucketDefaultMaxWaitSeconds      = 90
	inbucketCodeLookbackSeconds        = 5
	inbucketHealthcheckMailbox         = "__sub2api_healthcheck__"
)

var inbucketSixDigitCodePattern = regexp.MustCompile(`(^|[^0-9])([0-9]{6})([^0-9]|$)`)

type inbucketMailCodeFetcher struct {
	mu              sync.Mutex
	lastReturnedIDs map[string]string
}

type inbucketFetcherConfig struct {
	baseURL          *url.URL
	timeout          time.Duration
	pollInterval     time.Duration
	maxWait          time.Duration
	deleteAfterFetch bool
}

// NewInbucketMailCodeFetcher creates a MailCodeFetcher backed by the Inbucket HTTP API.
func NewInbucketMailCodeFetcher() service.MailCodeFetcher {
	return &inbucketMailCodeFetcher{lastReturnedIDs: map[string]string{}}
}

func (f *inbucketMailCodeFetcher) ListMessages(ctx context.Context, provider *service.MailCodeProvider, mailbox string) ([]service.MailCodeMessageSummary, error) {
	cfg, err := parseInbucketFetcherConfig(provider)
	if err != nil {
		return nil, err
	}
	mailbox = strings.TrimSpace(mailbox)
	if mailbox == "" {
		return nil, fmt.Errorf("inbucket mailbox is required")
	}

	body, err := f.doRequest(ctx, cfg, http.MethodGet, cfg.mailboxURL(mailbox), nil)
	if err != nil {
		return nil, err
	}
	return parseInbucketMessageSummaries(body)
}

func (f *inbucketMailCodeFetcher) GetMessage(ctx context.Context, provider *service.MailCodeProvider, mailbox, messageID string) (*service.MailCodeMessage, error) {
	cfg, err := parseInbucketFetcherConfig(provider)
	if err != nil {
		return nil, err
	}
	mailbox = strings.TrimSpace(mailbox)
	messageID = strings.TrimSpace(messageID)
	if mailbox == "" {
		return nil, fmt.Errorf("inbucket mailbox is required")
	}
	if messageID == "" {
		return nil, fmt.Errorf("inbucket message id is required")
	}

	body, err := f.doRequest(ctx, cfg, http.MethodGet, cfg.messageURL(mailbox, messageID), nil)
	if err != nil {
		return nil, err
	}
	message, err := parseInbucketMessage(body)
	if err != nil {
		return nil, err
	}
	return message, nil
}

func (f *inbucketMailCodeFetcher) WaitForOpenAICode(ctx context.Context, provider *service.MailCodeProvider, mailbox string, since time.Time) (*service.MailCodeOTPResult, error) {
	cfg, err := parseInbucketFetcherConfig(provider)
	if err != nil {
		return nil, err
	}
	mailbox = strings.TrimSpace(mailbox)
	if mailbox == "" {
		return nil, fmt.Errorf("inbucket mailbox is required")
	}

	deadline := time.Now().Add(cfg.maxWait)
	for {
		result, err := f.scanForOpenAICode(ctx, provider, cfg, mailbox, since)
		if err != nil {
			return nil, err
		}
		if result != nil {
			return result, nil
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, fmt.Errorf("timed out waiting for OpenAI mail code after %s", cfg.maxWait)
		}
		wait := cfg.pollInterval
		if wait > remaining {
			wait = remaining
		}

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func (f *inbucketMailCodeFetcher) Test(ctx context.Context, provider *service.MailCodeProvider) error {
	cfg, err := parseInbucketFetcherConfig(provider)
	if err != nil {
		return err
	}

	resp, err := f.roundTrip(ctx, cfg, http.MethodGet, cfg.mailboxURL(inbucketHealthcheckMailbox), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))

	if (resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices) || resp.StatusCode == http.StatusNotFound {
		return nil
	}
	return fmt.Errorf("inbucket healthcheck returned status %d", resp.StatusCode)
}

func (f *inbucketMailCodeFetcher) scanForOpenAICode(ctx context.Context, provider *service.MailCodeProvider, cfg inbucketFetcherConfig, mailbox string, since time.Time) (*service.MailCodeOTPResult, error) {
	summaries, err := f.ListMessages(ctx, provider, mailbox)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(summaries, func(i, j int) bool {
		return inbucketMessageSummaryIsNewer(summaries[i], summaries[j])
	})

	lastReturnedID := f.lastReturnedID(inbucketFetcherMailboxKey(cfg, mailbox))
	for i := range summaries {
		summary := summaries[i]
		messageID := strings.TrimSpace(summary.ID)
		if messageID == "" || !inbucketMessageIDAfter(messageID, lastReturnedID) {
			continue
		}
		if !inbucketMessageIDIsNumeric(messageID) && !inbucketMessageIsSince(summary.Date, since) {
			continue
		}
		if !inbucketMessageSummaryLooksLikeOpenAIOTP(summary) {
			continue
		}

		if code := inbucketExtractOpenAIOTP(summary.Subject); code != "" {
			if err := f.deleteMessageAfterFetch(ctx, cfg, mailbox, messageID); err != nil {
				return nil, err
			}
			f.markReturnedID(inbucketFetcherMailboxKey(cfg, mailbox), messageID)
			return &service.MailCodeOTPResult{Code: code, MessageID: messageID}, nil
		}

		message, err := f.GetMessage(ctx, provider, mailbox, messageID)
		if err != nil {
			return nil, err
		}
		messageDate := summary.Date
		if messageDate == nil {
			messageDate = message.Date
		}
		if !inbucketMessageIDIsNumeric(messageID) && !inbucketMessageIsSince(messageDate, since) {
			continue
		}

		content := strings.Join([]string{summary.Subject, message.Subject, message.Text, message.HTML}, "\n")
		code := inbucketExtractOpenAIOTP(content)
		if code == "" {
			return nil, nil
		}
		if err := f.deleteMessageAfterFetch(ctx, cfg, mailbox, messageID); err != nil {
			return nil, err
		}
		f.markReturnedID(inbucketFetcherMailboxKey(cfg, mailbox), messageID)
		return &service.MailCodeOTPResult{Code: code, MessageID: messageID, Message: message}, nil
	}

	return nil, nil
}

func (f *inbucketMailCodeFetcher) lastReturnedID(key string) string {
	if f == nil {
		return ""
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastReturnedIDs[key]
}

func (f *inbucketMailCodeFetcher) markReturnedID(key, messageID string) {
	if f == nil || strings.TrimSpace(key) == "" || strings.TrimSpace(messageID) == "" {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lastReturnedIDs == nil {
		f.lastReturnedIDs = map[string]string{}
	}
	if inbucketMessageIDAfter(messageID, f.lastReturnedIDs[key]) {
		f.lastReturnedIDs[key] = strings.TrimSpace(messageID)
	}
}

func inbucketFetcherMailboxKey(cfg inbucketFetcherConfig, mailbox string) string {
	baseURL := ""
	if cfg.baseURL != nil {
		baseURL = cfg.baseURL.String()
	}
	return baseURL + "\x00" + strings.TrimSpace(mailbox)
}

func inbucketMessageSummaryIsNewer(left, right service.MailCodeMessageSummary) bool {
	if leftID, ok := inbucketNumericMessageID(left.ID); ok {
		if rightID, ok := inbucketNumericMessageID(right.ID); ok && leftID != rightID {
			return leftID > rightID
		}
	}
	if left.Date == nil && right.Date == nil {
		return false
	}
	if left.Date == nil {
		return false
	}
	if right.Date == nil {
		return true
	}
	return left.Date.After(*right.Date)
}

func inbucketMessageIDAfter(messageID, afterID string) bool {
	messageID = strings.TrimSpace(messageID)
	afterID = strings.TrimSpace(afterID)
	if messageID == "" {
		return false
	}
	if afterID == "" {
		return true
	}
	messageNumeric, messageOK := inbucketNumericMessageID(messageID)
	afterNumeric, afterOK := inbucketNumericMessageID(afterID)
	if messageOK && afterOK {
		return messageNumeric > afterNumeric
	}
	return true
}

func inbucketMessageIDIsNumeric(messageID string) bool {
	_, ok := inbucketNumericMessageID(messageID)
	return ok
}

func inbucketNumericMessageID(messageID string) (uint64, bool) {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return 0, false
	}
	value, err := strconv.ParseUint(messageID, 10, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

func inbucketMessageSummaryLooksLikeOpenAIOTP(summary service.MailCodeMessageSummary) bool {
	content := strings.ToLower(strings.Join([]string{summary.Subject, summary.From, strings.Join(summary.To, " ")}, " "))
	for _, term := range inbucketMessageSummaryOTPTerms() {
		if strings.Contains(content, term) {
			return true
		}
	}
	return false
}

func inbucketMessageSummaryOTPTerms() []string {
	return []string{
		"openai",
		"chatgpt",
		"auth0",
		"authentication",
		"verification",
		"verify",
		"otp",
		"code",
		"login",
		"log in",
		"sign in",
		"sign-in",
		"signin",
		"one-time",
		"one time",
		"passcode",
		"temporary",
		"security",
		"验证码",
		"验证",
		"登录",
		"动态验证码",
		"一次性",
		"临时",
		"安全",
	}
}

func (f *inbucketMailCodeFetcher) deleteMessageAfterFetch(ctx context.Context, cfg inbucketFetcherConfig, mailbox, messageID string) error {
	if !cfg.deleteAfterFetch {
		return nil
	}
	body, err := f.doRequest(ctx, cfg, http.MethodDelete, cfg.messageURL(mailbox, messageID), nil)
	if err != nil {
		return fmt.Errorf("delete inbucket message after fetch: %w", err)
	}
	_ = body
	return nil
}

func (f *inbucketMailCodeFetcher) doRequest(ctx context.Context, cfg inbucketFetcherConfig, method, targetURL string, body io.Reader) ([]byte, error) {
	resp, err := f.roundTrip(ctx, cfg, method, targetURL, body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	payload, readErr := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		trimmed := strings.TrimSpace(string(payload))
		if trimmed != "" {
			return nil, fmt.Errorf("inbucket %s %s returned status %d: %s", method, targetURL, resp.StatusCode, trimmed)
		}
		return nil, fmt.Errorf("inbucket %s %s returned status %d", method, targetURL, resp.StatusCode)
	}
	if readErr != nil {
		return nil, fmt.Errorf("read inbucket response: %w", readErr)
	}
	return payload, nil
}

func (f *inbucketMailCodeFetcher) roundTrip(ctx context.Context, cfg inbucketFetcherConfig, method, targetURL string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, targetURL, body)
	if err != nil {
		return nil, fmt.Errorf("create inbucket request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	client := &http.Client{Timeout: cfg.timeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("perform inbucket request: %w", err)
	}
	return resp, nil
}

func parseInbucketFetcherConfig(provider *service.MailCodeProvider) (inbucketFetcherConfig, error) {
	cfg := inbucketFetcherConfig{
		timeout:      inbucketDefaultTimeoutSeconds * time.Second,
		pollInterval: inbucketDefaultPollIntervalSeconds * time.Second,
		maxWait:      inbucketDefaultMaxWaitSeconds * time.Second,
	}
	if provider == nil {
		return cfg, fmt.Errorf("inbucket provider is required")
	}
	if provider.Type != "" && provider.Type != service.MailCodeProviderTypeInbucket {
		return cfg, fmt.Errorf("inbucket provider type is invalid: %s", provider.Type)
	}
	if provider.Config == nil {
		return cfg, fmt.Errorf("inbucket provider config is required")
	}

	baseURLValue, ok := provider.Config["base_url"]
	if !ok {
		return cfg, fmt.Errorf("inbucket provider config base_url is required")
	}
	baseURL, ok := baseURLValue.(string)
	if !ok {
		return cfg, fmt.Errorf("inbucket provider config base_url must be a string")
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return cfg, fmt.Errorf("inbucket provider config base_url is required")
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		if err == nil {
			err = fmt.Errorf("missing scheme or host")
		}
		return cfg, fmt.Errorf("inbucket provider config base_url is invalid: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return cfg, fmt.Errorf("inbucket provider config base_url scheme must be http or https")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	cfg.baseURL = parsed

	if timeout, ok, err := inbucketConfigDuration(provider.Config, "timeout_seconds", cfg.timeout); err != nil {
		return cfg, err
	} else if ok {
		cfg.timeout = timeout
	}
	if pollInterval, ok, err := inbucketConfigDuration(provider.Config, "poll_interval_seconds", cfg.pollInterval); err != nil {
		return cfg, err
	} else if ok {
		cfg.pollInterval = pollInterval
	}
	if maxWait, ok, err := inbucketConfigDuration(provider.Config, "max_wait_seconds", cfg.maxWait); err != nil {
		return cfg, err
	} else if ok {
		cfg.maxWait = maxWait
	}
	if deleteAfterFetch, ok, err := inbucketConfigBool(provider.Config, "delete_after_fetch"); err != nil {
		return cfg, err
	} else if ok {
		cfg.deleteAfterFetch = deleteAfterFetch
	}

	return cfg, nil
}

func inbucketConfigDuration(config map[string]any, key string, defaultValue time.Duration) (time.Duration, bool, error) {
	value, ok := config[key]
	if !ok || value == nil {
		return defaultValue, false, nil
	}

	var seconds float64
	switch v := value.(type) {
	case int:
		seconds = float64(v)
	case int8:
		seconds = float64(v)
	case int16:
		seconds = float64(v)
	case int32:
		seconds = float64(v)
	case int64:
		seconds = float64(v)
	case uint:
		seconds = float64(v)
	case uint8:
		seconds = float64(v)
	case uint16:
		seconds = float64(v)
	case uint32:
		seconds = float64(v)
	case uint64:
		seconds = float64(v)
	case float32:
		seconds = float64(v)
	case float64:
		seconds = v
	case json.Number:
		parsed, err := v.Float64()
		if err != nil {
			return 0, true, fmt.Errorf("inbucket provider config %s must be a positive number of seconds", key)
		}
		seconds = parsed
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return 0, true, fmt.Errorf("inbucket provider config %s must be a positive number of seconds", key)
		}
		seconds = parsed
	case time.Duration:
		if v <= 0 {
			return 0, true, fmt.Errorf("inbucket provider config %s must be positive", key)
		}
		return v, true, nil
	default:
		return 0, true, fmt.Errorf("inbucket provider config %s must be a positive number of seconds", key)
	}

	if seconds <= 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		return 0, true, fmt.Errorf("inbucket provider config %s must be positive", key)
	}
	return time.Duration(seconds * float64(time.Second)), true, nil
}

func inbucketConfigBool(config map[string]any, key string) (bool, bool, error) {
	value, ok := config[key]
	if !ok || value == nil {
		return false, false, nil
	}
	switch v := value.(type) {
	case bool:
		return v, true, nil
	case string:
		parsed, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return false, true, fmt.Errorf("inbucket provider config %s must be a boolean", key)
		}
		return parsed, true, nil
	case int:
		return v != 0, true, nil
	case int64:
		return v != 0, true, nil
	case float64:
		return v != 0, true, nil
	case json.Number:
		parsed, err := strconv.ParseBool(v.String())
		if err == nil {
			return parsed, true, nil
		}
		intValue, intErr := v.Int64()
		if intErr != nil {
			return false, true, fmt.Errorf("inbucket provider config %s must be a boolean", key)
		}
		return intValue != 0, true, nil
	default:
		return false, true, fmt.Errorf("inbucket provider config %s must be a boolean", key)
	}
}

func (cfg inbucketFetcherConfig) mailboxURL(mailbox string) string {
	return cfg.endpointURL("api", "v1", "mailbox", mailbox)
}

func (cfg inbucketFetcherConfig) messageURL(mailbox, messageID string) string {
	return cfg.endpointURL("api", "v1", "mailbox", mailbox, messageID)
}

func (cfg inbucketFetcherConfig) endpointURL(parts ...string) string {
	u := *cfg.baseURL
	basePath := strings.TrimRight(u.Path, "/")
	escapedBasePath := strings.TrimRight(u.EscapedPath(), "/")

	decodedSegments := make([]string, 0, len(parts))
	escapedSegments := make([]string, 0, len(parts))
	for _, part := range parts {
		decodedSegments = append(decodedSegments, part)
		escapedSegments = append(escapedSegments, inbucketPathEscapeSegment(part))
	}
	decodedEndpointPath := "/" + strings.Join(decodedSegments, "/")
	escapedEndpointPath := "/" + strings.Join(escapedSegments, "/")
	if basePath != "" {
		u.Path = basePath + decodedEndpointPath
		u.RawPath = escapedBasePath + escapedEndpointPath
	} else {
		u.Path = decodedEndpointPath
		u.RawPath = escapedEndpointPath
	}
	return u.String()
}

func inbucketPathEscapeSegment(segment string) string {
	return strings.ReplaceAll(url.PathEscape(segment), "+", "%2B")
}

func parseInbucketMessageSummaries(data []byte) ([]service.MailCodeMessageSummary, error) {
	var payload any
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("decode inbucket message list: %w", err)
	}

	items, err := inbucketListItems(payload)
	if err != nil {
		return nil, err
	}

	messages := make([]service.MailCodeMessageSummary, 0, len(items))
	for i, item := range items {
		raw, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("decode inbucket message list: item %d is not an object", i)
		}
		messages = append(messages, inbucketMessageSummaryFromRaw(raw))
	}
	return messages, nil
}

func inbucketListItems(payload any) ([]any, error) {
	switch value := payload.(type) {
	case []any:
		return value, nil
	case map[string]any:
		for _, key := range []string{"messages", "items", "data", "mail"} {
			if rawItems, ok := inbucketGet(value, key); ok {
				items, ok := rawItems.([]any)
				if !ok {
					return nil, fmt.Errorf("decode inbucket message list: %s is not an array", key)
				}
				return items, nil
			}
		}
		return nil, fmt.Errorf("decode inbucket message list: no messages array found")
	default:
		return nil, fmt.Errorf("decode inbucket message list: response is not an array or object")
	}
}

func parseInbucketMessage(data []byte) (*service.MailCodeMessage, error) {
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("decode inbucket message: %w", err)
	}
	message := inbucketMessageFromRaw(raw)
	return &message, nil
}

func inbucketMessageFromRaw(raw map[string]any) service.MailCodeMessage {
	message := service.MailCodeMessage{
		MailCodeMessageSummary: inbucketMessageSummaryFromRaw(raw),
		RawMessage:             raw,
	}
	message.Raw = raw

	if text, ok := inbucketStringField(raw, "text", "Text"); ok {
		message.Text = text
	}
	if html, ok := inbucketStringField(raw, "html", "HTML"); ok {
		message.HTML = html
	}
	if bodyRaw, ok := inbucketGet(raw, "body", "Body"); ok {
		switch body := bodyRaw.(type) {
		case string:
			if message.Text == "" {
				message.Text = body
			}
		case map[string]any:
			if message.Text == "" {
				if text, ok := inbucketStringField(body, "text", "Text", "plain", "Plain"); ok {
					message.Text = text
				}
			}
			if message.HTML == "" {
				if html, ok := inbucketStringField(body, "html", "HTML"); ok {
					message.HTML = html
				}
			}
		}
	}
	return message
}

func inbucketMessageSummaryFromRaw(raw map[string]any) service.MailCodeMessageSummary {
	summary := service.MailCodeMessageSummary{Raw: raw}
	if id, ok := inbucketStringishField(raw, "id", "ID", "message_id", "messageId", "MessageID"); ok {
		summary.ID = id
	}
	if fromRaw, ok := inbucketGet(raw, "from", "From"); ok {
		summary.From = inbucketFormatAddress(fromRaw)
	}
	if toRaw, ok := inbucketGet(raw, "to", "To"); ok {
		summary.To = inbucketFormatAddressList(toRaw)
	}
	if subject, ok := inbucketStringField(raw, "subject", "Subject"); ok {
		summary.Subject = subject
	}
	if dateRaw, ok := inbucketGet(raw, "date", "Date", "created_at", "createdAt", "timestamp", "Timestamp"); ok {
		if date, ok := inbucketParseTime(dateRaw); ok {
			summary.Date = &date
		}
	}
	if size, ok := inbucketInt64Field(raw, "size", "Size"); ok {
		summary.Size = size
	}
	if seen, ok := inbucketBoolField(raw, "seen", "Seen", "read", "Read"); ok {
		summary.Seen = seen
	}
	return summary
}

func inbucketGet(raw map[string]any, keys ...string) (any, bool) {
	for _, key := range keys {
		if value, ok := raw[key]; ok {
			return value, true
		}
	}
	for rawKey, value := range raw {
		for _, key := range keys {
			if strings.EqualFold(rawKey, key) {
				return value, true
			}
		}
	}
	return nil, false
}

func inbucketStringField(raw map[string]any, keys ...string) (string, bool) {
	value, ok := inbucketGet(raw, keys...)
	if !ok {
		return "", false
	}
	text, ok := value.(string)
	if !ok {
		return "", false
	}
	return text, true
}

func inbucketStringishField(raw map[string]any, keys ...string) (string, bool) {
	value, ok := inbucketGet(raw, keys...)
	if !ok {
		return "", false
	}
	return inbucketStringish(value)
}

func inbucketStringish(value any) (string, bool) {
	switch v := value.(type) {
	case string:
		return v, true
	case json.Number:
		return v.String(), true
	case float64:
		if math.Trunc(v) == v {
			return strconv.FormatInt(int64(v), 10), true
		}
		return strconv.FormatFloat(v, 'f', -1, 64), true
	case float32:
		f := float64(v)
		if math.Trunc(f) == f {
			return strconv.FormatInt(int64(f), 10), true
		}
		return strconv.FormatFloat(f, 'f', -1, 64), true
	case int:
		return strconv.Itoa(v), true
	case int8:
		return strconv.FormatInt(int64(v), 10), true
	case int16:
		return strconv.FormatInt(int64(v), 10), true
	case int32:
		return strconv.FormatInt(int64(v), 10), true
	case int64:
		return strconv.FormatInt(v, 10), true
	case uint:
		return strconv.FormatUint(uint64(v), 10), true
	case uint8:
		return strconv.FormatUint(uint64(v), 10), true
	case uint16:
		return strconv.FormatUint(uint64(v), 10), true
	case uint32:
		return strconv.FormatUint(uint64(v), 10), true
	case uint64:
		return strconv.FormatUint(v, 10), true
	default:
		return "", false
	}
}

func inbucketInt64Field(raw map[string]any, keys ...string) (int64, bool) {
	value, ok := inbucketGet(raw, keys...)
	if !ok {
		return 0, false
	}
	switch v := value.(type) {
	case int:
		return int64(v), true
	case int8:
		return int64(v), true
	case int16:
		return int64(v), true
	case int32:
		return int64(v), true
	case int64:
		return v, true
	case uint:
		return int64(v), true
	case uint8:
		return int64(v), true
	case uint16:
		return int64(v), true
	case uint32:
		return int64(v), true
	case uint64:
		if v > math.MaxInt64 {
			return 0, false
		}
		return int64(v), true
	case float64:
		return int64(v), true
	case float32:
		return int64(v), true
	case json.Number:
		if parsed, err := v.Int64(); err == nil {
			return parsed, true
		}
		if parsed, err := v.Float64(); err == nil {
			return int64(parsed), true
		}
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err == nil {
			return parsed, true
		}
	}
	return 0, false
}

func inbucketBoolField(raw map[string]any, keys ...string) (bool, bool) {
	value, ok := inbucketGet(raw, keys...)
	if !ok {
		return false, false
	}
	switch v := value.(type) {
	case bool:
		return v, true
	case string:
		parsed, err := strconv.ParseBool(strings.TrimSpace(v))
		if err == nil {
			return parsed, true
		}
	case float64:
		return v != 0, true
	case json.Number:
		parsed, err := strconv.ParseBool(v.String())
		if err == nil {
			return parsed, true
		}
		if intValue, intErr := v.Int64(); intErr == nil {
			return intValue != 0, true
		}
	}
	return false, false
}

func inbucketFormatAddressList(value any) []string {
	switch v := value.(type) {
	case nil:
		return nil
	case string:
		if strings.TrimSpace(v) == "" {
			return nil
		}
		return []string{v}
	case []string:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if strings.TrimSpace(item) != "" {
				out = append(out, item)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			formatted := inbucketFormatAddress(item)
			if strings.TrimSpace(formatted) != "" {
				out = append(out, formatted)
			}
		}
		return out
	case map[string]any:
		if addresses, ok := inbucketGet(v, "addresses", "address", "items"); ok {
			return inbucketFormatAddressList(addresses)
		}
		formatted := inbucketFormatAddress(v)
		if strings.TrimSpace(formatted) == "" {
			return nil
		}
		return []string{formatted}
	default:
		formatted := inbucketFormatAddress(value)
		if strings.TrimSpace(formatted) == "" {
			return nil
		}
		return []string{formatted}
	}
}

func inbucketFormatAddress(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case map[string]any:
		if address, ok := inbucketStringField(v, "address", "email", "addr"); ok && strings.TrimSpace(address) != "" {
			if name, ok := inbucketStringField(v, "name", "display", "displayName"); ok && strings.TrimSpace(name) != "" {
				return fmt.Sprintf("%s <%s>", name, address)
			}
			return address
		}
		mailbox, _ := inbucketStringishField(v, "mailbox", "Mailbox", "local", "Local")
		host, _ := inbucketStringishField(v, "host", "Host", "domain", "Domain")
		address := strings.TrimSpace(mailbox)
		if address != "" && strings.TrimSpace(host) != "" {
			address += "@" + strings.TrimSpace(host)
		}
		if address == "" {
			return ""
		}
		if name, ok := inbucketStringField(v, "name", "display", "displayName"); ok && strings.TrimSpace(name) != "" {
			return fmt.Sprintf("%s <%s>", name, address)
		}
		return address
	case []any:
		parts := inbucketFormatAddressList(v)
		return strings.Join(parts, ", ")
	default:
		text, _ := inbucketStringish(v)
		return text
	}
}

func inbucketParseTime(value any) (time.Time, bool) {
	switch v := value.(type) {
	case time.Time:
		return v, true
	case string:
		return inbucketParseTimeString(v)
	case json.Number:
		if intValue, err := v.Int64(); err == nil {
			return inbucketTimeFromUnixNumber(float64(intValue)), true
		}
		if floatValue, err := v.Float64(); err == nil {
			return inbucketTimeFromUnixNumber(floatValue), true
		}
	case float64:
		return inbucketTimeFromUnixNumber(v), true
	case float32:
		return inbucketTimeFromUnixNumber(float64(v)), true
	case int:
		return inbucketTimeFromUnixNumber(float64(v)), true
	case int64:
		return inbucketTimeFromUnixNumber(float64(v)), true
	}
	return time.Time{}, false
}

func inbucketParseTimeString(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		time.RFC1123Z,
		time.RFC1123,
		time.RFC822Z,
		time.RFC822,
		time.RubyDate,
		http.TimeFormat,
		"2006-01-02 15:04:05 -0700 MST",
		"2006-01-02 15:04:05 -0700",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		parsed, err := time.Parse(layout, value)
		if err == nil {
			return parsed, true
		}
	}
	if number, err := strconv.ParseFloat(value, 64); err == nil {
		return inbucketTimeFromUnixNumber(number), true
	}
	return time.Time{}, false
}

func inbucketTimeFromUnixNumber(value float64) time.Time {
	absValue := math.Abs(value)
	switch {
	case absValue > 1e17:
		return time.Unix(0, int64(value)).UTC()
	case absValue > 1e14:
		return time.Unix(0, int64(value)*int64(time.Microsecond)).UTC()
	case absValue > 1e11:
		millis := int64(value)
		return time.Unix(millis/1000, (millis%1000)*int64(time.Millisecond)).UTC()
	default:
		seconds, fraction := math.Modf(value)
		return time.Unix(int64(seconds), int64(fraction*float64(time.Second))).UTC()
	}
}

func inbucketMessageIsSince(messageDate *time.Time, since time.Time) bool {
	if messageDate == nil || since.IsZero() {
		return true
	}
	compareSince := inbucketCodeSinceWithLookback(since)
	if messageDate.Nanosecond() == 0 {
		compareSince = compareSince.Truncate(time.Second)
	}
	return !messageDate.Before(compareSince)
}

func inbucketCodeSinceWithLookback(since time.Time) time.Time {
	if since.IsZero() {
		return since
	}
	return since.Add(-inbucketCodeLookbackSeconds * time.Second)
}

func inbucketExtractOpenAIOTP(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	matches := inbucketSixDigitCodePattern.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return ""
	}

	lower := strings.ToLower(text)
	if code := inbucketBestContextualCode(text, lower, matches, func(window string) bool {
		return strings.Contains(window, "openai") && inbucketContainsCodeContext(window)
	}); code != "" {
		return code
	}
	if code := inbucketBestContextualCode(text, lower, matches, inbucketContainsCodeContext); code != "" {
		return code
	}
	if len(matches) == 1 {
		code := text[matches[0][4]:matches[0][5]]
		if text == code {
			return code
		}
	}
	if strings.Contains(lower, "openai") {
		return text[matches[0][4]:matches[0][5]]
	}
	return ""
}

func inbucketBestContextualCode(text, lower string, matches [][]int, accept func(string) bool) string {
	bestCode := ""
	bestDistance := math.MaxInt
	for _, match := range matches {
		window := inbucketCodeContextWindow(lower, match[4], match[5])
		if !accept(window) {
			continue
		}
		distance := inbucketNearestContextDistance(lower, match[4], match[5])
		if distance < bestDistance {
			bestCode = text[match[4]:match[5]]
			bestDistance = distance
		}
	}
	return bestCode
}

func inbucketCodeContextWindow(text string, start, end int) string {
	windowStart := start - 96
	if windowStart < 0 {
		windowStart = 0
	}
	windowEnd := end + 96
	if windowEnd > len(text) {
		windowEnd = len(text)
	}
	return text[windowStart:windowEnd]
}

func inbucketContainsCodeContext(text string) bool {
	for _, context := range inbucketCodeContextTerms() {
		if strings.Contains(text, context) {
			return true
		}
	}
	return false
}

func inbucketNearestContextDistance(text string, start, end int) int {
	best := math.MaxInt
	for _, term := range inbucketCodeContextTerms() {
		searchFrom := 0
		for {
			idx := strings.Index(text[searchFrom:], term)
			if idx < 0 {
				break
			}
			idx += searchFrom
			distance := 0
			switch {
			case idx+len(term) < start:
				distance = start - (idx + len(term))
			case idx > end:
				distance = idx - end
			}
			if distance < best {
				best = distance
			}
			searchFrom = idx + len(term)
			if searchFrom >= len(text) {
				break
			}
		}
	}
	return best
}

func inbucketCodeContextTerms() []string {
	return []string{
		"code",
		"验证码",
		"verification",
		"verify",
		"login",
		"log in",
		"sign in",
		"sign-in",
		"signin",
		"one-time",
		"one time",
		"otp",
		"auth0",
		"authentication",
		"passcode",
		"temporary",
		"security",
		"验证",
		"登录",
		"一次性",
		"临时",
		"安全",
	}
}
