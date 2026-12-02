package service

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravityide"
)

const antigravityIDEModelCacheTTL = 5 * time.Minute

type antigravityIDEModelCacheEntry struct {
	identity  string
	expiresAt time.Time
	models    map[string]antigravityide.ModelDescriptor
}

// GetModelDescriptor is optional inference metadata. A cache miss is safe to
// reload; entries are isolated by account, credentials, project and proxy.
func (p *AntigravityIDETokenProvider) GetModelDescriptor(ctx context.Context, account *Account, physicalModel string) (*antigravityide.ModelDescriptor, error) {
	if !account.UsesAntigravityIDE() {
		return nil, errors.New("account does not use IDE request mode")
	}
	if p.oauth == nil || p.oauth.management == nil {
		return nil, nil
	}
	token, err := p.GetAccessToken(ctx, account)
	if err != nil {
		return nil, err
	}
	proxyURL, err := ResolveAccountProxyURL(ctx, p.oauth.proxyResolver, account, antigravityide.BaseURL)
	if err != nil {
		return nil, err
	}
	identity := token + "\x00" + antigravityIDEConfiguredProjectID(account) + "\x00" + proxyURL
	now := time.Now()
	p.modelsMu.Lock()
	entry, ok := p.models[account.ID]
	if ok && entry.identity == identity && now.Before(entry.expiresAt) {
		descriptor, found := entry.models[antigravityide.NormalizeModelID(physicalModel)]
		p.modelsMu.Unlock()
		if !found {
			return nil, nil
		}
		return &descriptor, nil
	}
	p.modelsMu.Unlock()
	_, raw, err := p.oauth.management.FetchAvailableModels(ctx, token, antigravityIDEConfiguredProjectID(account), proxyURL, "")
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(raw["models"])
	if err != nil {
		return nil, err
	}
	var available map[string]json.RawMessage
	if err := json.Unmarshal(payload, &available); err != nil {
		return nil, err
	}
	descriptors := make(map[string]antigravityide.ModelDescriptor, len(available))
	for id, info := range available {
		if descriptor, ok := antigravityide.ModelDescriptorFromAvailableModel(id, info); ok {
			descriptors[antigravityide.NormalizeModelID(id)] = descriptor
		}
	}
	p.modelsMu.Lock()
	if p.models == nil {
		p.models = make(map[int64]antigravityIDEModelCacheEntry)
	}
	for id, cached := range p.models {
		if !now.Before(cached.expiresAt) {
			delete(p.models, id)
		}
	}
	p.models[account.ID] = antigravityIDEModelCacheEntry{identity: identity, expiresAt: now.Add(antigravityIDEModelCacheTTL), models: descriptors}
	p.modelsMu.Unlock()
	descriptor, found := descriptors[antigravityide.NormalizeModelID(physicalModel)]
	if !found {
		return nil, nil
	}
	return &descriptor, nil
}
