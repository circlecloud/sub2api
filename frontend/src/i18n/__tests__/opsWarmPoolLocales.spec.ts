import { describe, expect, it } from 'vitest'

import en from '../locales/en'
import zh from '../locales/zh'

const groupedSummaryKeys = [
  'activeGroups',
  'targetPerGroup',
  'refillPerGroup',
  'groupsBelowTarget',
  'groupsBelowRefill',
] as const

function expectGroupedSummaryCountPlaceholders(locale: unknown, localeName: string) {
  const summary = (locale as {
    admin: { ops: { openaiWarmPool: { summary: Record<string, unknown> } } }
  }).admin.ops.openaiWarmPool.summary

  for (const key of groupedSummaryKeys) {
    const value = summary[key]
    expect(value, `${localeName}.${key}`).toEqual(expect.any(String))
    expect(value, `${localeName}.${key} placeholder`).toContain('{count}')
  }
}

describe('OpenAI warm pool locale keys', () => {
  it('contains grouped summary count placeholders in zh and en', () => {
    expectGroupedSummaryCountPlaceholders(zh, 'zh')
    expectGroupedSummaryCountPlaceholders(en, 'en')
  })

  it('contains account-availability and all-prewarmed statuses in zh and en', () => {
    expect(zh.admin.ops.openaiWarmPool.bucketStatus.noSchedulable).toBe('无可调度账号')
    expect(zh.admin.ops.openaiWarmPool.bucketStatus.noWarmPoolEligible).toBe('不存在支持预热的账号')
    expect(zh.admin.ops.openaiWarmPool.bucketStatus.all).toBe('已预热全部可预热账号')
    expect(zh.admin.ops.openaiWarmPool.globalStatus.noSchedulable).toBe('无可调度账号')
    expect(zh.admin.ops.openaiWarmPool.globalStatus.noWarmPoolEligible).toBe('不存在支持预热的账号')
    expect(zh.admin.ops.openaiWarmPool.globalStatus.all).toBe('已预热全部可预热账号')
    expect(en.admin.ops.openaiWarmPool.bucketStatus.noSchedulable).toBe('No schedulable accounts')
    expect(en.admin.ops.openaiWarmPool.bucketStatus.noWarmPoolEligible).toBe('No accounts support prewarming')
    expect(en.admin.ops.openaiWarmPool.bucketStatus.all).toBe('All eligible accounts prewarmed')
    expect(en.admin.ops.openaiWarmPool.globalStatus.noSchedulable).toBe('No schedulable accounts')
    expect(en.admin.ops.openaiWarmPool.globalStatus.noWarmPoolEligible).toBe('No accounts support prewarming')
    expect(en.admin.ops.openaiWarmPool.globalStatus.all).toBe('All eligible accounts prewarmed')
  })
})
