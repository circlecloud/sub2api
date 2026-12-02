package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/imroc/req/v3"
	"github.com/tidwall/gjson"
)

const (
	// openAIChatGPTConversationInitURL 为 ChatGPT Web 客户端在打开会话页面时主动拉取
	// 的 init 元数据接口，返回 blocked_features / limits_progress 等 free 账号配额信息。
	openAIChatGPTConversationInitURL = "https://chatgpt.com/backend-api/conversation/init"

	chatgptInitFeatureImageGen        = "image_gen"
	chatgptInitFeatureFileUpload      = "file_upload"
	chatgptInitFeatureDeepResearch    = "deep_research"
	chatgptInitFeaturePasteTextToFile = "paste_text_to_file"

	chatgptInitProbeTimeout   = 15 * time.Second
	chatgptInitMaxResponseLen = 128 * 1024

	// chatgptInitProbeMinInterval 控制每个账号拉取 init 的最小间隔（节流）。
	chatgptInitProbeMinInterval = 60 * time.Second
)

// chatgptInitTestOverrideURL 允许测试替换 probe 的实际 URL（非空时生效）。
var chatgptInitTestOverrideURL string

func openAIChatGPTConversationInitRequestURL() string {
	if strings.TrimSpace(chatgptInitTestOverrideURL) != "" {
		return chatgptInitTestOverrideURL
	}
	return openAIChatGPTConversationInitURL
}

// chatgptInitTrackedFeatures 是需要持久化到 account.extra 的特性名称集合。
var chatgptInitTrackedFeatures = []string{
	chatgptInitFeatureImageGen,
	chatgptInitFeatureFileUpload,
	chatgptInitFeatureDeepResearch,
	chatgptInitFeaturePasteTextToFile,
}

// openAIChatGPTInitResponse 是 /backend-api/conversation/init 的精简解析结果。
type openAIChatGPTInitResponse struct {
	BlockedFeatures []openAIChatGPTBlockedFeature
	LimitsProgress  []openAIChatGPTLimitProgress
}

// openAIChatGPTBlockedFeature 表示某一个功能当前处于阻塞（额度耗尽）状态。
type openAIChatGPTBlockedFeature struct {
	Name            string
	Title           string
	Description     string
	ResetsAfterText string
	BlockReason     string
	CallToAction    []string
	ResetsAfter     *time.Time
	Limit           *float64
}

// openAIChatGPTLimitProgress 表示 free 账号各功能剩余额度及重置时间。
type openAIChatGPTLimitProgress struct {
	FeatureName string
	Remaining   *float64
	ResetAfter  *time.Time
}

// probeOpenAIChatGPTInit 向 ChatGPT 后台发起 conversation/init POST 请求，解析返回中的
// blocked_features / limits_progress 信息。非 2xx 返回 error；响应体限制 128KiB。
func probeOpenAIChatGPTInit(ctx context.Context, client *req.Client, headers http.Header) (*openAIChatGPTInitResponse, error) {
	return probeOpenAIChatGPTInitWithOffset(ctx, client, headers, -480)
}

func probeOpenAIChatGPTInitWithOffset(ctx context.Context, client *req.Client, headers http.Header, offsetMinutes int) (*openAIChatGPTInitResponse, error) {
	if client == nil {
		return nil, fmt.Errorf("chatgpt init probe client is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, chatgptInitProbeTimeout)
	defer cancel()

	targetURL := openAIChatGPTConversationInitRequestURL()
	requestBody := map[string]any{
		"requested_default_model": nil,
		"conversation_id":         nil,
		"timezone_offset_min":     offsetMinutes,
	}
	requestBytes, err := json.Marshal(requestBody)
	if err != nil {
		return nil, fmt.Errorf("chatgpt init probe encode body: %w", err)
	}
	targetHeaders := cloneOpenAIBackendAPITargetHeaders(headers, targetURL)
	targetHeaders.Set("Accept", "*/*")
	targetHeaders.Set("Content-Type", "application/json")
	resp, err := client.R().
		SetContext(probeCtx).
		DisableAutoReadResponse().
		SetHeaders(headerToMap(targetHeaders)).
		SetBodyBytes(requestBytes).
		Post(targetURL)
	if err != nil {
		return nil, err
	}
	defer func() {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
	}()
	if resp == nil || resp.Response == nil {
		return nil, fmt.Errorf("chatgpt init probe empty response")
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("chatgpt init probe status=%d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(chatgptInitMaxResponseLen)))
	if err != nil {
		return nil, fmt.Errorf("chatgpt init probe read body: %w", err)
	}
	return parseOpenAIChatGPTInitBody(body)
}

// parseOpenAIChatGPTInitBody 兼容根对象直接含字段与 type=conversation_detail_metadata 包装两种形式。
func parseOpenAIChatGPTInitBody(body []byte) (*openAIChatGPTInitResponse, error) {
	if len(body) == 0 {
		return nil, fmt.Errorf("chatgpt init probe empty body")
	}
	root := gjson.ParseBytes(body)
	blocked := root.Get("blocked_features")
	limits := root.Get("limits_progress")
	if !blocked.Exists() && !limits.Exists() {
		if root.Get("type").String() == "conversation_detail_metadata" {
			blocked = root.Get("blocked_features")
			limits = root.Get("limits_progress")
		}
	}
	out := &openAIChatGPTInitResponse{}
	if blocked.IsArray() {
		blocked.ForEach(func(_, item gjson.Result) bool {
			name := strings.TrimSpace(item.Get("name").String())
			if name == "" {
				return true
			}
			feature := openAIChatGPTBlockedFeature{
				Name:            name,
				Title:           strings.TrimSpace(item.Get("title").String()),
				Description:     strings.TrimSpace(item.Get("description").String()),
				ResetsAfterText: strings.TrimSpace(item.Get("resets_after_text").String()),
				BlockReason:     strings.TrimSpace(item.Get("block_reason").String()),
			}
			if limit := item.Get("limit"); limit.Exists() && limit.Type == gjson.Number {
				v := limit.Float()
				feature.Limit = &v
			}
			if ra := item.Get("resets_after"); ra.Exists() && ra.Type == gjson.String {
				if ts, err := parseChatGPTInitTime(ra.String()); err == nil {
					feature.ResetsAfter = &ts
				}
			}
			if cta := item.Get("call_to_action"); cta.IsArray() {
				cta.ForEach(func(_, v gjson.Result) bool {
					if s := strings.TrimSpace(v.String()); s != "" {
						feature.CallToAction = append(feature.CallToAction, s)
					}
					return true
				})
			}
			out.BlockedFeatures = append(out.BlockedFeatures, feature)
			return true
		})
	}
	if limits.IsArray() {
		limits.ForEach(func(_, item gjson.Result) bool {
			name := strings.TrimSpace(item.Get("feature_name").String())
			if name == "" {
				return true
			}
			progress := openAIChatGPTLimitProgress{FeatureName: name}
			if rem := item.Get("remaining"); rem.Exists() && rem.Type == gjson.Number {
				v := rem.Float()
				progress.Remaining = &v
			}
			if ra := item.Get("reset_after"); ra.Exists() && ra.Type == gjson.String {
				if ts, err := parseChatGPTInitTime(ra.String()); err == nil {
					progress.ResetAfter = &ts
				}
			}
			out.LimitsProgress = append(out.LimitsProgress, progress)
			return true
		})
	}
	return out, nil
}

// parseChatGPTInitTime 优先使用 RFC3339Nano 解析，失败回退到 RFC3339。
func parseChatGPTInitTime(value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, fmt.Errorf("empty time value")
	}
	if ts, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return ts, nil
	}
	return time.Parse(time.RFC3339, value)
}

// buildOpenAIChatGPTInitExtraUpdates 把解析到的 init 信息拉平为 account.extra 更新集合。
// limits_progress 仍按 tracked features 写入/清空；blocked limit 和 inactive reset 保留历史展示值；
// active reset 使用本次 blocked/limits 提供的时间，未提供时显式写入 nil 表示未知；
// blocked active/title/description 等状态字段按本次 blocked_features 刷新，避免旧 blocked 状态长期残留。
func buildOpenAIChatGPTInitExtraUpdates(resp *openAIChatGPTInitResponse, now time.Time) map[string]any {
	updates := make(map[string]any, 1+len(chatgptInitTrackedFeatures)*8)
	updates["chatgpt_init_updated_at"] = now.UTC().Format(time.RFC3339Nano)

	limitsByName := map[string]openAIChatGPTLimitProgress{}
	blockedByName := map[string]openAIChatGPTBlockedFeature{}
	if resp != nil {
		for _, item := range resp.LimitsProgress {
			limitsByName[item.FeatureName] = item
		}
		for _, item := range resp.BlockedFeatures {
			blockedByName[item.Name] = item
		}
	}

	for _, feature := range chatgptInitTrackedFeatures {
		limitKey := "chatgpt_limits_" + feature + "_remaining"
		limitResetKey := "chatgpt_limits_" + feature + "_reset_at"
		if lp, ok := limitsByName[feature]; ok {
			if lp.Remaining != nil {
				updates[limitKey] = *lp.Remaining
			} else {
				updates[limitKey] = nil
			}
			if lp.ResetAfter != nil {
				updates[limitResetKey] = lp.ResetAfter.UTC().Format(time.RFC3339Nano)
			} else {
				updates[limitResetKey] = nil
			}
		} else {
			updates[limitKey] = nil
			updates[limitResetKey] = nil
		}

		blockedResetKey := "chatgpt_blocked_" + feature + "_resets_at"
		blockedLimitKey := "chatgpt_blocked_" + feature + "_limit"
		blockedTitleKey := "chatgpt_blocked_" + feature + "_title"
		blockedDescKey := "chatgpt_blocked_" + feature + "_description"
		blockedTextKey := "chatgpt_blocked_" + feature + "_resets_after_text"
		blockedCTAKey := "chatgpt_blocked_" + feature + "_call_to_action"
		blockedReasonKey := "chatgpt_blocked_" + feature + "_block_reason"
		blockedActiveKey := "chatgpt_blocked_" + feature + "_active"
		if bf, ok := blockedByName[feature]; ok {
			updates[blockedActiveKey] = true
			if bf.ResetsAfter != nil {
				updates[blockedResetKey] = bf.ResetsAfter.UTC().Format(time.RFC3339Nano)
			} else if lp, ok := limitsByName[feature]; ok && lp.ResetAfter != nil {
				updates[blockedResetKey] = lp.ResetAfter.UTC().Format(time.RFC3339Nano)
			} else {
				// Preserve unknown as JSON null so later cache hits cannot borrow
				// a historical blocked or streamed limits deadline for this block.
				updates[blockedResetKey] = nil
			}
			if bf.Limit != nil {
				updates[blockedLimitKey] = *bf.Limit
			}
			if bf.Title != "" {
				updates[blockedTitleKey] = bf.Title
			} else {
				updates[blockedTitleKey] = nil
			}
			if bf.Description != "" {
				updates[blockedDescKey] = bf.Description
			} else {
				updates[blockedDescKey] = nil
			}
			if bf.ResetsAfterText != "" {
				updates[blockedTextKey] = bf.ResetsAfterText
			} else {
				updates[blockedTextKey] = nil
			}
			if len(bf.CallToAction) > 0 {
				updates[blockedCTAKey] = strings.Join(bf.CallToAction, ",")
			} else {
				updates[blockedCTAKey] = nil
			}
			if bf.BlockReason != "" {
				updates[blockedReasonKey] = bf.BlockReason
			} else {
				updates[blockedReasonKey] = nil
			}
		} else {
			updates[blockedActiveKey] = false
			updates[blockedTitleKey] = nil
			updates[blockedDescKey] = nil
			updates[blockedTextKey] = nil
			updates[blockedCTAKey] = nil
			updates[blockedReasonKey] = nil
		}
	}

	return updates
}
