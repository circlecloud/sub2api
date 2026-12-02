package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const (
	openAIImagePreuploadSessionKeyPrefix = "openai:image_preupload:session:"
	openAIImagePreuploadRefKeyPrefix     = "openai:image_preupload:ref:"
)

type openAIImagePreuploadStore struct {
	rdb *redis.Client
}

type openAIImagePreuploadSessionRecord struct {
	Owner        string    `json:"owner"`
	Account      string    `json:"account"`
	RefIDs       []string  `json:"ref_ids,omitempty"`
	Status       string    `json:"status"`
	ErrorMessage string    `json:"error_message,omitempty"`
	Expires      time.Time `json:"expires"`
}

type openAIImagePreuploadRefRecord struct {
	Owner          string         `json:"owner"`
	Account        string         `json:"account"`
	UpstreamFileID string         `json:"upstream_file_id"`
	Metadata       map[string]any `json:"metadata"`
	Status         string         `json:"status"`
	ErrorMessage   string         `json:"error_message,omitempty"`
	Expires        time.Time      `json:"expires"`
}

func NewOpenAIImagePreuploadStore(rdb *redis.Client) service.OpenAIImagePreuploadStore {
	return &openAIImagePreuploadStore{rdb: rdb}
}

func (s *openAIImagePreuploadStore) StoreUploading(ctx context.Context, session service.OpenAIImagePreuploadSession, files []service.OpenAIImagePreuploadFile, ttl time.Duration) error {
	if err := requireOpenAIImagePreuploadTTL(ttl); err != nil {
		return err
	}
	if session.ID == "" {
		return errors.New("openai image preupload session id is required")
	}

	expires := time.Now().UTC().Add(ttl)
	refIDs := make([]string, 0, len(files))
	payloads := make(map[string][]byte, len(files)+1)

	for _, file := range files {
		if file.RefID == "" {
			return errors.New("openai image preupload ref id is required")
		}
		refIDs = append(refIDs, file.RefID)

		owner := file.Owner
		if owner == "" {
			owner = session.Owner
		}
		account := file.Account
		if account == "" {
			account = session.Account
		}

		payload, err := json.Marshal(openAIImagePreuploadRefRecord{
			Owner:          owner,
			Account:        account,
			UpstreamFileID: "",
			Metadata:       normalizeOpenAIImagePreuploadMetadata(file.Metadata),
			Status:         service.OpenAIImagePreuploadStatusUploading,
			Expires:        expires,
		})
		if err != nil {
			return fmt.Errorf("marshal openai image preupload ref %s: %w", file.RefID, err)
		}
		payloads[openAIImagePreuploadRefKey(file.RefID)] = payload
	}

	sessionPayload, err := json.Marshal(openAIImagePreuploadSessionRecord{
		Owner:   session.Owner,
		Account: session.Account,
		RefIDs:  refIDs,
		Status:  service.OpenAIImagePreuploadStatusUploading,
		Expires: expires,
	})
	if err != nil {
		return fmt.Errorf("marshal openai image preupload session %s: %w", session.ID, err)
	}
	payloads[openAIImagePreuploadSessionKey(session.ID)] = sessionPayload

	pipe := s.rdb.Pipeline()
	for key, payload := range payloads {
		pipe.Set(ctx, key, payload, ttl)
	}
	_, err = pipe.Exec(ctx)
	return err
}

func (s *openAIImagePreuploadStore) StoreReady(ctx context.Context, sessionID string, uploaded []service.OpenAIImagePreuploadUploadedFile, ttl time.Duration) error {
	if err := requireOpenAIImagePreuploadTTL(ttl); err != nil {
		return err
	}
	if sessionID == "" {
		return errors.New("openai image preupload session id is required")
	}

	sessionKey := openAIImagePreuploadSessionKey(sessionID)
	sessionRecord, err := s.getSessionRecord(ctx, sessionKey, sessionID)
	if err != nil {
		return err
	}

	expires := time.Now().UTC().Add(ttl)
	sessionRecord.Status = service.OpenAIImagePreuploadStatusReady
	sessionRecord.ErrorMessage = ""
	sessionRecord.Expires = expires

	sessionPayload, err := json.Marshal(sessionRecord)
	if err != nil {
		return fmt.Errorf("marshal openai image preupload session %s: %w", sessionID, err)
	}

	refKeys := make([]string, 0, len(uploaded))
	for _, file := range uploaded {
		if file.RefID == "" {
			return errors.New("openai image preupload ref id is required")
		}
		refKeys = append(refKeys, openAIImagePreuploadRefKey(file.RefID))
	}

	refRecords, err := s.getRefRecords(ctx, refKeys, uploadedRefIDs(uploaded))
	if err != nil {
		return err
	}

	refPayloads := make(map[string][]byte, len(uploaded))
	for i, file := range uploaded {
		record := refRecords[i]
		record.UpstreamFileID = file.UpstreamFileID
		record.Metadata = normalizeOpenAIImagePreuploadMetadata(file.Metadata)
		record.Status = service.OpenAIImagePreuploadStatusReady
		record.ErrorMessage = ""
		record.Expires = expires

		payload, err := json.Marshal(record)
		if err != nil {
			return fmt.Errorf("marshal openai image preupload ref %s: %w", file.RefID, err)
		}
		refPayloads[refKeys[i]] = payload
	}

	pipe := s.rdb.Pipeline()
	pipe.Set(ctx, sessionKey, sessionPayload, ttl)
	for key, payload := range refPayloads {
		pipe.Set(ctx, key, payload, ttl)
	}
	_, err = pipe.Exec(ctx)
	return err
}

func (s *openAIImagePreuploadStore) StoreFailed(ctx context.Context, sessionID string, message string, ttl time.Duration) error {
	if err := requireOpenAIImagePreuploadTTL(ttl); err != nil {
		return err
	}
	if sessionID == "" {
		return errors.New("openai image preupload session id is required")
	}

	sessionKey := openAIImagePreuploadSessionKey(sessionID)
	sessionRecord, err := s.getSessionRecord(ctx, sessionKey, sessionID)
	if err != nil {
		return err
	}

	expires := time.Now().UTC().Add(ttl)
	sessionRecord.Status = service.OpenAIImagePreuploadStatusFailed
	sessionRecord.ErrorMessage = message
	sessionRecord.Expires = expires

	sessionPayload, err := json.Marshal(sessionRecord)
	if err != nil {
		return fmt.Errorf("marshal openai image preupload session %s: %w", sessionID, err)
	}

	refIDs := make([]string, 0, len(sessionRecord.RefIDs))
	refKeys := make([]string, 0, len(sessionRecord.RefIDs))
	for _, refID := range sessionRecord.RefIDs {
		if refID == "" {
			continue
		}
		refIDs = append(refIDs, refID)
		refKeys = append(refKeys, openAIImagePreuploadRefKey(refID))
	}

	refRecords, err := s.getRefRecords(ctx, refKeys, refIDs)
	if err != nil {
		return err
	}

	pipe := s.rdb.Pipeline()
	pipe.Set(ctx, sessionKey, sessionPayload, ttl)
	for i, key := range refKeys {
		record := refRecords[i]
		record.Status = service.OpenAIImagePreuploadStatusFailed
		record.ErrorMessage = message
		record.Expires = expires

		payload, err := json.Marshal(record)
		if err != nil {
			return fmt.Errorf("marshal openai image preupload ref %s: %w", refIDs[i], err)
		}
		pipe.Set(ctx, key, payload, ttl)
	}
	_, err = pipe.Exec(ctx)
	return err
}

func (s *openAIImagePreuploadStore) GetFilesByRefIDs(ctx context.Context, refIDs []string) ([]service.OpenAIImagePreuploadFile, error) {
	if len(refIDs) == 0 {
		return []service.OpenAIImagePreuploadFile{}, nil
	}

	keys := make([]string, 0, len(refIDs))
	for _, refID := range refIDs {
		if refID == "" {
			return nil, errors.New("openai image preupload ref id is required")
		}
		keys = append(keys, openAIImagePreuploadRefKey(refID))
	}

	records, err := s.getRefRecords(ctx, keys, refIDs)
	if err != nil {
		return nil, err
	}

	files := make([]service.OpenAIImagePreuploadFile, 0, len(records))
	for i, record := range records {
		files = append(files, service.OpenAIImagePreuploadFile{
			RefID:          refIDs[i],
			Owner:          record.Owner,
			Account:        record.Account,
			UpstreamFileID: record.UpstreamFileID,
			Metadata:       normalizeOpenAIImagePreuploadMetadata(record.Metadata),
			Status:         record.Status,
			ErrorMessage:   record.ErrorMessage,
			Expires:        record.Expires,
		})
	}
	return files, nil
}

func (s *openAIImagePreuploadStore) getSessionRecord(ctx context.Context, key string, sessionID string) (openAIImagePreuploadSessionRecord, error) {
	raw, err := s.rdb.Get(ctx, key).Result()
	if errors.Is(err, redis.Nil) {
		return openAIImagePreuploadSessionRecord{}, fmt.Errorf("%w: session_id=%s", service.ErrOpenAIImagePreuploadNotFound, sessionID)
	}
	if err != nil {
		return openAIImagePreuploadSessionRecord{}, err
	}

	var record openAIImagePreuploadSessionRecord
	if err := json.Unmarshal([]byte(raw), &record); err != nil {
		return openAIImagePreuploadSessionRecord{}, fmt.Errorf("unmarshal openai image preupload session %s: %w", sessionID, err)
	}
	return record, nil
}

func (s *openAIImagePreuploadStore) getRefRecords(ctx context.Context, keys []string, refIDs []string) ([]openAIImagePreuploadRefRecord, error) {
	if len(keys) == 0 {
		return []openAIImagePreuploadRefRecord{}, nil
	}

	values, err := s.rdb.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, err
	}

	records := make([]openAIImagePreuploadRefRecord, 0, len(values))
	for i, value := range values {
		if value == nil {
			return nil, fmt.Errorf("%w: ref_id=%s", service.ErrOpenAIImagePreuploadNotFound, refIDs[i])
		}

		raw, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("openai image preupload ref %s has unexpected redis value type %T", refIDs[i], value)
		}

		var record openAIImagePreuploadRefRecord
		if err := json.Unmarshal([]byte(raw), &record); err != nil {
			return nil, fmt.Errorf("unmarshal openai image preupload ref %s: %w", refIDs[i], err)
		}
		record.Metadata = normalizeOpenAIImagePreuploadMetadata(record.Metadata)
		records = append(records, record)
	}
	return records, nil
}

func requireOpenAIImagePreuploadTTL(ttl time.Duration) error {
	if ttl <= 0 {
		return errors.New("openai image preupload ttl must be positive")
	}
	return nil
}

func openAIImagePreuploadSessionKey(sessionID string) string {
	return openAIImagePreuploadSessionKeyPrefix + sessionID
}

func openAIImagePreuploadRefKey(refID string) string {
	return openAIImagePreuploadRefKeyPrefix + refID
}

func normalizeOpenAIImagePreuploadMetadata(metadata map[string]any) map[string]any {
	if metadata == nil {
		return map[string]any{}
	}

	out := make(map[string]any, len(metadata))
	for key, value := range metadata {
		if isOpenAIImagePreuploadBinaryMetadataKey(key) {
			continue
		}
		sanitized, ok := sanitizeOpenAIImagePreuploadMetadataValue(value)
		if !ok {
			continue
		}
		out[key] = sanitized
	}
	return out
}

func sanitizeOpenAIImagePreuploadMetadataValue(value any) (any, bool) {
	switch v := value.(type) {
	case []byte:
		return nil, false
	case json.RawMessage:
		return nil, false
	case map[string]any:
		return normalizeOpenAIImagePreuploadMetadata(v), true
	case map[string]string:
		out := make(map[string]any, len(v))
		for key, value := range v {
			if isOpenAIImagePreuploadBinaryMetadataKey(key) {
				continue
			}
			out[key] = value
		}
		return out, true
	case []any:
		out := make([]any, 0, len(v))
		for _, item := range v {
			sanitized, ok := sanitizeOpenAIImagePreuploadMetadataValue(item)
			if ok {
				out = append(out, sanitized)
			}
		}
		return out, true
	default:
		return value, true
	}
}

func isOpenAIImagePreuploadBinaryMetadataKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "image_bytes", "image_base64", "bytes", "base64", "b64", "b64_json":
		return true
	default:
		return false
	}
}

func uploadedRefIDs(uploaded []service.OpenAIImagePreuploadUploadedFile) []string {
	refIDs := make([]string, 0, len(uploaded))
	for _, file := range uploaded {
		refIDs = append(refIDs, file.RefID)
	}
	return refIDs
}
