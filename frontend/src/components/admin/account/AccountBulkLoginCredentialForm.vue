<template>
  <div class="space-y-4" data-test="bulk-create-credential-form">
    <div class="space-y-1.5">
      <label class="text-sm font-medium text-gray-700 dark:text-gray-300" for="bulk-create-credentials">
        {{ t(isEmailLogin ? 'admin.accounts.openaiLogin.batchCreate.emailInputLabel' : 'admin.accounts.openaiLogin.batchCreate.inputLabel') }}
      </label>
      <textarea
        id="bulk-create-credentials"
        :value="modelValue"
        data-test="bulk-create-credentials"
        class="input min-h-32 w-full font-mono text-sm"
        rows="5"
        autocomplete="off"
        autocapitalize="off"
        :spellcheck="false"
        :placeholder="t(isEmailLogin ? 'admin.accounts.openaiLogin.batchCreate.emailInputPlaceholder' : 'admin.accounts.openaiLogin.batchCreate.inputPlaceholder')"
        aria-describedby="bulk-create-input-hint"
        @input="emit('update:modelValue', ($event.target as HTMLTextAreaElement).value)"
      />
      <p id="bulk-create-input-hint" class="text-xs text-gray-500 dark:text-gray-400">
        {{ t(isEmailLogin ? 'admin.accounts.openaiLogin.batchCreate.emailInputHint' : 'admin.accounts.openaiLogin.batchCreate.inputHint') }}
      </p>
    </div>
    <div v-if="parsed.previews.length || parsed.errors.length" class="space-y-2 text-sm" data-test="bulk-create-preview">
      <p>{{ t(isEmailLogin ? 'admin.accounts.openaiLogin.batchCreate.emailRecognized' : 'admin.accounts.openaiLogin.batchCreate.recognized', { count }) }}</p>
      <ul class="max-h-40 space-y-1 overflow-y-auto">
        <li v-for="preview in parsed.previews" :key="preview.line" class="flex flex-wrap gap-2 text-emerald-700 dark:text-emerald-300" data-test="bulk-create-preview-row">
          <span>{{ preview.line }}</span>
          <span class="break-all">{{ preview.email }}</span>
          <span>{{ t(isEmailLogin ? loadingMail ? 'admin.accounts.openaiLogin.batchCreate.loadingMail' : 'admin.accounts.openaiLogin.batchCreate.emailValid' : 'admin.accounts.openaiLogin.batchCreate.valid') }}</span>
        </li>
        <li v-for="error in parsed.errors" :key="`error-${error.line}`" class="text-red-600 dark:text-red-400" data-test="bulk-create-input-error">
          {{ t('admin.accounts.openaiLogin.batchCreate.inputError', { line: error.line, reason: t(`admin.accounts.openaiLogin.batchCreate.errors.${error.reason}`) }) }}
        </li>
      </ul>
    </div>
    <div class="space-y-1.5">
      <label class="text-sm font-medium text-gray-700 dark:text-gray-300" for="bulk-reauth-concurrency-input">
        {{ t('admin.accounts.openaiLogin.batchCreate.concurrency') }}
      </label>
      <input
        id="bulk-reauth-concurrency-input"
        :value="concurrency"
        data-test="bulk-reauth-concurrency-input"
        type="number"
        min="1"
        :max="resolvedMaxConcurrency"
        class="input w-full"
        @input="emit('update:concurrency', ($event.target as HTMLInputElement).value)"
        @blur="clampConcurrencyInput"
      />
      <p class="text-xs text-gray-500 dark:text-gray-400">
        {{ t(isEmailLogin ? 'admin.accounts.openaiLogin.batchCreate.emailConcurrencyHint' : 'admin.accounts.bulkActions.operationOptionsConcurrencyHint', { default: resolvedDefaultConcurrency, max: resolvedMaxConcurrency }) }}
      </p>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { parseOpenAILoginCredentialBatch, parseOpenAILoginEmailBatch, type OpenAILoginMethod } from '@/composables/useOpenAILogin'
import type { Mailbox, MailProviderType } from '@/api/admin/mailServices'
import { isLoginMailboxEligible, matchLoginMailbox, requiresMailboxCredentials } from '@/utils/mailServices'

const props = withDefaults(defineProps<{
  modelValue: string
  concurrency: number | string
  defaultConcurrency?: number
  maxConcurrency?: number
  loginMethod?: OpenAILoginMethod
  mailboxes?: Mailbox[]
  providerType?: MailProviderType
  loadingMail?: boolean
}>(), {
  defaultConcurrency: 5,
  maxConcurrency: 50,
  loginMethod: 'password_totp',
  mailboxes: () => [],
  loadingMail: false
})
const emit = defineEmits<{
  'update:modelValue': [value: string]
  'update:concurrency': [value: number | string]
}>()
const { t } = useI18n()
const isEmailLogin = computed(() => props.loginMethod === 'email_otp')
const parsed = computed(() => {
  if (!isEmailLogin.value) return parseOpenAILoginCredentialBatch(props.modelValue)
  const result = parseOpenAILoginEmailBatch(props.modelValue)
  if (!requiresMailboxCredentials(props.providerType) || props.loadingMail) return result
  const mailboxes = props.mailboxes.filter(mailbox => isLoginMailboxEligible(mailbox, props.providerType))
  const errors: Array<{ line: number; reason: string }> = [...result.errors]
  const rows = result.rows.flatMap(row => {
    const mailbox = matchLoginMailbox(mailboxes, row.email)
    if (mailbox) return [{ ...row, mailbox_id: mailbox.id }]
    errors.push({ line: row.line, reason: 'mailbox' })
    return []
  })
  return { rows, previews: rows.map(({ line, email }) => ({ line, email })), errors }
})
const count = computed(() => parsed.value.previews.length)
const valid = computed(() => count.value > 0 && parsed.value.errors.length === 0 && (!isEmailLogin.value || !props.loadingMail))
const resolvedMaxConcurrency = computed(() => {
  const numeric = Number(props.maxConcurrency)
  return Number.isFinite(numeric) ? Math.max(1, Math.trunc(numeric)) : 50
})
const normalizeConcurrency = (value: number | string | undefined, fallback: number) => {
  const numeric = Number(value)
  const candidate = Number.isFinite(numeric) ? Math.trunc(numeric) : fallback
  return Math.max(1, Math.min(resolvedMaxConcurrency.value, candidate))
}
const resolvedDefaultConcurrency = computed(() => normalizeConcurrency(props.defaultConcurrency, 5))
const clampConcurrencyInput = () => {
  const concurrency = normalizeConcurrency(props.concurrency, resolvedDefaultConcurrency.value)
  emit('update:concurrency', concurrency)
  return concurrency
}
const getSubmission = () => {
  if (!valid.value) return null
  return {
    rows: parsed.value.rows.map(row => ({ ...row })),
    concurrency: clampConcurrencyInput()
  }
}

defineExpose({ count, valid, getSubmission })
</script>
