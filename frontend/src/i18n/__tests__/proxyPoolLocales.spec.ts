import { describe, expect, it } from 'vitest'

import en from '../locales/en'
import zh from '../locales/zh'

type ProxyLocale = {
  common: Record<string, string>
  admin: {
    proxies: {
      poolLinksPlaceholder: string
      poolObservability: {
        pageTitle: string
        pageDescription: string
        invalidPoolId: string
        backToProxies: string
        tabs: Record<string, string>
        status: Record<string, string>
        proxyUrlHidden: string
        showProxyUrl: string
        hideProxyUrl: string
        members: { columns: Record<string, string>; details: { fields: Record<string, string> } }
        logs: { title: string; memberId: string; error: string; latency: string; eventTypes: Record<string, string> }
      }
    }
  }
}

function expectProxyPoolPlaceholderEscapesAt(locale: unknown, localeName: string) {
  const placeholder = (locale as ProxyLocale).admin.proxies.poolLinksPlaceholder

  expect(placeholder, `${localeName} poolLinksPlaceholder should use vue-i18n literal interpolation for @`).toContain("{'@'}")
  expect(placeholder, `${localeName} poolLinksPlaceholder must not contain a bare @ that vue-i18n JIT parses as linked syntax`).not.toMatch(/(^|[^'])@/)
}

describe('proxy pool locale messages', () => {
  it('escapes @ in pool link placeholders so vue-i18n JIT does not throw tokenizer errors', () => {
    expectProxyPoolPlaceholderEscapesAt(zh, 'zh')
    expectProxyPoolPlaceholderEscapesAt(en, 'en')
  })

  it('contains proxy pool observability tab, status, URL reveal, and event log messages', () => {
    for (const [localeName, locale] of [['zh', zh], ['en', en]] as const) {
      const messages = (locale as ProxyLocale).admin.proxies.poolObservability

      expect(messages.pageTitle, `${localeName} page title`).toBeTruthy()
      expect(messages.pageDescription, `${localeName} page description`).toBeTruthy()
      expect(messages.invalidPoolId, `${localeName} invalid pool id`).toBeTruthy()
      expect(messages.backToProxies, `${localeName} back to proxies`).toBeTruthy()
      expect(messages.tabs.members, `${localeName} members tab`).toBeTruthy()
      expect(messages.tabs.logs, `${localeName} logs tab`).toBeTruthy()
      expect(messages.status.enabled, `${localeName} enabled status`).toBeTruthy()
      expect(messages.status.rate_limited, `${localeName} rate_limited status`).toBeTruthy()
      expect(messages.status.unreachable, `${localeName} unreachable status`).toBeTruthy()
      expect(messages.proxyUrlHidden, `${localeName} URL hidden`).toBeTruthy()
      expect(messages.showProxyUrl, `${localeName} show URL`).toBeTruthy()
      expect((locale as ProxyLocale).common.details, `${localeName} common details`).toBeTruthy()
      expect(messages.hideProxyUrl, `${localeName} hide URL`).toBeTruthy()
      expect(messages.members.columns.usageStatus, `${localeName} usage status column`).toBeTruthy()
      expect(messages.members.columns.location, `${localeName} location column`).toBeTruthy()
      expect(messages.members.columns.latency, `${localeName} latency column`).toBeTruthy()
      expect(messages.members.columns.currentState, `${localeName} current state column`).toBeTruthy()
      expect(messages.members.columns.lastSelectedAt, `${localeName} last selected column`).toBeTruthy()
      expect(messages.members.details.fields.exitIp, `${localeName} detail exit IP`).toBeTruthy()
      expect(messages.members.details.fields.countryCode, `${localeName} detail country code`).toBeTruthy()
      expect(messages.members.details.fields.geoCheckedAt, `${localeName} detail geo checked at`).toBeTruthy()
      expect(messages.logs.title, `${localeName} event log title`).toBeTruthy()
      expect(messages.logs.memberId, `${localeName} member id`).toBeTruthy()
      expect(messages.logs.error, `${localeName} error`).toBeTruthy()
      expect(messages.logs.latency, `${localeName} latency`).toBeTruthy()
      expect(messages.logs.eventTypes.rate_limit_switch, `${localeName} rate_limit_switch`).toBeTruthy()
      expect(messages.logs.eventTypes.status_switch, `${localeName} status_switch`).toBeTruthy()
      expect(messages.logs.eventTypes.network_switch, `${localeName} network_switch`).toBeTruthy()
      expect(messages.logs.eventTypes.probe_failure, `${localeName} probe_failure`).toBeTruthy()
      expect(messages.logs.eventTypes.member_disabled, `${localeName} member_disabled`).toBeTruthy()
    }
  })
})
