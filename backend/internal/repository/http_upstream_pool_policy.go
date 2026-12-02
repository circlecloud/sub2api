package repository

import (
	"context"
	"net/http"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// upstreamPoolPolicySnapshot is captured once by the final request entry point.
type upstreamPoolPolicySnapshot bool

type upstreamPoolPolicyInput struct {
	isolation             string
	proxyKey              string
	poolGroupID           int64
	profile               service.HTTPUpstreamProfile
	protocolMode          string
	responseHeaderTimeout time.Duration
}

type upstreamPoolPolicyResult struct {
	cacheKey string
	poolKey  string
	settings poolSettings
}

func requestPoolGroupIDOverride(req *http.Request) (int64, bool) {
	if req == nil {
		return 0, false
	}
	return service.HTTPUpstreamPoolGroupIDFromContext(req.Context())
}

func (s *httpUpstreamService) requestPoolPolicy(req *http.Request) upstreamPoolPolicySnapshot {
	ctx := context.Background()
	if req != nil {
		ctx = req.Context()
	}
	return s.poolPolicySnapshot(ctx)
}

func (s *httpUpstreamService) poolPolicySnapshot(ctx context.Context) upstreamPoolPolicySnapshot {
	return upstreamPoolPolicySnapshot(s.poolPolicy != nil && s.poolPolicy(ctx))
}

// Internal client helpers also support direct use without a request entry point.
func (s *httpUpstreamService) resolvePoolPolicySnapshot(snapshot []upstreamPoolPolicySnapshot) upstreamPoolPolicySnapshot {
	if len(snapshot) > 0 {
		return snapshot[0]
	}
	return s.poolPolicySnapshot(context.Background())
}

func (s *httpUpstreamService) applyPoolPolicy(snapshot upstreamPoolPolicySnapshot, input upstreamPoolPolicyInput, upstream upstreamPoolPolicyResult) upstreamPoolPolicyResult {
	if !snapshot {
		return upstream
	}
	return s.applyLocalPoolPolicy(input, upstream)
}
