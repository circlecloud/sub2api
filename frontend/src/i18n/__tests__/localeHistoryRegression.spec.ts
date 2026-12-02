import { describe, expect, it } from 'vitest'

import en from '../locales/en'
import zh from '../locales/zh'

function getMessage(messages: Record<string, unknown>, path: string): unknown {
  return path.split('.').reduce<unknown>((value, key) => {
    if (!value || typeof value !== 'object') return undefined
    return (value as Record<string, unknown>)[key]
  }, messages)
}

const restoredZhUserMessages = {
  searchGroups: '搜索分组...',
  fuzzySearch: '模糊搜索',
  apiKeyGroupFilter: 'API Key 分组',
  apiKeyGroupExclusive: '专用分组',
  apiKeyGroupPublic: '公开分组',
  apiKeyGroupSubscription: '订阅分组',
  apiKeyGroupDisabled: '已禁用分组',
  authorizedGroupFilter: '授权分组',
  allAuthorizedGroups: '全部授权分组',
  searchAuthorizedGroups: '搜索授权分组...',
  allApiKeyGroups: '全部 API Key 分组',
  searchApiKeyGroups: '搜索 API Key 分组...',
  statusFilter: '状态筛选',
  allStatuses: '全部状态',
  admin: '管理员',
  user: '用户',
  disabled: '禁用',
  email: '邮箱',
  password: '密码',
  username: '用户名',
  notes: '备注',
  enterEmail: '请输入邮箱',
  enterPassword: '请输入密码',
  enterUsername: '请输入用户名（选填）',
  enterNotes: '请输入备注（仅管理员可见）',
  notesHint: '此备注仅对管理员可见',
  enterNewPassword: '请输入新密码（选填）',
  leaveEmptyToKeep: '留空则保持原密码不变',
  generatePassword: '生成随机密码',
  copyPassword: '复制密码',
  creating: '创建中...',
  updating: '更新中...'
} as const

const zhVirtualGroupMessages = {
  title: '虚拟分组',
  descriptionText: '把多个真实分组组合成一个快捷入口；业务接口仍只提交真实分组。',
  manage: '虚拟分组',
  create: '新增虚拟分组',
  edit: '编辑虚拟分组',
  delete: '删除虚拟分组',
  empty: '暂无虚拟分组，手机端可直接点击上方按钮创建。',
  name: '虚拟分组名称',
  namePlaceholder: '例如：生产 OpenAI 组合',
  description: '说明',
  descriptionPlaceholder: '可选说明',
  sortOrderLabel: '排序值',
  sortOrder: '排序 {order}',
  memberGroups: '所属真实分组',
  memberCount: '{count} 个真实分组',
  shortLabel: '虚拟',
  noRealGroups: '暂无可选真实分组',
  deleteConfirm: '确定删除虚拟分组「{name}」吗？真实分组不会被删除。',
  nameRequired: '请输入虚拟分组名称',
  created: '虚拟分组创建成功',
  updated: '虚拟分组更新成功',
  deleted: '虚拟分组删除成功',
  failedToLoad: '加载虚拟分组失败',
  failedToSave: '保存虚拟分组失败',
  failedToDelete: '删除虚拟分组失败',
  allFilter: '全部虚拟分组',
  filterPlaceholder: '按虚拟分组筛选',
  filterActiveHint: '当前仅显示虚拟分组「{name}」包含的真实分组，可勾选后使用批量修改。'
} as const

describe('locale history regression contract', () => {
  it('restores all 32 pre-split zh admin user messages without replacing valid user semantics', () => {
    expect(Object.keys(restoredZhUserMessages)).toHaveLength(32)

    for (const [key, message] of Object.entries(restoredZhUserMessages)) {
      expect(getMessage(zh, `admin.users.${key}`), key).toBe(message)
    }

    expect(getMessage(zh, 'admin.users.exclusive')).toBe('独占')
    expect(getMessage(zh, 'admin.users.nonExclusive')).toBe('非独占')
    expect(getMessage(zh, 'admin.users.public')).toBe('公开')
  })

  it('places virtual and real group messages only under the groups namespace', () => {
    expect(getMessage(zh, 'admin.groups.virtual')).toEqual(zhVirtualGroupMessages)
    expect(getMessage(zh, 'admin.groups.real.title')).toBe('真实分组')
    expect(getMessage(zh, 'admin.users.virtual')).toBeUndefined()
    expect(getMessage(zh, 'admin.users.real')).toBeUndefined()
  })

  it('contains the zh OpenAI mailbox empty-state message', () => {
    expect(getMessage(zh, 'admin.accounts.openaiLogin.mailboxNoMatches')).toBe(
      '未找到匹配的邮箱，您可以继续手动输入。'
    )
  })

  it('restores the historical zh MiaoPay copy exactly', () => {
    // Evidence: backup/miaopay-guidance-snapshot-20260426-011919/.../zh.ts and
    // historical commits 182e540eb5, f5621bda9, and 7bbb8a9cc5.
    expect(getMessage(zh, 'admin.settings.payment.providerMiaopay')).toBe('MiaoPay')
    expect(getMessage(zh, 'admin.settings.payment.field_appId')).toBe('App ID')
    expect(getMessage(zh, 'payment.methods.miaopay')).toBe('MiaoPay')
    expect(getMessage(zh, 'payment.qr.scanMiaopayHint')).toBe(
      '请使用手机打开微信或支付宝，扫描二维码完成支付'
    )
    expect(getMessage(zh, 'payment.admin.refundCode')).toBe('退款验证码')
    expect(getMessage(zh, 'payment.admin.refundCodePlaceholder')).toBe(
      '请输入 MiaoPay 退款验证码'
    )
    expect(getMessage(zh, 'payment.admin.refundCodeHint')).toBe(
      '先发送验证码，再填写收到的验证码完成退款。'
    )
    expect(getMessage(zh, 'payment.admin.sendRefundCode')).toBe('发送验证码')
    expect(getMessage(zh, 'payment.admin.sendRefundCodeCooldown')).toBe(
      '重新发送 ({seconds}s)'
    )
    expect(getMessage(zh, 'payment.admin.refundCodeSent')).toBe('退款验证码已发送')
    expect(getMessage(zh, 'payment.admin.refundCodeSendLimitReached')).toBe(
      '本次退款会话的验证码发送次数已达上限'
    )
    expect(getMessage(zh, 'payment.admin.productName')).toBe('订单名称')
    expect(getMessage(zh, 'payment.admin.productNameHint')).toBe(
      '留空则使用系统默认订单名称（包含套餐名称）'
    )
  })

  it('restores the historical en MiaoPay copy exactly', () => {
    // Evidence: historical commits 182e540eb5, f5621bda9, and 7bbb8a9cc5.
    expect(getMessage(en, 'admin.settings.payment.providerMiaopay')).toBe('MiaoPay')
    expect(getMessage(en, 'payment.methods.miaopay')).toBe('MiaoPay')
    expect(getMessage(en, 'payment.qr.scanMiaopayHint')).toBe(
      'Open WeChat or Alipay on your phone and scan the QR code to pay'
    )
    expect(getMessage(en, 'payment.admin.refundCode')).toBe('Refund Code')
    expect(getMessage(en, 'payment.admin.refundCodePlaceholder')).toBe(
      'Enter the MiaoPay refund verification code'
    )
    expect(getMessage(en, 'payment.admin.refundCodeHint')).toBe(
      'Send a code first, then enter the verification code to complete the refund.'
    )
    expect(getMessage(en, 'payment.admin.sendRefundCodeCooldown')).toBe('Resend ({seconds}s)')
    expect(getMessage(en, 'payment.admin.refundCodeSent')).toBe('Refund verification code sent')
    expect(getMessage(en, 'payment.admin.refundCodeSendLimitReached')).toBe(
      'The refund code send limit has been reached for this refund session'
    )
    expect(getMessage(en, 'payment.admin.productName')).toBe('Order Name')
    expect(getMessage(en, 'payment.admin.productNameHint')).toBe(
      'Leave blank to use the default payment order name, which includes the plan name.'
    )
  })

  it('restores the original Ops rectifier timeout copy exactly', () => {
    // Evidence: historical commit f8fe4d6fd.
    expect(getMessage(en, 'admin.ops.settings.ignoreOpenAIStreamRectifierTimeouts')).toBe(
      'Ignore OpenAI Rectifier Timeout Errors'
    )
    expect(getMessage(en, 'admin.ops.settings.ignoreOpenAIStreamRectifierTimeoutsHint')).toBe(
      'When enabled, exhausted OpenAI rectifier 502 responses are skipped from Ops error logs and SLA. Intermediate rectifier timeouts are never persisted as upstream errors.'
    )
    expect(getMessage(zh, 'admin.ops.settings.ignoreOpenAIStreamRectifierTimeouts')).toBe(
      '忽略 OpenAI 整流器超时错误'
    )
    expect(getMessage(zh, 'admin.ops.settings.ignoreOpenAIStreamRectifierTimeoutsHint')).toBe(
      '启用后，OpenAI 整流器 exhausted 后返回给客户端的 502 不会写入运维错误日志，也不会计入 SLA。中间阶段整流超时本身始终不会进入上游错误。'
    )
  })
})
