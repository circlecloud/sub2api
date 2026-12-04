import { beforeEach, describe, expect, it, vi } from 'vitest'
import { exportData } from '@/api/admin/accounts'

import {
  buildActiveAccountFilters,
  buildAccountListFilters,
  buildAccountSortQuery,
  buildBulkAccountFilters,
  type AccountQuerySource
} from '../query'

const { get } = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock('@/api/client', () => ({ apiClient: { get } }))

const invalidShadowStrings = [' ', '\t\n', ' spark ', 'excel ', ' none', 'all ', 'unknown', 'SPARK']
const invalidShadowValues = [null, 0, 1, false, true, [], ['spark'], {}, { toString: () => 'spark' }]
const shadowSource = (shadow_type: unknown) => ({ shadow_type } as AccountQuerySource)

describe('admin account query helpers', () => {
  describe.each([
    ['shared active filters', buildActiveAccountFilters],
    ['list and export filters', buildAccountListFilters],
    ['bulk filters', buildBulkAccountFilters]
  ] as const)('%s shadow category validation', (_name, buildFilters) => {
    it.each(['', 'none', 'all', 'spark', 'excel', 'siwc'])('preserves the supported category %j', shadow_type => {
      expect(buildFilters({ shadow_type })).toEqual(shadow_type === '' ? {} : { shadow_type })
    })

    it('omits only the absent value or exact empty string', () => {
      expect(buildFilters({})).toEqual({})
      expect(buildFilters({ shadow_type: undefined })).toEqual({})
      expect(buildFilters({ shadow_type: '' })).toEqual({})
    })

    it.each(invalidShadowStrings)('preserves invalid string %j for server rejection', shadow_type => {
      expect(buildFilters({ shadow_type })).toEqual({ shadow_type })
    })

    it.each(invalidShadowValues.map(value => ({ value })))('rejects non-string shadow type $value', ({ value }) => {
      expect(() => buildFilters(shadowSource(value))).toThrow(new TypeError('shadow_type must be a string'))
    })
  })

  describe('export request scope', () => {
    beforeEach(() => { get.mockReset().mockResolvedValue({ data: {} }) })

    it.each(invalidShadowStrings)('sends invalid string %j unchanged to the export endpoint', async shadow_type => {
      await exportData({ filters: buildAccountListFilters({ shadow_type }) })
      expect(get).toHaveBeenCalledWith('/admin/accounts/data', { params: { shadow_type } })
    })

    it.each(invalidShadowValues.map(value => ({ value })))('blocks export before sending non-string $value', ({ value }) => {
      expect(() => exportData({ filters: buildAccountListFilters(shadowSource(value)) }))
        .toThrow(new TypeError('shadow_type must be a string'))
      expect(get).not.toHaveBeenCalled()
    })
  })

  it('trims string filters, removes empty values, and excludes list-only sort fields from bulk filters', () => {
    expect(buildBulkAccountFilters({
      platform: ' openai ',
      type: '   ',
      status: 'active',
      openai_plan_type: ' pro ',
      group: '',
      search: '  team account  ',
      privacy_mode: ' training_set_cf_blocked ',
      has_refresh_token: ' yes ',
      sort_by: 'name',
      sort_order: 'desc',
      lite: '1'
    })).toEqual({
      platform: 'openai',
      status: 'active',
      openai_plan_type: 'pro',
      search: 'team account',
      privacy_mode: 'training_set_cf_blocked',
      has_refresh_token: 'yes'
    })
  })

  it('sends OpenAI plan type for list and bulk filters while omitting blank values', () => {
    expect(buildAccountListFilters({ openai_plan_type: 'prolite' })).toEqual({
      openai_plan_type: 'prolite'
    })
    expect(buildBulkAccountFilters({ openai_plan_type: 'k12' })).toEqual({
      openai_plan_type: 'k12'
    })
    expect(buildAccountListFilters({ openai_plan_type: '   ' })).toEqual({})
    expect(buildBulkAccountFilters({ openai_plan_type: '' })).toEqual({})
  })

  it('does not auto-enable exact group matching for filtered bulk operations', () => {
    expect(buildBulkAccountFilters({
      group: '1,2'
    })).toEqual({
      group: '1,2'
    })
  })

  it('preserves explicitly requested exact group matching', () => {
    expect(buildBulkAccountFilters({
      group: ' 2,1 ',
      group_match: ' exact '
    })).toEqual({
      group: '1,2',
      group_match: 'exact'
    })
  })

  it('preserves normalized group exclude filters', () => {
    expect(buildBulkAccountFilters({
      group: ' 2,1 ',
      group_exclude: ' 5,4 '
    })).toEqual({
      group: '1,2',
      group_exclude: '4,5'
    })
  })

  it('clears exclude and exact filters when filtering ungrouped accounts', () => {
    expect(buildBulkAccountFilters({
      group: 'ungrouped',
      group_exclude: '5',
      group_match: 'exact'
    })).toEqual({
      group: 'ungrouped'
    })
  })

  it('adds timezone for last-used range filters', () => {
    expect(buildBulkAccountFilters({
      last_used_filter: 'range',
      last_used_start_date: '2026-04-01',
      last_used_end_date: '2026-04-30'
    }, { timezone: 'America/New_York' })).toEqual({
      last_used_filter: 'range',
      last_used_start_date: '2026-04-01',
      last_used_end_date: '2026-04-30',
      timezone: 'America/New_York'
    })
  })

  it('does not attach timezone when last-used range is not active', () => {
    expect(buildBulkAccountFilters({
      last_used_filter: 'unused',
      last_used_start_date: '2026-04-01',
      last_used_end_date: '2026-04-30'
    }, { timezone: 'America/New_York' })).toEqual({
      last_used_filter: 'unused'
    })
  })

  it('trims id search values for account list requests', () => {
    expect(buildAccountListFilters({
      search: ' id:42 '
    })).toEqual({
      search: 'id:42'
    })
  })

  it('preserves refresh token filter for bulk operations', () => {
    expect(buildBulkAccountFilters({
      has_refresh_token: ' no '
    })).toEqual({
      has_refresh_token: 'no'
    })
  })

  it('preserves group include/exclude/match plus sort and lite for list requests', () => {
    expect(buildAccountListFilters({
      group: ' 2,1 ',
      group_exclude: ' 5,4 ',
      group_match: 'exact',
      sort_by: 'priority',
      sort_order: 'desc',
      lite: '1'
    })).toEqual({
      group: '1,2',
      group_exclude: '4,5',
      group_match: 'exact',
      sort_by: 'priority',
      sort_order: 'desc',
      lite: '1'
    })
  })

  it('normalizes account sort query fields independently', () => {
    expect(buildAccountSortQuery({
      sort_by: ' priority ',
      sort_order: 'desc'
    })).toEqual({
      sort_by: 'priority',
      sort_order: 'desc'
    })
  })

  it('preserves multi-sort CSV order fields for list requests', () => {
    expect(buildAccountSortQuery({
      sort_by: ' status,id ',
      sort_order: ' asc,desc '
    })).toEqual({
      sort_by: 'status,id',
      sort_order: 'asc,desc'
    })
  })
})
