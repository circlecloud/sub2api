//go:build unit

package handler

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type handlerSessionCache struct {
	service.SessionLimitCache
	registered, released []string
}

func (s *handlerSessionCache) RegisterSession(ctx context.Context, id int64, key string, max int, idle time.Duration) (bool, error) {
	s.registered = append(s.registered, key)
	return true, nil
}
func (s *handlerSessionCache) RegisterSessionOwned(ctx context.Context, id int64, key string, max int, idle time.Duration) (bool, string, error) {
	allowed, err := s.RegisterSession(ctx, id, key, max, idle)
	return allowed, "new-token", err
}

func (s *handlerSessionCache) ReleaseSessionOwned(ctx context.Context, id int64, key, token string) error {
	return s.UnregisterSession(ctx, id, key)
}

func (s *handlerSessionCache) IsSessionActive(context.Context, int64, string) (bool, error) {
	return false, nil
}

func (s *handlerSessionCache) UnregisterSession(ctx context.Context, id int64, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.released = append(s.released, key)
	return nil
}

// Cancel when Forward writes its failure, after selection has completed.
type cancelOnWriteRecorder struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (r *cancelOnWriteRecorder) WriteHeader(status int) {
	r.cancel()
	r.ResponseRecorder.WriteHeader(status)
}

func TestGatewaySessionRelease_Entrypoints(t *testing.T) {
	for _, endpoint := range []string{"messages", "messages/count_tokens"} {
		for _, canceled := range []bool{false, true} {
			t.Run(endpoint+map[bool]string{false: "/failure", true: "/canceled"}[canceled], func(t *testing.T) {
				group := &service.Group{ID: 2001, Hydrated: true, Platform: service.PlatformAnthropic, Status: service.StatusActive}
				account := &service.Account{ID: 1001, Platform: service.PlatformAnthropic, Type: service.AccountTypeOAuth, Extra: map[string]any{"max_sessions": 1}, Concurrency: 1, Status: service.StatusActive, Schedulable: true, AccountGroups: []service.AccountGroup{{AccountID: 1001, GroupID: 2001}}}
				sessions := &handlerSessionCache{}
				h, cleanup := newTestGatewayHandlerWithSessions(t, group, []*service.Account{account}, sessions)
				defer cleanup()
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest("POST", "/v1/"+endpoint, strings.NewReader(`{"model":"claude-sonnet-4-5","max_tokens":32,"messages":[{"role":"user","content":"hello"}],"metadata":{"user_id":"user_test_account_test_session_12345678-1234-1234-1234-123456789abc"}}`))
				ctx, cancel := context.WithCancel(context.WithValue(c.Request.Context(), ctxkey.Group, group))
				defer cancel()
				c.Request = c.Request.WithContext(ctx)
				if canceled {
					request := c.Request
					c, _ = gin.CreateTestContext(&cancelOnWriteRecorder{ResponseRecorder: rec, cancel: cancel})
					c.Request = request
				}
				key := &service.APIKey{ID: 3001, UserID: 4001, GroupID: &group.ID, Status: service.StatusActive, User: &service.User{ID: 4001, Concurrency: 10, Balance: 100}, Group: group}
				c.Set(string(middleware.ContextKeyAPIKey), key)
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: key.UserID, Concurrency: 10})
				if endpoint == "messages" {
					h.Messages(c)
				} else {
					h.CountTokens(c)
				}
				require.GreaterOrEqual(t, rec.Code, 400, rec.Body.String())
				if endpoint == "messages/count_tokens" {
					require.Empty(t, sessions.registered)
					require.Empty(t, sessions.released, "CountTokens does not own a registration")
				}
				if endpoint == "messages" {
					require.Len(t, sessions.released, 1, rec.Body.String())
					require.NotEmpty(t, sessions.registered, rec.Body.String())
					require.Equal(t, sessions.registered, sessions.released)
				}
				if canceled {
					require.ErrorIs(t, ctx.Err(), context.Canceled)
				}
			})
		}
	}
}
