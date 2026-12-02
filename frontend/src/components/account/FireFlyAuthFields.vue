<template>
  <div class="space-y-3" data-testid="firefly-auth-fields">
    <div>
      <label class="input-label">{{ t('admin.accounts.firefly.authMode') }}</label>
      <div class="mt-2 grid grid-cols-1 gap-3 sm:grid-cols-2">
        <button v-for="mode in modes" :key="mode" type="button" :disabled="fixed" :aria-pressed="modelValue === mode" :data-testid="`firefly-auth-${mode}`"
          :class="['flex min-w-0 items-start gap-3 break-words rounded-lg border-2 p-3 text-left transition-all', modelValue === mode ? 'border-amber-500 bg-amber-50 dark:bg-amber-900/20' : 'border-gray-200 hover:border-amber-300 dark:border-dark-600 dark:hover:border-amber-700']"
          @click="$emit('update:modelValue', mode)">
          <div :class="['flex h-8 w-8 shrink-0 items-center justify-center rounded-lg', modelValue === mode ? 'bg-amber-500 text-white' : 'bg-gray-100 text-gray-500 dark:bg-dark-600 dark:text-gray-400']"><AdobeExperienceCloudIcon size="sm" /></div>
          <div class="min-w-0 flex-1">
            <span class="block break-words text-sm font-medium text-gray-900 dark:text-white">{{ t(`admin.accounts.firefly.${mode}`) }}</span>
            <span class="text-xs text-gray-500 dark:text-gray-400">{{ t(`admin.accounts.firefly.${mode}Desc`) }}</span>
          </div>
        </button>
      </div>
      <p v-if="fixed" class="input-hint">{{ t('admin.accounts.firefly.modeFixed') }}</p>
    </div>
    <div v-if="modelValue === 'adobe'" class="space-y-2">
      <label class="input-label" for="firefly-cookie">{{ t('admin.accounts.firefly.cookie') }}</label>
      <textarea id="firefly-cookie" :value="cookie" :required="!fixed" autocomplete="off" spellcheck="false" class="input font-mono" rows="3" data-testid="firefly-cookie" @input="$emit('update:cookie', ($event.target as HTMLTextAreaElement).value)" />
      <p class="input-hint">{{ t('admin.accounts.firefly.cookieHint') }}</p>
      <p class="input-hint">{{ t('admin.accounts.firefly.secretHint') }}</p>
      <p v-if="fixed" class="input-hint">{{ t(hasCookie ? 'admin.accounts.firefly.cookiePresent' : 'admin.accounts.firefly.cookieMissing') }} · {{ t('admin.accounts.firefly.replaceHint') }}</p>
    </div>
    <div v-else class="space-y-3 rounded-lg border border-amber-200 bg-amber-50 px-3 py-3 text-xs leading-relaxed text-amber-800 dark:border-amber-800/40 dark:bg-amber-900/20 dark:text-amber-200">
      <p>{{ t('admin.accounts.firefly.hint') }}</p>
      <label class="input-label" for="firefly-count">{{ t('admin.accounts.firefly.anonymousCredentialCount') }}</label>
      <input id="firefly-count" :value="count" type="number" min="1" max="128" step="1" class="input" data-testid="firefly-anonymous-credential-count" @input="$emit('update:count', Number(($event.target as HTMLInputElement).value))" />
      <p class="input-hint">{{ t('admin.accounts.firefly.anonymousCredentialCountHint') }}</p>
    </div>
  </div>
</template>
<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import AdobeExperienceCloudIcon from '@/components/common/AdobeExperienceCloudIcon.vue'
defineProps<{ modelValue: 'anonymous' | 'adobe'; cookie: string; count: number; fixed?: boolean; hasCookie?: boolean }>()
defineEmits<{ 'update:modelValue': [value: 'anonymous' | 'adobe']; 'update:cookie': [value: string]; 'update:count': [value: number] }>()
const { t } = useI18n()
const modes = ['adobe', 'anonymous'] as const
</script>
