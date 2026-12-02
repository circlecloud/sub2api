// Trace identity allocation is adapted from narrafork-unified-gateway
// internal/antigravity/request_session.go at 73149a380d95143181cb466bd6114fe8fd919105.
package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravityide"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
)

const (
	antigravityIDESessionTTL = 24 * time.Hour
	antigravityIDESessionMax = 4096
)

type antigravityIDESession struct {
	conversation  string
	trajectory    string
	requests      uint64
	lastExecution string
	touched       time.Time
}

// Store only bounded trace metadata: prompts and tool results never enter this
// cache. Retries reuse the prepared plan rather than advancing the trajectory.
type antigravityIDESessions struct {
	mu      sync.Mutex
	entries map[[32]byte]antigravityIDESession
}

func (s *antigravityIDESessions) prepare(c *gin.Context, account *Account, call antigravityIDECall, plan antigravityide.V1InternalPlan, now time.Time) antigravityide.V1InternalPlan {
	if plan.Intent == antigravityide.IntentWebSearch {
		return plan
	}
	conversation := call.conversation
	if conversation == "" {
		conversation = antigravityIDEConversation(c, call.originalBody)
	}
	user := strconv.FormatInt(getAPIKeyIDFromContext(c), 10)
	credential := strconv.FormatInt(account.ID, 10)
	key := sha256.Sum256([]byte(credential + "\x00" + user + "\x00" + conversation))
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries == nil {
		s.entries = make(map[[32]byte]antigravityIDESession)
	}
	for k, v := range s.entries {
		if now.Sub(v.touched) >= antigravityIDESessionTTL {
			delete(s.entries, k)
		}
	}
	entry, found := s.entries[key]
	if !found {
		if len(s.entries) >= antigravityIDESessionMax {
			var oldest [32]byte
			var oldestTime time.Time
			for k, v := range s.entries {
				if oldestTime.IsZero() || v.touched.Before(oldestTime) {
					oldest, oldestTime = k, v.touched
				}
			}
			delete(s.entries, oldest)
		}
		entry = antigravityIDESession{conversation: uuid.NewString(), trajectory: uuid.NewString()}
	}
	index, lastExecution := entry.requests, entry.lastExecution
	isImage := plan.Intent == antigravityide.IntentImageGen || antigravityide.IsImageModel(plan.Model)
	isCheckpoint := plan.Intent == antigravityide.IntentCheckpoint
	if !isImage && !isCheckpoint {
		entry.requests++
		entry.lastExecution = uuid.NewString()
	}
	entry.touched = now
	s.entries[key] = entry
	mac := hmac.New(sha256.New, []byte("sub2api/antigravity-ide/session-id/v1"))
	_, _ = mac.Write([]byte("credential\x00" + credential))
	sum := mac.Sum(nil)
	plan.SessionID = strconv.FormatInt(int64(binary.BigEndian.Uint64(sum[:8])), 10)
	plan.TrajectoryID = entry.trajectory
	plan.ConversationID = entry.conversation
	if isCheckpoint {
		plan.RequestID = "checkpoint/" + uuid.NewString()
		plan.Labels = nil
	} else if isImage {
		plan.RequestID = fmt.Sprintf("image_gen/%d/%s/%d", now.UnixMilli(), entry.trajectory, 2*index+1)
		plan.SessionID = ""
		plan.Labels = nil
	} else {
		plan.RequestID = fmt.Sprintf("agent/%s/%d/%s/%d", entry.conversation, now.UnixMilli(), entry.trajectory, 2*index+1)
		plan.Labels = antigravityide.LabelsForTrajectory(plan.Model, antigravityide.TrajectoryLabels{
			Cascade: entry.conversation, Trajectory: entry.trajectory, RequestIndex: index,
			LastStep: 2 * index, LastExecution: lastExecution,
		})
	}
	return plan
}

func antigravityIDEConversation(c *gin.Context, body []byte) string {
	if c != nil && c.Request != nil {
		for _, key := range []string{"X-Session-Id", "Session-Id", "X-Conversation-Id"} {
			if value := strings.TrimSpace(c.GetHeader(key)); value != "" {
				return value
			}
		}
	}
	for _, key := range []string{"metadata.user_id", "conversation_id", "session_id", "prompt_cache_key"} {
		if value := strings.TrimSpace(gjson.GetBytes(body, key).String()); value != "" {
			return value
		}
	}
	// Clients lacking an explicit ID retain the source's opening-turn affinity;
	// only its digest survives this function and the authenticated user scopes it.
	h := sha256.New()
	for _, key := range []string{"system", "instructions", "systemInstruction", "system_instruction", "tools"} {
		_, _ = h.Write([]byte(gjson.GetBytes(body, key).Raw))
		_, _ = h.Write([]byte{0})
	}
	for _, path := range []string{"messages", "contents", "input"} {
		value := gjson.GetBytes(body, path)
		if value.IsArray() {
			for _, item := range value.Array() {
				role := item.Get("role").String()
				if role == "system" || role == "developer" {
					_, _ = h.Write([]byte(item.Raw))
					continue
				}
				if role == "user" || role == "" {
					_, _ = h.Write([]byte(item.Raw))
					return fmt.Sprintf("derived:%x", h.Sum(nil))
				}
			}
		} else if value.Type == gjson.String {
			_, _ = h.Write([]byte(value.Str))
			return fmt.Sprintf("derived:%x", h.Sum(nil))
		}
	}
	return uuid.NewString()
}
