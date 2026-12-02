package service

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestSelectAccountForOpenAIImagePreupload_DefaultSchedulerPreservesTypedNoAvailableChain(t *testing.T) {
	resetOpenAIAdvancedSchedulerSettingCacheForTest()
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{},
		cfg:                &config.Config{},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}

	selection, decision, err := svc.SelectAccountForOpenAIImagePreupload(context.Background(), nil, "", "gpt-image-2")

	require.Nil(t, selection)
	require.ErrorIs(t, err, ErrNoAvailableAccounts)
	var selectionErr *OpenAIAccountSelectionError
	require.ErrorAs(t, err, &selectionErr)
	require.Equal(t, decision.FailureReason, selectionErr.Reason)
	require.Equal(t, decision.FailureDetail, selectionErr.Detail)
}

func TestOpenAIImagePreuploadID(t *testing.T) {
	sessionID, err := NewOpenAIImagePreuploadSessionID()
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(sessionID, OpenAIImagePreuploadSessionIDPrefix))
	require.True(t, IsOpenAIImagePreuploadSessionID(sessionID))
	require.False(t, IsOpenAIImagePreuploadSessionID("imgref_not_a_session"))

	secondSessionID, err := NewOpenAIImagePreuploadSessionID()
	require.NoError(t, err)
	require.NotEqual(t, sessionID, secondSessionID)

	fileRefID, err := NewOpenAIImagePreuploadFileRefID()
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(fileRefID, OpenAIImagePreuploadFileRefPrefix))
	require.True(t, IsOpenAIImagePreuploadFileRefID(fileRefID))
	require.False(t, IsOpenAIImagePreuploadFileRefID("ipu_not_a_file_ref"))

	secondFileRefID, err := NewOpenAIImagePreuploadFileRefID()
	require.NoError(t, err)
	require.NotEqual(t, fileRefID, secondFileRefID)
}

func TestOpenAIImagePreuploadRefParsing(t *testing.T) {
	fileRefID := "imgref_abc123"

	parsed, err := ParseOpenAIImagePreuploadRef(OpenAIImagePreuploadRefScheme + fileRefID)
	require.NoError(t, err)
	require.Equal(t, fileRefID, parsed)

	uri, err := BuildOpenAIImagePreuploadRefURI(fileRefID)
	require.NoError(t, err)
	require.Equal(t, OpenAIImagePreuploadRefScheme+fileRefID, uri)

	validated, err := ValidateOpenAIImagePreuploadFileID("  " + fileRefID + "  ")
	require.NoError(t, err)
	require.Equal(t, fileRefID, validated)

	_, err = ValidateOpenAIImagePreuploadFileID("file_abc123")
	require.ErrorIs(t, err, ErrOpenAIImagePreuploadInvalidRef)

	_, err = ParseOpenAIImagePreuploadRef("https://example.com/imgref_abc123")
	require.ErrorIs(t, err, ErrOpenAIImagePreuploadInvalidRef)

	_, err = ParseOpenAIImagePreuploadRef(OpenAIImagePreuploadRefScheme + "file_abc123")
	require.ErrorIs(t, err, ErrOpenAIImagePreuploadInvalidRef)
}

func TestOpenAIImagePreuploadErrorMapping(t *testing.T) {
	missingErr := MapOpenAIImagePreuploadRedisError(redis.Nil, "imgref_missing")
	require.ErrorIs(t, missingErr, ErrOpenAIImagePreuploadMissing)
	require.ErrorIs(t, missingErr, ErrOpenAIImagePreuploadNotFound)
	require.True(t, IsOpenAIImagePreuploadMissing(missingErr))
	require.Equal(t, OpenAIImagePreuploadErrorMissing, OpenAIImagePreuploadErrorKindOf(missingErr))
	require.Equal(t, http.StatusGone, OpenAIImagePreuploadHTTPStatus(missingErr))
	require.Equal(t, OpenAIImagePreuploadErrorMissing, OpenAIImagePreuploadErrorKindOf(ErrOpenAIImagePreuploadNotFound))
	require.Equal(t, http.StatusGone, OpenAIImagePreuploadHTTPStatus(ErrOpenAIImagePreuploadNotFound))

	expiredErr := NewOpenAIImagePreuploadExpiredError("imgref_expired", nil)
	require.ErrorIs(t, expiredErr, ErrOpenAIImagePreuploadExpired)
	require.True(t, IsOpenAIImagePreuploadExpired(expiredErr))
	require.Equal(t, http.StatusGone, OpenAIImagePreuploadHTTPStatus(expiredErr))

	storeErrCause := errors.New("redis connection refused")
	storeErr := MapOpenAIImagePreuploadRedisError(storeErrCause, "imgref_store")
	require.ErrorIs(t, storeErr, ErrOpenAIImagePreuploadStoreUnavailable)
	require.ErrorIs(t, storeErr, storeErrCause)
	require.Equal(t, OpenAIImagePreuploadErrorStoreUnavailable, OpenAIImagePreuploadErrorKindOf(storeErr))
	require.Equal(t, http.StatusServiceUnavailable, OpenAIImagePreuploadHTTPStatus(storeErr))
	require.Contains(t, storeErr.Error(), "Preuploaded image store is temporarily unavailable")
	require.NotContains(t, storeErr.Error(), "redis connection refused")

	require.Equal(t, http.StatusConflict, OpenAIImagePreuploadHTTPStatus(NewOpenAIImagePreuploadUploadingError("imgref_uploading", nil)))
	require.Equal(t, http.StatusConflict, OpenAIImagePreuploadHTTPStatus(NewOpenAIImagePreuploadFailedError("imgref_failed", nil)))
	require.Equal(t, http.StatusForbidden, OpenAIImagePreuploadHTTPStatus(NewOpenAIImagePreuploadForbiddenError("imgref_forbidden", nil)))
	require.Equal(t, http.StatusBadRequest, OpenAIImagePreuploadHTTPStatus(ErrOpenAIImagePreuploadInvalidRef))
	require.Equal(t, http.StatusInternalServerError, OpenAIImagePreuploadHTTPStatus(errors.New("plain error")))
}
