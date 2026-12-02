<template>
  <div class="relative">
    <input
      :id="inputId"
      :value="modelValue"
      type="email"
      class="input"
      :data-testid="inputTestId"
      :disabled="disabled"
      :placeholder="placeholder || t(requiresConfiguredMailbox ? 'admin.accounts.openaiLogin.configuredEmailPlaceholder' : 'admin.accounts.openaiLogin.emailPlaceholder')"
      :aria-invalid="requiresConfiguredMailbox && !!modelValue.trim() && !matchedMailbox"
      @focus="openPicker"
      @input="handleInput"
      @keydown.escape="isOpen = false"
    />
    <div
      v-if="isOpen && !disabled"
      class="fixed inset-0 z-[90]"
      data-testid="email-combobox-outside-overlay"
      @pointerdown="isOpen = false"
    />
    <div v-if="isOpen && !disabled" class="absolute z-[100] mt-1 max-h-56 w-full overflow-y-auto rounded-lg border border-gray-200 bg-white py-1 shadow-lg dark:border-dark-700 dark:bg-dark-800">
      <button
        v-for="mailbox in filteredMailboxes"
        :key="mailbox.id"
        type="button"
        class="block w-full px-3 py-2 text-left text-sm text-gray-700 hover:bg-gray-50 dark:text-gray-300 dark:hover:bg-dark-700"
        :data-testid="`${optionTestIdPrefix}${mailbox.id}`"
        @click="selectMailbox(mailbox)"
      >
        <span class="block truncate font-medium">{{ mailbox.email || mailbox.mailbox }}</span>
        <span v-if="mailbox.email && mailbox.mailbox && mailbox.email !== mailbox.mailbox" class="block truncate text-xs text-gray-500 dark:text-gray-400">{{ mailbox.mailbox }}</span>
      </button>
      <div v-if="filteredMailboxes.length === 0" class="px-3 py-2 text-sm text-gray-500 dark:text-gray-400">
        {{ t('admin.accounts.openaiLogin.mailboxNoMatches') }}
      </div>
    </div>
    <p class="input-hint">{{ t(requiresConfiguredMailbox ? 'admin.accounts.openaiLogin.configuredMailboxSearchHint' : 'admin.accounts.openaiLogin.mailboxSearchHint') }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Mailbox, MailProviderType } from '@/api/admin/mailServices'
import { matchLoginMailbox, requiresMailboxCredentials } from '@/utils/mailServices'

const { t } = useI18n()

const props = withDefaults(defineProps<{
  modelValue: string
  selectedMailboxId: number | null
  mailboxes: Mailbox[]
  providerType?: MailProviderType
  disabled?: boolean
  inputId?: string
  inputTestId?: string
  optionTestIdPrefix?: string
  placeholder?: string
}>(), {
  disabled: false,
  providerType: 'inbucket',
  inputTestId: undefined,
  optionTestIdPrefix: 'openai-login-mailbox-option-',
  placeholder: undefined
})

const emit = defineEmits<{
  'update:modelValue': [value: string]
  'update:selectedMailboxId': [value: number | null]
  open: []
}>()

const isOpen = ref(false)

const mailboxEmail = (mailbox: Mailbox) => mailbox.email || mailbox.mailbox || ''

const requiresConfiguredMailbox = computed(() => requiresMailboxCredentials(props.providerType))
const availableMailboxes = computed(() => props.mailboxes.filter(mailbox =>
  !requiresConfiguredMailbox.value || (mailbox.credentials_configured === true && (!mailbox.status || mailbox.status === 'active'))
))
const matchedMailbox = computed(() => matchLoginMailbox(availableMailboxes.value, props.modelValue))

const filteredMailboxes = computed(() => {
  const query = props.modelValue.trim().toLowerCase()
  if (!query) return availableMailboxes.value
  return availableMailboxes.value.filter((mailbox) => {
    const email = (mailbox.email || '').toLowerCase()
    const name = (mailbox.mailbox || '').toLowerCase()
    return email.includes(query) || name.includes(query)
  })
})

const openPicker = () => {
  if (!isOpen.value) {
    emit('open')
  }
  isOpen.value = true
}

const handleInput = (event: Event) => {
  const value = (event.target as HTMLInputElement).value
  emit('update:modelValue', value)
  emit('update:selectedMailboxId', requiresConfiguredMailbox.value ? (matchLoginMailbox(availableMailboxes.value, value)?.id ?? null) : null)
  openPicker()
}

const selectMailbox = (mailbox: Mailbox) => {
  emit('update:modelValue', mailboxEmail(mailbox))
  emit('update:selectedMailboxId', mailbox.id)
  isOpen.value = false
}

</script>
