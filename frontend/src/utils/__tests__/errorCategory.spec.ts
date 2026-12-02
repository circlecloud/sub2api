import { describe, expect, it } from 'vitest'
import { mapErrorCategory } from '../errorCategory'

describe('mapErrorCategory', () => {
  it.each([
    ['upstream', 'invalid_response', 'model_router'],
    ['UPSTREAM', 'INVALID_RESPONSE', 'model_router'],
    ['upstream', 'upstream_error', 'upstream'],
    ['upstream', 'api_error', 'upstream'],
    ['upstream', null, 'upstream'],
    ['account_auth', 'invalid_response', 'upstream'],
    ['network', 'invalid_response', 'upstream'],
    ['routing', 'invalid_response', 'service_unavailable'],
    ['request', 'invalid_response', 'other'],
    ['auth', 'authentication_error', 'auth'],
    ['request', 'rate_limit_error', 'rate_limit'],
    ['request', 'billing_error', 'quota'],
    ['request', 'subscription_error', 'quota'],
    ['request', 'invalid_request_error', 'invalid_request'],
    ['request', 'cyber_policy', 'cyber'],
    ['internal', 'api_error', 'internal'],
    [null, null, 'other'],
    [undefined, undefined, 'other']
  ])('maps phase=%s type=%s to %s', (phase, type, expected) => {
    expect(mapErrorCategory(phase, type)).toBe(expected)
  })
})
