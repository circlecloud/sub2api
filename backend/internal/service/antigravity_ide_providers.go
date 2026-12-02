package service

import "github.com/Wei-Shaw/sub2api/internal/config"

func ProvideAntigravityIDEGatewayService(tokens *AntigravityIDETokenProvider, upstream HTTPUpstream, settings *SettingService, resolver *ProxyResolver, channelService *ChannelService) *AntigravityIDEGatewayService {
	gateway := NewAntigravityIDEGatewayService(tokens, upstream, settings, resolver)
	gateway.SetChannelService(channelService)
	return gateway
}
func ProvideAntigravityQuotaFetcher(proxies ProxyRepository, cfg *config.Config, tokens *AntigravityIDETokenProvider, management *AntigravityIDEManagement) *AntigravityQuotaFetcher {
	fetcher := NewAntigravityQuotaFetcher(proxies, cfg)
	fetcher.ideTokens = tokens
	fetcher.ideManagement = management
	return fetcher
}
