package service

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// fireFlyRequestIdentity separates login identity from anonymous pool lifecycle.
type fireFlyRequestIdentity struct {
	Mode     string
	Token    string
	NonceID  string
	ARP      string
	Executor fireFlyHTTPExecutor
}

type fireFlyHTTPExecutor interface {
	Do(req *http.Request) (*http.Response, error)
	CloseIdleConnections()
}

type fireFlyPlainHTTPExecutor interface {
	DoPlain(req *http.Request, proxyURL string) (*http.Response, error)
}

func fireFlyExecutorCookieJar(executor fireFlyHTTPExecutor) http.CookieJar {
	if executor == nil {
		return nil
	}
	if provider, ok := executor.(interface{ CookieJar() http.CookieJar }); ok {
		return provider.CookieJar()
	}
	if client, ok := executor.(*http.Client); ok {
		return client.Jar
	}
	return nil
}

type fireFlyOutboundRequestValidator interface {
	ValidateRequestHost(req *http.Request) error
}

type fireFlyHTTPExecutorContextKey struct{}

func withFireFlyHTTPExecutor(ctx context.Context, executor fireFlyHTTPExecutor) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if executor == nil {
		return ctx
	}
	return context.WithValue(ctx, fireFlyHTTPExecutorContextKey{}, executor)
}

func fireFlyHTTPExecutorFromContext(ctx context.Context) fireFlyHTTPExecutor {
	if ctx == nil {
		return nil
	}
	executor, _ := ctx.Value(fireFlyHTTPExecutorContextKey{}).(fireFlyHTTPExecutor)
	return executor
}

func withoutFireFlyHTTPExecutor(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, fireFlyHTTPExecutorContextKey{}, nil)
}

type FireFlyErrorCategory string

const (
	FireFlyErrorUnknown                FireFlyErrorCategory = "unknown"
	FireFlyErrorTasteExhausted         FireFlyErrorCategory = "taste_exhausted"
	FireFlyErrorInvalidUsage           FireFlyErrorCategory = "invalid_usage"
	FireFlyErrorUnauthorized           FireFlyErrorCategory = "unauthorized"
	FireFlyErrorQuotaExceeded          FireFlyErrorCategory = "quota_exceeded"
	FireFlyErrorContentPolicyViolation FireFlyErrorCategory = "content_policy_violation"
	FireFlyErrorBadRequest             FireFlyErrorCategory = "bad_request"
	FireFlyErrorRuntime                FireFlyErrorCategory = "runtime_error"
)

type FireFlyToken struct {
	AccessToken  string
	GuestID      string
	ExpiresIn    time.Duration
	ExpiresAt    time.Time
	CookieHeader string
}

type FireFlyTokenResponse struct {
	AccessToken string `json:"access_token,omitempty"`
	GuestID     string `json:"guestId,omitempty"`
	TokenType   string `json:"token_type,omitempty"`
	ExpiresIn   any    `json:"expires_in,omitempty"`
}

type FireFlyUploadImageResponse struct {
	ID        string                    `json:"id,omitempty"`
	BlobID    string                    `json:"blobId,omitempty"`
	Images    []FireFlyUploadImageEntry `json:"images,omitempty"`
	MediaType string                    `json:"mediaType,omitempty"`
	Raw       json.RawMessage           `json:"-"`
}

type FireFlyUploadImageEntry struct {
	ID string `json:"id,omitempty"`
}

type FireFlyGenerateRequest struct {
	N                    int                        `json:"n,omitempty"`
	Seeds                []int64                    `json:"seeds,omitempty"`
	Output               FireFlyGenerateOutput      `json:"output,omitempty"`
	Prompt               string                     `json:"prompt,omitempty"`
	Size                 FireFlyGenerateSize        `json:"size,omitempty"`
	ReferenceBlobs       []FireFlyReferenceBlob     `json:"referenceBlobs,omitempty"`
	ModelSpecificPayload map[string]any             `json:"modelSpecificPayload"`
	ModelID              string                     `json:"modelId,omitempty"`
	ModelVersion         string                     `json:"modelVersion,omitempty"`
	GenerationMetadata   *FireFlyGenerationMetadata `json:"generationMetadata,omitempty"`
	GenerationSettings   *FireFlyGenerationSettings `json:"generationSettings,omitempty"`
}

type FireFlyGenerateSize struct {
	Width  int `json:"width,omitempty"`
	Height int `json:"height,omitempty"`
}

type FireFlyGenerateOutput struct {
	StoreInputs bool `json:"storeInputs"`
}

type FireFlyGenerationMetadata struct {
	Module    string `json:"module,omitempty"`
	Submodule string `json:"submodule,omitempty"`
}

type FireFlyGenerationSettings struct {
	DetailLevel int `json:"detailLevel,omitempty"`
}

type FireFlyReferenceBlob struct {
	ID    string `json:"id,omitempty"`
	Usage string `json:"usage,omitempty"`
}

type FireFlySubmitResponse struct {
	ResultURL string             `json:"resultUrl,omitempty"`
	StatusURL string             `json:"statusUrl,omitempty"`
	Links     FireFlySubmitLinks `json:"links,omitempty"`
	ID        string             `json:"id,omitempty"`
	Raw       json.RawMessage    `json:"-"`
}

type FireFlySubmitLinks struct {
	Result FireFlySubmitLink `json:"result,omitempty"`
	Cancel FireFlySubmitLink `json:"cancel,omitempty"`
}

type FireFlySubmitLink struct {
	Href string `json:"href,omitempty"`
}

type FireFlyPollResponse struct {
	Status    string              `json:"status,omitempty"`
	Progress  *float64            `json:"progress,omitempty"`
	Links     FireFlySubmitLinks  `json:"links,omitempty"`
	Outputs   []FireFlyPollOutput `json:"outputs,omitempty"`
	Result    *FireFlyPollResult  `json:"result,omitempty"`
	ErrorCode string              `json:"error_code,omitempty"`
	Code      string              `json:"code,omitempty"`
	Message   string              `json:"message,omitempty"`
	Error     FireFlyImageError   `json:"error,omitempty"`
}

type FireFlyPollResult struct {
	Outputs []FireFlyPollOutput `json:"outputs,omitempty"`
}

type FireFlyPollOutput struct {
	PresignedURL string              `json:"presignedUrl,omitempty"`
	URL          string              `json:"url,omitempty"`
	Image        FireFlyPollImageRef `json:"image,omitempty"`
}

type FireFlyPollImageRef struct {
	PresignedURL string `json:"presignedUrl,omitempty"`
	URL          string `json:"url,omitempty"`
}

type FireFlyImageErrorResponse struct {
	Error     FireFlyImageError `json:"error,omitempty"`
	ErrorCode string            `json:"error_code,omitempty"`
	Code      string            `json:"code,omitempty"`
	Message   string            `json:"message,omitempty"`
}

type FireFlyImageError struct {
	Message string `json:"message,omitempty"`
	Code    string `json:"code,omitempty"`
	Type    string `json:"type,omitempty"`
}
