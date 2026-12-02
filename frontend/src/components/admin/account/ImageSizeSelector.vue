<template>
  <div class="min-w-0 space-y-1.5">
    <label :for="id" class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ label }}</label>
    <input :id="id" v-model="size" type="text" class="input" :placeholder="placeholder" :aria-label="label" :aria-invalid="!valid" :aria-describedby="`${id}-hint`" :disabled="disabled" :data-testid="`${testId}-input`" />
    <div class="grid items-end gap-3" :class="$slots.extra ? 'grid-cols-1 sm:grid-cols-3' : 'grid-cols-2'">
      <div class="min-w-0 space-y-1.5">
        <label :for="`${id}-tier`" class="text-sm text-gray-700 dark:text-gray-300">{{ t('admin.accounts.imageSizeTier') }}</label>
        <Select :id="`${id}-tier`" :model-value="tier" :options="tierOptions" :searchable="false" :wrap-option-labels="true" :aria-label="t('admin.accounts.imageSizeTier')" :disabled="disabled" :data-testid="`${testId}-tier-select`" @update:model-value="selectTier" />
      </div>
      <div class="min-w-0 space-y-1.5">
        <label :for="`${id}-ratio`" class="text-sm text-gray-700 dark:text-gray-300">{{ t('admin.accounts.imageSizeRatio') }}</label>
        <Select :id="`${id}-ratio`" :model-value="ratio" :options="ratioOptions" :searchable="false" :aria-label="t('admin.accounts.imageSizeRatio')" :disabled="disabled" :data-testid="`${testId}-ratio-select`" @update:model-value="selectRatio" />
      </div>
      <slot name="extra" />
    </div>
    <p :id="`${id}-hint`" class="text-xs" :class="valid ? 'text-gray-500 dark:text-gray-400' : 'text-red-500'">{{ hint }}</p>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Select from '@/components/common/Select.vue'
import { imageSizePresets, imageSizeRatios, resolveImageSize, type ImageSizeRatio, type ImageSizeTier } from './imageSizePresets'

defineProps<{ id: string; testId: string; label: string; hint: string; placeholder: string; disabled: boolean; valid: boolean }>()
const size = defineModel<string>({ required: true })
const ratio = ref<ImageSizeRatio>('auto')
const tier = ref<ImageSizeTier>('auto')
const { t } = useI18n()
const ratioOptions = computed(() => [
  { value: 'auto', label: 'auto' },
  ...imageSizeRatios.map(value => ({ value, label: value }))
])
const tierOptions = computed(() => [
  { value: 'auto', label: 'auto' },
  { value: '1K', label: t('admin.accounts.imageSizeTier1K') },
  { value: '2K', label: t('admin.accounts.imageSizeTier2K') },
  { value: '4K', label: t('admin.accounts.imageSizeTier4K') }
])
function selectTier(value: string | number | boolean | null | undefined) {
  tier.value = value as ImageSizeTier
  size.value = resolveImageSize(tier.value, ratio.value)
}
function selectRatio(value: string | number | boolean | null | undefined) {
  ratio.value = value as ImageSizeRatio
  size.value = resolveImageSize(tier.value, ratio.value)
}
// Input remains authoritative; synchronizing helper controls never writes it back.
watch(size, value => {
  if (value === resolveImageSize(tier.value, ratio.value)) return
  tier.value = 'auto'
  ratio.value = 'auto'
  const normalized = value.trim().replace('*', 'x')
  for (const candidate of ['1K', '2K', '4K'] as const) {
    if (normalized === candidate.toLowerCase()) {
      tier.value = candidate
      return
    }
    const index = imageSizePresets[candidate].indexOf(normalized)
    if (index !== -1) {
      tier.value = candidate
      ratio.value = imageSizeRatios[index]!
      return
    }
  }
}, { immediate: true })
</script>
