import { describe, expect, it } from 'vitest'
import en from '../locales/en'
import zh from '../locales/zh'

describe('kiro locale messages', () => {
  it.each([
    ['en', en.admin.accounts.oauth.kiro.tokenJSONPlaceholder],
    ['zh', zh.admin.accounts.oauth.kiro.tokenJSONPlaceholder]
  ] as const)('keeps the Token JSON placeholder for %s free of vue-i18n interpolation braces', (_locale, placeholder) => {
    expect(placeholder).toContain('access_token')
    expect(placeholder).toContain('email----password----access_token----refresh_token')
    expect(placeholder).not.toContain('{')
    expect(placeholder).not.toContain('}')
  })

  it.each([
    ['en', en.admin.settings.kiro],
    ['zh', zh.admin.settings.kiro]
  ] as const)('keeps Kiro settings tab and rate limit messages for %s complete', (_locale, messages) => {
    expect(messages.sectionTabs.tabListLabel).toBeTruthy()
    expect(messages.sectionTabs.general).toBeTruthy()
    expect(messages.sectionTabs.modelList).toBeTruthy()
    expect(messages.sectionTabs.rateLimit).toBeTruthy()
    expect(messages.rateLimitTitle).toBeTruthy()
    expect(messages.accountRequestIntervalSeconds).toBeTruthy()
    expect(messages.accountQueueTimeoutSeconds).toBeTruthy()
    expect(messages.accountQueueMaxSize).toBeTruthy()
    expect(messages.accountQueue429Hint).toContain('429')
    expect(messages.keepHistoryImagesEnabled).toBeTruthy()
    expect(messages.keepHistoryImagesEnabledTip).toBeTruthy()
    expect(messages.manyImageDownscaleEnabled).toContain('3000')
    expect(messages.manyImageDownscaleEnabledTip).toContain('20')
    expect(messages).not.toHaveProperty('imageDimensionLimitEnabled')
  })
})
