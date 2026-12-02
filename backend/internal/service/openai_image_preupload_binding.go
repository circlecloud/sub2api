package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type OpenAIImagePreuploadBinding struct {
	AccountID    int64
	FilesByRefID map[string]openAIUploadedImage
}

func (s *OpenAIGatewayService) BindOpenAIImagePreuploads(ctx context.Context, owner string, task *OpenAIImageTask) (*OpenAIImagePreuploadBinding, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = PrepareOpenAIImageSizeRouting(ctx, task)
	refIDs := collectOpenAIImageTaskPreuploadRefIDs(task)
	if len(refIDs) == 0 {
		return nil, nil
	}

	store := s.openAIImagePreuploadStore()
	if store == nil {
		return nil, NewOpenAIImagePreuploadStoreUnavailableError(refIDs[0], ErrOpenAIImagePreuploadStoreUnavailable)
	}

	files, err := store.GetFilesByRefIDs(ctx, refIDs)
	if err != nil {
		if IsOpenAIImagePreuploadMissing(err) || errors.Is(err, ErrOpenAIImagePreuploadNotFound) {
			return nil, NewOpenAIImagePreuploadMissingError(refIDs[0], err)
		}
		if IsOpenAIImagePreuploadExpired(err) {
			return nil, NewOpenAIImagePreuploadExpiredError(refIDs[0], err)
		}
		return nil, NewOpenAIImagePreuploadStoreUnavailableError(refIDs[0], err)
	}
	if len(files) != len(refIDs) {
		return nil, NewOpenAIImagePreuploadMissingError(refIDs[0], fmt.Errorf("expected %d preupload files, got %d", len(refIDs), len(files)))
	}

	requested := make(map[string]struct{}, len(refIDs))
	for _, refID := range refIDs {
		requested[refID] = struct{}{}
	}

	now := time.Now()
	trimmedOwner := strings.TrimSpace(owner)
	filesByRefID := make(map[string]openAIUploadedImage, len(refIDs))
	var boundAccountID int64
	for i, file := range files {
		refID := strings.TrimSpace(file.RefID)
		if refID == "" && i < len(refIDs) {
			refID = refIDs[i]
		}
		if _, ok := requested[refID]; !ok {
			return nil, NewOpenAIImagePreuploadMissingError(refIDs[0], fmt.Errorf("unexpected preupload ref %q", refID))
		}
		if !file.Expires.IsZero() && !now.Before(file.Expires) {
			return nil, NewOpenAIImagePreuploadExpiredError(refID, nil)
		}
		if strings.TrimSpace(file.Owner) != trimmedOwner {
			return nil, NewOpenAIImagePreuploadForbiddenError(refID, nil)
		}
		switch strings.TrimSpace(file.Status) {
		case OpenAIImagePreuploadStatusReady:
		case OpenAIImagePreuploadStatusUploading:
			return nil, NewOpenAIImagePreuploadUploadingError(refID, nil)
		case OpenAIImagePreuploadStatusFailed:
			return nil, NewOpenAIImagePreuploadFailedError(refID, nil)
		default:
			return nil, newOpenAIImagePreuploadBindingConflictError(refID, fmt.Errorf("preupload ref has unsupported status %q", file.Status))
		}

		accountID, err := parseOpenAIImagePreuploadAccountID(file.Account)
		if err != nil {
			return nil, newOpenAIImagePreuploadBindingConflictError(refID, err)
		}
		if boundAccountID == 0 {
			boundAccountID = accountID
		} else if boundAccountID != accountID {
			return nil, newOpenAIImagePreuploadBindingConflictError(refID, fmt.Errorf("preupload refs are bound to multiple accounts"))
		}

		filesByRefID[refID] = openAIUploadedImageFromPreuploadFile(file, refID)
	}
	if boundAccountID <= 0 {
		return nil, newOpenAIImagePreuploadBindingConflictError(refIDs[0], fmt.Errorf("preupload ref has no bound account"))
	}

	account, err := s.getSchedulableAccount(ctx, boundAccountID)
	if err != nil || account == nil {
		if err == nil {
			err = fmt.Errorf("account %d not found", boundAccountID)
		}
		return nil, newOpenAIImagePreuploadBindingConflictError(refIDs[0], err)
	}
	ctx = WithOpenAIImageSizeRouting(ctx, task.imageInputSize())
	account, err = s.validateOpenAIImagePreuploadBoundAccountForSchedule(ctx, account, task.openAIImagePreuploadGroupID())
	if err != nil {
		return nil, newOpenAIImagePreuploadBindingConflictError(refIDs[0], err)
	}

	return &OpenAIImagePreuploadBinding{AccountID: account.ID, FilesByRefID: filesByRefID}, nil
}

func (s *OpenAIGatewayService) SelectForcedOpenAIImageAccount(ctx context.Context, groupID *int64, accountID int64) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if requirements := imageSchedulingRequirements(ctx); requirements != nil && requirements.Task != nil {
		ctx = PrepareOpenAIImageSizeRouting(ctx, requirements.Task)
	}
	ctx = WithOpenAIImagesEndpoint(ctx)
	decision := OpenAIAccountScheduleDecision{Layer: "openai_image_preupload_binding", CandidateCount: 1, TopK: 1, SelectedAccountID: accountID}
	account, err := s.getSchedulableAccount(ctx, accountID)
	if err != nil || account == nil {
		if err == nil {
			err = fmt.Errorf("account %d not found", accountID)
		}
		decision.setFailure("forced_account_unavailable", strings.TrimSpace(err.Error()))
		return nil, decision, withOpenAIAccountSelectionDecision(errors.Join(ErrNoAvailableAccounts, err), decision)
	}
	account, err = s.validateOpenAIImagePreuploadBoundAccountForSchedule(ctx, account, groupID)
	if err != nil {
		decision.setFailure("forced_account_unavailable", strings.TrimSpace(err.Error()))
		return nil, decision, withOpenAIAccountSelectionDecision(errors.Join(ErrNoAvailableAccounts, err), decision)
	}
	if requirements := imageSchedulingRequirements(ctx); requirements != nil {
		plan, reason := EvaluateOpenAIImageAccount(requirements, account)
		imageDiagnosticCollector(ctx).account(account, reason, plan, requirements.Task)
		if reason != "" {
			decision.setFailure(reason, reason)
			return nil, decision, withOpenAIAccountSelectionDecision(ErrNoAvailableAccounts, decision)
		}
	}
	decision.SelectedAccountID = account.ID
	decision.SelectedAccountType = account.Type
	result, acquireErr := s.tryAcquireAccountSlot(ctx, account.ID, account.Concurrency)
	if acquireErr != nil {
		decision.setFailure("forced_account_slot_unavailable", strings.TrimSpace(acquireErr.Error()))
		return nil, decision, withOpenAIAccountSelectionDecision(acquireErr, decision)
	}
	if result != nil && result.Acquired {
		selection, selectionErr := s.newSelectionResult(ctx, account, true, result.ReleaseFunc, nil)
		if selectionErr != nil {
			decision.setFailure("forced_proxy_slot_unavailable", strings.TrimSpace(selectionErr.Error()))
			return nil, decision, withOpenAIAccountSelectionDecision(selectionErr, decision)
		}
		return selection, decision, nil
	}
	cfg := s.schedulingConfig()
	selection, selectionErr := s.newSelectionResult(ctx, account, false, nil, &AccountWaitPlan{
		AccountID:      account.ID,
		MaxConcurrency: account.Concurrency,
		Timeout:        cfg.FallbackWaitTimeout,
		MaxWaiting:     cfg.FallbackMaxWaiting,
	})
	if selectionErr != nil {
		decision.setFailure("forced_proxy_slot_unavailable", strings.TrimSpace(selectionErr.Error()))
		return nil, decision, withOpenAIAccountSelectionDecision(selectionErr, decision)
	}
	return selection, decision, nil
}

func openAIImagePreuploadRequestedSize(ctx context.Context) string {
	if requirements := imageSchedulingRequirements(ctx); requirements != nil && requirements.Task != nil {
		return requirements.Task.imageInputSize()
	}
	size, _ := openAIImageSizeRoutingFromContext(ctx)
	return size
}

func (s *OpenAIGatewayService) validateOpenAIImagePreuploadBoundAccountForSchedule(ctx context.Context, account *Account, groupID *int64) (*Account, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	req := openAIImagePreuploadScheduleRequest(groupID)
	req.SkipGroupMembershipCheck = s.shouldSkipOpenAIScheduleGroupMembershipCheck()
	fresh := s.recheckSelectedOpenAIAccountFromDBForSchedule(ctx, account, req, false)
	if fresh == nil {
		return nil, fmt.Errorf("bound preupload account is not currently eligible for backend image scheduling")
	}
	if err := validateOpenAIImagePreuploadBoundAccount(fresh, groupID); err != nil {
		return nil, err
	}
	if group := s.openAIImagePreuploadBoundAccountGroup(ctx, fresh, groupID); group != nil && group.RequirePrivacySet && !fresh.IsPrivacySet() {
		return nil, fmt.Errorf("bound preupload account privacy is not set for group %d", group.ID)
	}
	// A bound account must satisfy an explicit tier, but auto keeps its binding
	// instead of entering the unbound scheduler's size-preference passes.
	hardCtx := withoutOpenAIImageSizePass(ctx)
	if _, active := openAIImageSizeRoutingFromContext(hardCtx); !active {
		if requirements := imageSchedulingRequirements(hardCtx); requirements != nil {
			hardCtx = PrepareOpenAIImageSizeRouting(hardCtx, requirements.Task)
		}
	}
	// Binding already fixes the backend route. Check its request facts before
	// task planning so an incomplete preupload task cannot hide a concrete size
	// policy rejection behind an unrelated missing route parameter.
	if err := ValidateOpenAIImageSizeForAccount(hardCtx, fresh, nil, OpenAIImageRoutePlan{Upstream: OpenAIImageProtocolBackend}); err != nil {
		return nil, fmt.Errorf("bound preupload account is incompatible: %w", err)
	}
	return fresh, nil
}

func openAIImagePreuploadScheduleRequest(groupID *int64) OpenAIAccountScheduleRequest {
	return OpenAIAccountScheduleRequest{
		GroupID:                           groupID,
		RequiredTransport:                 OpenAIUpstreamTransportHTTPSSE,
		RequiredCapability:                OpenAIEndpointCapabilityAny,
		RequiredImageCapability:           OpenAIImagesCapabilityBasic,
		RequireOpenAIImagesBackendEnabled: true,
		IgnoreRateLimitForBackendImages:   true,
	}
}

func validateOpenAIImagePreuploadBoundAccount(account *Account, groupID *int64) error {
	if !isOpenAIBackendImageAccountEligibleForBinding(account, time.Now()) {
		return fmt.Errorf("bound preupload account is not an enabled backend-routed OpenAI backend image account")
	}
	if groupID != nil && *groupID > 0 && !openAIImagePreuploadAccountHasGroup(account, *groupID) {
		return fmt.Errorf("bound preupload account does not belong to group %d", *groupID)
	}
	return nil
}

func (s *OpenAIGatewayService) openAIImagePreuploadBoundAccountGroup(ctx context.Context, account *Account, groupID *int64) *Group {
	if account == nil || groupID == nil || *groupID <= 0 {
		return nil
	}
	for _, group := range account.Groups {
		if group != nil && group.ID == *groupID {
			return group
		}
	}
	for _, accountGroup := range account.AccountGroups {
		if accountGroup.GroupID == *groupID && accountGroup.Group != nil {
			return accountGroup.Group
		}
	}
	if s != nil && s.schedulerSnapshot != nil {
		group, _ := s.schedulerSnapshot.GetGroupByID(ctx, *groupID)
		return group
	}
	return nil
}

func openAIImagePreuploadAccountHasGroup(account *Account, groupID int64) bool {
	if account == nil || groupID <= 0 {
		return false
	}
	for _, id := range account.GroupIDs {
		if id == groupID {
			return true
		}
	}
	for _, group := range account.Groups {
		if group != nil && group.ID == groupID {
			return true
		}
	}
	for _, accountGroup := range account.AccountGroups {
		if accountGroup.GroupID == groupID {
			return true
		}
		if accountGroup.Group != nil && accountGroup.Group.ID == groupID {
			return true
		}
	}
	return false
}

func collectOpenAIImageTaskPreuploadRefIDs(task *OpenAIImageTask) []string {
	if task == nil {
		return nil
	}
	seen := make(map[string]struct{})
	refs := make([]string, 0)
	add := func(refID string) {
		validated, err := ValidateOpenAIImagePreuploadFileID(refID)
		if err != nil {
			return
		}
		if _, ok := seen[validated]; ok {
			return
		}
		seen[validated] = struct{}{}
		refs = append(refs, validated)
	}
	for _, input := range task.referenceInputs {
		if strings.TrimSpace(input.RefID) != "" {
			add(input.RefID)
			continue
		}
		if refID, ok := parseOpenAIImagePreuploadRefFromString(input.Value); ok {
			add(refID)
		}
	}
	for _, raw := range task.InputImageURLs {
		if refID, ok := parseOpenAIImagePreuploadRefFromString(raw); ok {
			add(refID)
		}
	}
	if refID, ok := parseOpenAIImagePreuploadRefFromString(task.MaskImageURL); ok {
		add(refID)
	}
	return refs
}

func parseOpenAIImagePreuploadAccountID(raw string) (int64, error) {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimPrefix(trimmed, "openai-account:")
	trimmed = strings.TrimPrefix(trimmed, "account:")
	if trimmed == "" {
		return 0, fmt.Errorf("preupload ref has empty account")
	}
	id, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || id <= 0 {
		if err == nil {
			err = fmt.Errorf("account id must be positive")
		}
		return 0, fmt.Errorf("invalid preupload account %q: %w", raw, err)
	}
	return id, nil
}

func openAIUploadedImageFromPreuploadFile(file OpenAIImagePreuploadFile, fallbackRefID string) openAIUploadedImage {
	metadata := file.Metadata
	refID := strings.TrimSpace(file.RefID)
	if refID == "" {
		refID = strings.TrimSpace(fallbackRefID)
	}
	fieldName := openAIImagePreuploadMetadataString(metadata, "field_name")
	if fieldName == "" {
		fieldName = "image"
	}
	mimeType := openAIImagePreuploadMetadataString(metadata, "mime_type")
	fileName := openAIImagePreuploadMetadataString(metadata, "filename")
	if fileName == "" && refID != "" {
		ext := ".png"
		if !isOpenAIUploadedImageType(mimeType) {
			ext = ".txt"
		}
		fileName = refID + ext
	}
	return openAIUploadedImage{
		FieldName: fieldName,
		FileID:    strings.TrimSpace(file.UpstreamFileID),
		FileName:  coalesceOpenAIFileName(fileName, "image.png"),
		FileSize:  openAIImagePreuploadMetadataInt(metadata, "size_bytes"),
		MimeType:  mimeType,
		Width:     openAIImagePreuploadMetadataInt(metadata, "width"),
		Height:    openAIImagePreuploadMetadataInt(metadata, "height"),
	}
}

func openAIImagePreuploadMetadataString(metadata map[string]any, key string) string {
	if metadata == nil {
		return ""
	}
	if value, ok := metadata[key]; ok {
		return strings.TrimSpace(fmt.Sprint(value))
	}
	return ""
}

func openAIImagePreuploadMetadataInt(metadata map[string]any, key string) int {
	if metadata == nil {
		return 0
	}
	value, ok := metadata[key]
	if !ok || value == nil {
		return 0
	}
	switch v := value.(type) {
	case int:
		return v
	case int8:
		return int(v)
	case int16:
		return int(v)
	case int32:
		return int(v)
	case int64:
		return int(v)
	case uint:
		return int(v)
	case uint8:
		return int(v)
	case uint16:
		return int(v)
	case uint32:
		return int(v)
	case uint64:
		return int(v)
	case float32:
		return int(v)
	case float64:
		return int(v)
	case string:
		parsed, _ := strconv.Atoi(strings.TrimSpace(v))
		return parsed
	default:
		parsed, _ := strconv.Atoi(strings.TrimSpace(fmt.Sprint(value)))
		return parsed
	}
}

func newOpenAIImagePreuploadBindingConflictError(ref string, cause error) *OpenAIImagePreuploadError {
	return &OpenAIImagePreuploadError{
		Kind:                 OpenAIImagePreuploadErrorFailed,
		Ref:                  strings.TrimSpace(ref),
		Message:              "OpenAI image preupload binding conflict",
		cause:                cause,
		suppressCauseInError: true,
	}
}

func cloneOpenAIImagePreuploadBinding(binding *OpenAIImagePreuploadBinding) *OpenAIImagePreuploadBinding {
	if binding == nil {
		return nil
	}
	cloned := &OpenAIImagePreuploadBinding{AccountID: binding.AccountID}
	if len(binding.FilesByRefID) > 0 {
		cloned.FilesByRefID = make(map[string]openAIUploadedImage, len(binding.FilesByRefID))
		for refID, file := range binding.FilesByRefID {
			cloned.FilesByRefID[refID] = file
		}
	}
	return cloned
}
