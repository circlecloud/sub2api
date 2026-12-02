import { describe, expect, it } from 'vitest'

import en from '../locales/en'
import zh from '../locales/zh'

function getMessage(messages: Record<string, any>, path: string): string {
  return path.split('.').reduce((value, key) => value?.[key], messages)
}

describe('OpenAI Login flow log locale messages', () => {
  it('contains manual OTP descriptions', () => {
    expect(getMessage(en, 'admin.accounts.openaiLogin.manualOtp.description')).toBeTruthy()
    expect(getMessage(zh, 'admin.accounts.openaiLogin.manualOtp.description')).toBeTruthy()
  })

  it('contains labels for every flow status used by the log modal', () => {
    const keys = ['idle', 'running', 'success', 'failed', 'canceled']

    for (const key of keys) {
      expect(getMessage(en, `admin.accounts.openaiLogin.flowLog.${key}`)).toBeTruthy()
      expect(getMessage(zh, `admin.accounts.openaiLogin.flowLog.${key}`)).toBeTruthy()
    }
  })
})

describe('OpenAI Login create account locale messages', () => {
  it('uses green-baseline OpenAI Login copy with localized email OTP subtitle', () => {
    expect(getMessage(en, 'admin.accounts.openaiLogin.summaryTitle')).toBe('OpenAI Login')
    expect(getMessage(zh, 'admin.accounts.openaiLogin.summaryTitle')).toBe('OpenAI Login')
    expect(getMessage(en, 'admin.accounts.openaiLogin.emailOtp')).toBe('Email OTP')
    expect(getMessage(zh, 'admin.accounts.openaiLogin.emailOtp')).toBe('邮箱验证码')
  })
})
