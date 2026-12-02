package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// OpenAISiwcCreationDraftKey is protected authorization state, never DTO data.
const OpenAISiwcCreationDraftKey = "_siwc_creation_draft"

var ErrOpenAISiwcCreationAuthorizationRequired = siwcBadRequest("AUTHORIZATION_REQUIRED", "create SIWC accounts through individual authorization")

// EnsureOpenAISiwcCreationDraft reserves the account ID needed by every SIWC
// authorization method without publishing an unauthenticated account.
func EnsureOpenAISiwcCreationDraft(account *Account, ownerKey string) error {
	if !account.IsOpenAISiwc() || ValidateOpenAISiwcInferenceAccount(account) == nil {
		return nil
	}
	account.Schedulable = false
	if account.GetCredential(OpenAISiwcCreationDraftKey) != "" {
		return nil
	}
	if ownerKey == "" {
		var random [32]byte
		if _, err := rand.Read(random[:]); err != nil {
			return err
		}
		ownerKey = hex.EncodeToString(random[:])
	}
	if len(ownerKey) < 32 || len(ownerKey) > 128 || strings.TrimSpace(ownerKey) != ownerKey {
		return siwcBadRequest("DRAFT_KEY_INVALID", "a random SIWC draft ownership key is required")
	}
	account.Credentials = shallowCopyMap(account.Credentials)
	account.Credentials[OpenAISiwcCreationDraftKey] = OpenAISiwcDraftOwnerHash(ownerKey)
	return nil
}

func OpenAISiwcDraftOwnerHash(ownerKey string) string {
	digest := sha256.Sum256([]byte(ownerKey))
	return hex.EncodeToString(digest[:])
}

// FinalizeOpenAISiwcCreationDraft is called inside the credential CAS boundary.
// Registration-only writes and insufficient grants retain the original owner;
// only the established authorization contract can publish the account.
func FinalizeOpenAISiwcCreationDraft(current *Account, credentials map[string]any) map[string]any {
	result := shallowCopyMap(credentials)
	delete(result, OpenAISiwcCreationDraftKey)
	if owner := current.GetCredential(OpenAISiwcCreationDraftKey); owner != "" {
		candidate := *current
		candidate.Credentials = result
		if ValidateOpenAISiwcInferenceAccount(&candidate) != nil {
			result[OpenAISiwcCreationDraftKey] = owner
		}
	}
	return result
}

func CanCancelOpenAISiwcCreationDraft(account *Account, ownerKey string) bool {
	return ownerKey != "" && account.IsOpenAISiwc() &&
		account.GetCredential(OpenAISiwcCreationDraftKey) == OpenAISiwcDraftOwnerHash(ownerKey) &&
		ValidateOpenAISiwcInferenceAccount(account) != nil
}

type openAISiwcDraftRepository interface {
	CancelOpenAISiwcCreationDraft(context.Context, int64, string) error
}

func (s *OpenAIOAuthService) CancelSIWCCreationDraft(ctx context.Context, accountID int64, ownerKey string) error {
	if accountID <= 0 || len(ownerKey) < 32 || len(ownerKey) > 128 {
		return siwcBadRequest("DRAFT_KEY_INVALID", "a SIWC draft and its ownership key are required")
	}
	repo, ok := s.siwcAccountRepo.(openAISiwcDraftRepository)
	if !ok {
		return siwcBadRequest("NOT_CONFIGURED", "controlled SIWC draft storage is unavailable")
	}
	return repo.CancelOpenAISiwcCreationDraft(ctx, accountID, ownerKey)
}
