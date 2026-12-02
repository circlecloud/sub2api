package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravityide"
)

// AntigravityIDEManagementClient exposes only the IDE management wire boundary.
type AntigravityIDEManagementClient interface {
	DoManagement(context.Context, string, string, []byte) (json.RawMessage, error)
}

type AntigravityIDEManagement struct {
	newClient func(proxyURL, baseURL string) (AntigravityIDEManagementClient, error)
}

func NewAntigravityIDEManagement() *AntigravityIDEManagement {
	return &AntigravityIDEManagement{newClient: func(proxyURL, baseURL string) (AntigravityIDEManagementClient, error) {
		return antigravityide.NewClient(antigravityide.ClientOptions{ProxyURL: proxyURL, BaseURL: baseURL, Timeout: 30 * time.Second})
	}}
}

func (s *AntigravityIDEManagement) call(ctx context.Context, proxyURL, baseURL, operation, token string, body any, out any) (map[string]any, error) {
	if s == nil || s.newClient == nil {
		return nil, errors.New("IDE management client is not configured")
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	hosts := []string{baseURL}
	if baseURL == "" {
		hosts = []string{antigravityide.BaseURL, antigravityide.ProductionBaseURL}
	}
	var raw json.RawMessage
	for index, host := range hosts {
		client, clientErr := s.newClient(proxyURL, host)
		if clientErr != nil {
			return nil, clientErr
		}
		raw, err = client.DoManagement(ctx, operation, token, payload)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var statusErr *antigravityide.StatusError
		var networkErr net.Error
		fallback := errors.As(err, &networkErr)
		if errors.As(err, &statusErr) {
			if statusErr.StatusCode == 403 {
				return nil, &antigravity.ForbiddenError{Body: string(statusErr.Body)}
			}
			fallback = statusErr.StatusCode == 429 || statusErr.StatusCode == 408 || statusErr.StatusCode == 404 || statusErr.StatusCode >= 500
		}
		if !fallback || index == len(hosts)-1 {
			return nil, err
		}
	}
	if err != nil {
		return nil, err
	}
	if out != nil {
		if err = json.Unmarshal(raw, out); err != nil {
			return nil, err
		}
	}
	var result map[string]any
	if err = json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func (s *AntigravityIDEManagement) LoadCodeAssist(ctx context.Context, token, proxyURL string) (*antigravity.LoadCodeAssistResponse, map[string]any, error) {
	// Match the source Node management identity, not the inference Hub metadata.
	body := map[string]any{"metadata": antigravityide.ClientMetadata{IDEType: "ANTIGRAVITY", IDEVersion: antigravityide.DefaultNodeVersion, IDEName: "antigravity"}}
	var result antigravity.LoadCodeAssistResponse
	raw, err := s.call(ctx, proxyURL, "", "loadCodeAssist", token, body, &result)
	return &result, raw, err
}

func (s *AntigravityIDEManagement) FetchAvailableModels(ctx context.Context, token, project, proxyURL, baseURL string) (*antigravity.FetchAvailableModelsResponse, map[string]any, error) {
	var result antigravity.FetchAvailableModelsResponse
	body := map[string]any{"project": strings.TrimSpace(project)}
	raw, err := s.call(ctx, proxyURL, baseURL, "fetchAvailableModels", token, body, &result)
	return &result, raw, err
}

func (s *AntigravityIDEManagement) RetrieveUserQuotaSummary(ctx context.Context, token, project, proxyURL string) (*antigravity.QuotaSummaryResponse, error) {
	var result antigravity.QuotaSummaryResponse
	_, err := s.call(ctx, proxyURL, "", "retrieveUserQuotaSummary", token, map[string]any{"project": project}, &result)
	return &result, err
}

func (s *AntigravityIDEManagement) ResolveProject(ctx context.Context, token, proxyURL string) (string, string, error) {
	load, raw, err := s.LoadCodeAssist(ctx, token, proxyURL)
	if err != nil {
		return "", "", err
	}
	plan := NormalizeAntigravitySubscription(load).PlanType
	if project := strings.TrimSpace(load.CloudAICompanionProject); project != "" {
		return project, plan, nil
	}
	tier := resolveDefaultTierID(raw)
	if tier == "" {
		return "", plan, errors.New("IDE loadCodeAssist returned no project or default tier")
	}
	for attempt := 0; attempt < 5; attempt++ {
		var onboard map[string]any
		_, err = s.call(ctx, proxyURL, "", "onboardUser", token, map[string]any{"tier_id": tier, "metadata": antigravityide.ClientMetadata{IDEType: "ANTIGRAVITY", IDEVersion: antigravityide.DefaultNodeVersion, IDEName: "antigravity"}}, &onboard)
		if err != nil {
			return "", plan, err
		}
		if done, _ := onboard["done"].(bool); done {
			if project := antigravityIDEProjectFromOperation(onboard); project != "" {
				return project, plan, nil
			}
			return "", plan, fmt.Errorf("IDE onboardUser completed without a project")
		}
		if attempt < 4 {
			select {
			case <-time.After(2 * time.Second):
			case <-ctx.Done():
				return "", plan, ctx.Err()
			}
		}
	}
	return "", plan, fmt.Errorf("IDE onboardUser did not complete")
}

func antigravityIDEProjectFromOperation(raw map[string]any) string {
	for _, key := range []string{"cloudaicompanionProject", "cloudAICompanionProject", "project"} {
		if value, ok := raw[key].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
		if value, ok := raw[key].(map[string]any); ok {
			if id, _ := value["id"].(string); id != "" {
				return id
			}
		}
	}
	for _, key := range []string{"response", "result"} {
		if nested, ok := raw[key].(map[string]any); ok {
			if project := antigravityIDEProjectFromOperation(nested); project != "" {
				return project
			}
		}
	}
	return ""
}

func (s *AntigravityIDEManagement) SetPrivacy(ctx context.Context, token, project, proxyURL string) string {
	if token == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var settings antigravity.SetUserSettingsResponse
	if _, err := s.call(ctx, proxyURL, "", "setUserSettings", token, map[string]any{"user_settings": map[string]any{}}, &settings); err != nil || !settings.IsSuccess() {
		return AntigravityPrivacyFailed
	}
	if strings.TrimSpace(project) == "" {
		return AntigravityPrivacyFailed
	}
	var info antigravity.FetchUserInfoResponse
	if _, err := s.call(ctx, proxyURL, "", "fetchUserInfo", token, map[string]any{"project": project}, &info); err != nil || !info.IsPrivate() {
		return AntigravityPrivacyFailed
	}
	return AntigravityPrivacySet
}

// setAntigravityAccountPrivacy preserves the legacy policy and changes only its wire client.
func setAntigravityAccountPrivacy(ctx context.Context, account *Account, token, project, proxyURL string, managers ...*AntigravityIDEManagement) string {
	if account.UsesAntigravityIDE() {
		var manager *AntigravityIDEManagement
		if len(managers) > 0 {
			manager = managers[0]
		}
		return antigravityIDEManagementOrDefault(manager).SetPrivacy(ctx, token, antigravityIDEConfiguredProjectID(account), proxyURL)
	}
	return setAntigravityPrivacy(ctx, token, project, proxyURL)
}
