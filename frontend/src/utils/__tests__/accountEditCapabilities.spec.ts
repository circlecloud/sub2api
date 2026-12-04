import { describe, expect, it } from 'vitest'
import { getAccountEditCapabilities, isAccountIdentityReliable, isExcelAccount } from '../accountEditCapabilities'
const excel = { id: 1, platform: 'openai', type: 'oauth', parent_account_id: 10, upstream_protocol: 'excel', quota_dimension: 'global' }
describe('account edit capabilities', () => {
  it('accepts omitted ordinary parent metadata without fetching credentials', () => {
    const parent = { id: 2, platform: 'openai', type: 'oauth' }
    expect(isAccountIdentityReliable(parent)).toBe(true)
    expect(getAccountEditCapabilities([parent])).toMatchObject({ identity_complete: true, all_excel: false, can_edit_proxy: true, can_edit_long_context: true, min_concurrency: 1 })
  })
  it.each(['global', 'spark', undefined])('allows parent long-context updates with default/%s shadows', quota_dimension => {
    const parent = { id: 10, platform: 'openai', type: 'oauth' }
    const shadow = { ...parent, id: 11, parent_account_id: 10, upstream_protocol: 'default', quota_dimension }
    expect(getAccountEditCapabilities([parent, shadow])).toMatchObject({ can_edit_long_context: true, has_other_shadow: true, can_edit_proxy: false })
    expect(getAccountEditCapabilities([shadow]).can_edit_long_context).toBe(false)
    expect(getAccountEditCapabilities([parent, shadow, excel]).can_edit_long_context).toBe(false)
    expect(getAccountEditCapabilities([parent, { ...shadow, upstream_protocol: 'excel' }]).can_edit_long_context).toBe(false)
    expect(getAccountEditCapabilities([parent, { ...shadow, type: 'apikey' }]).can_edit_long_context).toBe(false)
  })
  it('keeps the proxy editable on a bound SIWC route with independent concurrency', () => {
    const siwc = { ...excel, upstream_protocol: 'siwc' }
    expect(getAccountEditCapabilities([siwc])).toMatchObject({
      identity_complete: true, can_edit_proxy: true, min_concurrency: 1,
      can_edit_compact: false, can_edit_temp_unschedulable: false, can_edit_excel_fast_billing: false
    })
    expect(isAccountIdentityReliable({ ...siwc, parent_account_id: siwc.id })).toBe(false)
  })

  it('recognizes Excel children independently of their parent login method', () => {
    expect(isExcelAccount(excel)).toBe(true)
    expect(isExcelAccount({ ...excel, quota_dimension: undefined })).toBe(true)
    expect(getAccountEditCapabilities([excel])).toMatchObject({ all_excel: true, can_edit_excel_fast_billing: true, can_edit_temp_unschedulable: true, can_edit_compact: false, can_edit_long_context: false, min_concurrency: 0 })
  })
  it.each([{ parent_account_id: 0 }, { parent_account_id: -1 }, { parent_account_id: null }, { parent_account_id: 1.5 }, { platform: 'anthropic' }, { type: 'web' }, { upstream_protocol: 'default' }, { quota_dimension: 'spark' }, { quota_dimension: 'invalid' }])('rejects invalid Excel identity %j', patch => {
    expect(isExcelAccount({ ...excel, ...patch })).toBe(false)
    expect(getAccountEditCapabilities([{ ...excel, ...patch }]).can_edit_excel_fast_billing).toBe(false)
    if (patch.upstream_protocol !== 'default') expect(getAccountEditCapabilities([{ ...excel, ...patch }]).can_edit_compact).toBe(false)
  })
  it.each([undefined, { ...excel, upstream_protocol: undefined }, { ...excel, parent_account_id: undefined }])('handles unreliable identity conservatively', account => {
    expect(isAccountIdentityReliable(account)).toBe(false)
    expect(getAccountEditCapabilities([account])).toMatchObject({ identity_complete: false, can_edit_proxy: false, can_edit_compact: false, can_edit_long_context: false })
  })
  it.each(['oauth', 'web', 'spark'])('intersects Excel and %s capabilities', type => {
    const other = { id: 2, platform: 'openai', type: type === 'spark' ? 'oauth' : type, ...(type === 'spark' ? { parent_account_id: 10, upstream_protocol: 'default', quota_dimension: 'spark' } : {}) }
    expect(getAccountEditCapabilities([excel, other])).toMatchObject({ all_excel: false, has_excel: true, has_other_shadow: type === 'spark', can_edit_proxy: type !== 'spark', can_edit_excel_fast_billing: false, can_edit_temp_unschedulable: type !== 'spark', can_edit_compact: false, can_edit_long_context: false, min_concurrency: 1 })
  })
})
