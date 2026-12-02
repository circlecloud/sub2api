import { describe, expect, it } from 'vitest'
import type { Account } from '@/types'

import {
  accountMatchesGroupFilters,
  accountMatchesListFilters,
  applyAccountUpdateToList,
  mergeRuntimeAccountFields,
  normalizeAccountGroupCsv
} from '../listState'

const baseAccount = (overrides: Partial<Account> = {}): Account => ({
  id: 1,
  name: 'Team OpenAI Account',
  platform: 'openai',
  type: 'oauth',
  proxy_id: null,
  concurrency: 1,
  priority: 1,
  status: 'active',
  error_message: null,
  last_used_at: null,
  expires_at: null,
  auto_pause_on_expired: false,
  created_at: '2026-04-01T00:00:00Z',
  updated_at: '2026-04-01T00:00:00Z',
  schedulable: true,
  rate_limited_at: null,
  rate_limit_reset_at: null,
  overload_until: null,
  temp_unschedulable_until: null,
  temp_unschedulable_reason: null,
  session_window_start: null,
  session_window_end: null,
  session_window_status: null,
  ...overrides
})

describe('admin account list state helpers', () => {
  it('normalizes group CSV values for local group matching', () => {
    expect(normalizeAccountGroupCsv(' 3,1,3 ')).toBe('1,3')
    expect(normalizeAccountGroupCsv(' ungrouped ')).toBe('ungrouped')
    expect(normalizeAccountGroupCsv('')).toBe('')
  })

  it('matches contains group filters when an account has any included group', () => {
    expect(accountMatchesGroupFilters(baseAccount({ group_ids: [1] }), { group: '1,2' })).toBe(true)
    expect(accountMatchesGroupFilters(baseAccount({ group_ids: [2] }), { group: '1,2' })).toBe(true)
    expect(accountMatchesGroupFilters(baseAccount({ group_ids: [1, 2, 3] }), { group: '1,2' })).toBe(true)
    expect(accountMatchesGroupFilters(baseAccount({ group_ids: [3] }), { group: '1,2' })).toBe(false)
  })

  it('matches exact group filters as the same normalized group set', () => {
    expect(accountMatchesGroupFilters(baseAccount({ group_ids: [2, 1] }), {
      group: '1,2',
      group_match: 'exact'
    })).toBe(true)
    expect(accountMatchesGroupFilters(baseAccount({ group_ids: [1] }), {
      group: '1,2',
      group_match: 'exact'
    })).toBe(false)
    expect(accountMatchesGroupFilters(baseAccount({ group_ids: [1, 2, 3] }), {
      group: '1,2',
      group_match: 'exact'
    })).toBe(false)
  })

  it('matches exclude-only group filters by removing accounts with excluded groups', () => {
    expect(accountMatchesGroupFilters(baseAccount({ group_ids: [2] }), { group_exclude: '1' })).toBe(true)
    expect(accountMatchesGroupFilters(baseAccount({ group_ids: [] }), { group_exclude: '1' })).toBe(true)
    expect(accountMatchesGroupFilters(baseAccount({ group_ids: [1] }), { group_exclude: '1' })).toBe(false)
    expect(accountMatchesGroupFilters(baseAccount({ group_ids: [1, 2] }), { group_exclude: '1' })).toBe(false)
  })

  it('matches include plus exclude filters with backend-compatible semantics', () => {
    const filters = { group: '1,2', group_exclude: '2' }

    expect(accountMatchesGroupFilters(baseAccount({ group_ids: [1] }), filters)).toBe(true)
    expect(accountMatchesGroupFilters(baseAccount({ group_ids: [2] }), filters)).toBe(false)
    expect(accountMatchesGroupFilters(baseAccount({ group_ids: [1, 2] }), filters)).toBe(false)
    expect(accountMatchesGroupFilters(baseAccount({ group_ids: [3] }), filters)).toBe(false)
  })

  it('matches ungrouped and ignores exclude/exact fields for that mode', () => {
    const filters = { group: 'ungrouped', group_exclude: '5', group_match: 'exact' }

    expect(accountMatchesGroupFilters(baseAccount({ group_ids: [] }), filters)).toBe(true)
    expect(accountMatchesGroupFilters(baseAccount({ group_ids: [5] }), filters)).toBe(false)
    expect(accountMatchesGroupFilters(baseAccount({ group_ids: [1] }), filters)).toBe(false)
  })

  it('matches group, privacy, search, and active runtime filters', () => {
    const account = baseAccount({
      group_ids: [12],
      extra: { privacy_mode: 'training_set_cf_blocked' }
    })

    expect(accountMatchesListFilters(account, {
      platform: 'openai',
      type: 'oauth',
      status: 'active',
      group: '12',
      privacy_mode: 'training_set_cf_blocked',
      search: 'team openai'
    }, { now: Date.parse('2026-04-30T00:00:00Z') })).toBe(true)
  })

  it('treats active accounts with future rate limits as rate_limited rather than active', () => {
    const account = baseAccount({
      rate_limit_reset_at: '2026-04-30T01:00:00Z'
    })

    const now = Date.parse('2026-04-30T00:00:00Z')
    expect(accountMatchesListFilters(account, { status: 'active' }, { now })).toBe(false)
    expect(accountMatchesListFilters(account, { status: 'rate_limited' }, { now })).toBe(true)
  })

  it('matches id-prefixed searches against account id instead of name text', () => {
    const account = baseAccount({ id: 42, name: 'Plain Account' })

    expect(accountMatchesListFilters(account, { search: ' id:42 ' })).toBe(true)
    expect(accountMatchesListFilters(account, { search: 'id:41' })).toBe(false)
  })

  it('keeps local active status semantics aligned with overload and expired auto-pause filters', () => {
    const now = Date.parse('2026-04-30T00:00:00Z')

    expect(accountMatchesListFilters(baseAccount({
      overload_until: '2026-04-30T01:00:00Z'
    }), { status: 'active' }, { now })).toBe(false)

    expect(accountMatchesListFilters(baseAccount({
      expires_at: Date.parse('2026-04-29T00:00:00Z') / 1000,
      auto_pause_on_expired: true
    }), { status: 'active' }, { now })).toBe(false)

    expect(accountMatchesListFilters(baseAccount({
      expires_at: Date.parse('2026-04-29T00:00:00Z') / 1000,
      auto_pause_on_expired: false
    }), { status: 'active' }, { now })).toBe(true)
  })

  it('uses backend list semantics for runtime-only rate_limited and temp/unschedulable filters', () => {
    const now = Date.parse('2026-04-30T00:00:00Z')

    expect(accountMatchesListFilters(baseAccount({
      status: 'inactive',
      rate_limit_reset_at: '2026-04-30T01:00:00Z'
    }), { status: 'rate_limited' }, { now })).toBe(true)

    expect(accountMatchesListFilters(baseAccount({
      status: 'inactive',
      temp_unschedulable_until: '2026-04-30T01:00:00Z'
    }), { status: 'temp_unschedulable' }, { now })).toBe(false)

    expect(accountMatchesListFilters(baseAccount({
      schedulable: false,
      rate_limit_reset_at: '2026-04-30T01:00:00Z'
    }), { status: 'unschedulable' }, { now })).toBe(false)
  })

  it('applies last-used filters before keeping local patches in the current list', () => {
    const account = baseAccount({ last_used_at: '2026-04-15T12:00:00Z' })

    expect(accountMatchesListFilters(account, {
      last_used_filter: 'range',
      last_used_start_date: '2026-04-01',
      last_used_end_date: '2026-04-30'
    })).toBe(true)

    expect(accountMatchesListFilters(account, {
      last_used_filter: 'unused'
    })).toBe(false)

    expect(accountMatchesListFilters(baseAccount({ last_used_at: null }), {
      last_used_filter: 'unused'
    })).toBe(true)
  })

  it('matches OpenAI plan filters with override, alias, and parent fallback semantics', () => {
    expect(accountMatchesListFilters(baseAccount({
      credentials: { plan_type: ' CHATGPTPRO ', chatgpt_plan_type: 'free' }
    }), { openai_plan_type: 'pro' })).toBe(true)

    expect(accountMatchesListFilters(baseAccount({
      credentials: { plan_type: 'free', chatgpt_plan_type: 'pro' }
    }), { openai_plan_type: 'pro' })).toBe(false)

    expect(accountMatchesListFilters(baseAccount({
      credentials: { plan_type: ' ', chatgpt_plan_type: 'chatgptprolite' }
    }), { openai_plan_type: 'prolite' })).toBe(true)

    expect(accountMatchesListFilters(baseAccount({
      credentials: {},
      parent_plan_type: 'plus'
    }), { openai_plan_type: 'plus' })).toBe(true)

    expect(accountMatchesListFilters(baseAccount({
      credentials: { plan_type: ' SELF_SERVE_BUSINESS_PROLITE ' }
    }), { openai_plan_type: 'self_serve_business_prolite' })).toBe(true)
    expect(accountMatchesListFilters(baseAccount({
      credentials: { plan_type: 'self_serve_business_prolite' }
    }), { openai_plan_type: 'prolite' })).toBe(false)

    expect(accountMatchesListFilters(baseAccount({
      credentials: {},
      parent_plan_type: 'SELF_SERVE_BUSINESS_PRO'
    }), { openai_plan_type: 'self_serve_business_pro' })).toBe(true)
    expect(accountMatchesListFilters(baseAccount({
      credentials: { plan_type: 'self_serve_business_pro' }
    }), { openai_plan_type: 'pro' })).toBe(false)

    expect(accountMatchesListFilters(baseAccount({
      type: 'apikey',
      credentials: { plan_type: 'pro' }
    }), { openai_plan_type: 'pro' })).toBe(false)
  })

  it('matches refresh-token filters with backend-compatible credentials semantics', () => {
    const withRefreshToken = baseAccount({ credentials: { refresh_token: 'rt-123' } })
    const withoutRefreshToken = baseAccount({ credentials: { refresh_token: '' } })
    const missingRefreshToken = baseAccount({ credentials: { access_token: 'at-123' } })

    expect(accountMatchesListFilters(withRefreshToken, { has_refresh_token: 'yes' })).toBe(true)
    expect(accountMatchesListFilters(withoutRefreshToken, { has_refresh_token: 'yes' })).toBe(false)
    expect(accountMatchesListFilters(missingRefreshToken, { has_refresh_token: 'yes' })).toBe(false)

    expect(accountMatchesListFilters(withRefreshToken, { has_refresh_token: 'no' })).toBe(false)
    expect(accountMatchesListFilters(withoutRefreshToken, { has_refresh_token: 'no' })).toBe(true)
    expect(accountMatchesListFilters(missingRefreshToken, { has_refresh_token: 'no' })).toBe(true)
  })

  it('preserves runtime fields when merging an updated account', () => {
    const current = baseAccount({
      current_concurrency: 3,
      current_window_cost: 1.25,
      active_sessions: 2,
      overload_until: '2026-04-30T01:00:00Z',
      expires_at: Date.parse('2026-04-29T00:00:00Z') / 1000,
      auto_pause_on_expired: true
    })
    const updated = baseAccount({
      name: 'Renamed',
      updated_at: '2026-04-02T00:00:00Z',
      current_concurrency: undefined,
      current_window_cost: undefined,
      active_sessions: undefined,
      overload_until: undefined,
      expires_at: undefined,
      auto_pause_on_expired: undefined
    } as Partial<Account>)

    expect(mergeRuntimeAccountFields(current, updated)).toMatchObject({
      name: 'Renamed',
      current_concurrency: 3,
      current_window_cost: 1.25,
      active_sessions: 2,
      overload_until: '2026-04-30T01:00:00Z',
      expires_at: Date.parse('2026-04-29T00:00:00Z') / 1000,
      auto_pause_on_expired: true
    })
  })

  it('preserves proxy pool assignment when update omits it and replaces explicit assignment values', () => {
    const currentAssignment = {
      desired_count: 2,
      assigned_count: 2,
      available_count: 2,
      effective_concurrency: 6,
      status: 'ready' as const,
      proxy_concurrency_slots: []
    }
    const current = baseAccount({ proxy_pool_assignment: currentAssignment })

    expect(mergeRuntimeAccountFields(current, baseAccount({ proxy_pool_assignment: undefined } as Partial<Account>)).proxy_pool_assignment)
      .toEqual(currentAssignment)

    const replacement = { ...currentAssignment, assigned_count: 1, status: 'degraded' as const }
    expect(mergeRuntimeAccountFields(current, baseAccount({ proxy_pool_assignment: replacement })).proxy_pool_assignment)
      .toEqual(replacement)
  })

  it('removes an updated account locally when it no longer matches filters', () => {
    const current = baseAccount({ id: 1, status: 'active' })
    const updated = baseAccount({ id: 1, status: 'inactive' })

    expect(applyAccountUpdateToList([current], updated, { status: 'active' })).toEqual({
      accounts: [],
      removed: true,
      updated: true,
      matched: false
    })
  })

  it('removes an updated account locally when it no longer matches group include/exclude filters', () => {
    const current = baseAccount({ id: 1, group_ids: [1] })
    const updated = baseAccount({ id: 1, group_ids: [1, 2] })

    expect(applyAccountUpdateToList([current], updated, {
      group: '1',
      group_exclude: '2'
    })).toEqual({
      accounts: [],
      removed: true,
      updated: true,
      matched: false
    })
  })

  it('removes an updated account locally when its effective OpenAI plan changes', () => {
    const current = baseAccount({ id: 1, credentials: { plan_type: 'pro' } })
    const updated = baseAccount({ id: 1, credentials: { plan_type: 'free', chatgpt_plan_type: 'pro' } })

    expect(applyAccountUpdateToList([current], updated, {
      openai_plan_type: 'pro'
    })).toEqual({
      accounts: [],
      removed: true,
      updated: true,
      matched: false
    })
  })

  it('removes an updated account locally when it no longer matches last-used filters', () => {
    const current = baseAccount({ id: 1, last_used_at: '2026-04-15T12:00:00Z' })
    const updated = baseAccount({ id: 1, last_used_at: null })

    expect(applyAccountUpdateToList([current], updated, {
      last_used_filter: 'range',
      last_used_start_date: '2026-04-01',
      last_used_end_date: '2026-04-30'
    })).toEqual({
      accounts: [],
      removed: true,
      updated: true,
      matched: false
    })
  })
})
