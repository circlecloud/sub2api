<template>
  <div :class="flat ? '' : 'card overflow-hidden'">
    <div
      v-if="showIpGeoToolbar"
      class="flex items-center justify-end gap-2 border-b border-gray-200 px-4 py-2 dark:border-dark-700"
    >
      <span v-if="pendingIpCount > 0" class="text-xs text-gray-500 dark:text-gray-400">
        {{ t('usage.ipGeo.pending', { count: pendingIpCount }) }}
      </span>
      <button
        type="button"
        class="inline-flex items-center gap-1 rounded px-2 py-1 text-xs font-medium text-primary-600 transition-colors hover:bg-primary-50 disabled:cursor-not-allowed disabled:opacity-50 dark:text-primary-400 dark:hover:bg-primary-900/30"
        :disabled="ipGeoBatchLoading || pendingIpCount === 0"
        @click="handleBatchFetchIpGeo"
      >
        {{ ipGeoBatchLoading ? t('usage.ipGeo.batchFetching') : t('usage.ipGeo.batchFetch') }}
      </button>
    </div>
    <div class="overflow-auto">
      <DataTable
        :columns="columns"
        :data="data"
        :loading="loading"
        :server-side-sort="serverSideSort"
        :default-sort-key="defaultSortKey"
        :default-sort-order="defaultSortOrder"
        @sort="handleSort"
      >
        <template #cell-user="{ row }">
          <div class="text-sm">
            <button
              v-if="row.user?.email"
              class="font-medium text-primary-600 underline decoration-dashed underline-offset-2 transition-colors hover:text-primary-700 dark:text-primary-400 dark:hover:text-primary-300"
              @click="$emit('userClick', row.user_id, row.user?.email)"
              :title="t('admin.usage.clickToViewBalance')"
            >
              {{ row.user.email }}
            </button>
            <span v-else class="font-medium text-gray-900 dark:text-white">-</span>
            <span v-if="row.user?.deleted_at" class="ml-1 inline-flex items-center rounded px-1 py-px text-[10px] font-medium leading-tight bg-rose-100 text-rose-600 ring-1 ring-inset ring-rose-200 dark:bg-rose-500/20 dark:text-rose-400 dark:ring-rose-500/30">
              {{ t('admin.usage.userDeletedBadge') }}
            </span>
            <span class="ml-1 text-gray-500 dark:text-gray-400">#{{ row.user_id }}</span>
          </div>
        </template>

        <template #cell-username="{ row }">
          <span v-if="row.user?.username?.trim()" class="text-sm text-gray-900 dark:text-white">{{ row.user.username.trim() }}</span>
          <span v-else class="text-sm text-gray-400 dark:text-gray-500">-</span>
        </template>

        <template #cell-api_key="{ row }">
          <span class="text-sm text-gray-900 dark:text-white">{{ row.api_key?.name || '-' }}</span>
        </template>

        <template #cell-account="{ row }">
          <span class="text-sm text-gray-900 dark:text-white">{{ row.account?.name || '-' }}</span>
        </template>

        <template #cell-model="{ row }">
          <div class="space-y-0.5 text-xs">
            <div class="flex items-center gap-1">
              <span class="break-all font-medium text-gray-900 dark:text-white">
                {{ row.model_mapping_chain?.includes('→') ? row.model_mapping_chain.split('→')[0] : row.model }}
              </span>
              <span
                v-if="row.upstream_model_mismatch === true && row.upstream_response_model"
                class="inline-flex shrink-0 rounded px-1 py-px text-[10px] font-medium ring-1 ring-inset"
                :class="isLikelyModelVariant(row)
                  ? 'bg-amber-50 text-amber-700 ring-amber-200 dark:bg-amber-500/10 dark:text-amber-300 dark:ring-amber-500/30'
                  : 'bg-orange-50 text-orange-700 ring-orange-200 dark:bg-orange-500/10 dark:text-orange-300 dark:ring-orange-500/30'"
              >
                {{ isLikelyModelVariant(row) ? t('usage.modelVariant') : t('usage.modelMismatch') }}
              </span>
            </div>
            <div v-if="row.model_mapping_chain && row.model_mapping_chain.includes('→')" class="space-y-0.5">
              <div v-for="(step, i) in row.model_mapping_chain.split('→').slice(1)" :key="i"
                   class="break-all text-gray-500 dark:text-gray-400"
                   :style="`padding-left: ${(i + 1) * 0.75}rem`">
                <span class="mr-0.5">↳</span>{{ step }}
              </div>
            </div>
            <div v-else-if="row.upstream_model && row.upstream_model !== row.model" class="break-all text-gray-500 dark:text-gray-400">
              <span class="mr-0.5">↳</span>{{ row.upstream_model }}
            </div>
            <div v-else-if="row.response_model && row.response_model !== row.model" class="break-all text-gray-500 dark:text-gray-400" :title="t('usage.responseModel')">
              <span class="mr-0.5">↳</span>{{ row.response_model }}
            </div>
            <div
              v-if="row.upstream_model_mismatch === true && row.upstream_response_model"
              class="break-all pl-3 text-[11px]"
              :class="isLikelyModelVariant(row) ? 'text-amber-600 dark:text-amber-400' : 'text-orange-600 dark:text-orange-400'"
              :title="modelAuditTitle(row)"
            >
              <span class="mr-1">↳ {{ t('usage.upstreamResponseModel') }}:</span>{{ row.upstream_response_model }}
            </div>
          </div>
        </template>

        <template #cell-reasoning_effort="{ row }">
          <div v-if="hasReasoningEffortMapping(row)" data-testid="reasoning-effort-cell" class="space-y-0.5 text-xs">
            <div class="font-medium text-gray-900 dark:text-white">
              {{ formatReasoningEffort(row.reasoning_effort) }}
            </div>
            <div class="text-gray-500 dark:text-gray-400">
              <span class="mr-0.5">↳</span>{{ formatReasoningEffort(row.upstream_reasoning_effort) }}
            </div>
          </div>
          <span v-else data-testid="reasoning-effort-cell" class="text-sm text-gray-900 dark:text-white">
            {{ formatReasoningEffort(row.reasoning_effort) }}
          </span>
        </template>

        <template #cell-endpoint="{ row }">
          <div class="max-w-[320px] space-y-1 text-xs">
            <div class="break-all text-gray-700 dark:text-gray-300">
              <span class="font-medium text-gray-500 dark:text-gray-400">{{ t('usage.inbound') }}:</span>
              <span class="ml-1">{{ row.inbound_endpoint?.trim() || '-' }}</span>
            </div>
            <div v-if="showUpstreamEndpoint" class="break-all text-gray-700 dark:text-gray-300">
              <span class="font-medium text-gray-500 dark:text-gray-400">{{ t('usage.upstream') }}:</span>
              <span class="ml-1">{{ row.upstream_endpoint?.trim() || '-' }}</span>
            </div>
          </div>
        </template>

        <template #cell-group="{ row }">
          <GroupBadge
            v-if="row.group"
            :name="row.group.name"
            :platform="row.group.platform"
            :subscription-type="row.group.subscription_type"
            :rate-multiplier="row.group.rate_multiplier"
            :show-rate="false"
          />
          <span v-else class="text-sm text-gray-400 dark:text-gray-500">-</span>
        </template>

        <template #cell-routing="{ row }">
          <div class="space-y-1 text-xs text-gray-600 dark:text-gray-300">
            <div v-if="getUsageGroupRouteItems(row).length" class="flex flex-wrap items-center gap-1">
              <template v-for="(group, index) in getUsageGroupRouteItems(row)" :key="`${group.id ?? group.name}-${index}`">
                <GroupBadge
                  data-testid="usage-group-route-badge"
                  :name="group.name"
                  :platform="group.platform"
                  :subscription-type="group.subscription_type"
                  :rate-multiplier="group.rate_multiplier"
                  :show-rate="false"
                />
                <span v-if="index < getUsageGroupRouteItems(row).length - 1" class="text-gray-400 dark:text-gray-500">→</span>
              </template>
            </div>
            <span v-else class="text-sm text-gray-400 dark:text-gray-500">-</span>
            <div v-if="row.multi_group_routing_enabled" class="text-primary-600 dark:text-primary-400">
              {{ t('usage.multiGroupRoutingEnabled') }}
            </div>
            <div v-if="row.current_group_unavailable_reason" class="text-amber-600 dark:text-amber-400" :title="row.current_group_unavailable_reason">
              {{ row.current_group_unavailable_reason }}
            </div>
          </div>
        </template>

        <template #cell-stream="{ row }">
          <div class="flex flex-wrap items-center gap-1">
            <span
              data-testid="usage-type-badge-primary"
              class="inline-flex items-center rounded px-2 py-0.5 text-xs font-medium"
              :class="getRequestTypeBadges(row).primary.className"
            >
              {{ getRequestTypeBadges(row).primary.label }}
            </span>
            <span
              v-if="getRequestTypeBadges(row).secondary"
              data-testid="usage-type-badge-secondary"
              class="inline-flex items-center rounded px-2 py-0.5 text-xs font-medium"
              :class="getRequestTypeBadges(row).secondary?.className"
            >
              {{ getRequestTypeBadges(row).secondary?.label }}
            </span>
            <span
              v-if="row.native_compaction_v2"
              data-testid="native-compaction-badge"
              class="inline-flex items-center rounded bg-teal-100 px-2 py-0.5 text-xs font-medium text-teal-800 dark:bg-teal-900 dark:text-teal-200"
            >
              {{ t('usage.nativeCompactionV2') }}
            </span>
          </div>
        </template>

        <template #cell-billing_mode="{ row }">
          <div data-testid="usage-billing-mode-cell" class="flex flex-wrap items-center gap-1">
            <span
              data-testid="usage-billing-mode-label"
              class="inline-flex items-center rounded px-2 py-0.5 text-xs font-medium"
              :class="getBillingModeBadgeClass(getDisplayBillingMode(row))"
            >
              {{ getBillingModeLabel(getDisplayBillingMode(row), t) }}
            </span>
            <span
              v-if="getUsageServiceTierTagLabel(row.service_tier, t)"
              data-testid="usage-service-tier-tag"
              class="inline-flex items-center rounded px-2 py-0.5 text-xs font-medium"
              :class="normalizeUsageServiceTier(row.service_tier) === 'ultrafast'
                ? 'bg-violet-100 text-violet-800 dark:bg-violet-900/30 dark:text-violet-300'
                : 'bg-cyan-100 text-cyan-800 dark:bg-cyan-900/30 dark:text-cyan-300'"
            >
              {{ getUsageServiceTierTagLabel(row.service_tier, t) }}
            </span>
            <span
              v-if="row.long_context_billing_applied"
              data-testid="usage-long-context-tag"
              class="inline-flex items-center rounded bg-amber-100 px-2 py-0.5 text-xs font-medium text-amber-800 dark:bg-amber-900/30 dark:text-amber-300"
            >
              {{ t('usage.longContext') }}
            </span>
          </div>
        </template>

        <template #cell-billing_source="{ row }">
          <div data-testid="usage-billing-source-cell" class="flex flex-wrap items-center gap-1">
            <span
              data-testid="usage-billing-source-type"
              class="inline-flex items-center rounded px-2 py-0.5 text-xs font-medium"
              :class="row.billing_type === 1
                ? 'bg-violet-100 text-violet-700 dark:bg-violet-900/30 dark:text-violet-300'
                : 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300'"
            >
              {{ t(row.billing_type === 1 ? 'usage.subscriptionSource' : 'usage.balanceSource') }}
            </span>
            <GroupBadge
              v-if="row.billing_type === 1 && getSubscriptionSourceName(row)"
              data-testid="usage-billing-source-group"
              :name="getSubscriptionSourceName(row)"
              :platform="row.subscription?.group?.platform"
              subscription-type="subscription"
              :show-rate="false"
              :title="getSubscriptionSourceName(row)"
              class="min-w-0 max-w-64"
            />
          </div>
        </template>

        <template #cell-tokens="{ row }">
          <UsageTokenCell :row="row" />
        </template>

        <template #cell-cost="{ row }">
          <div data-testid="usage-cost-cell" class="flex items-center gap-1.5 text-sm">
            <div>
              <div class="flex items-center gap-1.5">
                <span class="font-medium text-green-600 dark:text-green-400">${{ effectiveActualCost(row).toFixed(6) }}</span>
                <span
                  v-if="getDisplayBillingMultiplier(row) != null"
                  data-testid="usage-billing-multiplier"
                  class="inline-flex items-center rounded px-1 py-px text-[10px] font-semibold leading-tight bg-amber-100 text-amber-700 ring-1 ring-inset ring-amber-200 dark:bg-amber-500/20 dark:text-amber-300 dark:ring-amber-500/30"
                >x{{ formatUsageBillingMultiplier(getDisplayBillingMultiplier(row)) }}</span>
              </div>
              <div v-if="showAccountBilling && row.account_rate_multiplier != null" class="mt-0.5 text-[11px] text-orange-500 dark:text-orange-400">
                A ${{ accountBilled(row).toFixed(6) }}
              </div>
            </div>
            <!-- Cost Detail Tooltip -->
            <div
              data-testid="usage-cost-tooltip-trigger"
              class="group relative self-center"
              @mouseenter="showTooltip($event, row)"
              @mouseleave="hideTooltip"
            >
              <div class="flex h-4 w-4 cursor-help items-center justify-center rounded-full bg-gray-100 transition-colors group-hover:bg-blue-100 dark:bg-gray-700 dark:group-hover:bg-blue-900/50">
                <Icon name="infoCircle" size="xs" class="text-gray-400 group-hover:text-blue-500 dark:text-gray-500 dark:group-hover:text-blue-400" />
              </div>
            </div>
          </div>
        </template>

        <!-- 首延迟优先 R→T，同步缺失时用 R→B 补位；首字节 R→B、首事件 B→T 保留接口原值；秒输出与悬浮详情的输出速率同源，按输出时长（总耗时减首输出）计算。 -->
        <template #cell-latency="{ row }">
          <div class="flex items-stretch gap-2">
            <span
              data-testid="usage-latency-health"
              class="w-1 shrink-0 rounded-full"
              :class="latencyHealthMs(row) != null
                ? ['bg-gradient-to-b from-40% to-60%', LATENCY_BAR_FROM_CLASSES[initialLatencySeverity(row)], LATENCY_BAR_TO_CLASSES[durationSeverity(normalizeLatencyMs(row.duration_ms) ?? 0)]]
                : LATENCY_BAR_CLASSES[durationSeverity(normalizeLatencyMs(row.duration_ms) ?? 0)]"
              aria-hidden="true"
            ></span>
            <div class="grid grid-cols-[max-content_max-content] items-baseline gap-x-2 gap-y-0.5 text-xs">
              <span class="text-gray-400 dark:text-gray-500" :title="getFirstLatencyHint(row)">{{ t('usage.latencyFirstToken') }}</span>
              <span v-if="getUsageFirstLatency(row).ms != null" data-testid="usage-first-latency" class="font-medium tabular-nums" :class="LATENCY_TEXT_CLASSES[firstTokenSeverity(getUsageFirstLatency(row).ms ?? 0)]" :title="getFirstLatencyHint(row)">{{ formatDuration(getUsageFirstLatency(row).ms) }}</span>
              <span v-else data-testid="usage-first-latency" class="text-gray-400 dark:text-gray-500">-</span>
              <template v-if="normalizeLatencyMs(row.first_byte_ms) != null">
                <span class="text-gray-400 dark:text-gray-500">{{ t('usage.latencyFirstByte') }}</span>
                <span data-testid="usage-first-byte" class="font-medium tabular-nums" :class="LATENCY_TEXT_CLASSES[firstTokenSeverity(normalizeLatencyMs(row.first_byte_ms) ?? 0)]">{{ formatDuration(row.first_byte_ms) }}</span>
              </template>
              <template v-if="normalizeLatencyMs(row.stream_first_event_ms) != null">
                <span class="text-gray-400 dark:text-gray-500">{{ t('usage.latencyFirstEvent') }}</span>
                <span data-testid="usage-first-event" class="font-medium tabular-nums" :class="LATENCY_TEXT_CLASSES[firstTokenSeverity(normalizeLatencyMs(row.stream_first_event_ms) ?? 0)]">{{ formatDuration(row.stream_first_event_ms) }}</span>
              </template>
              <span class="text-gray-400 dark:text-gray-500">{{ t('usage.latencyDuration') }}</span>
              <span class="font-medium tabular-nums" :class="LATENCY_TEXT_CLASSES[durationSeverity(normalizeLatencyMs(row.duration_ms) ?? 0)]">{{ formatDuration(row.duration_ms) }}</span>
              <template v-if="getUsageOutputRate(row) != null">
                <span class="text-gray-400 dark:text-gray-500" :title="t('usage.outputTpsHint')">{{ t('usage.outputTps') }}</span>
                <span data-testid="output-tps" class="font-medium tabular-nums" :class="LATENCY_TEXT_CLASSES[outputTpsSeverity(getUsageOutputRate(row)) ?? 'critical']">{{ formatUsageOutputRate(row) }}</span>
              </template>
            </div>
            <div
              data-testid="usage-latency-tooltip-trigger"
              class="group relative self-center"
              @mouseenter="showLatencyTooltip($event, row)"
              @mouseleave="hideLatencyTooltip"
            >
              <div class="flex h-4 w-4 cursor-help items-center justify-center rounded-full bg-gray-100 transition-colors group-hover:bg-blue-100 dark:bg-gray-700 dark:group-hover:bg-blue-900/50">
                <Icon name="infoCircle" size="xs" class="text-gray-400 group-hover:text-blue-500 dark:text-gray-500 dark:group-hover:text-blue-400" />
              </div>
            </div>
          </div>
        </template>

        <template #cell-created_at="{ value }">
          <span class="text-sm text-gray-600 dark:text-gray-400">{{ formatDateTime(value) }}</span>
        </template>

        <template #cell-request_id="{ row }">
          <div v-if="row.request_id" class="flex max-w-[160px] items-center gap-1.5">
            <span class="truncate font-mono text-xs text-gray-500 dark:text-gray-400" :title="row.request_id">
              {{ row.request_id }}
            </span>
            <button
              type="button"
              class="shrink-0 rounded p-0.5 text-gray-400 transition-colors hover:bg-gray-100 hover:text-gray-600 dark:hover:bg-dark-700 dark:hover:text-gray-300"
              :class="copiedRequestId === row.request_id ? 'text-green-500 hover:text-green-500' : ''"
              :title="copiedRequestId === row.request_id ? t('keys.copied') : t('keys.copyToClipboard')"
              @click="copyRequestId(row.request_id)"
            >
              <Icon :name="copiedRequestId === row.request_id ? 'check' : 'copy'" size="sm" class="h-3.5 w-3.5" />
            </button>
          </div>
          <span v-else class="text-sm text-gray-400 dark:text-gray-500">-</span>
        </template>

        <template #cell-user_agent="{ row }">
          <span v-if="row.user_agent" class="text-sm text-gray-600 dark:text-gray-400 block max-w-[320px] truncate" :title="row.user_agent">{{ formatUserAgent(row.user_agent) }}</span>
          <span v-else class="text-sm text-gray-400 dark:text-gray-500">-</span>
        </template>

        <template #cell-ip_address="{ row }">
          <div v-if="row.ip_address">
            <span class="text-sm font-mono text-gray-600 dark:text-gray-400">{{ row.ip_address }}</span>
            <IpGeoCell :ip="row.ip_address" />
          </div>
          <span v-else class="text-sm text-gray-400 dark:text-gray-500">-</span>
        </template>

        <template #empty><EmptyState :message="t('usage.noRecords')" /></template>
      </DataTable>
    </div>
  </div>


  <!-- Latency Tooltip Portal -->
  <Teleport to="body">
    <div
      v-if="latencyTooltipVisible"
      ref="latencyTooltipEl"
      class="fixed z-[9999] pointer-events-none"
      :style="{
        left: latencyTooltipPosition.x + 'px',
        top: latencyTooltipPosition.y + 'px'
      }"
    >
      <div data-testid="usage-latency-tooltip" class="w-max max-w-[calc(100vw-1rem)] whitespace-normal rounded-lg border border-gray-700 bg-gray-900 px-3 py-2.5 text-xs leading-4 text-white shadow-xl dark:border-gray-600 dark:bg-gray-800 sm:whitespace-nowrap [&_span]:whitespace-nowrap">
        <div data-testid="usage-latency-tooltip-title" class="mb-1 text-xs font-semibold text-gray-300">{{ t('usage.latencyDetailTitle') }}</div>
        <div data-testid="usage-latency-details" class="flex min-w-0 flex-col gap-0.5">
          <div
            v-for="item in getLatencyDetailItems(latencyTooltipData)"
            :key="item.key"
            data-testid="usage-latency-detail"
            :data-latency-key="item.key"
            class="flex items-center justify-between gap-2"
            :class="item.key === 'total' ? 'border-t border-gray-700 pt-2 font-semibold' : ''"
          >
            <span :class="item.key === 'total' ? 'text-white' : 'text-gray-400'">{{ item.label }}</span>
            <span class="tabular-nums text-white">{{ item.value == null ? '—' : item.key === 'output-rate' ? formatOutputRate(item.value) : formatDuration(item.value) }}</span>
          </div>
        </div>
        <div
          v-if="latencyTooltipPlacement === 'right'"
          class="absolute right-full top-1/2 h-0 w-0 -translate-y-1/2 border-b-[6px] border-r-[6px] border-t-[6px] border-b-transparent border-r-gray-900 border-t-transparent dark:border-r-gray-800"
        ></div>
        <div
          v-else
          class="absolute left-full top-1/2 h-0 w-0 -translate-y-1/2 border-b-[6px] border-l-[6px] border-t-[6px] border-b-transparent border-l-gray-900 border-t-transparent dark:border-l-gray-800"
        ></div>
      </div>
    </div>
  </Teleport>

  <!-- Cost Tooltip Portal -->
  <Teleport to="body">
    <div
      v-if="tooltipVisible"
      ref="tooltipEl"
      class="fixed z-[9999] pointer-events-none"
      :style="{
        left: tooltipPosition.x + 'px',
        top: tooltipPosition.y + 'px'
      }"
    >
      <div class="w-max max-w-[calc(100vw-1rem)] whitespace-normal rounded-lg border border-gray-700 bg-gray-900 px-3 py-2.5 text-xs text-white shadow-xl dark:border-gray-600 dark:bg-gray-800 sm:whitespace-nowrap [&_span]:whitespace-nowrap">
        <div class="space-y-1.5">
          <!-- Cost Breakdown -->
          <div class="mb-2 border-b border-gray-700 pb-1.5">
            <div class="mb-1 text-xs font-semibold text-gray-300">{{ t('usage.costDetails') }}</div>
            <template v-if="showModelBillingDetails(tooltipData)">
              <div data-testid="usage-model-billing-details">
                <div v-if="tooltipData && tooltipData.input_cost > 0 && textInputTokens(tooltipData) > 0 && tooltipMultipliers.input != null" class="flex items-center justify-between gap-4">
                  <span class="text-gray-400">{{ t('usage.modelInputTokenPrice') }}</span>
                  <span class="font-medium text-sky-300">{{ formatBaseTokenPricePerMillion(tooltipData.input_cost, textInputTokens(tooltipData), tooltipMultipliers.input) }} {{ t('usage.perMillionTokens') }}</span>
                </div>
                <div v-if="tooltipData && tooltipData.output_cost > 0 && textOutputTokens(tooltipData) > 0 && tooltipMultipliers.output != null" class="flex items-center justify-between gap-4">
                  <span class="text-gray-400">{{ t('usage.modelOutputTokenPrice') }}</span>
                  <span class="font-medium text-violet-300">{{ formatBaseTokenPricePerMillion(tooltipData.output_cost, textOutputTokens(tooltipData), tooltipMultipliers.output) }} {{ t('usage.perMillionTokens') }}</span>
                </div>
                <div v-if="tooltipData && tooltipData.cache_creation_cost > 0 && tooltipMultipliers.cacheCreation != null" class="flex items-center justify-between gap-4">
                  <span class="text-gray-400">{{ t('usage.modelCacheCreationPrice') }}</span>
                  <span class="font-medium text-amber-300">{{ formatBaseTokenPricePerMillion(tooltipData.cache_creation_cost, getCacheCreationPriceTokens(tooltipData), tooltipMultipliers.cacheCreation) }} {{ t('usage.perMillionTokens') }}</span>
                </div>
                <div v-if="tooltipData && tooltipData.cache_read_cost > 0 && tooltipMultipliers.cacheRead != null" class="flex items-center justify-between gap-4">
                  <span class="text-gray-400">{{ t('usage.modelCacheReadPrice') }}</span>
                  <span class="font-medium text-sky-300">{{ formatBaseTokenPricePerMillion(tooltipData.cache_read_cost, tooltipData.cache_read_tokens, tooltipMultipliers.cacheRead) }} {{ t('usage.perMillionTokens') }}</span>
                </div>
                <div v-if="tooltipMultipliers.input != null" class="flex items-center justify-between gap-4">
                  <span class="text-gray-400">{{ t('usage.inputBillingMultiplier') }}</span>
                  <span data-testid="usage-input-billing-multiplier" class="font-medium text-blue-400">{{ formatUsageBillingMultiplier(tooltipMultipliers.input) }}x</span>
                </div>
                <div v-if="tooltipMultipliers.output != null" class="flex items-center justify-between gap-4">
                  <span class="text-gray-400">{{ t('usage.outputBillingMultiplier') }}</span>
                  <span data-testid="usage-output-billing-multiplier" class="font-medium text-blue-400">{{ formatUsageBillingMultiplier(tooltipMultipliers.output) }}x</span>
                </div>
                <div v-if="tooltipMultipliers.cacheCreation != null && (tooltipIsUltrafast || (tooltipData?.cache_creation_cost ?? 0) > 0)" class="flex items-center justify-between gap-4">
                  <span class="text-gray-400">{{ t('usage.cacheCreationBillingMultiplier') }}</span>
                  <span data-testid="usage-cache-creation-billing-multiplier" class="font-medium text-blue-400">{{ formatUsageBillingMultiplier(tooltipMultipliers.cacheCreation) }}x</span>
                </div>
                <div v-if="tooltipMultipliers.cacheRead != null && (tooltipIsUltrafast || (tooltipData?.cache_read_cost ?? 0) > 0)" class="flex items-center justify-between gap-4">
                  <span class="text-gray-400">{{ t('usage.cacheReadBillingMultiplier') }}</span>
                  <span data-testid="usage-cache-read-billing-multiplier" class="font-medium text-blue-400">{{ formatUsageBillingMultiplier(tooltipMultipliers.cacheRead) }}x</span>
                </div>
              </div>
              <div data-testid="usage-model-billing-divider" class="my-1.5 border-t border-gray-700"></div>
            </template>
            <div v-if="tooltipData && tooltipData.input_cost > 0" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('admin.usage.inputCost') }}</span>
              <span class="font-medium text-white">${{ tooltipData.input_cost.toFixed(8) }}</span>
            </div>
            <div v-if="tooltipData && hasImageInputCost(tooltipData)" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('usage.imageInputCost') }}</span>
              <span class="font-medium text-fuchsia-300">${{ tooltipData.image_input_cost.toFixed(8) }}</span>
            </div>
            <div v-if="tooltipData && tooltipData.output_cost > 0" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('admin.usage.outputCost') }}</span>
              <span class="font-medium text-white">${{ tooltipData.output_cost.toFixed(8) }}</span>
            </div>
            <div v-if="tooltipData && hasImageOutputCost(tooltipData)" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('usage.imageOutputCost') }}</span>
              <span class="font-medium text-pink-300">${{ tooltipData.image_output_cost.toFixed(8) }}</span>
            </div>
            <!-- Token billing: show unit prices per 1M tokens -->
            <template v-if="tooltipData && !isImageUsage(tooltipData) && (!tooltipData.billing_mode || tooltipData.billing_mode === BILLING_MODE_TOKEN)">
              <div v-if="tooltipData && textInputTokens(tooltipData) > 0" class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.inputTokenPrice') }}</span>
                <span class="font-medium text-sky-300">{{ formatTokenPricePerMillion(tooltipData.input_cost, textInputTokens(tooltipData)) }} {{ t('usage.perMillionTokens') }}</span>
              </div>
              <div v-if="tooltipData && hasImageInputTokens(tooltipData)" class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.imageInputTokenPrice') }}</span>
                <span class="font-medium text-fuchsia-300">{{ formatTokenPricePerMillion(tooltipData.image_input_cost ?? 0, tooltipData.image_input_tokens) }} {{ t('usage.perMillionTokens') }}</span>
              </div>
              <div v-if="tooltipData && tooltipData.output_cost > 0 && textOutputTokens(tooltipData) > 0" class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.outputTokenPrice') }}</span>
                <span class="font-medium text-violet-300">{{ formatTokenPricePerMillion(tooltipData.output_cost, textOutputTokens(tooltipData)) }} {{ t('usage.perMillionTokens') }}</span>
              </div>
              <div v-if="tooltipData && hasImageOutputTokens(tooltipData)" class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.imageOutputTokenPrice') }}</span>
                <span class="font-medium text-pink-300">{{ formatTokenPricePerMillion(tooltipData.image_output_cost ?? 0, tooltipData.image_output_tokens) }} {{ t('usage.perMillionTokens') }}</span>
              </div>
            </template>
            <template v-else-if="tooltipData && isImageUsage(tooltipData)">
              <div class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.imageCount') }}</span>
                <span class="font-medium text-white">{{ tooltipData.image_count }}{{ t('usage.imageUnit') }}</span>
              </div>
              <div class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.imageBillingSize') }}</span>
                <span class="font-medium text-white">{{ formatImageBillingSize(tooltipData, t) }}</span>
              </div>
              <div class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.imageSizeSource') }}</span>
                <span class="font-medium text-white">{{ formatImageSizeSource(tooltipData, t) }}</span>
              </div>
              <div class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.imageInputSize') }}</span>
                <span class="font-medium text-white">{{ formatImageInputSize(tooltipData, t) }}</span>
              </div>
              <div class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.imageOutputSize') }}</span>
                <span class="font-medium text-white">{{ formatImageOutputSize(tooltipData, t) }}</span>
              </div>
              <div v-if="formatImageSizeBreakdown(tooltipData)" class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.imageSizeBreakdown') }}</span>
                <span class="font-medium text-white">{{ formatImageSizeBreakdown(tooltipData) }}</span>
              </div>
              <div class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.imageUnitPrice') }}</span>
                <span class="font-medium text-sky-300">${{ imageUnitPrice(tooltipData).toFixed(8) }}</span>
              </div>
              <div class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.imageTotalPrice') }}</span>
                <span class="font-medium text-white">${{ tooltipData.total_cost?.toFixed(8) || '0.00000000' }}</span>
              </div>
            </template>
            <div v-else class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('usage.unitPrice') }}</span>
              <span class="font-medium text-sky-300">${{ tooltipData?.total_cost?.toFixed(8) || '0.00000000' }}</span>
            </div>
            <div v-if="tooltipData && tooltipData.cache_creation_cost > 0" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('admin.usage.cacheCreationCost') }}</span>
              <span class="font-medium text-white">${{ tooltipData.cache_creation_cost.toFixed(8) }}</span>
            </div>
            <div v-if="tooltipData && tooltipData.cache_creation_cost > 0 && tooltipData.cache_creation_tokens > 0" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('usage.cacheCreationPrice') }}</span>
              <span class="font-medium text-amber-300">{{ formatTokenPricePerMillion(tooltipData.cache_creation_cost, tooltipData.cache_creation_tokens) }} {{ t('usage.perMillionTokens') }}</span>
            </div>
            <div v-if="tooltipData && tooltipData.cache_read_cost > 0" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('admin.usage.cacheReadCost') }}</span>
              <span class="font-medium text-white">${{ tooltipData.cache_read_cost.toFixed(8) }}</span>
            </div>
            <div v-if="tooltipData && tooltipData.cache_read_cost > 0 && tooltipData.cache_read_tokens > 0" class="flex items-center justify-between gap-4">
              <span class="text-gray-400">{{ t('usage.cacheReadPrice') }}</span>
              <span class="font-medium text-sky-300">{{ formatTokenPricePerMillion(tooltipData.cache_read_cost, tooltipData.cache_read_tokens) }} {{ t('usage.perMillionTokens') }}</span>
            </div>
            <template v-if="hasUpstreamUsage(tooltipData)">
              <div class="mt-1.5 border-t border-gray-700 pt-1.5 text-xs font-semibold text-gray-300">{{ t('usage.upstreamUsage') }}</div>
              <div class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.upstreamUsageQuantity') }}</span>
                <span class="font-medium text-white">{{ formatUpstreamUsageQuantity(tooltipData) }}</span>
              </div>
              <div class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.upstreamUsageRate') }}</span>
                <span class="font-medium text-sky-300">{{ formatUpstreamUsageRate(tooltipData) }}</span>
              </div>
              <div class="flex items-center justify-between gap-4">
                <span class="text-gray-400">{{ t('usage.upstreamUsageSource') }}</span>
                <span class="font-medium text-white">{{ formatUpstreamUsageSource(tooltipData) }}</span>
              </div>
            </template>
          </div>
          <!-- Rate and Summary -->
          <div class="flex items-center justify-between gap-6">
            <span class="text-gray-400">{{ t('usage.serviceTier') }}</span>
            <span
              data-testid="usage-service-tier-tooltip"
              class="font-semibold"
              :class="normalizeUsageServiceTier(tooltipData?.service_tier) === 'ultrafast' ? 'text-violet-300' : 'text-cyan-300'"
            >{{ getUsageServiceTierLabel(tooltipData?.service_tier, t) }}</span>
          </div>
          <div class="flex items-center justify-between gap-6">
            <span class="text-gray-400">{{ t('usage.rate') }}</span>
            <span class="font-semibold text-blue-400">{{ formatMultiplier(tooltipData?.rate_multiplier ?? 1) }}x</span>
          </div>
          <div class="flex items-center justify-between gap-6">
            <span class="text-gray-400">{{ t('usage.original') }}</span>
            <span class="font-medium text-white">${{ tooltipData?.total_cost?.toFixed(8) || '0.00000000' }}</span>
          </div>
          <div class="flex items-center justify-between gap-6">
            <span class="text-gray-400">{{ t('usage.userBilled') }}</span>
            <span class="font-semibold text-green-400">${{ tooltipData ? effectiveActualCost(tooltipData).toFixed(8) : '0.00000000' }}</span>
          </div>
          <!-- Account billing (separated from user billing) -->
          <template v-if="showAccountBilling">
            <div class="flex items-center justify-between gap-6 border-t border-gray-700 pt-1.5">
              <span class="text-gray-400">{{ t('usage.accountMultiplier') }}</span>
              <span class="font-semibold text-blue-400">{{ formatMultiplier(tooltipData?.account_rate_multiplier ?? 1) }}x</span>
            </div>
            <div class="flex items-center justify-between gap-6">
              <span class="text-gray-400">{{ t('usage.accountBilled') }}</span>
              <span class="font-semibold text-green-400">
                ${{ accountBilled({
                  total_cost: tooltipData?.total_cost,
                  account_stats_cost: tooltipData?.account_stats_cost,
                  account_rate_multiplier: tooltipData?.account_rate_multiplier,
                }).toFixed(8) }}
              </span>
            </div>
          </template>
        </div>
        <div
          v-if="tooltipPlacement === 'right'"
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
import { isLikelyModelVariant as classifyModelVariant } from '@/utils/modelAudit'
import { computed, nextTick, ref, watch, type Ref } from 'vue'
import { getModelPricing } from '@/api/usage'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { formatDateTime, formatReasoningEffort, reasoningEffortValuesEqual } from '@/utils/format'
import { getTooltipPosition } from '@/utils/floatingPanel'
import { formatMultiplier } from '@/utils/formatters'
import { formatTokenPricePerMillion, formatUsageBillingMultiplier, getUsageCacheCreationTokens, type UsageModelPricing } from '@/utils/usagePricing'
import {
  getUsageBillingMultiplier,
  getUsageBillingMultipliers,
  getUsageServiceTierLabel,
  getUsageServiceTierTagLabel,
  normalizeUsageServiceTier,
} from '@/utils/usageServiceTier'
import { getUsageRequestTypeBadgeParts, resolveUsageRequestType } from '@/utils/usageRequestType'
import {
  LATENCY_BAR_CLASSES,
  LATENCY_BAR_FROM_CLASSES,
  LATENCY_BAR_TO_CLASSES,
  LATENCY_TEXT_CLASSES,
  durationSeverity,
  firstTokenSeverity,
  formatUsageOutputRate,
  getUsageFirstLatency,
  getUsageOutputDuration,
  getUsageOutputRate,
  outputTpsSeverity,
} from '@/utils/latencyHealth'
import { BILLING_MODE_IMAGE, BILLING_MODE_TOKEN, getBillingModeBadgeClass, getBillingModeLabel } from '@/utils/billingMode'
import type { SideTooltipPlacement } from '@/utils/floatingTooltip'
import {
  formatImageBillingSize,
  formatImageInputSize,
  formatImageOutputSize,
  formatImageSizeBreakdown,
  formatImageSizeSource,
  hasImageOutputTokens,
  textOutputTokens,
  hasImageOutputCost,
  hasImageInputTokens,
  textInputTokens,
  hasImageInputCost,
} from '@/utils/imageUsage'
import DataTable from '@/components/common/DataTable.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import IpGeoCell from '@/components/common/IpGeoCell.vue'
import Icon from '@/components/icons/Icon.vue'
import GroupBadge from '@/components/common/GroupBadge.vue'
import UsageTokenCell from '@/components/usage/UsageTokenCell.vue'
import { fetchBatch, getEntry } from '@/utils/ipGeoLookup'
import type { AdminUsageLog, Group, GroupPlatform, SubscriptionType } from '@/types'
import type { Column } from '@/components/common/types'

interface Props {
  data: AdminUsageLog[]
  loading?: boolean
  columns: Column[]
  serverSideSort?: boolean
  defaultSortKey?: string
  defaultSortOrder?: 'asc' | 'desc'
  /** Only the administrator usage page opts into transient State details. */
  showAccountBilling?: boolean
  showUpstreamEndpoint?: boolean
  /** 嵌入统一卡片内使用：去掉自身卡片外观 */
  flat?: boolean
}

const props = withDefaults(defineProps<Props>(), {
  loading: false,
  serverSideSort: false,
  defaultSortKey: '',
  defaultSortOrder: 'asc',
  showAccountBilling: true,
  showUpstreamEndpoint: true,
  flat: false
})
const emit = defineEmits<{
  userClick: [userID: number, email?: string]
  sort: [key: string, order: 'asc' | 'desc']
  ipGeoBatchFailed: []
}>()
const { t } = useI18n()
const appStore = useAppStore()
const copiedRequestId = ref<string | null>(null)
const showAccountBilling = props.showAccountBilling
const showUpstreamEndpoint = props.showUpstreamEndpoint
const ipGeoBatchLoading = ref(false)

const validGroupId = (id: number | null | undefined): number | undefined =>
  typeof id === 'number' && Number.isSafeInteger(id) && id > 0 ? id : undefined

const getSubscriptionSourceName = (row: AdminUsageLog): string => {
  const requestGroupId = validGroupId(row.group_id) ?? validGroupId(row.group?.id)
  const payerGroupId = validGroupId(row.subscription?.group_id) ?? validGroupId(row.subscription?.group?.id)
  if (requestGroupId !== undefined && requestGroupId === payerGroupId) return ''

  return row.subscription_group_name?.trim()
    || row.subscription?.group?.name?.trim()
    || (row.subscription_id ? t('usage.subscriptionFallback', { id: row.subscription_id }) : '')
}

const showIpGeoToolbar = computed(() => props.columns.some((col) => col.key === 'ip_address'))

const hasReasoningEffortMapping = (row: AdminUsageLog): boolean => {
  const requested = row.reasoning_effort?.trim() || ''
  const forwarded = row.upstream_reasoning_effort?.trim() || ''
  return requested !== '' && forwarded !== '' && !reasoningEffortValuesEqual(requested, forwarded)
}

const sentUpstreamModel = (row: AdminUsageLog): string => row.upstream_model?.trim() || row.model?.trim() || ''

const isLikelyModelVariant = (row: AdminUsageLog): boolean =>
  classifyModelVariant(sentUpstreamModel(row), row.upstream_response_model)

const modelAuditTitle = (row: AdminUsageLog): string => [
  `${t('usage.requestedModel')}: ${row.model || '-'}`,
  `${t('usage.sentUpstreamModel')}: ${sentUpstreamModel(row) || '-'}`,
  `${t('usage.upstreamResponseModel')}: ${row.upstream_response_model || '-'}`,
].join('\n')

const currentPageIps = computed(() =>
  Array.from(new Set(props.data.map((row) => row.ip_address).filter((ip): ip is string => Boolean(ip))))
)

const pendingIpCount = computed(() => {
  if (!showIpGeoToolbar.value) return 0
  return currentPageIps.value.filter((ip) => {
    const status = getEntry(ip).status
    return status === 'idle' || status === 'error'
  }).length
})

const handleBatchFetchIpGeo = async () => {
  ipGeoBatchLoading.value = true
  try {
    const ok = await fetchBatch(currentPageIps.value)
    if (!ok) emit('ipGeoBatchFailed')
  } finally {
    ipGeoBatchLoading.value = false
  }
}

const copyRequestId = async (requestId: string) => {
  try {
    await navigator.clipboard.writeText(requestId)
    copiedRequestId.value = requestId
    appStore.showSuccess(t('admin.usage.requestIdCopied'))
    window.setTimeout(() => {
      if (copiedRequestId.value === requestId) copiedRequestId.value = null
    }, 2000)
  } catch {
    appStore.showError(t('common.copyFailed'))
  }
}

const handleSort = (key: string, order: 'asc' | 'desc') => {
  emit('sort', key, order)
}

// Tooltip state - cost
const tooltipVisible = ref(false)
const tooltipPosition = ref({ x: 0, y: 0 })
const tooltipEl = ref<HTMLElement | null>(null)
const tooltipPlacement = ref<SideTooltipPlacement>('right')
const tooltipData = ref<AdminUsageLog | null>(null)

// Tooltip state - latency
const latencyTooltipVisible = ref(false)
const latencyTooltipPosition = ref({ x: 0, y: 0 })
const latencyTooltipEl = ref<HTMLElement | null>(null)
const latencyTooltipPlacement = ref<SideTooltipPlacement>('right')
const latencyTooltipData = ref<AdminUsageLog | null>(null)

const getRequestTypeBadges = (row: AdminUsageLog) => {
  if (resolveUsageRequestType(row) === 'live') {
    return {
      primary: {
        label: t('usage.live'),
        className: 'bg-emerald-100 text-emerald-800 dark:bg-emerald-900 dark:text-emerald-200'
      },
      secondary: null
    }
  }
  const badges = getUsageRequestTypeBadgeParts(row, t)
  if (!showAccountBilling && (row.image_count ?? 0) > 0) {
    return { ...badges, secondary: null }
  }
  return badges
}

const formatUserAgent = (ua: string): string => {
  return ua
}

const normalizeLatencyMs = (ms: number | string | null | undefined): number | null => {
  if (ms == null) return null
  const value = typeof ms === 'number' ? ms : Number(ms)
  return Number.isFinite(value) ? value : null
}

// 超过 1 分钟简化为 "Xm Ys"，免去人工换算（超过 1 小时再进位为 "Xh Ym"）。
const formatDuration = (ms: number | string | null | undefined): string => {
  const value = normalizeLatencyMs(ms)
  if (value == null) return '-'
  if (value < 1000) return `${value}ms`
  if (value < 60_000) return `${(value / 1000).toFixed(2)}s`
  const totalSec = Math.round(value / 1000)
  if (totalSec < 3600) return `${Math.floor(totalSec / 60)}m ${totalSec % 60}s`
  return `${Math.floor(totalSec / 3600)}h ${Math.floor((totalSec % 3600) / 60)}m`
}

// 浮层默认放在图标右侧，放不下时翻到左侧或贴视口边缘（见 getTooltipPosition）
const placeTooltip = async (
  rect: DOMRect,
  tipEl: Ref<HTMLElement | null>,
  position: Ref<{ x: number; y: number }>,
  placement: Ref<SideTooltipPlacement>
) => {
  // 先放在左上角渲染，测量时宽度不受右侧剩余空间挤压
  position.value = { x: 0, y: 0 }
  await nextTick()
  if (!tipEl.value) return
  const { width, height } = tipEl.value.getBoundingClientRect()
  const { left, top } = getTooltipPosition(
    rect,
    { width, height },
    document.documentElement.clientWidth || window.innerWidth,
    window.innerHeight,
    'right'
  )
  position.value = { x: left, y: top }
  placement.value = left >= rect.right ? 'right' : 'left'
}

const formatOutputRate = (rate: number): string => `${rate.toFixed(2)} t/s`

const getFirstLatencyHint = (row: AdminUsageLog): string => {
  const hint = t('usage.latencyFirstTokenHint')
  return getUsageFirstLatency(row).source === 'first_byte'
    ? `${hint} ${t('usage.latencyFirstTokenFallbackHint')}`
    : hint
}

// 同步健康条与首延迟展示值一致；其它请求保留首 Token / 首字节的既有健康分档。
const latencyHealthMs = (row: AdminUsageLog): number | null =>
  resolveUsageRequestType(row) === 'sync'
    ? getUsageFirstLatency(row).ms
    : normalizeLatencyMs(row.first_token_ms) ?? normalizeLatencyMs(row.first_byte_ms)

const initialLatencySeverity = (row: AdminUsageLog) =>
  firstTokenSeverity(latencyHealthMs(row) ?? 0)

const normalizeLatencyDetailMs = (ms: number | string | null | undefined): number | null => {
  if (typeof ms !== 'number' && (typeof ms !== 'string' || ms.trim() === '')) return null
  const value = normalizeLatencyMs(ms)
  return value != null && value >= 0 ? value : null
}

const getLatencyDetailItems = (row: AdminUsageLog | null) => {
  if (!row) return []
  const total = normalizeLatencyDetailMs(row.duration_ms)
  const firstByte = normalizeLatencyDetailMs(row.first_byte_ms)
  const upstream = normalizeLatencyDetailMs(row.upstream_latency_ms)
  const requestDuration = upstream != null && firstByte != null && upstream >= firstByte ? upstream - firstByte : null
  const response = total != null && firstByte != null && total >= firstByte ? total - firstByte : null
  const outputDuration = getUsageOutputDuration(row)
  const outputRate = getUsageOutputRate(row)
  return [
    { key: 'auth', label: t('usage.latencyDetailAuth'), value: normalizeLatencyDetailMs(row.auth_latency_ms) },
    { key: 'routing', label: t('usage.latencyDetailRouting'), value: normalizeLatencyDetailMs(row.routing_latency_ms) },
    { key: 'request-duration', label: t('usage.latencyDetailRequestDuration'), value: requestDuration },
    { key: 'first-byte', label: t('usage.latencyDetailFirstByte'), value: firstByte },
    { key: 'first-event', label: t('usage.latencyDetailFirstEvent'), value: normalizeLatencyDetailMs(row.stream_first_event_ms) },
    { key: 'response', label: t('usage.latencyDetailResponse'), value: response },
    { key: 'output-duration', label: t('usage.latencyOutputDuration'), value: outputDuration },
    { key: 'output-rate', label: t('usage.latencyOutputRate'), value: outputRate },
    { key: 'total', label: t('usage.latencyDetailTotal'), value: total },
  ].filter(item => item.value != null)
}

const imageUnitPrice = (row: AdminUsageLog | null): number => {
  if (!row || row.image_count <= 0) return 0
  const total = row.total_cost ?? 0
  const price = total / row.image_count
  return Number.isFinite(price) ? price : 0
}

const effectiveActualCost = (row: Pick<AdminUsageLog, 'actual_cost' | 'display_actual_cost'>): number => {
  const value = row.display_actual_cost ?? row.actual_cost ?? 0
  return Number.isFinite(value) ? value : 0
}

const accountBilled = (row: {
  total_cost?: number | null
  account_stats_cost?: number | null
  account_rate_multiplier?: number | null
}): number => {
  const base = row.account_stats_cost != null ? row.account_stats_cost : (row.total_cost ?? 0)
  const result = base * (row.account_rate_multiplier ?? 1)
  return Number.isFinite(result) ? result : 0
}

const isImageUsage = (row: Pick<AdminUsageLog, 'billing_mode' | 'image_count'> | null | undefined): boolean => {
  return (row?.image_count ?? 0) > 0 && row?.billing_mode !== BILLING_MODE_TOKEN
}


const getDisplayBillingMode = (row: Pick<AdminUsageLog, 'billing_mode' | 'image_count'> | null | undefined): string | null | undefined => {
  if (isImageUsage(row)) {
    return BILLING_MODE_IMAGE
  }
  return row?.billing_mode
}

type UsageRouteLog = AdminUsageLog & {
  current_group?: Group | null
  group_ids?: number[] | null
  multi_group_routing_enabled?: boolean | null
  current_group_unavailable_reason?: string | null
}

type UsageRouteGroupItem = {
  id: number | null
  name: string
  platform?: GroupPlatform
  subscription_type?: SubscriptionType
  rate_multiplier?: number
}

const normalizeUsageRouteGroup = (group: Group | null | undefined, fallbackId?: number | null): UsageRouteGroupItem | null => {
  if (group) {
    return {
      id: group.id,
      name: group.name,
      platform: group.platform,
      subscription_type: group.subscription_type,
      rate_multiplier: group.rate_multiplier,
    }
  }
  if (fallbackId != null) return { id: fallbackId, name: `#${fallbackId}` }
  return null
}

const getUsageGroupById = (log: UsageRouteLog, groupId: number): UsageRouteGroupItem => {
  if (log.current_group?.id === groupId) return normalizeUsageRouteGroup(log.current_group, groupId)!
  if (log.group?.id === groupId) return normalizeUsageRouteGroup(log.group, groupId)!
  return { id: groupId, name: `#${groupId}` }
}

const getUsageGroupRouteItems = (log: UsageRouteLog): UsageRouteGroupItem[] => {
  if (log.group_ids?.length) {
    return log.group_ids.map((groupId) => getUsageGroupById(log, groupId))
  }

  const currentGroup = normalizeUsageRouteGroup(log.current_group || log.group, log.group_id)
  return currentGroup ? [currentGroup] : []
}

const hasUpstreamUsage = (row: AdminUsageLog | null): boolean => {
  return row?.upstream_usage_quantity != null && !!row.upstream_usage_unit
}

const translateWithFallback = (key: string, fallback: string): string => {
  const translated = t(key)
  return translated === key ? fallback : translated
}

const formatUpstreamUsageQuantity = (row: AdminUsageLog | null): string => {
  const value = row?.upstream_usage_quantity
  return value == null ? '-' : value.toFixed(6)
}

const formatUpstreamUsageUnit = (row: AdminUsageLog | null): string => {
  const unit = row?.upstream_usage_unit
  if (!unit) return '-'
  return translateWithFallback(`usage.upstreamUsageUnits.${unit}`, unit)
}

const formatUpstreamUsageRate = (row: AdminUsageLog | null): string => {
  const value = row?.upstream_usage_usd_per_unit
  if (value == null) return '-'
  // Trim trailing zeros; whole-dollar rates keep two decimals ($1.00, $0.04).
  const formatted = value.toFixed(6).replace(/0+$/, '').replace(/\.$/, '.00')
  return `$${formatted}/${formatUpstreamUsageUnit(row)}`
}

const formatUpstreamUsageSource = (row: AdminUsageLog | null): string => {
  const source = row?.upstream_usage_source
  if (!source) return '-'
  return translateWithFallback(`usage.upstreamUsageSources.${source}`, source)
}

const currentModelPricing = ref<Record<string, UsageModelPricing | null>>({})
let modelPricingRequest = 0

const isUltrafastTokenUsage = (row: AdminUsageLog): boolean =>
  normalizeUsageServiceTier(row.service_tier) === 'ultrafast'
  && !isImageUsage(row)
  && (!row.billing_mode || row.billing_mode === BILLING_MODE_TOKEN)

const getDisplayBillingMultipliers = (row: AdminUsageLog | null) =>
  getUsageBillingMultipliers(row ?? {}, row && isUltrafastTokenUsage(row)
    ? currentModelPricing.value[row.model?.trim()] : null)

const getDisplayBillingMultiplier = (row: AdminUsageLog): number | null => {
  if (normalizeUsageServiceTier(row.service_tier) !== 'ultrafast') {
    return getUsageBillingMultiplier(row.service_tier, row.long_context_billing_applied)
  }
  const input = getDisplayBillingMultipliers(row).input
  return input != null && formatUsageBillingMultiplier(input) === '1' ? null : input
}

const tooltipMultipliers = computed(() => getDisplayBillingMultipliers(tooltipData.value))
const tooltipIsUltrafast = computed(() => normalizeUsageServiceTier(tooltipData.value?.service_tier) === 'ultrafast')

watch(() => props.data, async (rows, _previous, onCleanup) => {
  const request = ++modelPricingRequest
  currentModelPricing.value = {}
  const models = [...new Set(rows.filter(isUltrafastTokenUsage).map(row => row.model?.trim()).filter(Boolean))].slice(0, 100)
  if (models.length === 0) return
  const controller = new AbortController()
  onCleanup(() => controller.abort())
  try {
    const pricing = await getModelPricing(models, { signal: controller.signal })
    if (request === modelPricingRequest && !controller.signal.aborted) currentModelPricing.value = pricing ?? {}
  } catch {
    // Missing reference prices leave the recorded costs unchanged.
  }
}, { immediate: true })

const getCacheCreationPriceTokens = (row: AdminUsageLog): number => {
  if (normalizeUsageServiceTier(row.service_tier) === 'ultrafast') return getUsageCacheCreationTokens(row) ?? 0
  if (Number.isFinite(row.cache_creation_tokens) && row.cache_creation_tokens > 0) {
    return row.cache_creation_tokens
  }
  return [row.cache_creation_5m_tokens, row.cache_creation_1h_tokens]
    .reduce((total, tokens) => total + (Number.isFinite(tokens) && tokens > 0 ? tokens : 0), 0)
}

const formatBaseTokenPricePerMillion = (cost: number, tokens: number, multiplier: number | null): string =>
  multiplier != null && multiplier > 0 ? formatTokenPricePerMillion(cost / multiplier, tokens) : '-'

const showModelBillingDetails = (row: AdminUsageLog | null): boolean => {
  if (!row || isImageUsage(row)) return false
  if (row.billing_mode && row.billing_mode !== BILLING_MODE_TOKEN) return false
  if (normalizeUsageServiceTier(row.service_tier) === 'ultrafast') {
    return Object.values(getDisplayBillingMultipliers(row)).some(multiplier => multiplier != null)
  }
  return getUsageBillingMultiplier(row.service_tier, row.long_context_billing_applied) != null
}

// Cost tooltip functions
const showTooltip = (event: MouseEvent, row: AdminUsageLog) => {
  const target = event.currentTarget as HTMLElement
  const rect = target.getBoundingClientRect()
  tooltipData.value = row
  tooltipVisible.value = true
  placeTooltip(rect, tooltipEl, tooltipPosition, tooltipPlacement)
}

const hideTooltip = () => {
  tooltipVisible.value = false
  tooltipData.value = null
}


const showLatencyTooltip = (event: MouseEvent, row: AdminUsageLog) => {
  const target = event.currentTarget as HTMLElement
  const rect = target.getBoundingClientRect()
  latencyTooltipData.value = row
  latencyTooltipVisible.value = true
  placeTooltip(rect, latencyTooltipEl, latencyTooltipPosition, latencyTooltipPlacement)
}

const hideLatencyTooltip = () => {
  latencyTooltipVisible.value = false
  latencyTooltipData.value = null
}

</script>
