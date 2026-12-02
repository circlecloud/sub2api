import { afterEach, describe, expect, it } from 'vitest'

import { getPersistedPageSize, setPersistedPageSize } from '@/composables/usePersistedPageSize'

describe('usePersistedPageSize', () => {
  afterEach(() => {
    localStorage.clear()
    delete window.__APP_CONFIG__
  })

  it('uses the persisted localStorage page size when it is valid', () => {
    window.__APP_CONFIG__ = {
      table_default_page_size: 1000,
      table_page_size_options: [20, 50, 1000]
    } as any
    localStorage.setItem('table-page-size', '50')

    expect(getPersistedPageSize()).toBe(50)
  })

  it('keeps the default setter on the global storage key', () => {
    setPersistedPageSize(50)
    expect(localStorage.getItem('table-page-size')).toBe('50')
  })

  it('uses the configured default for a missing scoped value without migrating the global value', () => {
    window.__APP_CONFIG__ = {
      table_default_page_size: 35,
      table_page_size_options: [10, 50, 1000],
    } as any
    localStorage.setItem('table-page-size', '1000')

    expect(getPersistedPageSize(undefined, 'user-usage-page-size')).toBe(50)
    expect(localStorage.getItem('user-usage-page-size')).toBeNull()
    expect(localStorage.getItem('table-page-size')).toBe('1000')
  })

  it('stores and restores page sizes independently for global, user usage, and admin usage scopes', () => {
    window.__APP_CONFIG__ = {
      table_default_page_size: 20,
      table_page_size_options: [20, 50, 100, 1000],
    } as any
    setPersistedPageSize(1000)
    setPersistedPageSize(50, 'user-usage-page-size')
    setPersistedPageSize(100, 'admin-usage-page-size')

    expect(getPersistedPageSize()).toBe(1000)
    expect(getPersistedPageSize(undefined, 'user-usage-page-size')).toBe(50)
    expect(getPersistedPageSize(20, 'admin-usage-page-size', [10, 20, 50, 100])).toBe(100)
    setPersistedPageSize(20)
    expect(getPersistedPageSize(undefined, 'user-usage-page-size')).toBe(50)
    expect(getPersistedPageSize(20, 'admin-usage-page-size', [10, 20, 50, 100])).toBe(100)
  })

  it.each([null, 'invalid', '1000', '-1', '25'])('uses scoped defaults and legal options instead of global settings for stored value %s', (stored) => {
    window.__APP_CONFIG__ = {
      table_default_page_size: 1000,
      table_page_size_options: [1000],
    } as any
    localStorage.setItem('table-page-size', '1000')
    if (stored !== null) localStorage.setItem('admin-usage-page-size', stored)

    expect(getPersistedPageSize(20, 'admin-usage-page-size', [10, 20, 50, 100])).toBe(20)
    expect(getPersistedPageSize()).toBe(1000)
  })

  it('restores a legal scoped size even when global configured options exclude it', () => {
    window.__APP_CONFIG__ = {
      table_default_page_size: 1000,
      table_page_size_options: [1000],
    } as any
    localStorage.setItem('table-page-size', '1000')
    setPersistedPageSize(50, 'admin-usage-page-size')

    expect(getPersistedPageSize(20, 'admin-usage-page-size', [10, 20, 50, 100])).toBe(50)
    expect(localStorage.getItem('table-page-size')).toBe('1000')
  })
})
