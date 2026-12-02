import { readdirSync, readFileSync } from 'node:fs'
import { extname, resolve } from 'node:path'

import * as ts from 'typescript'
import { describe, expect, it } from 'vitest'

import {
  METHOD_ORDER,
  PROVIDER_CONFIG_FIELDS,
  PROVIDER_SUPPORTED_TYPES,
} from '../../components/payment/providerConfig'
import {
  getRedeemHistoryDisplay,
  getRedeemHistoryTypeOptions,
} from '../../utils/redeemHistoryDisplay'
import en from '../locales/en'
import zh from '../locales/zh'

type LocaleMessages = Record<string, unknown>
type StaticReference = { key: string; files: string[] }

const SOURCE_ROOT = resolve(process.cwd(), 'src')
const EXCLUDED_DIRECTORIES = new Set([
  '__fixtures__',
  '__tests__',
  'fixtures',
  'locales',
  'test-fixtures',
  'testFixtures',
])

function getMessage(locale: unknown, path: string): unknown {
  return path.split('.').reduce<unknown>((value, key) => {
    if (!value || typeof value !== 'object') return undefined
    return (value as Record<string, unknown>)[key]
  }, locale)
}

function isStaticMessage(locale: unknown, key: string): boolean {
  const message = getMessage(locale, key)
  return typeof message === 'string' && message.trim() !== ''
}

function isI18nGlobal(expression: ts.Expression): boolean {
  return ts.isPropertyAccessExpression(expression)
    && expression.name.text === 'global'
    && ts.isIdentifier(expression.expression)
    && expression.expression.text === 'i18n'
}

function isTranslateCallee(expression: ts.Expression): boolean {
  if (ts.isIdentifier(expression)) return expression.text === 't' || expression.text === '$t'
  if (!ts.isPropertyAccessExpression(expression)) return false

  if (expression.name.text === '$t') return true
  return expression.name.text === 't' && isI18nGlobal(expression.expression)
}

function extractTypeScriptLocaleKeys(source: string, fileName = 'source.ts'): string[] {
  const scriptKind = /\.tsx$/i.test(fileName) ? ts.ScriptKind.TSX : ts.ScriptKind.TS
  const sourceFile = ts.createSourceFile(fileName, source, ts.ScriptTarget.Latest, true, scriptKind)
  const keys = new Set<string>()

  function visit(node: ts.Node): void {
    if (ts.isCallExpression(node) && isTranslateCallee(node.expression)) {
      const argument = node.arguments[0]
      if (argument && (ts.isStringLiteral(argument) || ts.isNoSubstitutionTemplateLiteral(argument))) {
        keys.add(argument.text)
      }
    }
    ts.forEachChild(node, visit)
  }

  visit(sourceFile)
  return [...keys]
}

function withoutVueHtmlComments(source: string): string {
  return source.replace(/<!--[\s\S]*?-->/g, '')
}

function extractVueExpressionSources(source: string): string[] {
  const expressions: string[] = []

  for (const match of source.matchAll(/<script\b[^>]*>([\s\S]*?)<\/script>/gi)) {
    expressions.push(match[1])
  }
  for (const match of source.matchAll(/\{\{([\s\S]*?)\}\}/g)) {
    expressions.push(match[1])
  }
  // Vue directive/shorthand values are JavaScript expressions. Attribute text is
  // intentionally limited to quoted values so the fallback remains auditable.
  for (const match of source.matchAll(/(?:\bv-[\w-]+(?::[\w-]+)?|[:@#][\w.-]+)\s*=\s*(["'])([\s\S]*?)\1/g)) {
    expressions.push(match[2])
  }

  return expressions
}

function extractVueI18nKeypaths(source: string): string[] {
  const keys: string[] = []

  for (const tagMatch of source.matchAll(/<i18n-t\b[^>]*>/gi)) {
    const keypathMatch = tagMatch[0].match(/(?:^|\s)keypath\s*=\s*(["'])(.*?)\1/i)
    if (keypathMatch) keys.push(keypathMatch[2])
  }

  return keys
}

export function extractStaticLocaleKeys(source: string, fileName = 'source.ts'): string[] {
  const keys = extname(fileName) === '.vue'
    ? (() => {
        const uncommentedSource = withoutVueHtmlComments(source)
        return [
          ...extractVueExpressionSources(uncommentedSource)
            .flatMap((expression) => extractTypeScriptLocaleKeys(expression)),
          ...extractVueI18nKeypaths(uncommentedSource),
        ]
      })()
    : extractTypeScriptLocaleKeys(source, fileName)

  return [...new Set(keys)].sort()
}

function collectProductionSourceFiles(directory: string): string[] {
  return readdirSync(directory, { withFileTypes: true }).flatMap((entry) => {
    if (entry.isDirectory() && EXCLUDED_DIRECTORIES.has(entry.name)) return []

    const path = resolve(directory, entry.name)
    if (entry.isDirectory()) return collectProductionSourceFiles(path)
    if (!/\.(?:ts|tsx|vue)$/.test(entry.name)) return []
    if (/\.(?:spec|test)\.[^.]+$/.test(entry.name) || /fixture/i.test(entry.name)) return []
    return [path]
  })
}

function collectStaticLocaleReferences(): StaticReference[] {
  const references = new Map<string, Set<string>>()

  for (const file of collectProductionSourceFiles(SOURCE_ROOT)) {
    const relativeFile = file.slice(SOURCE_ROOT.length + 1)
    for (const key of extractStaticLocaleKeys(readFileSync(file, 'utf8'), file)) {
      const files = references.get(key) ?? new Set<string>()
      files.add(relativeFile)
      references.set(key, files)
    }
  }

  return [...references.entries()]
    .map(([key, files]) => ({ key, files: [...files].sort() }))
    .sort((a, b) => a.key.localeCompare(b.key))
}

function missingMessages(locale: unknown, references: readonly StaticReference[]): string[] {
  return references
    .filter(({ key }) => !isStaticMessage(locale, key))
    .map(({ key, files }) => `${key} <- ${files.join(', ')}`)
}

function placeholderNames(message: string): string[] {
  const names = [...message.matchAll(/\{(\d+|[A-Za-z_][A-Za-z0-9_.-]*)\}/g)]
    .map((match) => match[1])
  return [...new Set(names)].sort()
}

function linkedMessageKeys(message: string): string[] {
  return [...message.matchAll(/@(?:\.[a-z]+)?:([A-Za-z0-9_.-]+)/g)]
    .map((match) => match[1])
    .sort()
}

function localeContractProblems(keys: readonly string[]): string[] {
  const problems: string[] = []

  for (const key of [...new Set(keys)].sort()) {
    const enMessage = getMessage(en, key)
    const zhMessage = getMessage(zh, key)

    if (!isStaticMessage(en, key)) problems.push(`missing en: ${key}`)
    if (!isStaticMessage(zh, key)) problems.push(`missing zh: ${key}`)
    if (typeof enMessage !== 'string' || typeof zhMessage !== 'string') continue

    const enPlaceholders = placeholderNames(enMessage)
    const zhPlaceholders = placeholderNames(zhMessage)
    if (JSON.stringify(enPlaceholders) !== JSON.stringify(zhPlaceholders)) {
      problems.push(`placeholder mismatch: ${key} (en=${enPlaceholders.join(',')} zh=${zhPlaceholders.join(',')})`)
    }

    for (const linkedKey of linkedMessageKeys(enMessage)) {
      if (!isStaticMessage(en, linkedKey)) problems.push(`missing en linked message: ${key} -> ${linkedKey}`)
    }
    for (const linkedKey of linkedMessageKeys(zhMessage)) {
      if (!isStaticMessage(zh, linkedKey)) problems.push(`missing zh linked message: ${key} -> ${linkedKey}`)
    }
  }

  return problems
}

function expectLocaleContract(keys: readonly string[]): void {
  expect(localeContractProblems(keys)).toEqual([])
}

function realTranslator(locale: LocaleMessages, observedKeys: Set<string>) {
  return (key: string): string => {
    observedKeys.add(key)
    const message = getMessage(locale, key)
    return typeof message === 'string' ? message : `__missing__:${key}`
  }
}

const warmPoolDynamicKeys = [
  ...['idle', 'ready', 'probing', 'cooling', 'network_error']
    .map((state) => `admin.ops.openaiWarmPool.state.${state}`),
  ...['normal', 'pendingRefill', 'refilling', 'all']
    .flatMap((status) => [
      `admin.ops.openaiWarmPool.bucketStatus.${status}`,
      `admin.ops.openaiWarmPool.globalStatus.${status}`,
    ]),
]

describe('production locale source contract', () => {
  it('extracts every supported static call form and ignores dynamic/commented calls', () => {
    const fixture = `
      t('common.save')
      $t("nav.home")
      i18n.global.t(\`payment.methods.alipay\`)
      t(\`dynamic.\${value}\`)
      // t('comment.only')
      const text = "t('string.only')"
    `
    const vueFixture = `
      <!-- {{ $t('comment.template') }} -->
      <!-- <i18n-t keypath="comment.keypath" /> -->
      <template>
        <p>{{ $t('account.title') }}</p>
        <button :title="i18n.global.t('common.submit')" />
        <i18n-t
          tag="span"
          keypath="batchImage.list.selectedJobs"
          :plural="selectedCount"
        />
        <i18n-t scope="global" keypath='batchImage.pagination.pageNumber' tag="span" />
        <i18n-t :keypath="dynamicKeypath" />
        <i18n-t v-bind:keypath="dynamicKeypath" />
      </template>
      <script setup lang="ts">
      t('admin.users.title')
      </script>
    `

    expect(extractStaticLocaleKeys(fixture)).toEqual([
      'common.save',
      'nav.home',
      'payment.methods.alipay',
    ])
    expect(extractStaticLocaleKeys(vueFixture, 'fixture.vue')).toEqual([
      'account.title',
      'admin.users.title',
      'batchImage.list.selectedJobs',
      'batchImage.pagination.pageNumber',
      'common.submit',
    ])
  })

  it('collects the real batch-image i18n-t keypath for locale and placeholder checks', () => {
    const file = resolve(SOURCE_ROOT, 'views/user/BatchImageGuideView.vue')
    const keys = extractStaticLocaleKeys(readFileSync(file, 'utf8'), file)

    expect(keys).toContain('batchImage.list.selectedJobs')
    expectLocaleContract(['batchImage.list.selectedJobs'])
  })

  it('reports a deleted static key through the same missing-key contract', () => {
    const references = extractStaticLocaleKeys(`t('common.save'); $t('common.submit')`)
      .map((key) => ({ key, files: ['fixture.ts'] }))
    const fixtureMessages: LocaleMessages = {
      common: {
        save: 'Save',
        submit: 'Submit',
      },
    }

    delete (fixtureMessages.common as Record<string, unknown>).submit

    expect(missingMessages(fixtureMessages, references)).toEqual([
      'common.submit <- fixture.ts',
    ])
  })

  it('defines every static production key in the aggregated en and zh locales', () => {
    const references = collectStaticLocaleReferences()

    expect(references.length).toBeGreaterThan(500)
    expect({
      en: missingMessages(en, references),
      zh: missingMessages(zh, references),
    }, 'missing static locale messages').toEqual({ en: [], zh: [] })
    expectLocaleContract(references.map(({ key }) => key))
  })

  it('defines all production warm-pool dynamic state and status candidates', () => {
    expectLocaleContract(warmPoolDynamicKeys)
  })

  it('derives redeem and admin-redeem paths from the production option sets using real locales', () => {
    const observedKeys = new Set<string>()
    const adminOptions = getRedeemHistoryTypeOptions(realTranslator(en, observedKeys), {
      includeAll: true,
      includeAdminAdjustments: true,
      includeSystemConcurrency: true,
      includeQuotaEvents: true,
      includeInvitation: true,
      labelScope: 'admin-redeem',
    })
    const userOptions = getRedeemHistoryTypeOptions(realTranslator(zh, observedKeys), {
      includeAll: true,
      includeAffiliateBalance: true,
      includeAdminAdjustments: true,
      includeSystemConcurrency: true,
      includeQuotaEvents: true,
    })

    const unusedRedeemCodeTypes = new Set(['balance', 'concurrency', 'subscription', 'invitation'])
    for (const option of adminOptions.filter(({ value }) => value)) {
      const status = unusedRedeemCodeTypes.has(option.value) ? 'unused' : 'used'
      getRedeemHistoryDisplay(
        { type: option.value, value: 1, status },
        realTranslator(en, observedKeys),
        { mode: 'admin-redeem-list' },
      )
      getRedeemHistoryDisplay(
        { type: option.value, value: 1, status },
        realTranslator(zh, observedKeys),
        { mode: 'admin-redeem-list' },
      )
    }
    for (const option of userOptions.filter(({ value }) => value)) {
      getRedeemHistoryDisplay(
        { type: option.value, value: 1, status: 'used' },
        realTranslator(en, observedKeys),
        { mode: 'admin-history' },
      )
      getRedeemHistoryDisplay(
        { type: option.value, value: 1, status: 'used' },
        realTranslator(zh, observedKeys),
        { mode: 'admin-history' },
      )
    }

    expect(adminOptions.map(({ value }) => value).filter(Boolean)).toEqual([
      'balance',
      'admin_balance',
      'concurrency',
      'admin_concurrency',
      'system_concurrency',
      'subscription',
      'invitation',
      'quota_reset',
      'subscription_deduct',
    ])
    expect(userOptions.map(({ value }) => value).filter(Boolean)).toEqual([
      'balance',
      'affiliate_balance',
      'admin_balance',
      'concurrency',
      'admin_concurrency',
      'system_concurrency',
      'subscription',
      'quota_reset',
      'subscription_deduct',
    ])
    expect([...observedKeys].some((key) => key.startsWith('admin.redeem.types.'))).toBe(true)
    expectLocaleContract([...observedKeys])
  })

  it('derives built-in payment method and provider field/hint keys from production config', () => {
    const paymentMethods = new Set<string>(METHOD_ORDER)
    for (const methods of Object.values(PROVIDER_SUPPORTED_TYPES)) {
      for (const method of methods) paymentMethods.add(method)
    }

    const providerFieldKeys = Object.values(PROVIDER_CONFIG_FIELDS).flatMap((fields) =>
      fields.flatMap((field) => [
        ...(field.label ? [] : [`admin.settings.payment.field_${field.key}`]),
        ...(field.hintKey ? [field.hintKey] : []),
      ]),
    )

    expectLocaleContract([
      ...[...paymentMethods].map((method) => `payment.methods.${method}`),
      ...providerFieldKeys,
    ])
  })

  it('extracts unique positional and named placeholders across plural branches', () => {
    expect(placeholderNames('Compare {0} with {1} for {account_name}: {n} item | {n} items.')).toEqual([
      '0',
      '1',
      'account_name',
      'n',
    ])
  })

  it('keeps linked-message parsing auditable even when production has no linked entries', () => {
    expect(linkedMessageKeys('See @:common.save and @.lower:nav.home')).toEqual([
      'common.save',
      'nav.home',
    ])
  })
})
