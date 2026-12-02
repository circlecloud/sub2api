import { describe, it, expect, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import OpsErrorLogTable from '../OpsErrorLogTable.vue'
import zhLocale from '@/i18n/locales/zh'
import enLocale from '@/i18n/locales/en'
import type { OpsErrorLog } from '@/api/admin/ops'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => ({
        'admin.ops.errorLog.typeRequest': '请求',
        'admin.ops.errorLog.typeSecurityPolicy': '安全策略',
        'admin.ops.errorLog.requestTypeSync': '同步',
        'admin.ops.errorLog.requestTypeStream': '流式',
        'admin.ops.errorLog.requestTypeWs': 'WebSocket',
        'admin.ops.errorLog.requestTypeCyberBlocked': '安全策略拦截',
      } as Record<string, string>)[key] || key,
    }),
  }
})

const TooltipStub = { template: '<div><slot /></div>' }
const PaginationStub = { template: '<div class="pagination-stub" />' }

function mountTable(row: Partial<OpsErrorLog>) {
  const base = {
    id: 1,
    created_at: '2026-06-05T23:59:50Z',
    phase: 'upstream',
    type: '',
    error_owner: 'provider',
    error_source: 'upstream_http',
    severity: 'error',
    status_code: 529,
    platform: 'anthropic',
    model: 'claude-opus-4-8',
    resolved: false,
    client_request_id: '',
    request_id: 'req-1',
    message: 'boom',
    user_email: '',
    account_name: '',
    group_name: '',
    ...row,
  } as OpsErrorLog

  return mount(OpsErrorLogTable, {
    props: { rows: [base], total: 1, loading: false, page: 1, pageSize: 20 },
    global: { stubs: { 'el-tooltip': TooltipStub, Pagination: PaginationStub } },
  })
}

describe('OpsErrorLogTable type badges', () => {
  it.each(['cyber_policy', 'cyber_policy_session_blocked'])(
    'uses the localized security policy label instead of raw request for %s rows',
    (type) => {
      const wrapper = mountTable({
        phase: 'request',
        error_owner: 'provider',
        type,
      })

      const badge = wrapper.get('[data-testid="error-type-badge"]')
      expect(badge.text()).toBe('安全策略')
      expect(badge.text()).not.toBe('request')
    }
  )

  it('localizes known request phases even when the owner is provider', () => {
    const wrapper = mountTable({
      phase: 'request',
      error_owner: 'provider',
      type: 'provider_error',
    })

    expect(wrapper.get('[data-testid="error-type-badge"]').text()).toBe('请求')
  })

  it.each([
    [1, '同步'],
    [2, '流式'],
    [3, 'WebSocket'],
    [4, '安全策略拦截'],
  ])('renders request_type=%s with its localized label', (requestType, label) => {
    const wrapper = mountTable({ request_type: requestType })
    expect(wrapper.get('[data-testid="request-type-badge"]').text()).toBe(label)
  })

  it('keeps unknown positive request types blank', () => {
    const wrapper = mountTable({ request_type: 99 })
    expect(wrapper.get('[data-testid="request-type-badge"]').text()).toBe('')
  })

  it.each([
    [{ type: 'invalid_response', status_code: 502, severity: 'P1', request_type: 2 }, 'P1', '流式'],
    [{ type: 'invalid_response', status_code: 502, severity: 'error', request_type: null, stream: true }, 'P1', '流式'],
    [{ type: 'invalid_response', status_code: 502, severity: 'error', request_type: null, stream: false }, 'P1', '同步'],
  ])('renders current and historical model-router rows consistently', (row, severity, requestType) => {
    const wrapper = mountTable(row)
    expect(wrapper.text()).toContain(severity)
    expect(wrapper.get('[data-testid="request-type-badge"]').text()).toBe(requestType)
  })

  it.each([
    [{ type: 'provider_error', status_code: 503, severity: 'P1', request_type: 1 }, 'P1', '同步'],
    [{ type: 'provider_error', status_code: 502, severity: 'error', request_type: null, stream: false }, 'error', '同步'],
  ])('preserves ordinary error severity and derives only a missing request type', (row, severity, requestType) => {
    const wrapper = mountTable(row)
    expect(wrapper.text()).toContain(severity)
    expect(wrapper.get('[data-testid="request-type-badge"]').text()).toBe(requestType)
  })
})

describe('OpsErrorLogTable user/api-key/account columns', () => {
  // 回归:上游错误行(phase=upstream, owner=provider)以前在单一「用户」列里只显示账号、
  // 丢失用户;现在用户/API Key/账号各占独立列,三者同时可见。
  it('renders user, api key and account in separate columns for an upstream row', () => {
    const wrapper = mountTable({
      user_id: 2,
      user_email: 'alice@test.com',
      api_key_id: 5,
      api_key_name: 'my-key',
      account_id: 9,
      account_name: 'acct-A',
    })

    const text = wrapper.text()
    expect(text).toContain('alice@test.com') // 用户列(上游行也显示用户)
    expect(text).toContain('my-key') // API Key 列
    expect(text).toContain('acct-A') // 账号列
  })

  it('shows the deleted badge for a soft-deleted api key', () => {
    const wrapper = mountTable({
      api_key_id: 5,
      api_key_name: 'old-key',
      api_key_deleted: true,
    })

    expect(wrapper.text()).toContain('old-key')
    expect(wrapper.text()).toContain('admin.ops.errorLog.keyDeletedBadge')
  })
})

describe('OpsErrorLogTable column order', () => {
  it('puts time and response content first for ops without changing time sorting', async () => {
    const wrapper = mountTable({})
    await wrapper.setProps({ summaryFirst: true })

    const headers = wrapper.findAll('thead th')
    expect(headers.slice(0, 3).map((header) => header.text())).toEqual([
      'admin.ops.errorLog.time',
      'admin.ops.errorLog.message',
      'admin.ops.errorLog.user',
    ])
    expect(wrapper.findAll('tbody td')[1].text()).toBe('boom')

    await headers[0].trigger('click')
    expect(wrapper.emitted('sort')).toEqual([['created_at', 'asc']])
    wrapper.unmount()
  })

  it('preserves the usage column order and visibility by default', async () => {
    const wrapper = mountTable({})
    await wrapper.setProps({ visibleColumnKeys: ['created_at', 'user', 'message'] })

    expect(wrapper.findAll('thead th').map((header) => header.text())).toEqual([
      'admin.ops.errorLog.user',
      'admin.ops.errorLog.message',
      'admin.ops.errorLog.time',
    ])
    wrapper.unmount()
  })
})

// 防回归:组件用 admin.ops.errorLog.* 命名空间。若 i18n 键写错命名空间(如误放到
// errorDetail),真实 vue-i18n 会回退返回 key 本身 → 界面显示原始路径字符串。
// 这里用真实 locale 校验键确实可解析(返回译文而非 key)。
// 防回归:组件用 admin.ops.errorLog.* 命名空间。若键写错命名空间(如误放到
// errorDetail),界面会显示原始路径字符串而非译文。vitest 的 vue-i18n 为 runtime-only
// (无消息编译器,t() 对任何键都回退返回 key),故直接校验 locale 对象的命名空间含这些键。
describe('OpsErrorLogTable i18n keys exist in the errorLog namespace', () => {
  const locales: Record<string, any> = { zh: zhLocale, en: enLocale }
  for (const [name, msgs] of Object.entries(locales)) {
    it(`has error log and detail security-policy labels for ${name}`, () => {
      const errorLog = msgs?.admin?.ops?.errorLog
      const errorDetail = msgs?.admin?.ops?.errorDetail
      expect(errorLog?.apiKey).toBeTruthy()
      expect(errorLog?.keyDeletedBadge).toBeTruthy()
      expect(errorLog?.typeSecurityPolicy).toBe(name === 'zh' ? '安全策略' : 'Security Policy')
      expect(errorLog?.requestTypeCyberBlocked).toBe(name === 'zh' ? '安全策略拦截' : 'Security Policy Blocked')
      expect(errorDetail?.requestTypeCyberBlocked).toBe(name === 'zh' ? '安全策略拦截' : 'Security Policy Blocked')
    })
  }
})
