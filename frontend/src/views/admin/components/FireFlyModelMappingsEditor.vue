<template>
  <div class="space-y-3">
    <div class="hidden grid-cols-[minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_max-content] gap-3 text-xs font-medium text-gray-500 dark:text-gray-400 md:grid">
      <span>{{ t('admin.settings.firefly.downstreamModelId') }}</span>
      <span>{{ t('admin.settings.firefly.upstreamModelId') }}</span>
      <span>{{ t('admin.settings.firefly.upstreamModelVersion') }}</span>
      <span></span>
    </div>

    <div
      v-for="(mapping, index) in rows"
      :key="index"
      class="grid gap-3 md:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_max-content]"
    >
      <div>
        <label class="mb-1 block text-xs font-medium text-gray-500 dark:text-gray-400 md:hidden">
          {{ t('admin.settings.firefly.downstreamModelId') }}
        </label>
        <input
          :value="mapping.model_id"
          type="text"
          class="input font-mono text-sm"
          :data-testid="`firefly-model-mapping-model-id-${index}`"
          placeholder="gpt-image-2"
          @input="updateField(index, 'model_id', ($event.target as HTMLInputElement).value)"
        />
      </div>

      <div>
        <label class="mb-1 block text-xs font-medium text-gray-500 dark:text-gray-400 md:hidden">
          {{ t('admin.settings.firefly.upstreamModelId') }}
        </label>
        <input
          :value="mapping.upstream_model_id"
          type="text"
          class="input font-mono text-sm"
          :data-testid="`firefly-model-mapping-upstream-model-id-${index}`"
          placeholder="gpt-image"
          @input="updateField(index, 'upstream_model_id', ($event.target as HTMLInputElement).value)"
        />
      </div>

      <div>
        <label class="mb-1 block text-xs font-medium text-gray-500 dark:text-gray-400 md:hidden">
          {{ t('admin.settings.firefly.upstreamModelVersion') }}
        </label>
        <input
          :value="mapping.upstream_model_version"
          type="text"
          class="input font-mono text-sm"
          :data-testid="`firefly-model-mapping-upstream-model-version-${index}`"
          placeholder="2"
          @input="updateField(index, 'upstream_model_version', ($event.target as HTMLInputElement).value)"
        />
      </div>

      <button
        type="button"
        class="inline-flex self-end items-center justify-center gap-1.5 rounded-full border border-red-200 px-3.5 py-2 text-sm font-medium text-red-600 transition-colors hover:bg-red-50 hover:text-red-700 dark:border-red-900/60 dark:text-red-400 dark:hover:bg-red-900/20 dark:hover:text-red-300"
        :data-testid="`firefly-remove-model-mapping-${index}`"
        @click="removeRow(index)"
      >
        <Icon name="trash" size="sm" />
        <span>{{ t('admin.settings.firefly.removeModelMapping') }}</span>
      </button>
    </div>

    <button
      type="button"
      class="inline-flex items-center justify-center gap-1.5 rounded-full border border-primary-200 bg-primary-50 px-4 py-2 text-sm font-medium text-primary-700 transition-colors hover:bg-primary-100 dark:border-primary-900/60 dark:bg-primary-900/20 dark:text-primary-300 dark:hover:bg-primary-900/30"
      data-testid="firefly-add-model-mapping"
      @click="addRow"
    >
      <Icon name="plus" size="sm" />
      <span>{{ t('admin.settings.firefly.addModelMapping') }}</span>
    </button>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import type { FireFlyModelMapping } from '@/api/admin/settings'

const props = defineProps<{
  modelValue: FireFlyModelMapping[]
}>()

const emit = defineEmits<{
  'update:modelValue': [value: FireFlyModelMapping[]]
}>()

const { t } = useI18n()

const emptyMapping = (): FireFlyModelMapping => ({
  model_id: '',
  upstream_model_id: '',
  upstream_model_version: '',
})

const rows = computed(() => props.modelValue.length > 0 ? props.modelValue : [emptyMapping()])

function emitRows(rows: FireFlyModelMapping[]) {
  emit('update:modelValue', rows.length > 0 ? rows : [emptyMapping()])
}

function updateField(index: number, field: keyof FireFlyModelMapping, value: string) {
  const next = rows.value.map((mapping) => ({ ...mapping }))
  next[index] = { ...next[index], [field]: value }
  emitRows(next)
}

function addRow() {
  emitRows([...rows.value.map((mapping) => ({ ...mapping })), emptyMapping()])
}

function removeRow(index: number) {
  const next = rows.value.filter((_, rowIndex) => rowIndex !== index)
  emitRows(next)
}
</script>
