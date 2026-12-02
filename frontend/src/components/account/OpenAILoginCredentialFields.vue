<template>
  <div class="space-y-3" data-testid="openai-login-credentials">
    <div>
      <label class="input-label">{{ t('admin.accounts.openaiLogin.email') }}</label>
      <input :value="modelValue.email" type="email" autocomplete="off" class="input w-full" data-testid="openai-password-email" :disabled="disabled" @input="update('email', $event)" @paste="pasteCredentials" />
    </div>
    <div>
      <label class="input-label">{{ t('admin.accounts.openaiLogin.passwordTotp.password') }}</label>
      <input :value="modelValue.password" type="password" autocomplete="new-password" class="input w-full" data-testid="openai-password-input" :disabled="disabled" :placeholder="presence?.has_password ? t('admin.accounts.openaiLogin.passwordTotp.saved') : ''" @input="update('password', $event)" />
    </div>
    <div>
      <select :value="modelValue.totp_mode || 'auto'" class="input w-full" data-testid="openai-totp-mode" :disabled="disabled" @change="update('totp_mode', $event)">
        <option value="auto">{{ t('admin.accounts.openaiLogin.passwordTotp.automatic') }}</option>
        <option value="manual">{{ t('admin.accounts.openaiLogin.passwordTotp.manual') }}</option>
      </select>
    </div>
    <div v-if="modelValue.totp_mode !== 'manual'">
      <label class="input-label">{{ t('admin.accounts.openaiLogin.passwordTotp.secret') }}</label>
      <input :value="modelValue.totp_secret" type="password" autocomplete="new-password" class="input w-full" data-testid="openai-totp-secret" :disabled="disabled" :placeholder="presence?.has_totp_secret ? t('admin.accounts.openaiLogin.passwordTotp.saved') : ''" @input="update('totp_secret', $event)" />
    </div>
    <p class="input-hint">{{ t(`admin.accounts.openaiLogin.passwordTotp.${existing ? 'saveExisting' : 'saveNew'}`) }}</p>
    <p class="input-hint">{{ t('admin.accounts.openaiLogin.passwordTotp.storage') }}</p>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { parseOpenAILoginCredentialLine, type OpenAILoginCredentials } from '@/composables/useOpenAILogin'
const props = defineProps<{
  modelValue: OpenAILoginCredentials
  presence?: Record<string, boolean>
  existing?: boolean
  disabled?: boolean
}>()
const emit = defineEmits<{ 'update:modelValue': [value: OpenAILoginCredentials] }>()
const { t } = useI18n()
function fillCredentials(value: string, input: HTMLInputElement): boolean {
  const credentials = parseOpenAILoginCredentialLine(value, ['----', ','])
  if (!credentials) return false
  // Clear the raw DOM value before notifying any consumers of the email field.
  input.value = credentials.email || ''
  emit('update:modelValue', { ...props.modelValue, ...credentials })
  return true
}
function pasteCredentials(event: ClipboardEvent) {
  const value = event.clipboardData?.getData('text')
  if (value && fillCredentials(value, event.target as HTMLInputElement)) event.preventDefault()
}
function update(field: keyof OpenAILoginCredentials, event: Event) {
  const input = event.target as HTMLInputElement
  const value = input.value
  if (field === 'email' && fillCredentials(value, input)) return
  const next = { ...props.modelValue, [field]: value }
  if (field === 'email' && value !== props.modelValue.email) {
    next.password = ''
    next.totp_secret = ''
  }
  emit('update:modelValue', next)
}
</script>
