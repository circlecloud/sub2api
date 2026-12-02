import { describe, expect, it } from 'vitest'

import { getUsageRequestTypeBadgeParts, resolveUsageImageExecutionKind } from '../usageRequestType'

const t = (key: string) => ({
  'usage.sync': 'Sync',
  'usage.stream': 'Stream',
  'usage.unknown': 'Unknown',
  'usage.imageExecutionPaid': 'Paid',
  'usage.imageExecutionFree': 'Free',
  'usage.imageExecutionApi': 'API',
}[key] ?? key)

describe('resolveUsageImageExecutionKind', () => {
  it('maps images upstream endpoint to api kind', () => {
    expect(resolveUsageImageExecutionKind({ upstream_endpoint: '/v1/images/generations', image_count: 1 })).toBe('api')
  })

  it('maps responses upstream endpoint to paid kind', () => {
    expect(resolveUsageImageExecutionKind({ upstream_endpoint: '/v1/responses', image_count: 1 })).toBe('paid')
  })

  it('maps backend upstream endpoint to free kind', () => {
    expect(resolveUsageImageExecutionKind({ upstream_endpoint: '/backend-api/f/conversation', image_count: 1 })).toBe('free')
  })

  it('returns null for non-image records', () => {
    expect(resolveUsageImageExecutionKind({ upstream_endpoint: '/v1/responses', image_count: 0 })).toBeNull()
  })

  it('returns null for unknown endpoints', () => {
    expect(resolveUsageImageExecutionKind({ upstream_endpoint: '/v1/chat/completions', image_count: 1 })).toBeNull()
  })
})

describe('getUsageRequestTypeBadgeParts', () => {
  it('keeps the real stream request type for paid image rows', () => {
    expect(getUsageRequestTypeBadgeParts({ request_type: 'stream', upstream_endpoint: '/v1/responses', image_count: 1 }, t)).toMatchObject({
      primary: { label: 'Stream' },
      secondary: { label: 'Paid' },
    })
  })

  it('keeps the real sync request type for free backend image rows', () => {
    expect(getUsageRequestTypeBadgeParts({ request_type: 'sync', upstream_endpoint: '/backend-api/f/conversation', image_count: 1 }, t)).toMatchObject({
      primary: { label: 'Sync' },
      secondary: { label: 'Free' },
    })
  })

  it('keeps the real stream request type for images api rows', () => {
    expect(getUsageRequestTypeBadgeParts({ request_type: 'stream', upstream_endpoint: '/v1/images/generations', image_count: 1 }, t)).toMatchObject({
      primary: { label: 'Stream' },
      secondary: { label: 'API' },
    })
  })
})
