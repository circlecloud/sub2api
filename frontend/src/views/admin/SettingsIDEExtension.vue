<template>
  <div class="space-y-6">
    <div class="card">
      <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
        <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
          {{ t('admin.settings.ideExtension.title') }}
        </h2>
        <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
          {{ t('admin.settings.ideExtension.description') }}
        </p>
      </div>

      <div v-if="loading" class="flex items-center justify-center py-12">
        <div
          class="h-8 w-8 animate-spin rounded-full border-b-2 border-primary-600"
        ></div>
      </div>

      <div v-else class="space-y-6 p-6">
        <div class="rounded-lg border border-sky-200 bg-sky-50 p-4 text-sm leading-6 text-sky-800 dark:border-sky-800 dark:bg-sky-900/20 dark:text-sky-200">
          {{ t('admin.settings.ideExtension.eventUserAgentKeywordsNotice') }}
        </div>

        <div>
          <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
            {{ t('admin.settings.ideExtension.eventUserAgentKeywords') }}
          </label>
          <div class="rounded-lg border border-gray-300 bg-white p-2 dark:border-dark-500 dark:bg-dark-700">
            <div class="flex flex-wrap items-center gap-2">
              <span
                v-for="(keyword, index) in eventUserAgentKeywords"
                :key="`${keyword}-${index}`"
                class="inline-flex items-center gap-1 rounded-full bg-sky-50 px-2.5 py-1 text-xs font-medium text-sky-700 ring-1 ring-inset ring-sky-200 dark:bg-sky-900/30 dark:text-sky-200 dark:ring-sky-700/60"
                data-testid="ide-extension-event-user-agent-keyword-tag"
              >
                <span data-testid="ide-extension-event-user-agent-keyword-tag-value">{{ keyword }}</span>
                <button
                  type="button"
                  class="rounded-full px-1 text-sky-500 hover:bg-sky-100 hover:text-sky-700 disabled:cursor-not-allowed disabled:opacity-50 dark:text-sky-300 dark:hover:bg-sky-800/70 dark:hover:text-white"
                  :aria-label="`${t('admin.settings.ideExtension.removeKeyword')} ${keyword}`"
                  :disabled="saving"
                  data-testid="ide-extension-event-user-agent-keyword-tag-remove"
                  @click="removeEventUserAgentKeyword(index)"
                >
                  ×
                </button>
              </span>

              <div class="flex min-w-[180px] flex-1 items-center rounded border border-transparent px-2 py-1 focus-within:border-primary-300 dark:focus-within:border-primary-700">
                <input
                  v-model="eventUserAgentKeywordDraft"
                  type="text"
                  class="w-full bg-transparent text-sm font-mono text-gray-900 outline-none placeholder:text-gray-400 dark:text-white dark:placeholder:text-gray-500"
                  data-testid="ide-extension-event-user-agent-keywords-input"
                  :disabled="saving"
                  data-lpignore="true"
                  data-1p-ignore="true"
                  :placeholder="t('admin.settings.ideExtension.eventUserAgentKeywordsPlaceholder')"
                  @keydown="handleEventUserAgentKeywordKeydown"
                  @paste="handleEventUserAgentKeywordPaste"
                  @blur="commitEventUserAgentKeywordDraft"
                />
              </div>
            </div>
          </div>
          <p class="mt-1.5 text-xs leading-5 text-gray-500 dark:text-gray-400">
            {{ t('admin.settings.ideExtension.eventUserAgentKeywordsHint') }}
          </p>
        </div>

        <div class="flex items-center justify-between gap-4">
          <div>
            <label id="ide-extension-block-upstream-events-label" class="text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.ideExtension.blockUpstreamEvents') }}
            </label>
            <p id="ide-extension-block-upstream-events-hint" class="mt-0.5 text-xs leading-5 text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.ideExtension.blockUpstreamEventsHint') }}
            </p>
          </div>
          <Toggle
            v-model="blockUpstreamEvents"
            :disabled="saving"
            aria-labelledby="ide-extension-block-upstream-events-label"
            aria-describedby="ide-extension-block-upstream-events-hint"
            class="disabled:cursor-not-allowed disabled:opacity-50"
          />
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api'
import Toggle from '@/components/common/Toggle.vue'
import type { IDEExtensionSettings } from '@/api/admin/settings'
import { useAppStore } from '@/stores'
import { extractApiErrorMessage } from '@/utils/apiError'

const { t } = useI18n()
const appStore = useAppStore()

const loading = ref(true)
const saving = ref(false)
const eventUserAgentKeywords = ref<string[]>([])
const blockUpstreamEvents = ref(false)
const eventUserAgentKeywordDraft = ref('')

const keywordSeparatorKeys = new Set(['Enter', 'Tab', ',', '，'])

function normalizeEventUserAgentKeywords(values: string[]): string[] {
  const seen = new Set<string>()
  const result: string[] = []

  for (const value of values) {
    for (const item of String(value || '').split(/[\n,，]+/)) {
      const keyword = item.trim()
      if (!keyword) {
        continue
      }
      const dedupeKey = keyword.toLowerCase()
      if (seen.has(dedupeKey)) {
        continue
      }
      seen.add(dedupeKey)
      result.push(keyword)
    }
  }

  return result
}

function appendEventUserAgentKeywords(raw: string): boolean {
  const nextKeywords = normalizeEventUserAgentKeywords([
    ...eventUserAgentKeywords.value,
    raw,
  ])
  const changed = nextKeywords.length !== eventUserAgentKeywords.value.length
  eventUserAgentKeywords.value = nextKeywords
  return changed
}

function commitEventUserAgentKeywordDraft() {
  if (!eventUserAgentKeywordDraft.value.trim()) {
    return
  }

  appendEventUserAgentKeywords(eventUserAgentKeywordDraft.value)
  eventUserAgentKeywordDraft.value = ''
}

function removeEventUserAgentKeyword(index: number) {
  eventUserAgentKeywords.value = eventUserAgentKeywords.value.filter((_, itemIndex) => itemIndex !== index)
}

function handleEventUserAgentKeywordKeydown(event: KeyboardEvent) {
  if (event.isComposing || !keywordSeparatorKeys.has(event.key)) {
    return
  }

  if (event.key === 'Tab' && !eventUserAgentKeywordDraft.value.trim()) {
    return
  }

  event.preventDefault()
  commitEventUserAgentKeywordDraft()
}

function handleEventUserAgentKeywordPaste(event: ClipboardEvent) {
  const text = event.clipboardData?.getData('text') || ''
  if (!text.trim()) {
    return
  }

  event.preventDefault()
  if (appendEventUserAgentKeywords(text)) {
    eventUserAgentKeywordDraft.value = ''
  }
}

function applySettings(settings: IDEExtensionSettings) {
  eventUserAgentKeywords.value = normalizeEventUserAgentKeywords(settings.event_user_agent_keywords ?? [])
  blockUpstreamEvents.value = settings.block_upstream_events ?? false
  eventUserAgentKeywordDraft.value = ''
}

async function loadIDEExtensionSettings() {
  loading.value = true
  try {
    const settings = await adminAPI.settings.getIDEExtensionSettings()
    applySettings(settings)
  } catch (error: unknown) {
    appStore.showError(
      extractApiErrorMessage(error, t('admin.settings.ideExtension.loadFailed')),
    )
  } finally {
    loading.value = false
  }
}

async function saveIDEExtensionSettings() {
  commitEventUserAgentKeywordDraft()
  saving.value = true
  try {
    const updated = await adminAPI.settings.updateIDEExtensionSettings({
      event_user_agent_keywords: normalizeEventUserAgentKeywords(eventUserAgentKeywords.value),
      block_upstream_events: blockUpstreamEvents.value,
    })
    applySettings(updated)
    appStore.showSuccess(t('admin.settings.ideExtension.saved'))
  } catch (error: unknown) {
    appStore.showError(
      extractApiErrorMessage(error, t('admin.settings.ideExtension.saveFailed')),
    )
  } finally {
    saving.value = false
  }
}

defineExpose({
  saveIDEExtensionSettings,
})

onMounted(() => {
  loadIDEExtensionSettings()
})
</script>
