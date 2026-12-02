import { describe, expect, it } from 'vitest'

import en from '../locales/en'
import zh from '../locales/zh'

const requiredSourceKeys = ['frozen', 'probation'] as const
const requiredReasonKeys = ['freezeHold', 'probationHold'] as const
const requiredPhaseKeys = ['responseHeaderPhaseTitle', 'firstTokenPhaseTitle', 'phaseEnabledLabel'] as const

function rectifierLocale(locale: unknown) {
  return (locale as {
    admin: {
      settings: {
        openaiRectifier: Record<string, unknown> & {
          statusSources: Record<string, unknown>
          statusReasons: Record<string, unknown>
        }
      }
    }
  }).admin.settings.openaiRectifier
}

function expectRectifierRuntimeStateLocale(locale: unknown, localeName: string) {
  const rectifier = rectifierLocale(locale)

  for (const key of requiredPhaseKeys) {
    expect(rectifier[key], `${localeName}.${key}`).toEqual(expect.any(String))
    expect(String(rectifier[key]).trim(), `${localeName}.${key} non-empty`).not.toBe('')
  }

  for (const key of requiredSourceKeys) {
    expect(rectifier.statusSources[key], `${localeName}.statusSources.${key}`).toEqual(expect.any(String))
    expect(String(rectifier.statusSources[key]).trim(), `${localeName}.statusSources.${key} non-empty`).not.toBe('')
  }

  for (const key of requiredReasonKeys) {
    expect(rectifier.statusReasons[key], `${localeName}.statusReasons.${key}`).toEqual(expect.any(String))
    expect(String(rectifier.statusReasons[key]).trim(), `${localeName}.statusReasons.${key} non-empty`).not.toBe('')
  }
}

describe('OpenAI stream rectifier locale keys', () => {
  it('contains phase controls and frozen/probation runtime state translations in zh and en', () => {
    expectRectifierRuntimeStateLocale(zh, 'zh')
    expectRectifierRuntimeStateLocale(en, 'en')
  })

  it('contains the rectifier tab and concise image generation section labels', () => {
    expect(zh.admin.settings.openaiSectionTabs.rectifier).toBe('整流器')
    expect(en.admin.settings.openaiSectionTabs.rectifier).toBe('Rectifier')
    expect(zh.admin.settings.openaiSectionTabs.webCapability).toBe('生图能力配置')
    expect(en.admin.settings.openaiSectionTabs.webCapability).toBe('Image Generation')
    expect(zh.admin.settings.openaiWebCapabilityTabs).toMatchObject({
      webSettings: '基础配置',
      imageModelMapping: '模型映射',
      imageObjectStorage: '对象存储',
    })
    expect(en.admin.settings.openaiWebCapabilityTabs).toMatchObject({
      webSettings: 'Basic Settings',
      imageModelMapping: 'Model Mapping',
      imageObjectStorage: 'Object Storage',
    })
    expect(zh.admin.settings.openaiImageModelMapping.title).toBe('模型映射')
    expect(en.admin.settings.openaiImageModelMapping.title).toBe('Model Mapping')
    expect(zh.admin.settings.openaiChatImageObjectStorage.title).toBe('对象存储')
    expect(en.admin.settings.openaiChatImageObjectStorage.title).toBe('Object Storage')
  })
})
