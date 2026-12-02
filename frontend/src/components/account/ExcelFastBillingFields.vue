<template>
  <section class="space-y-3 pt-4" :class="{ 'border-t border-gray-200 dark:border-dark-700': allowInherit }" data-testid="excel-fast-billing">
    <div class="flex items-center justify-between gap-4">
      <div>
        <label class="input-label mb-0">{{ t('admin.settings.openaiExcel.fastBilling') }}</label>
        <p class="input-hint">{{ t(allowInherit ? 'admin.settings.openaiExcel.fastBillingOverrideHint' : 'admin.settings.openaiExcel.fastBillingHint') }}</p>
      </div>
      <Select v-if="allowInherit" class="w-40 shrink-0" data-testid="excel-fast-billing-mode" :aria-label="t('admin.settings.openaiExcel.fastBilling')" :model-value="mode" :options="modeOptions" @update:model-value="setMode" />
      <Toggle v-else data-testid="excel-fast-billing-enabled" :aria-label="t('admin.settings.openaiExcel.fastBilling')" :model-value="modelValue?.enabled === true" @update:model-value="setMode($event ? 'enabled' : 'disabled')" />
    </div>
    <div v-if="modelValue?.enabled" data-testid="excel-fast-billing-models" class="space-y-2">
      <label class="input-label">{{ t('admin.settings.openaiExcel.fastBillingModels') }}</label>
      <ModelTagInput :models="modelValue.models" :suggested-models="suggestedModels" platform="openai" :placeholder="t('admin.settings.openaiExcel.fastBillingAllModels')" @update:models="updateModels" />
      <p class="input-hint">{{ t('admin.settings.openaiExcel.fastBillingModelsHint') }}</p>
    </div>
  </section>
</template>
<script lang="ts">
export interface ExcelFastBillingConfig {
  enabled: boolean
  models: string[]
}
export function normalizeExcelFastBilling(value: unknown): ExcelFastBillingConfig | null {
  if (!value || typeof value !== 'object') return null
  const config = value as Partial<ExcelFastBillingConfig>
  if (typeof config.enabled !== 'boolean') return null
  return { enabled: config.enabled, models: [...new Set((Array.isArray(config.models) ? config.models : []).filter((model): model is string => typeof model === 'string').map(model => model.trim()).filter(Boolean))] }
}
</script>
<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import Select from '@/components/common/Select.vue'
import Toggle from '@/components/common/Toggle.vue'
import ModelTagInput from '@/components/admin/channel/ModelTagInput.vue'

const props = withDefaults(defineProps<{ modelValue: ExcelFastBillingConfig | null; allowInherit?: boolean; suggestedModels?: string[] }>(), { allowInherit: true, suggestedModels: () => [] })
const emit = defineEmits<{ (e: 'update:modelValue', value: ExcelFastBillingConfig | null): void }>()
const { t } = useI18n()
const mode = computed(() => props.modelValue == null ? 'inherit' : props.modelValue.enabled ? 'enabled' : 'disabled')
const modeOptions = computed(() => [
  { value: 'inherit', label: t('admin.settings.openaiExcel.fastBillingGlobal') },
  { value: 'enabled', label: t('common.enabled') },
  { value: 'disabled', label: t('common.disabled') }
])
function setMode(value: string | number | boolean | null) {
  if (value === 'inherit' && props.allowInherit) emit('update:modelValue', null)
  else if (value === 'enabled' || value === 'disabled') emit('update:modelValue', { enabled: value === 'enabled', models: [...(props.modelValue?.models ?? [])] })
}
function updateModels(models: string[]) {
  emit('update:modelValue', normalizeExcelFastBilling({ enabled: props.modelValue?.enabled === true, models }))
}
</script>
