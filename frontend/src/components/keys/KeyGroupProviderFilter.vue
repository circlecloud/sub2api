<template>
  <fieldset :disabled="disabled">
    <legend class="input-label">{{ t('keys.providerLabel') }}</legend>
    <div class="grid grid-cols-2 gap-2 sm:grid-cols-4">
      <button
        v-for="provider in providers"
        :key="provider.value"
        type="button"
        :name="name"
        :value="provider.value"
        :aria-pressed="modelValue === provider.value"
        :disabled="disabled || (provider.count === 0 && modelValue !== provider.value)"
        :title="provider.count === 0 ? t('common.noGroupsAvailable') : undefined"
        class="relative flex h-full min-w-0 flex-col items-center gap-2 rounded-xl border px-2 py-3 text-center transition-colors focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary-500 disabled:cursor-not-allowed disabled:opacity-40"
        :class="[
          modelValue === provider.value
            ? 'border-primary-500 bg-primary-50/60 ring-1 ring-primary-500 dark:bg-primary-500/10'
            : 'border-gray-200 bg-white dark:border-dark-600 dark:bg-dark-800',
          !disabled && (provider.count > 0 || modelValue === provider.value) && 'hover:border-primary-300 dark:hover:border-primary-700'
        ]"
        @click="selectProvider(provider.value)"
      >
        <span class="flex h-8 items-center justify-center gap-1.5" aria-hidden="true">
          <span
            v-for="platform in KEY_GROUP_PROVIDER_ICONS[provider.value]"
            :key="platform"
            class="flex h-8 w-8 items-center justify-center rounded-lg"
            :class="platformBadgeLightClass(platform)"
          >
            <PlatformIcon :platform="platform" size="lg" />
          </span>
        </span>
        <span class="text-sm font-semibold text-gray-800 dark:text-gray-100">{{ t(`keys.providers.${provider.value}`) }}</span>
        <span
          v-if="modelValue === provider.value"
          class="absolute right-1.5 top-1.5 flex h-4 w-4 items-center justify-center rounded-full bg-primary-500 text-white"
          aria-hidden="true"
        >
          <Icon name="check" size="xs" :stroke-width="3" />
        </span>
      </button>
    </div>
    <p class="mt-2 text-xs leading-5 text-gray-500 dark:text-gray-400" aria-live="polite">
      {{ providers.every((provider) => provider.count === 0) ? t('common.noGroupsAvailable') : t(`keys.providerHints.${modelValue ?? 'all'}`) }}
    </p>
  </fieldset>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Group } from '@/types'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import Icon from '@/components/icons/Icon.vue'
import { platformBadgeLightClass } from '@/utils/platformColors'
import { KEY_GROUP_PROVIDERS, KEY_GROUP_PROVIDER_ICONS, getKeyGroupProvider, isKeyGroupSelectable, type KeyGroupProvider } from '@/utils/keyGroupProviders'

const props = withDefaults(defineProps<{
  modelValue: KeyGroupProvider | null
  groups: Group[]
  disabled?: boolean
  name?: string
}>(), {
  disabled: false,
  name: 'key-provider'
})
const emit = defineEmits<{ 'update:modelValue': [value: KeyGroupProvider | null] }>()
const { t } = useI18n()
const providers = computed(() => KEY_GROUP_PROVIDERS.map((value) => ({
  value,
  count: new Set(props.groups.filter((group) => isKeyGroupSelectable(group) && getKeyGroupProvider(group.platform) === value).map((group) => group.id)).size
})))

const selectProvider = (provider: KeyGroupProvider) => {
  if (props.disabled || (props.modelValue !== provider && !providers.value.some((option) => option.value === provider && option.count > 0))) return
  emit('update:modelValue', props.modelValue === provider ? null : provider)
}
</script>
