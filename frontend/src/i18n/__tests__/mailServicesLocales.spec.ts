import { describe, expect, it } from 'vitest'

import en from '../locales/en'
import zh from '../locales/zh'

function getMessage(messages: Record<string, any>, path: string): string {
  return path.split('.').reduce((value, key) => value[key], messages)
}

describe('mail services locale messages', () => {
  it('escapes @ literals in mailbox import placeholders for vue-i18n linked-message syntax', () => {
    const key = 'admin.mailServices.form.importMailboxesPlaceholderByType.inbucket'

    expect(getMessage(en, key)).toBe("one{'@'}example.com\ntwo{'@'}example.com")
    expect(getMessage(zh, key)).toBe("one{'@'}example.com\ntwo{'@'}example.com")
  })

  it.each([
    'admin.mailServices.actions.editCredentials',
    'admin.mailServices.actions.testMailbox',
    'admin.mailServices.mailboxes.credentialsConfigured',
    'admin.mailServices.mailboxes.credentialsMissing',
    'admin.mailServices.form.imapHost',
    'admin.mailServices.form.imapPort',
    'admin.mailServices.form.imapTlsHint',
    'admin.mailServices.form.clientId',
    'admin.mailServices.form.refreshToken',
    'admin.mailServices.form.imapUsername',
    'admin.mailServices.form.imapPassword',
    'admin.mailServices.form.keepSecretHint',
    'admin.mailServices.form.providerTestHint',
    'admin.mailServices.form.mailboxTestHint',
    'admin.mailServices.form.importHints.inbucket',
    'admin.mailServices.form.importHints.outlook',
    'admin.mailServices.form.importHints.imap',
    'admin.mailServices.form.importLineError',
    'admin.mailServices.form.importErrors.email',
    'admin.mailServices.form.importErrors.outlookFormat',
    'admin.mailServices.form.importErrors.ambiguousClientId',
    'admin.mailServices.form.importErrors.imapFormat',
    'admin.mailServices.feedback.credentialsSaved',
    'admin.mailServices.feedback.mailboxTestPassed',
    'admin.mailServices.errors.imapConnectionRequired',
    'admin.mailServices.errors.outlookCredentialsRequired',
    'admin.mailServices.errors.imapPasswordRequired',
    'admin.mailServices.errors.saveCredentials',
    'admin.mailServices.errors.mailboxTestFailed',
    'admin.mailServices.errors.importItem',
    'admin.accounts.openaiLogin.configuredEmailPlaceholder',
    'admin.accounts.openaiLogin.configuredMailboxSearchHint',
    'admin.accounts.openaiLogin.configuredMailboxRequired'
  ])('provides matching Chinese and English messages for %s', key => {
    expect(getMessage(en, key)).toEqual(expect.any(String))
    expect(getMessage(zh, key)).toEqual(expect.any(String))
    expect(getMessage(en, key).length).toBeGreaterThan(0)
    expect(getMessage(zh, key).length).toBeGreaterThan(0)
  })

  it.each(['outlook', 'imap'])('escapes email addresses in %s import placeholders', type => {
    for (const messages of [en, zh]) {
      expect(getMessage(messages, `admin.mailServices.form.importMailboxesPlaceholderByType.${type}`)).toContain("{'@'}")
    }
  })

  it('contains mailbox section title and description keys used by the view', () => {
    expect(getMessage(en, 'admin.mailServices.mailboxes.title')).toBe('Mailboxes · {name}')
    expect(getMessage(en, 'admin.mailServices.mailboxes.description')).toBe(
      'Import email addresses in batches, or add a single mailbox for login flows.'
    )
    expect(getMessage(zh, 'admin.mailServices.mailboxes.title')).toBe('邮箱池 · {name}')
    expect(getMessage(zh, 'admin.mailServices.mailboxes.description')).toBe(
      '批量导入邮箱地址，或为登录流程添加单个邮箱。'
    )
  })

  it('contains three-column mailbox management labels', () => {
    expect(getMessage(en, 'admin.mailServices.actions.manageProviders')).toBe('Mail Providers')
    expect(getMessage(en, 'admin.mailServices.actions.openImportMailboxes')).toBe('Import Mailboxes')
    expect(getMessage(en, 'admin.mailServices.mailboxes.allTitle')).toBe('All Mailboxes')
    expect(getMessage(en, 'admin.mailServices.mailboxes.searchPlaceholder')).toBe('Search mailboxes')
    expect(getMessage(en, 'admin.mailServices.messages.listTitle')).toBe('Messages')
    expect(getMessage(en, 'admin.mailServices.messages.detailTitle')).toBe('Message Detail')
    expect(getMessage(en, 'admin.mailServices.messages.selectMailbox')).toBe('Select a mailbox to load messages.')
    expect(getMessage(en, 'admin.mailServices.form.timeoutSecondsLabel')).toBe('Timeout seconds')
    expect(getMessage(en, 'admin.mailServices.form.pollIntervalSecondsLabel')).toBe('Poll interval seconds')
    expect(getMessage(en, 'admin.mailServices.form.maxWaitSecondsLabel')).toBe('Max wait seconds')
    expect(getMessage(en, 'admin.mailServices.form.importProviderLabel')).toBe('Import to provider')
    expect(getMessage(en, 'admin.mailServices.form.importMailboxesPlaceholderByType.default')).toBe(
      "mailbox{'@'}example.com\nmailbox2{'@'}example.com"
    )
    expect(getMessage(zh, 'admin.mailServices.actions.manageProviders')).toBe('邮箱提供者')
    expect(getMessage(zh, 'admin.mailServices.actions.createProvider')).toBe('创建邮箱提供者')
    expect(getMessage(zh, 'admin.mailServices.actions.openImportMailboxes')).toBe('导入邮箱')
    expect(getMessage(zh, 'admin.mailServices.mailboxes.allTitle')).toBe('所有邮箱')
    expect(getMessage(zh, 'admin.mailServices.mailboxes.searchPlaceholder')).toBe('搜索邮箱')
    expect(getMessage(zh, 'admin.mailServices.messages.listTitle')).toBe('邮件列表')
    expect(getMessage(zh, 'admin.mailServices.messages.detailTitle')).toBe('邮件详情')
    expect(getMessage(zh, 'admin.mailServices.messages.selectMailbox')).toBe('请选择左侧邮箱以加载邮件。')
    expect(getMessage(zh, 'admin.mailServices.providers.createTitle')).toBe('创建邮箱提供者')
    expect(getMessage(zh, 'admin.mailServices.form.baseUrlLabel')).toBe('服务地址')
    expect(getMessage(zh, 'admin.mailServices.form.timeoutSecondsLabel')).toBe('超时时间（秒）')
    expect(getMessage(zh, 'admin.mailServices.form.pollIntervalSecondsLabel')).toBe('轮询间隔（秒）')
    expect(getMessage(zh, 'admin.mailServices.form.maxWaitSecondsLabel')).toBe('最大等待时间（秒）')
    expect(getMessage(zh, 'admin.mailServices.form.importProviderLabel')).toBe('导入到邮箱提供者')
    expect(getMessage(zh, 'admin.mailServices.form.importMailboxesPlaceholderByType.default')).toBe(
      "mailbox{'@'}example.com\nmailbox2{'@'}example.com"
    )
    expect(getMessage(zh, 'admin.mailServices.feedback.providerTestPassed')).toBe('邮箱提供者测试通过')
  })
})
