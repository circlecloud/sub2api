package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestChatGPTLimitsProgressPartialAndOrdering(t *testing.T) {
	now := time.Date(2026, 10, 15, 9, 0, 0, 0, time.UTC)
	data := []byte(`{"type":"conversation_detail_metadata","limits_progress":[{"feature_name":"image_gen","remaining":0,"reset_after":"2026-10-16T09:36:30.574846+00:00"},{"feature_name":"reason","remaining":159},{"feature_name":"file_upload","remaining":"bad","reset_after":"bad"}]}`)
	updates := chatGPTLimitsProgressUpdates(data, now)
	require.Equal(t, float64(0), updates["chatgpt_limits_image_gen_remaining"])
	require.Equal(t, "2026-10-16T09:36:30.574846Z", updates["chatgpt_limits_image_gen_reset_at"])
	require.NotContains(t, updates, "chatgpt_limits_reason_remaining")
	require.NotContains(t, updates, "chatgpt_limits_file_upload_remaining")
	account := &Account{Extra: map[string]any{"chatgpt_limits_file_upload_remaining": 7.0, "credits": 42.0, "codex_usage_updated_at": "unchanged"}}
	mergeAccountExtra(account, updates)
	require.Empty(t, preserveChatGPTLimitsProgress(account.Extra, chatGPTLimitsProgressUpdates(data, now.Add(time.Second))))
	require.Equal(t, 7.0, account.Extra["chatgpt_limits_file_upload_remaining"])
	require.Equal(t, 42.0, account.Extra["credits"])
	require.Equal(t, "unchanged", account.Extra["codex_usage_updated_at"])
	for _, body := range []string{
		`{"type":"conversation_detail_metadata"}`,
		`{"type":"conversation_detail_metadata","limits_progress":[{"feature_name":"image_gen","remaining":-1}]}`,
		`{"type":"conversation_detail_metadata","limits_progress":[{"feature_name":"image_gen","remaining":null}]}`,
		`{"type":"conversation_detail_metadata","limits_progress":[{"feature_name":"image_gen","remaining":0}]`,
	} {
		require.Empty(t, chatGPTLimitsProgressUpdates([]byte(body), now))
	}
	for _, reset := range []string{"2026-10-15T09:36:30Z", "2026-10-16T09:36:30.574846Z"} {
		incoming := chatGPTLimitsProgressUpdates([]byte(`{"type":"conversation_detail_metadata","limits_progress":[{"feature_name":"image_gen","remaining":100,"reset_after":"`+reset+`"}]}`), now.Add(time.Second))
		require.Empty(t, preserveChatGPTLimitsProgress(account.Extra, incoming))
	}
	newPeriod := chatGPTLimitsProgressUpdates([]byte(`{"type":"conversation_detail_metadata","limits_progress":[{"feature_name":"image_gen","remaining":100,"reset_after":"2026-10-17T09:36:30.574846Z"}]}`), now.Add(time.Second))
	require.Equal(t, 100.0, preserveChatGPTLimitsProgress(account.Extra, newPeriod)["chatgpt_limits_image_gen_remaining"])
	// Init and cached init overlays cannot clear a streamed partial snapshot.
	initUpdates := buildOpenAIChatGPTInitExtraUpdates(nil, now.Add(time.Second))
	protected := preserveChatGPTLimitsProgress(account.Extra, initUpdates)
	require.NotContains(t, protected, "chatgpt_limits_image_gen_remaining")
	require.NotContains(t, protected, "chatgpt_limits_image_gen_reset_at")
	require.Equal(t, 0.0, accountWithExtraUpdates(account, initUpdates).Extra["chatgpt_limits_image_gen_remaining"])
	older := chatGPTLimitsProgressUpdates([]byte(`{"type":"conversation_detail_metadata","limits_progress":[{"feature_name":"image_gen","remaining":100,"reset_after":"2026-10-18T09:36:30Z"}]}`), now.Add(-time.Second))
	require.Empty(t, preserveChatGPTLimitsProgress(account.Extra, older))
	resetOnly := chatGPTLimitsProgressUpdates([]byte(`{"type":"conversation_detail_metadata","limits_progress":[{"feature_name":"image_gen","reset_after":"2026-10-17T09:36:30Z"}]}`), now.Add(time.Second))
	mergeAccountExtra(account, preserveChatGPTLimitsProgress(account.Extra, resetOnly))
	remainingOnly := chatGPTLimitsProgressUpdates([]byte(`{"type":"conversation_detail_metadata","limits_progress":[{"feature_name":"image_gen","remaining":10}]}`), now.Add(2*time.Second))
	mergeAccountExtra(account, preserveChatGPTLimitsProgress(account.Extra, remainingOnly))
	require.Equal(t, 10.0, account.Extra["chatgpt_limits_image_gen_remaining"])
}

func TestChatGPTLimitsProgressEqualRemainingTracksNewPeriod(t *testing.T) {
	now := time.Date(2026, 10, 15, 9, 0, 0, 0, time.UTC)
	const prefix = "chatgpt_limits_image_gen"
	const oldReset = "2026-10-16T09:36:30Z"
	const newReset = "2026-10-17T09:36:30Z"
	for _, explicitRemainingReset := range []bool{false, true} {
		for _, split := range []bool{false, true} {
			name := map[bool]string{false: "legacy", true: "tracked"}[explicitRemainingReset] + "/" + map[bool]string{false: "combined", true: "split"}[split]
			t.Run(name, func(t *testing.T) {
				account := &Account{Extra: map[string]any{
					prefix + "_remaining":   0.0,
					prefix + "_reset_at":    oldReset,
					prefix + "_observed_at": now.Format(time.RFC3339Nano),
				}}
				if explicitRemainingReset {
					account.Extra[prefix+"_remaining_reset_at"] = oldReset
				}
				remaining := `{"feature_name":"image_gen","remaining":0,"reset_after":"` + newReset + `"}`
				if split {
					resetOnly := chatGPTLimitsProgressUpdates([]byte(`{"type":"conversation_detail_metadata","limits_progress":[{"feature_name":"image_gen","reset_after":"`+newReset+`"}]}`), now.Add(time.Second))
					mergeAccountExtra(account, preserveChatGPTLimitsProgress(account.Extra, resetOnly))
					require.Equal(t, oldReset, account.Extra[prefix+"_remaining_reset_at"])
					remaining = `{"feature_name":"image_gen","remaining":0}`
				}
				incoming := chatGPTLimitsProgressUpdates([]byte(`{"type":"conversation_detail_metadata","limits_progress":[`+remaining+`]}`), now.Add(2*time.Second))
				// An older observation must not advance the remaining value's period.
				stale := cloneAnyMap(incoming)
				stale[prefix+"_observed_at"] = now.Add(-time.Second).Format(time.RFC3339Nano)
				require.Empty(t, preserveChatGPTLimitsProgress(account.Extra, stale))
				updates := preserveChatGPTLimitsProgress(account.Extra, incoming)
				require.Equal(t, newReset, updates[prefix+"_remaining_reset_at"])
				mergeAccountExtra(account, updates)
				require.Equal(t, 0.0, account.Extra[prefix+"_remaining"])
				require.Equal(t, newReset, account.Extra[prefix+"_reset_at"])
				require.Empty(t, preserveChatGPTLimitsProgress(account.Extra, incoming))
				for _, reset := range []string{"", `,"reset_after":"` + newReset + `"`} {
					increase := chatGPTLimitsProgressUpdates([]byte(`{"type":"conversation_detail_metadata","limits_progress":[{"feature_name":"image_gen","remaining":100`+reset+`}]}`), now.Add(3*time.Second))
					require.Empty(t, preserveChatGPTLimitsProgress(account.Extra, increase))
				}
			})
		}
	}
}

type chatGPTStreamQuotaRepo struct {
	AccountRepository
	mu       sync.Mutex
	account  *Account
	writes   chan map[string]any
	gate     chan struct{}
	writeErr error
	calls    int
	reads    int
}

func (r *chatGPTStreamQuotaRepo) GetByID(context.Context, int64) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reads++
	result := *r.account
	result.Extra = cloneAnyMap(r.account.Extra)
	return &result, nil
}

func (r *chatGPTStreamQuotaRepo) UpdateExtra(ctx context.Context, id int64, updates map[string]any) error {
	if r.writes != nil {
		r.writes <- cloneAnyMap(updates)
	}
	if r.gate != nil {
		select {
		case <-r.gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.writeErr == nil && r.account.ID == id {
		mergeAccountExtra(r.account, updates)
	}
	return r.writeErr
}
