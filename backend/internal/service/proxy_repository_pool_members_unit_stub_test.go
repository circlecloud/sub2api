//go:build unit

package service

import "context"

func (s *proxyRepoStub) CreateWithPoolMembers(ctx context.Context, proxy *Proxy, members []ProxyPoolMember) error {
	return s.Create(ctx, proxy)
}

func (s *proxyRepoStub) UpdateWithPoolMembers(ctx context.Context, proxy *Proxy, members []ProxyPoolMember) error {
	return s.Update(ctx, proxy)
}

func (s *fakeProxyRepo) CreateWithPoolMembers(ctx context.Context, proxy *Proxy, members []ProxyPoolMember) error {
	return s.Create(ctx, proxy)
}

func (s *fakeProxyRepo) UpdateWithPoolMembers(ctx context.Context, proxy *Proxy, members []ProxyPoolMember) error {
	return s.Update(ctx, proxy)
}

func (s *openAIChatImageProxyRepoStub) CreateWithPoolMembers(ctx context.Context, proxy *Proxy, members []ProxyPoolMember) error {
	return s.Create(ctx, proxy)
}

func (s *openAIChatImageProxyRepoStub) UpdateWithPoolMembers(ctx context.Context, proxy *Proxy, members []ProxyPoolMember) error {
	return s.Update(ctx, proxy)
}

func (s *mockProxyRepoForOAuth) CreateWithPoolMembers(ctx context.Context, proxy *Proxy, members []ProxyPoolMember) error {
	return s.Create(ctx, proxy)
}

func (s *mockProxyRepoForOAuth) UpdateWithPoolMembers(ctx context.Context, proxy *Proxy, members []ProxyPoolMember) error {
	return s.Update(ctx, proxy)
}

func (s *mockGeminiProxyRepo) CreateWithPoolMembers(ctx context.Context, proxy *Proxy, members []ProxyPoolMember) error {
	return s.Create(ctx, proxy)
}

func (s *mockGeminiProxyRepo) UpdateWithPoolMembers(ctx context.Context, proxy *Proxy, members []ProxyPoolMember) error {
	return s.Update(ctx, proxy)
}
