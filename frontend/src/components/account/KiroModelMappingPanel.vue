<template>
  <div class="rounded-lg border border-purple-200 bg-purple-50 p-4 dark:border-purple-700 dark:bg-purple-900/20">
    <div class="mb-4 flex items-start justify-between gap-4">
      <div>
        <h4 class="font-semibold text-purple-900 dark:text-purple-200">
          {{ t('admin.accounts.kiro.modelMappingTitle') }}
        </h4>
        <p class="mt-1 text-sm text-purple-700 dark:text-purple-300">
          {{ t('admin.accounts.kiro.modelMappingDesc') }}
        </p>
      </div>
      <button
        type="button"
        data-testid="kiro-load-default-mapping"
        class="btn btn-secondary text-sm"
        :disabled="loadingDefault"
        @click="loadDefaultMapping"
      >
        <svg
          v-if="loadingDefault"
          class="-ml-1 mr-2 h-4 w-4 animate-spin"
          fill="none"
          viewBox="0 0 24 24"
        >
          <circle class="opacity-25" cx="12" cy="12" r="10" stroke="currentColor" stroke-width="4" />
          <path
            class="opacity-75"
            fill="currentColor"
            d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4zm2 5.291A7.962 7.962 0 014 12H0c0 3.042 1.135 5.824 3 7.938l3-2.647z"
          />
        </svg>
        {{ loadingDefault ? t('common.loading') : t('admin.accounts.kiro.loadDefaultMapping') }}
      </button>
    </div>

    <div v-if="rows.length > 0" class="mb-3 space-y-2">
      <div
        v-for="(row, index) in rows"
        :key="row.id"
        class="flex items-start gap-2"
      >
        <div class="min-w-0 flex-1">
          <input
            :value="row.from"
            type="text"
            class="input w-full font-mono text-sm"
            :class="!isValidWildcardPattern(row.from) ? 'border-red-500 dark:border-red-500' : ''"
            :placeholder="t('admin.accounts.requestModel')"
            @input="updateRow(index, 'from', ($event.target as HTMLInputElement).value)"
          />
          <p v-if="!isValidWildcardPattern(row.from)" class="mt-1 text-xs text-red-500">
            {{ t('admin.accounts.wildcardOnlyAtEnd') }}
          </p>
        </div>
        <span class="mt-2 flex-shrink-0 text-sm text-gray-400" aria-hidden="true">→</span>
        <input
          :value="row.to"
          type="text"
          class="input min-w-0 flex-1 font-mono text-sm"
          :placeholder="t('admin.accounts.actualModel')"
          @input="updateRow(index, 'to', ($event.target as HTMLInputElement).value)"
        />
        <button
          type="button"
          class="rounded-lg px-3 py-2 text-sm font-semibold text-red-500 transition-colors hover:bg-red-50 hover:text-red-600 dark:hover:bg-red-900/20"
          :aria-label="t('common.delete')"
          @click="removeRow(index)"
        >
          ×
        </button>
      </div>
    </div>

    <button
      type="button"
      data-testid="kiro-add-mapping"
      class="w-full rounded-lg border-2 border-dashed border-purple-300 px-4 py-2 text-sm text-purple-700 transition-colors hover:border-purple-400 hover:text-purple-800 dark:border-purple-700 dark:text-purple-300 dark:hover:border-purple-600"
      @click="addRow"
    >
      + {{ t('admin.accounts.addMapping') }}
    </button>
  </div>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { getKiroDefaultModelMapping } from '@/api/admin/accounts'
import { isValidWildcardPattern, type ModelMappingEntry } from '@/composables/useModelWhitelist'

interface MappingRow {
  id: string
  from: string
  to: string
}

// 只编辑非等值映射行；白名单（等值条目）由父组件单独维护并合成 model_mapping。
const props = defineProps<{
  mappings: ModelMappingEntry[]
}>()

const emit = defineEmits<{
  'update:mappings': [value: ModelMappingEntry[]]
  // 默认映射整份交给父组件拆分：等值条目进白名单，非等值条目进映射行。
  'load-default': [value: Record<string, string>]
}>()

const { t } = useI18n()
const appStore = useAppStore()
const loadingDefault = ref(false)
const rows = ref<MappingRow[]>([])
let rowSeq = 0
let pendingEmittedMappingsKey: string | null = null

const nextRowID = () => `kiro-mapping-${++rowSeq}`

const mappingsKey = (mappings: ModelMappingEntry[] | undefined): string =>
  JSON.stringify((mappings ?? []).map(({ from, to }) => [from, to]))

const entriesToRows = (entries: ModelMappingEntry[] | undefined): MappingRow[] =>
  (entries ?? []).map(({ from, to }) => ({ id: nextRowID(), from, to }))

// 仅输出完整且合法的行，草稿行保留在本地 rows 中。
const rowsToEntries = (): ModelMappingEntry[] => {
  const entries: ModelMappingEntry[] = []
  for (const row of rows.value) {
    const from = row.from.trim()
    const to = row.to.trim()
    if (!from || !to) continue
    if (!isValidWildcardPattern(from) || to.includes('*')) continue
    entries.push({ from, to })
  }
  return entries
}

const emitMappings = () => {
  const entries = rowsToEntries()
  const key = mappingsKey(entries)
  if (key === mappingsKey(props.mappings)) return
  pendingEmittedMappingsKey = key
  emit('update:mappings', entries)
}

watch(
  () => props.mappings,
  (mappings) => {
    const key = mappingsKey(mappings)
    if (pendingEmittedMappingsKey === key) {
      pendingEmittedMappingsKey = null
      return
    }
    pendingEmittedMappingsKey = null
    rows.value = entriesToRows(mappings)
  },
  { immediate: true }
)

const addRow = () => {
  rows.value = [...rows.value, { id: nextRowID(), from: '', to: '' }]
}

const removeRow = (index: number) => {
  rows.value = rows.value.filter((_, itemIndex) => itemIndex !== index)
  emitMappings()
}

const updateRow = (index: number, field: 'from' | 'to', value: string) => {
  rows.value = rows.value.map((row, itemIndex) =>
    itemIndex === index ? { ...row, [field]: value } : row
  )
  emitMappings()
}

const loadDefaultMapping = async () => {
  loadingDefault.value = true
  try {
    const mapping = await getKiroDefaultModelMapping()
    emit('load-default', mapping)
    appStore.showSuccess(t('admin.accounts.kiro.mappingLoaded', { count: Object.keys(mapping).length }))
  } catch (err: any) {
    const message = err?.response?.data?.detail || err?.message || t('admin.accounts.kiro.mappingLoadFailed')
    appStore.showError(message)
  } finally {
    loadingDefault.value = false
  }
}
</script>
