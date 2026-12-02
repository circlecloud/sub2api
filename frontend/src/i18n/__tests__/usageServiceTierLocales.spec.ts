import { describe, expect, it } from 'vitest'

import en from '../locales/en'
import zh from '../locales/zh'

describe('usage service tier locale keys', () => {
  it('contains zh labels for service tiers', () => {
    expect(zh.usage.serviceTier).toBe('服务档位')
    expect(zh.usage.serviceTierPriority).toBe('快速')
    expect(zh.usage.serviceTierFlex).toBe('Flex')
    expect(zh.usage.serviceTierStandard).toBe('Standard')
    expect(zh.usage.longContext).toBe('长上下文')
    expect(zh.usage.modelInputTokenPrice).toBe('模型输入单价')
    expect(zh.usage.modelOutputTokenPrice).toBe('模型输出单价')
    expect(zh.usage.modelCacheCreationPrice).toBe('缓存创建单价')
    expect(zh.usage.modelCacheReadPrice).toBe('缓存读取单价')
    expect(zh.usage.cacheCreationBillingMultiplier).toBe('缓存创建倍率')
    expect(zh.usage.cacheReadBillingMultiplier).toBe('缓存读取倍率')
    expect(zh.usage.inputBillingMultiplier).toBe('模型输入倍率')
    expect(zh.usage.outputBillingMultiplier).toBe('模型输出倍率')
    expect(zh.usage).not.toHaveProperty('billingMultiplierEstimate')
  })

  it('contains en labels for service tiers', () => {
    expect(en.usage.serviceTier).toBe('Service tier')
    expect(en.usage.serviceTierPriority).toBe('Fast')
    expect(en.usage.serviceTierFlex).toBe('Flex')
    expect(en.usage.serviceTierStandard).toBe('Standard')
    expect(en.usage.longContext).toBe('Long context')
    expect(en.usage.modelInputTokenPrice).toBe('Model input price')
    expect(en.usage.modelOutputTokenPrice).toBe('Model output price')
    expect(en.usage.modelCacheCreationPrice).toBe('Model cache creation base price')
    expect(en.usage.modelCacheReadPrice).toBe('Model cache read base price')
    expect(en.usage.cacheCreationBillingMultiplier).toBe('Cache creation billing multiplier')
    expect(en.usage.cacheReadBillingMultiplier).toBe('Cache read billing multiplier')
    expect(en.usage.inputBillingMultiplier).toBe('Model input multiplier')
    expect(en.usage.outputBillingMultiplier).toBe('Model output multiplier')
    expect(en.usage).not.toHaveProperty('billingMultiplierEstimate')
  })
})
