package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	openaisentinel "github.com/Wei-Shaw/sub2api/internal/pkg/openaisentinel"
	"github.com/google/uuid"
	"github.com/imroc/req/v3"
)

const (
	openAIEditableFileConversationDetailMaxBytes = 20 << 20
	openAIEditableFileMaxDownloadBytes           = 200 << 20
	openAIEditableFileZipFilename                = "result.zip"

	openAIWebBackendAccountSlotWaitTimeout  = 30 * time.Second
	openAIWebBackendAccountSlotPollInterval = 100 * time.Millisecond
)

var (
	openAIWebBackendStartURL                    = openAIChatGPTStartURL
	openAIWebBackendChatRequirementsURL         = openAIChatGPTChatRequirementsURL
	openAIWebBackendChatRequirementsPrepareURL  = openAIWebBackendChatRequirementsURL + "/prepare"
	openAIWebBackendChatRequirementsFinalizeURL = openAIWebBackendChatRequirementsURL + "/finalize"
	openAIWebBackendConversationPrepareURL      = openAIChatGPTConversationPrepareURL
	openAIWebBackendConversationURL             = openAIChatGPTConversationURL
	openAIWebBackendConversationDetailBaseURL   = "https://chatgpt.com/backend-api/conversation"
	openAIWebBackendFilesURL                    = openAIChatGPTFilesURL

	openAIEditableFileConversationPollTimeout  = 60 * time.Second
	openAIEditableFileConversationPollInterval = time.Second
)

type OpenAIWebSearchInput struct {
	GroupID     *int64
	SessionHash string
	Query       string
	ExcludedIDs map[int64]struct{}
}

type OpenAIWebSearchResult struct {
	AccountID int64  `json:"account_id,omitempty"`
	Model     string `json:"model"`
	Answer    string `json:"answer"`
}

type OpenAIWebBackendConversationResult struct {
	TaskID         string
	ConversationID string
	AccountID      int64
	Model          string
	Answer         string
}

type OpenAIEditableFileGenerationInput struct {
	GroupID      *int64
	OwnerID      string
	ClientTaskID string
	SessionHash  string
	Prompt       string
	Base64Images []string
	ExcludedIDs  map[int64]struct{}
}

type OpenAIEditableFileGenerationResult struct {
	Task      EditableFileTask `json:"task"`
	Answer    string           `json:"answer,omitempty"`
	AccountID int64            `json:"account_id,omitempty"`
}

type OpenAIEditableFileTaskRunnerFunc func(ctx context.Context, gateway *OpenAIGatewayService, dataDir string, task EditableFileTask, input OpenAIEditableFileGenerationInput)

var (
	openAIEditableFileTaskRunnerMu sync.RWMutex
	openAIEditableFileTaskRunner   OpenAIEditableFileTaskRunnerFunc = defaultOpenAIEditableFileTaskRunner
)

func SetOpenAIEditableFileTaskRunnerForTesting(runner OpenAIEditableFileTaskRunnerFunc) func() {
	openAIEditableFileTaskRunnerMu.Lock()
	previous := openAIEditableFileTaskRunner
	if runner == nil {
		openAIEditableFileTaskRunner = defaultOpenAIEditableFileTaskRunner
	} else {
		openAIEditableFileTaskRunner = runner
	}
	openAIEditableFileTaskRunnerMu.Unlock()
	return func() {
		openAIEditableFileTaskRunnerMu.Lock()
		openAIEditableFileTaskRunner = previous
		openAIEditableFileTaskRunnerMu.Unlock()
	}
}

func currentOpenAIEditableFileTaskRunner() OpenAIEditableFileTaskRunnerFunc {
	openAIEditableFileTaskRunnerMu.RLock()
	defer openAIEditableFileTaskRunnerMu.RUnlock()
	if openAIEditableFileTaskRunner == nil {
		return defaultOpenAIEditableFileTaskRunner
	}
	return openAIEditableFileTaskRunner
}

func (s *OpenAIGatewayService) SearchOpenAIWebBackend(ctx context.Context, input OpenAIWebSearchInput) (*OpenAIWebSearchResult, error) {
	result, err := s.runOpenAIWebBackendConversation(ctx, input.GroupID, input.SessionHash, openAIWebBackendSearchModel, input.ExcludedIDs, buildOpenAIWebSearchConversationRequest(input.Query), false)
	if err != nil {
		return nil, err
	}
	return &OpenAIWebSearchResult{AccountID: result.AccountID, Model: result.Model, Answer: result.Answer}, nil
}

func (s *OpenAIGatewayService) GenerateOpenAIEditableFile(ctx context.Context, dataDir string, kind EditableFileTaskKind, input OpenAIEditableFileGenerationInput) (*OpenAIEditableFileGenerationResult, error) {
	input.Prompt = strings.TrimSpace(input.Prompt)
	input.OwnerID = strings.TrimSpace(input.OwnerID)
	input.ClientTaskID = strings.TrimSpace(input.ClientTaskID)
	input.SessionHash = strings.TrimSpace(input.SessionHash)
	input.Base64Images = normalizeOpenAIWebBase64Images(input.Base64Images)
	if _, err := buildOpenAIWebEditableFileConversationRequest(kind, input.Prompt, input.Base64Images); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	store := NewEditableFileTaskStore(dataDir)
	createdTask, existed, err := store.CreateOrGetByClientTaskID(ctx, EditableFileTask{
		ID:           uuid.NewString(),
		TaskID:       "",
		Object:       "editable_file_task",
		OwnerID:      input.OwnerID,
		ClientTaskID: input.ClientTaskID,
		Kind:         kind,
		Status:       EditableFileTaskStatusQueued,
		CreatedAt:    now,
		UpdatedAt:    now,
	})
	if err != nil {
		return nil, err
	}
	if !existed {
		runnerCtx := ctx
		if runnerCtx == nil {
			runnerCtx = context.Background()
		}
		runnerCtx = context.WithoutCancel(runnerCtx)
		runner := currentOpenAIEditableFileTaskRunner()
		go runner(runnerCtx, s, dataDir, createdTask, input)
	}
	return &OpenAIEditableFileGenerationResult{Task: createdTask}, nil
}

func (s *OpenAIGatewayService) ListEditableFileTasks(ctx context.Context, dataDir string, ownerID string, ids []string) ([]EditableFileTask, []string, error) {
	return NewEditableFileTaskStore(dataDir).ListByOwner(ctx, ownerID, ids)
}

func (s *OpenAIGatewayService) acquireOpenAIWebBackendAccountSlot(ctx context.Context, selection *AccountSelectionResult) (func(), error) {
	if selection == nil || selection.Account == nil {
		return nil, ErrNoAvailableAccounts
	}
	if selection.Acquired {
		return onceOpenAIWebBackendRelease(selection.ReleaseFunc), nil
	}
	if selection.WaitPlan == nil || s == nil || s.concurrencyService == nil {
		return nil, ErrNoAvailableAccounts
	}
	if ctx == nil {
		ctx = context.Background()
	}
	waitPlan := selection.WaitPlan
	accountID := selection.Account.ID
	maxConcurrency := waitPlan.MaxConcurrency
	if maxConcurrency <= 0 {
		maxConcurrency = selection.Account.Concurrency
	}
	maxWaiting := waitPlan.MaxWaiting
	if maxWaiting <= 0 {
		maxWaiting = CalculateMaxWait(maxConcurrency)
	}
	timeout := waitPlan.Timeout
	if timeout <= 0 {
		timeout = openAIWebBackendAccountSlotWaitTimeout
	}
	if waitPlan.DetachFromRequestContext {
		ctx = context.WithoutCancel(ctx)
	}

	if release, acquired, err := s.tryAcquireOpenAIWebBackendAccountSlot(ctx, accountID, maxConcurrency); err != nil {
		return nil, err
	} else if acquired {
		return release, nil
	}

	canWait, err := s.concurrencyService.IncrementAccountWaitCount(ctx, accountID, maxWaiting)
	if err != nil {
		return nil, err
	}
	if !canWait {
		return nil, ErrNoAvailableAccounts
	}
	waiting := true
	releaseWait := func() {
		if waiting {
			s.concurrencyService.DecrementAccountWaitCount(ctx, accountID)
			waiting = false
		}
	}
	defer releaseWait()

	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(openAIWebBackendAccountSlotPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-waitCtx.Done():
			if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
				return nil, ErrNoAvailableAccounts
			}
			return nil, waitCtx.Err()
		case <-ticker.C:
			release, acquired, err := s.tryAcquireOpenAIWebBackendAccountSlot(waitCtx, accountID, maxConcurrency)
			if err != nil {
				return nil, err
			}
			if acquired {
				releaseWait()
				return release, nil
			}
		}
	}
}

func (s *OpenAIGatewayService) tryAcquireOpenAIWebBackendAccountSlot(ctx context.Context, accountID int64, maxConcurrency int) (func(), bool, error) {
	if s == nil || s.concurrencyService == nil {
		return nil, false, ErrNoAvailableAccounts
	}
	result, err := s.concurrencyService.AcquireAccountSlot(ctx, accountID, maxConcurrency)
	if err != nil {
		return nil, false, err
	}
	if result == nil || !result.Acquired {
		return nil, false, nil
	}
	return onceOpenAIWebBackendRelease(result.ReleaseFunc), true, nil
}

func onceOpenAIWebBackendRelease(release func()) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			if release != nil {
				release()
			}
		})
	}
}

func defaultOpenAIEditableFileTaskRunner(ctx context.Context, gateway *OpenAIGatewayService, dataDir string, task EditableFileTask, input OpenAIEditableFileGenerationInput) {
	if ctx == nil {
		ctx = context.Background()
	}
	store := NewEditableFileTaskStore(dataDir)
	task.Status = EditableFileTaskStatusRunning
	task.Error = ""
	task.Result = nil
	task.UpdatedAt = time.Now().UTC()
	if err := store.Upsert(ctx, task); err != nil {
		return
	}

	result, err := gateway.runOpenAIEditableFileExport(ctx, dataDir, task, input)
	task.UpdatedAt = time.Now().UTC()
	if err != nil {
		task.Status = EditableFileTaskStatusError
		task.Error = err.Error()
		task.Result = nil
		_ = store.Upsert(ctx, task)
		return
	}
	task.Status = EditableFileTaskStatusSuccess
	task.Error = ""
	task.Result = result
	_ = store.Upsert(ctx, task)
}

func (s *OpenAIGatewayService) runOpenAIEditableFileExport(ctx context.Context, dataDir string, task EditableFileTask, input OpenAIEditableFileGenerationInput) (*EditableFileTaskResult, error) {
	if s == nil {
		return nil, ErrNoAvailableAccounts
	}
	payload, err := buildOpenAIWebEditableFileConversationRequest(task.Kind, input.Prompt, input.Base64Images)
	if err != nil {
		return nil, err
	}
	requireFileUpload := openAIEditableFileRequiresFileUpload(task.Kind, input.Base64Images)
	bootstrapped, err := s.acquireBootstrappedOpenAIWebBackendAccount(ctx, input.GroupID, input.SessionHash, openAIWebBackendEditableFileModel, input.ExcludedIDs, requireFileUpload)
	if err != nil {
		return nil, err
	}
	defer bootstrapped.release()
	client := bootstrapped.client
	headers := bootstrapped.headers
	chatReqs, err := fetchOpenAIWebBackendChatRequirements(ctx, client, headers, openAIUpstreamErrorBodyReadLimit)
	if err != nil {
		return nil, err
	}
	if chatReqs.Arkose.Required {
		return nil, newOpenAIImageSyntheticStatusError(GatewayFailureOriginLocal, http.StatusForbidden, "chat-requirements requires unsupported challenge (arkose)", openAIWebBackendChatRequirementsURL)
	}
	sentinelTokens := openAIWebBackendSentinelTokensFromChatRequirements(chatReqs)
	if sentinelTokens.ProofToken == "" {
		sentinelTokens.ProofToken = openaisentinel.GenerateChatGPTWebProofToken(chatReqs.ProofOfWork.Required, chatReqs.ProofOfWork.Seed, chatReqs.ProofOfWork.Difficulty, headers.Get("User-Agent"))
	}
	parentMessageID := uuid.NewString()
	conduitToken, err := prepareOpenAIWebEditableFileConversation(ctx, client, headers, input.Prompt, parentMessageID, openAIWebBackendEditableFileModel, sentinelTokens, openAIUpstreamErrorBodyReadLimit)
	if err != nil {
		return nil, err
	}
	payload["parent_message_id"] = parentMessageID
	payload["client_prepare_state"] = "success"
	userMessageID := openAIWebEditableFileUserMessageID(payload)
	tracker := newOpenAIWebSandboxTracker(userMessageID)
	conversationID, _, err := postOpenAIWebBackendConversation(ctx, client, headers, payload, sentinelTokens, conduitToken, openAIUpstreamErrorBodyReadLimit, tracker.Observe)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(conversationID) == "" {
		return nil, errors.New("editable file conversation did not return conversation_id")
	}

	budget := newOpenAIWebSandboxBudget(ctx)
	downloader := openAIWebSandboxDownloaderFactory(client, headers, budget)
	defer downloader.close()
	primaryCandidate, zipCandidate, err := pollOpenAIWebEditableFileCandidates(ctx, downloader, conversationID, userMessageID, task.Kind, tracker)
	if err != nil {
		return nil, err
	}
	primaryBytes, err := downloader.DownloadFile(conversationID, primaryCandidate)
	if err != nil {
		return nil, err
	}
	zipBytes, err := downloader.DownloadFile(conversationID, zipCandidate)
	if err != nil {
		return nil, err
	}
	primaryExtension, err := validateOpenAIWebEditableFilePrimary(ctx, task.Kind, primaryCandidate.Filename, primaryBytes, budget)
	if err != nil {
		return nil, err
	}
	if err := validateOpenAIWebEditableFileZIP(ctx, task.Kind, zipBytes, budget); err != nil {
		return nil, err
	}

	artifactStore := NewEditableFileArtifactStore(dataDir)
	primaryRel, err := artifactStore.Write(ctx, task.Kind, task.ID, "result"+primaryExtension, primaryBytes)
	if err != nil {
		return nil, err
	}
	zipRel, err := artifactStore.Write(ctx, task.Kind, task.ID, openAIEditableFileZipFilename, zipBytes)
	if err != nil {
		return nil, err
	}
	return &EditableFileTaskResult{
		ConversationID: strings.TrimSpace(conversationID),
		PrimaryURL:     "/files/" + primaryRel,
		ZipURL:         "/files/" + zipRel,
	}, nil
}

type openAIWebBackendBootstrappedAccount struct {
	account *Account
	client  *req.Client
	headers http.Header
	release func()
}

func (s *OpenAIGatewayService) acquireBootstrappedOpenAIWebBackendAccount(
	ctx context.Context,
	groupID *int64,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	requireFileUpload bool,
) (*openAIWebBackendBootstrappedAccount, error) {
	excludedForAttempt := cloneOpenAIWebBackendExcludedIDs(excludedIDs)
	var lastBootstrapErr error
	for {
		selection, _, err := s.SelectAccountWithSchedulerForWebBackend(ctx, groupID, sessionHash, requestedModel, excludedForAttempt, requireFileUpload)
		if err != nil {
			if lastBootstrapErr != nil && isOpenAIWebBackendNoAvailableAccountsError(err) {
				return nil, lastBootstrapErr
			}
			return nil, err
		}
		if selection == nil || selection.Account == nil {
			if lastBootstrapErr != nil {
				return nil, lastBootstrapErr
			}
			return nil, ErrNoAvailableAccounts
		}
		account := selection.Account
		releaseAccountSlot, err := s.acquireOpenAIWebBackendAccountSlot(ctx, selection)
		if err != nil {
			return nil, err
		}
		token, _, err := s.GetAccessToken(ctx, account)
		if err != nil {
			releaseAccountSlot()
			return nil, err
		}
		proxyURL, err := s.ResolveAccountProxyURL(ctx, account, openAIChatGPTConversationURL)
		if err != nil {
			releaseAccountSlot()
			return nil, fmt.Errorf("resolve proxy: %w", err)
		}
		client, err := openAIWebBackendAPIClientFactory(proxyURL)
		if err != nil {
			releaseAccountSlot()
			return nil, err
		}
		headers, err := s.buildOpenAIBackendAPIHeaders(ctx, account, token)
		if err != nil {
			releaseAccountSlot()
			return nil, err
		}
		if err := bootstrapOpenAIWebBackendAPIAllowRetryAfterAttemptFailure(ctx, client, headers, lastBootstrapErr != nil); err != nil {
			releaseAccountSlot()
			lastBootstrapErr = err
			if _, alreadyExcluded := excludedForAttempt[account.ID]; alreadyExcluded {
				return nil, lastBootstrapErr
			}
			excludedForAttempt = cloneOpenAIWebBackendExcludedIDs(excludedForAttempt)
			excludedForAttempt[account.ID] = struct{}{}
			continue
		}
		return &openAIWebBackendBootstrappedAccount{account: account, client: client, headers: headers, release: releaseAccountSlot}, nil
	}
}

func isOpenAIWebBackendNoAvailableAccountsError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrNoAvailableAccounts) {
		return true
	}
	return strings.TrimSpace(err.Error()) == "no available OpenAI accounts"
}

func cloneOpenAIWebBackendExcludedIDs(excludedIDs map[int64]struct{}) map[int64]struct{} {
	cloned := make(map[int64]struct{}, len(excludedIDs)+1)
	for id := range excludedIDs {
		cloned[id] = struct{}{}
	}
	return cloned
}

func (s *OpenAIGatewayService) runOpenAIWebBackendConversation(
	ctx context.Context,
	groupID *int64,
	sessionHash string,
	requestedModel string,
	excludedIDs map[int64]struct{},
	payload map[string]any,
	requireFileUploadAvailable ...bool,
) (*OpenAIWebBackendConversationResult, error) {
	if s == nil {
		return nil, ErrNoAvailableAccounts
	}
	requireFileUpload := len(requireFileUploadAvailable) > 0 && requireFileUploadAvailable[0]
	bootstrapped, err := s.acquireBootstrappedOpenAIWebBackendAccount(ctx, groupID, sessionHash, requestedModel, excludedIDs, requireFileUpload)
	if err != nil {
		return nil, err
	}
	defer bootstrapped.release()
	account := bootstrapped.account
	client := bootstrapped.client
	headers := bootstrapped.headers
	chatReqs, err := fetchOpenAIWebBackendChatRequirements(ctx, client, headers, openAIUpstreamErrorBodyReadLimit)
	if err != nil {
		return nil, err
	}
	if chatReqs.Arkose.Required {
		return nil, newOpenAIImageSyntheticStatusError(GatewayFailureOriginLocal, http.StatusForbidden, "chat-requirements requires unsupported challenge (arkose)", openAIWebBackendChatRequirementsURL)
	}
	sentinelTokens := openAIWebBackendSentinelTokensFromChatRequirements(chatReqs)
	if sentinelTokens.ProofToken == "" {
		sentinelTokens.ProofToken = openaisentinel.GenerateChatGPTWebProofToken(chatReqs.ProofOfWork.Required, chatReqs.ProofOfWork.Seed, chatReqs.ProofOfWork.Difficulty, headers.Get("User-Agent"))
	}
	conversationID, reply, err := postOpenAIWebBackendConversation(ctx, client, headers, payload, sentinelTokens, "", openAIUpstreamErrorBodyReadLimit)
	if err != nil {
		return nil, err
	}
	return &OpenAIWebBackendConversationResult{TaskID: uuid.NewString(), ConversationID: conversationID, AccountID: account.ID, Model: requestedModel, Answer: strings.TrimSpace(reply)}, nil
}

type openAIWebBackendSentinelTokens struct {
	ChatRequirementsToken string
	ProofToken            string
	TurnstileToken        string
	SOToken               string
}

func openAIWebBackendSentinelTokensFromChatRequirements(reqs *openAIChatRequirements) openAIWebBackendSentinelTokens {
	if reqs == nil {
		return openAIWebBackendSentinelTokens{}
	}
	return openAIWebBackendSentinelTokens{
		ChatRequirementsToken: strings.TrimSpace(reqs.Token),
		ProofToken:            strings.TrimSpace(reqs.ProofToken),
		TurnstileToken:        strings.TrimSpace(reqs.TurnstileToken),
		SOToken:               strings.TrimSpace(reqs.SOToken),
	}
}

func applyOpenAIWebBackendSentinelHeaders(headers http.Header, tokens openAIWebBackendSentinelTokens) {
	if headers == nil {
		return
	}
	if token := strings.TrimSpace(tokens.ChatRequirementsToken); token != "" {
		headers.Set("OpenAI-Sentinel-Chat-Requirements-Token", token)
	}
	if token := strings.TrimSpace(tokens.ProofToken); token != "" {
		headers.Set("OpenAI-Sentinel-Proof-Token", token)
	}
	if token := strings.TrimSpace(tokens.TurnstileToken); token != "" {
		headers.Set("OpenAI-Sentinel-Turnstile-Token", token)
	}
	if token := strings.TrimSpace(tokens.SOToken); token != "" {
		headers.Set("OpenAI-Sentinel-SO-Token", token)
	}
}

func prepareOpenAIWebEditableFileConversation(
	ctx context.Context,
	client *req.Client,
	headers http.Header,
	prompt string,
	parentMessageID string,
	backendModel string,
	sentinelTokens openAIWebBackendSentinelTokens,
	errorBodyReadLimit int64,
) (string, error) {
	messageID := uuid.NewString()
	payload := map[string]any{
		"action":                "next",
		"client_prepare_state":  "success",
		"fork_from_shared_post": false,
		"parent_message_id":     parentMessageID,
		"model":                 fallbackOpenAIImageBackendModel(backendModel),
		"timezone_offset_min":   openAITimezoneOffsetMinutes(),
		"timezone":              openAITimezoneName(),
		"conversation_mode":     map[string]any{"kind": openAIWebBackendConversationKind},
		"system_hints":          []string{openAIWebBackendConversationReason},
		"supports_buffering":    true,
		"supported_encodings":   []string{"v1"},
		"partial_query": map[string]any{
			"id":     messageID,
			"author": map[string]any{"role": "user"},
			"content": map[string]any{
				"content_type": "text",
				"parts":        []string{coalesceOpenAIFileName(prompt, "Generate the requested editable file.")},
			},
		},
		"client_contextual_info": openAIWebClientContextualInfo(DefaultOpenAIWebFingerprint()),
	}
	prepareHeaders := cloneHTTPHeader(headers)
	prepareHeaders.Set("Accept", "*/*")
	prepareHeaders.Set("Content-Type", "application/json")
	applyOpenAIWebBackendSentinelHeaders(prepareHeaders, sentinelTokens)
	var result struct {
		ConduitToken string `json:"conduit_token"`
	}
	resp, err := client.R().
		SetContext(ctx).
		SetHeaders(headerToMapForOpenAIBackendTarget(prepareHeaders, openAIWebBackendConversationPrepareURL)).
		SetBodyJsonMarshal(payload).
		SetSuccessResult(&result).
		Post(openAIWebBackendConversationPrepareURL)
	if err != nil {
		return "", err
	}
	if !resp.IsSuccessState() {
		return "", newOpenAIImageStatusError(resp, "conversation prepare failed", errorBodyReadLimit)
	}
	return strings.TrimSpace(result.ConduitToken), nil
}

func postOpenAIWebBackendConversation(ctx context.Context, client *req.Client, headers http.Header, payload map[string]any, sentinelTokens openAIWebBackendSentinelTokens, conduitToken string, errorBodyReadLimit int64, rawObservers ...func([]byte)) (string, string, error) {
	requestHeaders := cloneHTTPHeader(headers)
	requestHeaders.Set("Accept", "text/event-stream")
	requestHeaders.Set("Content-Type", "application/json")
	requestHeaders.Set("X-Oai-Turn-Trace-Id", uuid.NewString())
	applyOpenAIWebBackendSentinelHeaders(requestHeaders, sentinelTokens)
	if strings.TrimSpace(conduitToken) != "" {
		requestHeaders.Set("x-conduit-token", strings.TrimSpace(conduitToken))
	}
	resp, err := client.R().
		SetContext(ctx).
		DisableAutoReadResponse().
		SetHeaders(headerToMapForOpenAIBackendTarget(requestHeaders, openAIWebBackendConversationURL)).
		SetBodyJsonMarshal(payload).
		Post(openAIWebBackendConversationURL)
	if err != nil {
		return "", "", err
	}
	defer func() {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
	}()
	if resp.StatusCode >= http.StatusBadRequest {
		return "", "", newOpenAIImageStatusError(resp, "conversation request failed", errorBodyReadLimit)
	}
	var observer func([]byte)
	if len(rawObservers) > 0 {
		observer = func(raw []byte) {
			for _, observe := range rawObservers {
				if observe != nil {
					observe(raw)
				}
			}
		}
	}
	conversationID, _, _, _, reply, err := readOpenAIImageConversationStreamObserved(resp, time.Now(), observer)
	if err != nil {
		return "", "", err
	}
	return strings.TrimSpace(conversationID), strings.TrimSpace(reply.Text), nil
}

func fetchOpenAIWebEditableFileConversationDetail(ctx context.Context, client *req.Client, headers http.Header, conversationID string, errorBodyReadLimit int64) ([]byte, error) {
	downloader := openAIWebSandboxDownloaderFactory(client, headers, newOpenAIWebSandboxBudget(ctx))
	defer downloader.close()
	return downloader.ConversationDetail(conversationID)
}

func prefixOpenAIWebBackendBootstrapStatusError(err error) error {
	var statusErr *openAIImageStatusError
	if errors.As(err, &statusErr) && statusErr != nil {
		message := strings.TrimSpace(statusErr.Message)
		if !strings.Contains(strings.ToLower(message), "bootstrap") {
			if message == "" {
				message = "status " + strconv.Itoa(statusErr.StatusCode)
			}
			statusErr.Message = "bootstrap failed: " + message
		}
	}
	return err
}

func bootstrapOpenAIWebBackendAPI(ctx context.Context, client *req.Client, headers http.Header) error {
	return bootstrapOpenAIWebBackendAPIAllowRetryAfterAttemptFailure(ctx, client, headers, false)
}

func bootstrapOpenAIWebBackendAPIAllowRetryAfterAttemptFailure(ctx context.Context, client *req.Client, headers http.Header, allowRetryAfterAttemptFailure bool) error {
	userAgent := headers.Get("User-Agent")
	if _, ok := cachedOpenAIWebBootstrapInfo(userAgent); ok || (!allowRetryAfterAttemptFailure && recentOpenAIWebBootstrapFailure(userAgent)) {
		return nil
	}
	resp, err := client.R().
		SetContext(ctx).
		DisableAutoReadResponse().
		SetHeaders(headerToMapForOpenAIBackendTarget(headers, openAIWebBackendStartURL)).
		Get(openAIWebBackendStartURL)
	if err != nil {
		markOpenAIWebBootstrapFailure(userAgent)
		return fmt.Errorf("bootstrap failed: %w", err)
	}
	if resp == nil {
		markOpenAIWebBootstrapFailure(userAgent)
		return errors.New("bootstrap failed: empty response")
	}
	if resp.Body == nil {
		markOpenAIWebBootstrapFailure(userAgent)
		return errors.New("bootstrap failed: empty response body")
	}
	if !resp.IsSuccessState() {
		markOpenAIWebBootstrapFailure(userAgent)
		return prefixOpenAIWebBackendBootstrapStatusError(newOpenAIImageStatusError(resp, "bootstrap failed", openAIUpstreamErrorBodyReadLimit))
	}
	defer func() { _ = resp.Body.Close() }()
	bodyBytes, readErr := ioReadAllLimit(resp.Body, openAIWebBootstrapMaxBodyBytes+1)
	if readErr != nil {
		markOpenAIWebBootstrapFailure(userAgent)
		return fmt.Errorf("bootstrap failed: read body: %w", readErr)
	}
	if int64(len(bodyBytes)) > openAIWebBootstrapMaxBodyBytes {
		markOpenAIWebBootstrapFailure(userAgent)
		return fmt.Errorf("bootstrap failed: body exceeds %d bytes", openAIWebBootstrapMaxBodyBytes)
	}
	info := ParseOpenAIWebBootstrapInfo(string(bodyBytes))
	if !validOpenAIWebBootstrapInfo(info) {
		markOpenAIWebBootstrapFailure(userAgent)
		return errors.New("bootstrap failed: invalid bootstrap metadata")
	}
	cacheOpenAIWebBootstrapInfo(userAgent, info)
	return nil
}

type openAIWebBackendChatRequirementsPrepareResponse struct {
	PrepareToken string                                      `json:"prepare_token"`
	Token        string                                      `json:"token"`
	Arkose       openAIChatRequirementsChallengeRequirement  `json:"arkose"`
	ProofOfWork  openAIChatRequirementsProofOfWork           `json:"proofofwork"`
	Turnstile    openaisentinel.ChatGPTWebTurnstileChallenge `json:"turnstile"`
}

func (r openAIWebBackendChatRequirementsPrepareResponse) preparedToken() string {
	if token := strings.TrimSpace(r.PrepareToken); token != "" {
		return token
	}
	return strings.TrimSpace(r.Token)
}

func (r openAIWebBackendChatRequirementsPrepareResponse) toChatRequirements() *openAIChatRequirements {
	return &openAIChatRequirements{
		Token:       strings.TrimSpace(r.Token),
		Arkose:      r.Arkose,
		ProofOfWork: r.ProofOfWork,
		Turnstile:   r.Turnstile,
	}
}

type openAIWebBackendChatRequirementsFinalizeResponse struct {
	Token                        string `json:"token"`
	ChatRequirementsToken        string `json:"chat_requirements_token"`
	OpenAISentinelToken          string `json:"openai_sentinel_token"`
	OpenAISentinelChatReqToken   string `json:"openai_sentinel_chat_requirements_token"`
	SentinelToken                string `json:"sentinel_token"`
	ProofToken                   string `json:"proof_token"`
	Proof                        string `json:"proof"`
	ProofOfWork                  string `json:"proofofwork"`
	OpenAISentinelProofToken     string `json:"openai_sentinel_proof_token"`
	SentinelProofToken           string `json:"sentinel_proof_token"`
	TurnstileToken               string `json:"turnstile_token"`
	Turnstile                    string `json:"turnstile"`
	OpenAISentinelTurnstileToken string `json:"openai_sentinel_turnstile_token"`
	SentinelTurnstileToken       string `json:"sentinel_turnstile_token"`
	SOToken                      string `json:"so_token"`
	SO                           string `json:"so"`
	OpenAISentinelSOToken        string `json:"openai_sentinel_so_token"`
	SentinelSOToken              string `json:"sentinel_so_token"`
}

func firstTrimmedOpenAIWebBackendToken(candidates ...string) string {
	for _, candidate := range candidates {
		if token := strings.TrimSpace(candidate); token != "" {
			return token
		}
	}
	return ""
}

func (r openAIWebBackendChatRequirementsFinalizeResponse) finalizedToken() string {
	return firstTrimmedOpenAIWebBackendToken(r.Token, r.ChatRequirementsToken, r.OpenAISentinelToken, r.OpenAISentinelChatReqToken, r.SentinelToken)
}

func (r openAIWebBackendChatRequirementsFinalizeResponse) finalizedProofToken() string {
	return firstTrimmedOpenAIWebBackendToken(r.ProofToken, r.Proof, r.ProofOfWork, r.OpenAISentinelProofToken, r.SentinelProofToken)
}

func (r openAIWebBackendChatRequirementsFinalizeResponse) finalizedTurnstileToken() string {
	return firstTrimmedOpenAIWebBackendToken(r.TurnstileToken, r.Turnstile, r.OpenAISentinelTurnstileToken, r.SentinelTurnstileToken)
}

func (r openAIWebBackendChatRequirementsFinalizeResponse) finalizedSOToken() string {
	return firstTrimmedOpenAIWebBackendToken(r.SOToken, r.SO, r.OpenAISentinelSOToken, r.SentinelSOToken)
}

func fetchOpenAIWebBackendChatRequirements(ctx context.Context, client *req.Client, headers http.Header, errorBodyReadLimit int64) (*openAIChatRequirements, error) {
	var prepareResult openAIWebBackendChatRequirementsPrepareResponse
	preparePayload := map[string]any{"p": openaisentinel.GenerateRequirementsToken(headers.Get("User-Agent"))}
	prepareResp, err := client.R().
		SetContext(ctx).
		SetHeaders(headerToMapForOpenAIBackendTarget(headers, openAIWebBackendChatRequirementsPrepareURL)).
		SetBodyJsonMarshal(preparePayload).
		SetSuccessResult(&prepareResult).
		Post(openAIWebBackendChatRequirementsPrepareURL)
	if err != nil {
		return nil, err
	}
	if prepareResp.StatusCode == http.StatusNotFound || prepareResp.StatusCode == http.StatusMethodNotAllowed {
		return fetchOpenAIWebBackendLegacyChatRequirements(ctx, client, headers, errorBodyReadLimit)
	}
	if !prepareResp.IsSuccessState() {
		return nil, newOpenAIImageStatusError(prepareResp, "chat-requirements prepare failed", errorBodyReadLimit)
	}
	if prepareResult.Arkose.Required {
		return nil, newOpenAIImageSyntheticStatusError(GatewayFailureOriginLocal, http.StatusForbidden, "chat-requirements requires unsupported challenge (arkose)", openAIWebBackendChatRequirementsPrepareURL)
	}
	prepareToken := strings.TrimSpace(prepareResult.preparedToken())
	if prepareToken == "" {
		return nil, fmt.Errorf("chat-requirements prepare failed: empty prepare_token")
	}
	proofToken := openaisentinel.GenerateChatGPTWebProofToken(prepareResult.ProofOfWork.Required, prepareResult.ProofOfWork.Seed, prepareResult.ProofOfWork.Difficulty, headers.Get("User-Agent"))
	turnstileToken, err := openaisentinel.ResolveChatGPTWebTurnstileToken(ctx, prepareResult.Turnstile, headers.Get("User-Agent"), nil)
	if err != nil {
		return nil, newOpenAIImageSyntheticStatusError(GatewayFailureOriginLocal, http.StatusForbidden, "chat-requirements requires unsupported challenge (turnstile): "+err.Error(), openAIWebBackendChatRequirementsPrepareURL)
	}
	finalizePayload := map[string]any{"prepare_token": prepareToken}
	if strings.TrimSpace(proofToken) != "" {
		finalizePayload["proofofwork"] = proofToken
	}
	if strings.TrimSpace(turnstileToken) != "" {
		finalizePayload["turnstile"] = turnstileToken
	}
	var finalizeResult openAIWebBackendChatRequirementsFinalizeResponse
	finalizeResp, err := client.R().
		SetContext(ctx).
		SetHeaders(headerToMapForOpenAIBackendTarget(headers, openAIWebBackendChatRequirementsFinalizeURL)).
		SetBodyJsonMarshal(finalizePayload).
		SetSuccessResult(&finalizeResult).
		Post(openAIWebBackendChatRequirementsFinalizeURL)
	if err != nil {
		return nil, err
	}
	if !finalizeResp.IsSuccessState() {
		return nil, newOpenAIImageStatusError(finalizeResp, "chat-requirements finalize failed", errorBodyReadLimit)
	}
	finalToken := strings.TrimSpace(finalizeResult.finalizedToken())
	if finalToken == "" {
		return nil, fmt.Errorf("chat-requirements finalize failed: empty token")
	}
	result := prepareResult.toChatRequirements()
	result.Token = finalToken
	result.ProofToken = firstTrimmedOpenAIWebBackendToken(finalizeResult.finalizedProofToken(), proofToken)
	result.TurnstileToken = firstTrimmedOpenAIWebBackendToken(finalizeResult.finalizedTurnstileToken(), turnstileToken)
	result.SOToken = finalizeResult.finalizedSOToken()
	return result, nil
}

func fetchOpenAIWebBackendLegacyChatRequirements(ctx context.Context, client *req.Client, headers http.Header, errorBodyReadLimit int64) (*openAIChatRequirements, error) {
	var lastErr error
	for _, payload := range []map[string]any{{
		"p": nil,
	}, {
		"p": openaisentinel.GenerateRequirementsToken(headers.Get("User-Agent")),
	}} {
		var result openAIChatRequirements
		resp, err := client.R().
			SetContext(ctx).
			SetHeaders(headerToMapForOpenAIBackendTarget(headers, openAIWebBackendChatRequirementsURL)).
			SetBodyJsonMarshal(payload).
			SetSuccessResult(&result).
			Post(openAIWebBackendChatRequirementsURL)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.IsSuccessState() && strings.TrimSpace(result.Token) != "" {
			return &result, nil
		}
		lastErr = newOpenAIImageStatusError(resp, "chat-requirements failed", errorBodyReadLimit)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("chat-requirements failed")
	}
	return nil, lastErr
}

func editableFileTaskDefaultFilename(kind EditableFileTaskKind) string {
	switch kind {
	case EditableFileTaskKindPSD:
		return "result.psd"
	default:
		return "result.pptx"
	}
}

func openAIEditableFileRequiresFileUpload(kind EditableFileTaskKind, base64Images []string) bool {
	if kind == EditableFileTaskKindPSD {
		return true
	}
	return kind == EditableFileTaskKindPPT && len(normalizeOpenAIWebBase64Images(base64Images)) > 0
}

func ioReadAllLimit(r io.Reader, limit int64) ([]byte, error) {
	if limit > 0 {
		return io.ReadAll(io.LimitReader(r, limit))
	}
	return io.ReadAll(r)
}

func ioCopyDiscard(r io.Reader) (int64, error) {
	return io.Copy(io.Discard, r)
}

func normalizeOpenAIWebBackendTaskID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return uuid.NewString()
	}
	return id
}

func (s *OpenAIGatewayService) mustMarshalJSON(v any) string {
	data, _ := json.Marshal(v)
	return string(data)
}

func (s *OpenAIGatewayService) openAIWebBackendTaskError(err error) error {
	if err == nil {
		return nil
	}
	return err
}

func (s *OpenAIGatewayService) openAIWebBackendTaskString(result *OpenAIWebSearchResult) string {
	if result == nil {
		return ""
	}
	return strings.TrimSpace(result.Answer)
}
