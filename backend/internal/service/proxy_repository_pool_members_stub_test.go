package service

import "context"

func (s *fakeOpenAILoginProxyRepo) CreateWithPoolMembers(ctx context.Context, proxy *Proxy, members []ProxyPoolMember) error {
	return s.Create(ctx, proxy)
}

func (s *fakeOpenAILoginProxyRepo) UpdateWithPoolMembers(ctx context.Context, proxy *Proxy, members []ProxyPoolMember) error {
	return s.Update(ctx, proxy)
}

func (s *warmPoolProxyRepoStub) CreateWithPoolMembers(ctx context.Context, proxy *Proxy, members []ProxyPoolMember) error {
	return s.Create(ctx, proxy)
}

func (s *warmPoolProxyRepoStub) UpdateWithPoolMembers(ctx context.Context, proxy *Proxy, members []ProxyPoolMember) error {
	return s.Update(ctx, proxy)
}
