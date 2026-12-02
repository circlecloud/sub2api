import { beforeEach, describe, expect, it, vi } from 'vitest'

const { post } = vi.hoisted(() => ({ post: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: { post } }))

import { exchangeCode, generateAuthUrl, refreshAntigravityToken } from '@/api/admin/antigravity'

describe('admin Antigravity OAuth request mode', () => {
  beforeEach(() => {
    post.mockReset().mockResolvedValue({ data: { access_token: 'access' } })
  })

  it.each(['default', 'ide'] as const)('sends %s refresh-token requests', async mode => {
    await refreshAntigravityToken('refresh', 7, mode)
    expect(post).toHaveBeenCalledWith('/admin/antigravity/oauth/refresh-token', {
      refresh_token: 'refresh', proxy_id: 7,
      ...(mode === 'ide' ? { request_mode: 'ide' } : {})
    })
  })

  it('keeps the existing refresh-token request when mode is omitted', async () => {
    await refreshAntigravityToken('refresh')
    expect(post).toHaveBeenCalledWith('/admin/antigravity/oauth/refresh-token', { refresh_token: 'refresh' })
  })

  it('passes IDE mode through authorization and exchange endpoints', async () => {
    await generateAuthUrl({ proxy_id: 7, request_mode: 'ide' })
    expect(post).toHaveBeenLastCalledWith('/admin/antigravity/oauth/auth-url', { proxy_id: 7, request_mode: 'ide' })
    const payload = { session_id: 'session', state: 'state', code: 'code', request_mode: 'ide' as const }
    await exchangeCode(payload)
    expect(post).toHaveBeenLastCalledWith('/admin/antigravity/oauth/exchange-code', payload)
  })
})
