package service

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type openAILoginMailboxContextKey struct{}

func openAILoginOwnerID(ctx context.Context) int64 {
	owner, _ := ctx.Value(openAILoginOwnerKey{}).(int64)
	return owner
}

type openAILoginOwnerKey struct{}
type openAILoginAccountKey struct{}

func WithOpenAILoginOwner(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, openAILoginOwnerKey{}, id)
}
func WithOpenAILoginAccount(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, openAILoginAccountKey{}, id)
}

type OpenAILoginSubmitCredentialsInput struct {
	SessionID   string                      `json:"session_id"`
	ChallengeID string                      `json:"challenge_id"`
	Email       string                      `json:"email,omitempty"`
	Password    *OpenAIAccountPasswordInput `json:"password,omitempty"`
	TOTPSecret  string                      `json:"totp_secret,omitempty"`
	TOTPMode    string                      `json:"totp_mode,omitempty"`
}
type openAILoginInteraction struct {
	owner           int64
	challenge, kind string
	expires         time.Time
	consumed        bool
	result          chan any
	cancel          context.CancelFunc
	options         []OpenAIWorkspaceOption
}

var openAILoginInteractions = struct {
	sync.Mutex
	sessions map[string]*openAILoginInteraction
}{sessions: map[string]*openAILoginInteraction{}}

// Recovery carries only the original workspace identity; credentials stay in the request.
type openAILoginUnattendedKey struct{}

func withOpenAILoginUnattended(ctx context.Context, workspaceID string) context.Context {
	return context.WithValue(ctx, openAILoginUnattendedKey{}, workspaceID)
}

func openAILoginUnattendedWorkspace(ctx context.Context) (string, bool) {
	workspaceID, ok := ctx.Value(openAILoginUnattendedKey{}).(string)
	return workspaceID, ok
}

const OpenAILoginManualRequiredReason = "OPENAI_LOGIN_MANUAL_REQUIRED"

func openAILoginManualRequired() error {
	return infraerrors.New(http.StatusConflict, OpenAILoginManualRequiredReason, "openai authorization requires manual intervention")
}

func (s *OpenAILoginToOAuthService) ValidateOpenAIWorkspaceSelection(ctx context.Context, workspaceID string) error {
	if expected, unattended := openAILoginUnattendedWorkspace(ctx); unattended && (expected == "" || workspaceID != expected) {
		return openAILoginManualRequired()
	}
	return nil
}

func waitOpenAILoginInteraction(ctx context.Context, kind string, required []string, options []OpenAIWorkspaceOption, timeout time.Duration, sessionIDs ...string) (any, error) {
	if workspaceID, unattended := openAILoginUnattendedWorkspace(ctx); unattended {
		if kind == "workspace" && workspaceID != "" {
			matches := 0
			for _, option := range options {
				if option.ID == workspaceID {
					matches++
				}
			}
			if matches == 1 {
				return workspaceID, nil
			}
		}
		return nil, openAILoginManualRequired()
	}
	id, err := generateOpenAILoginSessionID()
	if err != nil {
		return nil, err
	}
	if len(sessionIDs) > 0 && sessionIDs[0] != "" {
		id = sessionIDs[0]
	}
	challenge, err := generateOpenAILoginSessionID()
	if err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	owner, _ := ctx.Value(openAILoginOwnerKey{}).(int64)
	interaction := &openAILoginInteraction{owner: owner, challenge: challenge, kind: kind, expires: time.Now().Add(timeout), result: make(chan any, 1), cancel: cancel, options: options}
	openAILoginInteractions.Lock()
	openAILoginInteractions.sessions[id] = interaction
	openAILoginInteractions.Unlock()
	defer func() {
		openAILoginInteractions.Lock()
		if openAILoginInteractions.sessions[id] == interaction {
			delete(openAILoginInteractions.sessions, id)
		}
		openAILoginInteractions.Unlock()
	}()
	phase := "otp_required"
	if kind == "credentials" {
		phase = "credentials_required"
	}
	if kind == "workspace" {
		phase = "workspace_required"
	}
	event := OpenAILoginFlowLogEvent{Type: "phase", Phase: phase, Message: "waiting for login input", SessionID: id, ChallengeID: challenge, ExpiresAt: interaction.expires.UTC().Format(time.RFC3339), RequiredFields: required, Workspaces: options, Metadata: map[string]string{"session_id": id, "challenge_id": challenge, "expires_at": interaction.expires.UTC().Format(time.RFC3339)}}
	if kind == "email_otp" || kind == "totp" {
		event.VerificationType = kind
		event.Metadata["verification_type"] = kind
	}
	if len(required) > 0 {
		event.Metadata["required_fields"] = strings.Join(required, ",")
	}
	event.AccountID, _ = ctx.Value(openAILoginAccountKey{}).(int64)
	if mailbox, ok := ctx.Value(openAILoginMailboxContextKey{}).(string); ok {
		event.Metadata["mailbox"] = mailbox
	}
	EmitOpenAILoginFlowEvent(ctx, event)
	select {
	case result := <-interaction.result:
		return result, nil
	case <-waitCtx.Done():
		if waitCtx.Err() == context.Canceled {
			return nil, infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_CANCELLED", "login cancelled")
		}
		return nil, infraerrors.New(http.StatusRequestTimeout, "OPENAI_LOGIN_INTERACTION_EXPIRED", "login input expired; restart authorization")
	}
}

func submitOpenAILoginInteraction(ctx context.Context, id, challenge, kind string, result any) error {
	owner, _ := ctx.Value(openAILoginOwnerKey{}).(int64)
	openAILoginInteractions.Lock()
	defer openAILoginInteractions.Unlock()
	session := openAILoginInteractions.sessions[id]
	if session == nil || time.Now().After(session.expires) {
		return infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_SESSION_NOT_FOUND", "login session not found or expired; restart authorization")
	}
	if session.owner != owner {
		return infraerrors.New(http.StatusForbidden, "OPENAI_LOGIN_SESSION_FORBIDDEN", "login session belongs to another administrator")
	}
	legacy := challenge == "" && kind == "email_otp" && session.kind == "email_otp"
	if !legacy && (challenge == "" || session.challenge != challenge) {
		return infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_CHALLENGE_MISMATCH", "login challenge does not match")
	}
	if session.kind != kind || session.consumed {
		return infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_CHALLENGE_CONSUMED", "login challenge is not accepting this input")
	}
	if kind == "workspace" {
		found := false
		for _, option := range session.options {
			if option.ID == result {
				found = true
				break
			}
		}
		if !found {
			return infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_INVALID_WORKSPACE", "workspace is not in the current challenge")
		}
	}
	session.consumed = true
	session.result <- result
	return nil
}
func SubmitOpenAILoginOTP(ctx context.Context, input OpenAILoginSubmitOTPInput) error {
	kind := input.VerificationType
	if kind == "" {
		kind = "email_otp"
	}
	code := strings.TrimSpace(input.Code)
	if len(code) != 6 {
		return infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_INVALID_OTP", "OTP must contain six digits")
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			return infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_INVALID_OTP", "OTP must contain six digits")
		}
	}
	return submitOpenAILoginInteraction(ctx, input.SessionID, input.ChallengeID, kind, code)
}
func SubmitOpenAILoginCredentials(ctx context.Context, input OpenAILoginSubmitCredentialsInput) error {
	if _, err := normalizeOpenAILoginCredentials(OpenAILoginMethodPasswordTOTP, input.Email, input.Password, input.TOTPSecret, input.TOTPMode, nil); err != nil {
		return err
	}
	return submitOpenAILoginInteraction(ctx, input.SessionID, input.ChallengeID, "credentials", input)
}
func SubmitOpenAILoginWorkspace(ctx context.Context, id, challenge, workspace string) error {
	if strings.TrimSpace(workspace) == "" {
		return infraerrors.New(http.StatusBadRequest, "OPENAI_LOGIN_INVALID_WORKSPACE", "workspace_id is required")
	}
	return submitOpenAILoginInteraction(ctx, id, challenge, "workspace", strings.TrimSpace(workspace))
}
func CancelOpenAILoginInteraction(ctx context.Context, id string) error {
	owner, _ := ctx.Value(openAILoginOwnerKey{}).(int64)
	openAILoginInteractions.Lock()
	defer openAILoginInteractions.Unlock()
	session := openAILoginInteractions.sessions[id]
	if session == nil {
		return infraerrors.New(http.StatusConflict, "OPENAI_LOGIN_SESSION_NOT_FOUND", "login session not found or expired")
	}
	if owner != session.owner {
		return infraerrors.New(http.StatusForbidden, "OPENAI_LOGIN_SESSION_FORBIDDEN", "login session belongs to another administrator")
	}
	session.cancel()
	delete(openAILoginInteractions.sessions, id)
	return nil
}
func WaitForOpenAILoginCredentials(ctx context.Context, accountID int64, required []string) (*OpenAILoginSubmitCredentialsInput, error) {
	result, err := waitOpenAILoginInteraction(WithOpenAILoginAccount(ctx, accountID), "credentials", required, nil, 5*time.Minute)
	if err != nil {
		return nil, err
	}
	input := result.(OpenAILoginSubmitCredentialsInput)
	return &input, nil
}
func (s *OpenAILoginToOAuthService) WaitForOpenAITOTP(ctx context.Context) (string, error) {
	result, err := waitOpenAILoginInteraction(ctx, "totp", nil, nil, s.otpWaitTimeout)
	if err != nil {
		return "", err
	}
	return result.(string), nil
}
