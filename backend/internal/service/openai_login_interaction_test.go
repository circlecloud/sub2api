package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

func waitOpenAILoginTestPhase(t *testing.T, events <-chan OpenAILoginFlowLogEvent, phase string) OpenAILoginFlowLogEvent {
	t.Helper()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for {
		select {
		case event := <-events:
			if phase == "" || event.Phase == phase {
				return event
			}
		case <-timer.C:
			t.Fatal("timed out waiting for login interaction")
			return OpenAILoginFlowLogEvent{}
		}
	}
}

func TestOpenAILoginInteractionUnattendedReturnsWithoutWaiting(t *testing.T) {
	for _, kind := range []string{"credentials", "totp", "email_otp", "workspace"} {
		t.Run(kind, func(t *testing.T) {
			svc := &OpenAILoginToOAuthService{otpWaitTimeout: time.Minute}
			ctx, cancel := context.WithTimeout(withOpenAILoginUnattended(context.Background(), "original"), 100*time.Millisecond)
			defer cancel()
			ctx = WithOpenAILoginFlowLogger(ctx, OpenAILoginFlowLoggerFunc(func(context.Context, OpenAILoginFlowLogEvent) {
				t.Error("unattended login must not publish an interactive challenge")
			}))
			var err error
			switch kind {
			case "credentials":
				_, err = WaitForOpenAILoginCredentials(ctx, 1, []string{"password"})
			case "totp":
				_, err = svc.WaitForOpenAITOTP(ctx)
			case "email_otp":
				_, err = svc.WaitForOpenAIEmailOTP(ctx)
			case "workspace":
				_, err = svc.WaitForOpenAIWorkspaceSelection(ctx, []OpenAIWorkspaceOption{{ID: "other"}})
			}
			require.Equal(t, OpenAILoginManualRequiredReason, infraerrors.Reason(err))
			require.NoError(t, ctx.Err())
		})
	}
}

func TestOpenAILoginInteractionUnattendedWorkspaceExactMatch(t *testing.T) {
	for _, tc := range []struct {
		name, saved string
		options     []OpenAIWorkspaceOption
		success     bool
	}{
		{"multiple", "original", []OpenAIWorkspaceOption{{ID: "other"}, {ID: "original"}}, true},
		{"single", "original", []OpenAIWorkspaceOption{{ID: "original"}}, true},
		{"missing", "", []OpenAIWorkspaceOption{{ID: "original"}}, false},
		{"different", "original", []OpenAIWorkspaceOption{{ID: "other"}}, false},
		{"duplicate", "original", []OpenAIWorkspaceOption{{ID: "original"}, {ID: "original"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := withOpenAILoginUnattended(context.Background(), tc.saved)
			id, err := (&OpenAILoginToOAuthService{}).WaitForOpenAIWorkspaceSelection(ctx, tc.options)
			if tc.success {
				require.NoError(t, err)
				require.Equal(t, tc.saved, id)
			} else {
				require.Equal(t, OpenAILoginManualRequiredReason, infraerrors.Reason(err))
				require.Empty(t, id)
			}
		})
	}
}

func TestOpenAILoginUnattendedWorkspaceValidation(t *testing.T) {
	svc := &OpenAILoginToOAuthService{}
	require.NoError(t, svc.ValidateOpenAIWorkspaceSelection(context.Background(), "other"))
	require.NoError(t, svc.ValidateOpenAIWorkspaceSelection(withOpenAILoginUnattended(context.Background(), "original"), "original"))
	require.Equal(t, OpenAILoginManualRequiredReason, infraerrors.Reason(svc.ValidateOpenAIWorkspaceSelection(withOpenAILoginUnattended(context.Background(), "original"), "other")))
	require.Equal(t, OpenAILoginManualRequiredReason, infraerrors.Reason(svc.ValidateOpenAIWorkspaceSelection(withOpenAILoginUnattended(context.Background(), ""), "original")))
}

func TestOpenAILoginWorkspaceEventPreservesDisplayFields(t *testing.T) {
	events := make(chan OpenAILoginFlowLogEvent, 1)
	done := make(chan error, 1)
	ctx := WithOpenAILoginFlowLogger(context.Background(), OpenAILoginFlowLoggerFunc(func(_ context.Context, event OpenAILoginFlowLogEvent) { events <- event }))
	options := []OpenAIWorkspaceOption{{ID: "org-a", Kind: "organization", ProfilePictureAltText: "Techno Hochberg"}, {ID: "personal-a", Kind: "personal"}}
	go func() {
		_, err := (&OpenAILoginToOAuthService{}).WaitForOpenAIWorkspaceSelection(ctx, options)
		done <- err
	}()
	event := waitOpenAILoginTestPhase(t, events, "workspace_required")
	require.Equal(t, options, event.Workspaces)
	encoded, err := json.Marshal(event)
	require.NoError(t, err)
	require.Contains(t, string(encoded), `"kind":"organization"`)
	require.Contains(t, string(encoded), `"profile_picture_alt_text":"Techno Hochberg"`)
	require.NotContains(t, string(encoded), "password")
	require.NotContains(t, string(encoded), "totp_secret")
	require.NoError(t, SubmitOpenAILoginWorkspace(ctx, event.SessionID, event.ChallengeID, "org-a"))
	require.NoError(t, <-done)
}

func TestOpenAILoginInteractionOwnershipChallengeAndConsumption(t *testing.T) {
	events := make(chan OpenAILoginFlowLogEvent, 1)
	result := make(chan error, 1)
	ctx := WithOpenAILoginFlowLogger(WithOpenAILoginOwner(context.Background(), 42), OpenAILoginFlowLoggerFunc(func(_ context.Context, event OpenAILoginFlowLogEvent) { events <- event }))
	go func() { _, err := waitOpenAILoginInteraction(ctx, "totp", nil, nil, time.Second); result <- err }()
	event := waitOpenAILoginTestPhase(t, events, "")
	require.Equal(t, "totp", event.VerificationType)
	require.NotEmpty(t, event.ChallengeID)
	req := OpenAILoginSubmitOTPInput{SessionID: event.SessionID, ChallengeID: event.ChallengeID, VerificationType: "totp", Code: "123456"}
	require.Equal(t, "OPENAI_LOGIN_SESSION_FORBIDDEN", infraerrors.Reason(SubmitOpenAILoginOTP(WithOpenAILoginOwner(context.Background(), 99), req)))
	wrong := req
	wrong.ChallengeID = "other"
	require.Equal(t, "OPENAI_LOGIN_CHALLENGE_MISMATCH", infraerrors.Reason(SubmitOpenAILoginOTP(ctx, wrong)))
	wrong = req
	wrong.VerificationType = "email_otp"
	require.Error(t, SubmitOpenAILoginOTP(ctx, wrong))
	require.NoError(t, SubmitOpenAILoginOTP(ctx, req))
	require.Error(t, SubmitOpenAILoginOTP(ctx, req))
	require.NoError(t, <-result)
}
func TestOpenAILoginInteractionCancelAndLegacyEmail(t *testing.T) {
	for _, cancelFlow := range []bool{true, false} {
		events := make(chan OpenAILoginFlowLogEvent, 1)
		result := make(chan error, 1)
		ctx := WithOpenAILoginFlowLogger(WithOpenAILoginOwner(context.Background(), 42), OpenAILoginFlowLoggerFunc(func(_ context.Context, event OpenAILoginFlowLogEvent) { events <- event }))
		go func() { _, err := waitOpenAILoginInteraction(ctx, "email_otp", nil, nil, time.Second); result <- err }()
		event := waitOpenAILoginTestPhase(t, events, "")
		if cancelFlow {
			require.NoError(t, CancelOpenAILoginInteraction(ctx, event.SessionID))
			require.Error(t, <-result)
		} else {
			require.NoError(t, SubmitOpenAILoginOTP(ctx, OpenAILoginSubmitOTPInput{SessionID: event.SessionID, Code: "123456"}))
			require.NoError(t, <-result)
		}
		require.Error(t, SubmitOpenAILoginOTP(ctx, OpenAILoginSubmitOTPInput{SessionID: event.SessionID, Code: "123456"}))
	}
}
func TestOpenAILoginCancelDoesNotResendEmail(t *testing.T) {
	svc, client, fetcher, _, _ := newOpenAILoginServiceForTest()
	fetcher.err = errors.New("mail unavailable")
	svc.manualOTPDelay = -1
	events := make(chan OpenAILoginFlowLogEvent, 16)
	done := make(chan error, 1)
	ctx := WithOpenAILoginFlowLogger(context.Background(), OpenAILoginFlowLoggerFunc(func(_ context.Context, event OpenAILoginFlowLogEvent) { events <- event }))
	go func() {
		_, err := svc.waitOpenAILoginEmailOTPWithRetry(ctx, "test", &MailCodeProvider{ID: 1}, &MailCodeMailbox{Mailbox: "person"}, time.Now(), &OpenAILoginChallenge{}, "", &openAILoginSession{ID: "cancel-fixture"})
		done <- err
	}()
	event := waitOpenAILoginTestPhase(t, events, "otp_required")
	require.NoError(t, CancelOpenAILoginInteraction(ctx, event.SessionID))
	require.Equal(t, "OPENAI_LOGIN_CANCELLED", infraerrors.Reason(<-done))
	require.Zero(t, client.resendCalls)
}

func TestOpenAILoginInteractionCleanupPreservesReplacement(t *testing.T) {
	events := make(chan OpenAILoginFlowLogEvent, 2)
	ctx := WithOpenAILoginFlowLogger(context.Background(), OpenAILoginFlowLoggerFunc(func(_ context.Context, event OpenAILoginFlowLogEvent) { events <- event }))
	firstCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	firstDone := make(chan error, 1)
	secondDone := make(chan error, 1)
	go func() {
		_, err := waitOpenAILoginInteraction(firstCtx, "email_otp", nil, nil, time.Second, "replacement-fixture")
		firstDone <- err
	}()
	first := waitOpenAILoginTestPhase(t, events, "otp_required")
	go func() {
		_, err := waitOpenAILoginInteraction(ctx, "email_otp", nil, nil, time.Second, "replacement-fixture")
		secondDone <- err
	}()
	second := waitOpenAILoginTestPhase(t, events, "otp_required")
	require.NotEqual(t, first.ChallengeID, second.ChallengeID)
	cancel()
	require.Error(t, <-firstDone)
	require.NoError(t, SubmitOpenAILoginOTP(ctx, OpenAILoginSubmitOTPInput{SessionID: second.SessionID, ChallengeID: second.ChallengeID, VerificationType: "email_otp", Code: "123456"}))
	require.NoError(t, <-secondDone)
}

func TestOpenAILoginCredentialsEventContainsNoSecrets(t *testing.T) {
	events := make(chan OpenAILoginFlowLogEvent, 1)
	result := make(chan error, 1)
	ctx := WithOpenAILoginFlowLogger(context.Background(), OpenAILoginFlowLoggerFunc(func(_ context.Context, event OpenAILoginFlowLogEvent) { events <- event }))
	go func() { _, err := WaitForOpenAILoginCredentials(ctx, 10, []string{"email", "password"}); result <- err }()
	event := waitOpenAILoginTestPhase(t, events, "")
	require.Equal(t, int64(10), event.AccountID)
	require.Equal(t, "email,password", event.Metadata["required_fields"])
	require.NoError(t, SubmitOpenAILoginCredentials(ctx, OpenAILoginSubmitCredentialsInput{SessionID: event.SessionID, ChallengeID: event.ChallengeID, Email: "person@example.com", Password: &OpenAIAccountPasswordInput{Password: " test "}}))
	require.NoError(t, <-result)
}
