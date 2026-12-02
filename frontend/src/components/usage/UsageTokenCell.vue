<template>
  <div data-testid="usage-token-cell" class="flex items-center gap-2">
    <div class="min-w-0 flex-1 space-y-1.5 text-sm">
      <div v-if="hasMediaCountLine" class="flex flex-wrap items-center gap-3">
        <div v-if="inputFileCount > 0" data-testid="usage-input-file-count" class="inline-flex items-center gap-1">
          <svg
            class="h-4 w-4 text-emerald-500"
            fill="none"
            stroke="currentColor"
            viewBox="0 0 24 24"
            aria-hidden="true"
          >
            <path
              stroke-linecap="round"
              stroke-linejoin="round"
              stroke-width="2"
              d="M7 3h6l5 5v13a2 2 0 01-2 2H7a2 2 0 01-2-2V5a2 2 0 012-2z"
            />
            <path
              stroke-linecap="round"
              stroke-linejoin="round"
              stroke-width="2"
              d="M13 3v6h5M8 13h8M8 17h6"
            />
          </svg>
          <span class="font-medium text-gray-900 dark:text-white">{{ inputFileCount }}{{ t('usage.fileCountUnit') }}</span>
        </div>
        <div v-if="inputImageCount > 0" data-testid="usage-input-image-count" class="inline-flex items-center gap-1">
          <svg
            class="h-4 w-4 text-emerald-500"
            fill="none"
            stroke="currentColor"
            viewBox="0 0 24 24"
            aria-hidden="true"
          >
            <path
              stroke-linecap="round"
              stroke-linejoin="round"
              stroke-width="2"
              d="M4 16l4.586-4.586a2 2 0 012.828 0L16 16m-2-2l1.586-1.586a2 2 0 012.828 0L20 14m-6-6h.01M6 20h12a2 2 0 002-2V6a2 2 0 00-2-2H6a2 2 0 00-2 2v12a2 2 0 002 2z"
            />
          </svg>
          <span class="font-medium text-gray-900 dark:text-white">{{ inputImageCount }}{{ t('usage.imageUnit') }}</span>
        </div>
        <div v-if="outputImageCount > 0" data-testid="usage-output-image-count" class="inline-flex items-center gap-1.5">
          <svg
            class="h-4 w-4 text-indigo-500"
            fill="none"
            stroke="currentColor"
            viewBox="0 0 24 24"
            aria-hidden="true"
          >
            <path
              stroke-linecap="round"
              stroke-linejoin="round"
              stroke-width="2"
              d="M4 16l4.586-4.586a2 2 0 012.828 0L16 16m-2-2l1.586-1.586a2 2 0 012.828 0L20 14m-6-6h.01M6 20h12a2 2 0 002-2V6a2 2 0 00-2-2H6a2 2 0 00-2 2v12a2 2 0 002 2z"
            />
          </svg>
          <span class="font-medium text-gray-900 dark:text-white">{{ outputImageCount }}{{ t('usage.imageUnit') }}</span>
          <span class="text-gray-400">({{ displayImageSize }})</span>
        </div>
      </div>

      <div class="flex flex-wrap items-center gap-3">
        <div data-testid="usage-input-tokens" class="inline-flex items-center gap-1">
          <Icon name="arrowDown" size="sm" class="text-emerald-500" />
          <span class="font-medium text-gray-900 dark:text-white">{{ formatInteger(row.input_tokens) }}</span>
        </div>
        <div data-testid="usage-output-tokens" class="inline-flex items-center gap-1">
          <Icon name="arrowUp" size="sm" class="text-violet-500" />
          <span class="font-medium text-gray-900 dark:text-white">{{ formatInteger(row.output_tokens) }}</span>
        </div>
      </div>

      <div
        v-if="hasTokenSupplementLine"
        data-testid="usage-token-cache-line"
        class="flex flex-wrap items-center gap-3"
      >
        <div v-if="row.cache_read_tokens > 0" data-testid="usage-cache-read-tokens" class="inline-flex items-center gap-1">
          <Icon name="inbox" size="sm" class="text-sky-500" />
          <span class="font-medium text-sky-600 dark:text-sky-400">{{ formatCacheTokens(row.cache_read_tokens) }}</span>
        </div>
        <div v-if="hasThinkingTokens" data-testid="usage-thinking-tokens" class="inline-flex items-center gap-1">
          <svg
            class="h-3.5 w-3.5 text-fuchsia-500"
            fill="none"
            stroke="currentColor"
            viewBox="0 0 24 24"
            aria-hidden="true"
          >
            <path
              stroke-linecap="round"
              stroke-linejoin="round"
              stroke-width="1.8"
              d="M8.25 4.5a3 3 0 00-3 3v.25A3.5 3.5 0 003 11v.5a3.5 3.5 0 002.25 3.27V16a3.5 3.5 0 006.25 2.16A3.5 3.5 0 0017.75 16v-1.23A3.5 3.5 0 0020 11.5V11a3.5 3.5 0 00-2.25-3.25V7.5a3 3 0 00-5.25-1.98A3 3 0 008.25 4.5z"
            />
            <path
              stroke-linecap="round"
              stroke-linejoin="round"
              stroke-width="1.8"
              d="M9.25 8.25v8.5M14.75 8.25v8.5M6.75 10.5c1.25 0 2.1.6 2.5 1.5M17.25 10.5c-1.25 0-2.1.6-2.5 1.5"
            />
          </svg>
          <span class="font-medium text-fuchsia-600 dark:text-fuchsia-400">{{ formatInteger(row.thinking_tokens) }}</span>
        </div>
        <div v-if="row.cache_creation_tokens > 0" data-testid="usage-cache-creation-tokens" class="inline-flex items-center gap-1">
          <Icon name="edit" size="sm" class="text-amber-500" />
          <span class="font-medium text-amber-600 dark:text-amber-400">{{ formatCacheTokens(row.cache_creation_tokens) }}</span>
          <span
            v-if="row.cache_creation_1h_tokens > 0"
            class="inline-flex items-center rounded px-1 py-px text-[10px] font-medium leading-tight bg-orange-100 text-orange-600 ring-1 ring-inset ring-orange-200 dark:bg-orange-500/20 dark:text-orange-400 dark:ring-orange-500/30"
          >
            1h
          </span>
          <span
            v-if="(row.cache_creation_12h_tokens ?? 0) > 0"
            class="inline-flex items-center rounded px-1 py-px text-[10px] font-medium leading-tight bg-orange-100 text-orange-600 ring-1 ring-inset ring-orange-200 dark:bg-orange-500/20 dark:text-orange-400 dark:ring-orange-500/30"
          >
            12h
          </span>
          <span
            v-if="row.cache_ttl_overridden"
            :title="t('usage.cacheTtlOverriddenHint')"
            class="inline-flex items-center rounded px-1 py-px text-[10px] font-medium leading-tight bg-rose-100 text-rose-600 ring-1 ring-inset ring-rose-200 dark:bg-rose-500/20 dark:text-rose-400 dark:ring-rose-500/30 cursor-help"
          >
            R
          </span>
        </div>
        <div v-if="hasImageOutputTokens" data-testid="usage-image-output-tokens" class="inline-flex items-center gap-1">
          <svg
            class="h-3.5 w-3.5 text-indigo-500"
            fill="none"
            stroke="currentColor"
            viewBox="0 0 24 24"
            aria-hidden="true"
          >
            <path
              stroke-linecap="round"
              stroke-linejoin="round"
              stroke-width="1.8"
              d="M4 16l4.586-4.586a2 2 0 012.828 0L16 16m-2-2l1.586-1.586a2 2 0 012.828 0L20 14m-6-6h.01M6 20h12a2 2 0 002-2V6a2 2 0 00-2-2H6a2 2 0 00-2 2v12a2 2 0 002 2z"
            />
          </svg>
          <span class="font-medium text-indigo-600 dark:text-indigo-400">{{ formatInteger(row.image_output_tokens) }}</span>
        </div>
      </div>

    </div>

    <div
      data-testid="usage-token-details-trigger"
      class="group relative self-center"
      @mouseenter="showTokenTooltip"
      @mouseleave="hideTokenTooltip"
    >
      <div
        class="flex h-4 w-4 cursor-help items-center justify-center rounded-full bg-gray-100 transition-colors group-hover:bg-blue-100 dark:bg-gray-700 dark:group-hover:bg-blue-900/50"
      >
        <Icon
          name="infoCircle"
          size="xs"
          class="text-gray-400 group-hover:text-blue-500 dark:text-gray-500 dark:group-hover:text-blue-400"
        />
      </div>
    </div>
  </div>

  <Teleport to="body">
    <div
      v-if="tokenTooltipVisible"
      ref="tokenTooltipEl"
      class="fixed z-[9999] pointer-events-none"
      :style="{
        left: tokenTooltipPosition.x + 'px',
        top: tokenTooltipPosition.y + 'px'
      }"
    >
      <div class="w-max max-w-[calc(100vw-1rem)] whitespace-normal rounded-lg border border-gray-700 bg-gray-900 px-3 py-2.5 text-xs text-white shadow-xl dark:border-gray-600 dark:bg-gray-800 sm:whitespace-nowrap [&_span]:whitespace-nowrap">
        <div class="space-y-2">
          <div>
            <div class="mb-1 text-xs font-semibold text-gray-300">{{ t('usage.tokenDetails') }}</div>
            <div class="space-y-1.5">
              <div v-if="inputFileCount > 0" class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.inputFileCount') }}</span>
                <span class="font-medium text-white">{{ formatInteger(inputFileCount) }}</span>
              </div>
              <div v-if="inputImageCount > 0" class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.inputImageCount') }}</span>
                <span class="font-medium text-white">{{ formatInteger(inputImageCount) }}</span>
              </div>
              <div v-if="outputImageCount > 0" class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.outputImageCount') }}</span>
                <span class="font-medium text-white">{{ formatInteger(outputImageCount) }}</span>
              </div>
              <div class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('admin.usage.inputTokens') }}</span>
                <span class="font-medium text-white">{{ formatInteger(row.input_tokens) }}</span>
              </div>
              <div class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('admin.usage.outputTokens') }}</span>
                <span class="font-medium text-white">{{ formatInteger(row.output_tokens) }}</span>
              </div>
              <div v-if="hasThinkingTokens" class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.thinkingTokens') }}</span>
                <span class="font-medium text-white">{{ formatInteger(row.thinking_tokens) }}</span>
              </div>
              <div v-if="isImageRow || row.image_output_tokens > 0" class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.outputTextTokens') }}</span>
                <span class="font-medium text-white">{{ formatInteger(outputTextTokens) }}</span>
              </div>
              <div v-if="isImageRow || row.image_output_tokens > 0" class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.imageOutputTokens') }}</span>
                <span class="font-medium text-white">{{ formatInteger(row.image_output_tokens) }}</span>
              </div>
              <div v-if="hasContextUsagePercentage" class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.contextUsagePercentage') }}</span>
                <span class="font-medium text-white">{{ formatPercentage(row.context_usage_percentage) }}</span>
              </div>
              <div v-if="hasCurrentModelContextWindow" class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.contextWindow') }}</span>
                <span class="font-medium text-white">{{ formatContextWindow(currentModelContextWindow) }}</span>
              </div>
            </div>
          </div>

          <div v-if="hasCacheDetails" class="border-t border-gray-700 pt-1.5">
            <div class="mb-1 text-xs font-semibold text-gray-300">{{ t('usage.cacheDetails') }}</div>
            <div class="space-y-1.5">
              <div v-if="row.cache_read_tokens > 0" class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('admin.usage.cacheReadTokens') }}</span>
                <span class="font-medium text-white">{{ formatInteger(row.cache_read_tokens) }}</span>
              </div>
              <div v-if="row.cache_creation_tokens > 0">
                <template v-if="row.cache_creation_5m_tokens > 0 || row.cache_creation_1h_tokens > 0 || (row.cache_creation_30m_tokens ?? 0) > 0 || (row.cache_creation_12h_tokens ?? 0) > 0">
                  <div v-if="row.cache_creation_5m_tokens > 0" class="flex items-center justify-between gap-4">
                    <span class="text-gray-400 flex items-center gap-1.5">
                      {{ t('admin.usage.cacheCreation5mTokens') }}
                      <span class="inline-flex items-center rounded px-1 py-px text-[10px] font-medium leading-tight bg-amber-500/20 text-amber-400 ring-1 ring-inset ring-amber-500/30">5m</span>
                    </span>
                    <span class="font-medium text-white">{{ formatInteger(row.cache_creation_5m_tokens) }}</span>
                  </div>
                  <div v-if="row.cache_creation_1h_tokens > 0" class="flex items-center justify-between gap-4">
                    <span class="text-gray-400 flex items-center gap-1.5">
                      {{ t('admin.usage.cacheCreation1hTokens') }}
                      <span class="inline-flex items-center rounded px-1 py-px text-[10px] font-medium leading-tight bg-orange-500/20 text-orange-400 ring-1 ring-inset ring-orange-500/30">1h</span>
                    </span>
                    <span class="font-medium text-white">{{ formatInteger(row.cache_creation_1h_tokens) }}</span>
                  </div>
                  <template v-for="bucket in [{ ttl: '30m', tokens: row.cache_creation_30m_tokens ?? 0 }, { ttl: '12h', tokens: row.cache_creation_12h_tokens ?? 0 }]" :key="bucket.ttl">
                    <div v-if="bucket.tokens > 0" class="flex items-center justify-between gap-4">
                      <span class="text-gray-400 flex items-center gap-1.5">
                        {{ t('admin.usage.cacheCreationTokens') }}
                        <span class="inline-flex items-center rounded px-1 py-px text-[10px] font-medium leading-tight bg-amber-500/20 text-amber-400 ring-1 ring-inset ring-amber-500/30">{{ bucket.ttl }}</span>
                      </span>
                      <span class="font-medium text-white">{{ formatInteger(bucket.tokens) }}</span>
                    </div>
                  </template>
                </template>
                <div v-else class="flex items-center justify-between gap-4">
                  <span class="text-gray-400">{{ t('admin.usage.cacheCreationTokens') }}</span>
                  <span class="font-medium text-white">{{ formatInteger(row.cache_creation_tokens) }}</span>
                </div>
              </div>
              <div v-if="row.cache_ttl_overridden" class="flex items-center justify-between gap-4">
                <span class="text-gray-400 flex items-center gap-1.5">
                  {{ t('usage.cacheTtlOverriddenLabel') }}
                  <span class="inline-flex items-center rounded px-1 py-px text-[10px] font-medium leading-tight bg-rose-500/20 text-rose-400 ring-1 ring-inset ring-rose-500/30">R-{{ row.cache_creation_1h_tokens > 0 ? '5m' : '1H' }}</span>
                </span>
                <span class="font-medium text-rose-400">{{ row.cache_creation_1h_tokens > 0 ? t('usage.cacheTtlOverridden1h') : t('usage.cacheTtlOverridden5m') }}</span>
              </div>
            </div>
          </div>

          <div class="flex items-center justify-between gap-6 border-t border-gray-700 pt-1.5">
            <span class="text-gray-400">{{ t('usage.totalTokens') }}</span>
            <span class="font-semibold text-blue-400">{{ formatInteger(totalTokens) }}</span>
          </div>
        </div>
        <div
          v-if="tokenTooltipPlacement === 'right'"
          class="absolute right-full top-1/2 h-0 w-0 -translate-y-1/2 border-b-[6px] border-r-[6px] border-t-[6px] border-b-transparent border-r-gray-900 border-t-transparent dark:border-r-gray-800"
        ></div>
        <div
          v-else
          class="absolute left-full top-1/2 h-0 w-0 -translate-y-1/2 border-b-[6px] border-l-[6px] border-t-[6px] border-b-transparent border-l-gray-900 border-t-transparent dark:border-l-gray-800"
        ></div>
      </div>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import Icon from '@/components/icons/Icon.vue'
import { formatCacheTokens } from '@/utils/formatters'
import { getTooltipPosition } from '@/utils/floatingPanel'
import type { SideTooltipPlacement } from '@/utils/floatingTooltip'
import { formatImageBillingSize } from '@/utils/imageUsage'
import type { ImageSizeBreakdown, ImageSizeSource } from '@/types'

interface UsageTokenRow {
  input_tokens: number
  output_tokens: number
  thinking_tokens?: number
  text_output_tokens?: number
  cache_creation_tokens: number
  cache_read_tokens: number
  cache_creation_5m_tokens: number
  cache_creation_1h_tokens: number
  cache_creation_30m_tokens?: number
  cache_creation_12h_tokens?: number
  cache_ttl_overridden: boolean
  image_count: number
  image_input_count?: number
  file_input_count?: number
  image_size: string | null
  image_input_size: string | null
  image_output_size: string | null
  image_size_source: ImageSizeSource | null
  image_size_breakdown: ImageSizeBreakdown | null
  billing_mode?: string | null
  upstream_endpoint?: string | null
  image_output_tokens: number
  context_usage_percentage?: number | null
}

const props = defineProps<{
  row: UsageTokenRow
}>()

const { t } = useI18n()

const tokenTooltipVisible = ref(false)
const tokenTooltipPosition = ref({ x: 0, y: 0 })
const tokenTooltipEl = ref<HTMLElement | null>(null)
const tokenTooltipPlacement = ref<SideTooltipPlacement>('right')

const inputImageCount = computed(() => Math.max(Number(props.row.image_input_count || 0), 0))
const inputFileCount = computed(() => Math.max(Number(props.row.file_input_count || 0), 0))
const outputImageCount = computed(() => Math.max(Number(props.row.image_count || 0), 0))
const isImageRow = computed(() => outputImageCount.value > 0)
const hasMediaCountLine = computed(() => inputFileCount.value > 0 || inputImageCount.value > 0 || outputImageCount.value > 0)
const hasThinkingTokens = computed(() => (props.row.thinking_tokens || 0) > 0)
const hasImageOutputTokens = computed(() => (props.row.image_output_tokens || 0) > 0)
const hasCacheLine = computed(() => (props.row.cache_read_tokens || 0) > 0 || (props.row.cache_creation_tokens || 0) > 0)
const hasTokenSupplementLine = computed(() => hasCacheLine.value || hasThinkingTokens.value || hasImageOutputTokens.value)
const hasCacheDetails = computed(() => hasCacheLine.value || props.row.cache_ttl_overridden)
const outputTextTokens = computed(() => {
  const textOutputTokens = Number(props.row.text_output_tokens)
  if (Number.isFinite(textOutputTokens)) return Math.max(textOutputTokens, 0)
  return Math.max(
    (props.row.output_tokens || 0) -
      (props.row.image_output_tokens || 0) -
      (props.row.thinking_tokens || 0),
    0
  )
})
const displayImageSize = computed(() => formatImageBillingSize(props.row, t))
const hasContextUsagePercentage = computed(() => Number.isFinite(Number(props.row.context_usage_percentage)))
const currentModelContextWindow = computed(() => {
  const percentage = Number(props.row.context_usage_percentage)
  // 上下文总量 = 非缓存输入 + 缓存读取 + 缓存写入（input_tokens 不含缓存部分）。
  const contextTokens =
    Number(props.row.input_tokens || 0) +
    Number(props.row.cache_read_tokens || 0) +
    Number(props.row.cache_creation_tokens || 0)
  if (!Number.isFinite(percentage) || percentage <= 0 || !Number.isFinite(contextTokens) || contextTokens <= 0) return null
  const window = Math.round((contextTokens * 100) / percentage)
  return window > 0 ? window : null
})
const hasCurrentModelContextWindow = computed(() => currentModelContextWindow.value !== null)
const totalTokens = computed(() =>
  (props.row.input_tokens || 0) +
  (props.row.output_tokens || 0) +
  (props.row.cache_creation_tokens || 0) +
  (props.row.cache_read_tokens || 0)
)

const formatInteger = (value: number | null | undefined): string => (value ?? 0).toLocaleString()
const formatPercentage = (value: number | null | undefined): string => {
  const numeric = Number(value)
  if (!Number.isFinite(numeric)) return '-'
  return `${numeric.toLocaleString(undefined, { maximumFractionDigits: 2 })}%`
}
const formatContextWindow = (value: number | null | undefined): string => {
  const numeric = Number(value)
  if (!Number.isFinite(numeric) || numeric <= 0) return '-'
  const base = numeric >= 1_000_000 ? 1_000_000 : 1_000
  const suffix = numeric >= 1_000_000 ? 'M' : 'K'
  const compact = numeric / base
  return `${compact.toLocaleString(undefined, { maximumFractionDigits: 1 })}${suffix}`
}

const showTokenTooltip = async (event: MouseEvent) => {
  const target = event.currentTarget as HTMLElement
  const rect = target.getBoundingClientRect()
  tokenTooltipPosition.value = { x: 0, y: 0 }
  tokenTooltipVisible.value = true
  await nextTick()
  if (!tokenTooltipEl.value) return
  const { width, height } = tokenTooltipEl.value.getBoundingClientRect()
  const { left, top } = getTooltipPosition(
    rect,
    { width, height },
    document.documentElement.clientWidth || window.innerWidth,
    window.innerHeight,
    'right'
  )
  tokenTooltipPosition.value = { x: left, y: top }
  tokenTooltipPlacement.value = left >= rect.right ? 'right' : 'left'
}

const hideTokenTooltip = () => {
  tokenTooltipVisible.value = false
}
</script>
