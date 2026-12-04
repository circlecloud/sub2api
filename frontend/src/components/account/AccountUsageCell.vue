<template>
  <div :aria-busy="loading || activeQueryLoading">
  <!-- API Key platforms share the same clickable local today-usage summary. -->
  <ApiKeyRecentUsage
    v-if="account.type === 'apikey'"
    :account-id="account.id"
    :refresh-token="manualRefreshToken"
    :today-stats="todayStats"
    :today-stats-loading="todayStatsLoading"
  />
  <div ref="rootRef" v-if="showUsageWindows && usageReadable && !usageInfo?.siwc_parent_unavailable">
    <!-- 有操作的平台在各自的空态中保留原有操作及可见性判断。 -->
    <div
      v-if="showDefaultCachedUsage && account.platform !== 'openai' && account.platform !== 'grok'"
      data-testid="usage-cache-empty"
      class="text-xs text-gray-400"
    >-</div>
    <!-- OpenAI Login accounts: show local account-list usage stats + ChatGPT 免费额度 -->
    <FireFlyAdobeUsage v-else-if="isFireFlyAdobeAccount" :usage="usageInfo?.firefly_adobe" :request-failed="Boolean(error || refreshError)" :loading="loading || activeQueryLoading" :active="account.status === 'active'" @refresh="loadActiveUsage" />
    <template v-else-if="isOpenAILoginAccount">
      <div v-if="usageInfo?.error" class="text-xs text-amber-600 dark:text-amber-400 truncate max-w-[200px]" :title="usageInfo.error">
        {{ usageInfo.error }}
      </div>
      <div v-else-if="todayStats" class="mb-0.5 flex items-center gap-1.5">
        <div class="flex items-center gap-1.5 text-[9px] text-gray-500 dark:text-gray-400">
          <span class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800">
            {{ formatKeyRequests }} req
          </span>
          <span class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800">
            {{ formatKeyTokens }}
          </span>
          <span class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800" :title="t('usage.accountBilled')">
            A ${{ formatKeyCost }}
          </span>
          <span
            v-if="todayStats.user_cost != null"
            class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800"
            :title="t('usage.userBilled')"
          >
            U ${{ formatKeyUserCost }}
          </span>
        </div>
      </div>
      <div
        v-else-if="account.type !== 'apikey' && todayStatsLoading"
        class="mb-0.5 flex items-center gap-1"
      >
        <div class="h-3 w-10 animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
        <div class="h-3 w-8 animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
        <div class="h-3 w-12 animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
      </div>

      <!-- 媒体生成次数与 ChatGPT 剩余额度是不同口径，单独标注避免混淆。 -->
      <div v-if="!usageInfo?.error && openAILoginMediaImageCount != null" class="mb-0.5 flex items-center">
        <span
          data-testid="openai-login-media-image-usage"
          class="rounded bg-violet-100 px-1.5 py-0.5 text-[10px] text-violet-700 dark:bg-violet-900/40 dark:text-violet-300"
        >
          {{ t('admin.accounts.usageWindow.mediaImageGenerated') }}: {{ openAILoginMediaImageCount }} req
        </span>
      </div>

      <!-- ChatGPT 免费额度（image_gen / file_upload） -->
      <!-- 降级错误：优先复用 usageInfo.error 文案 -->
      <div v-if="!usageInfo?.error && hasOpenAILoginFreeQuota" class="flex flex-wrap items-center gap-1">
        <span
          v-for="row in openAILoginFreeQuotaRows"
          :key="row.key"
          class="inline-flex items-center gap-1 rounded bg-gray-100 px-1.5 py-0.5 text-[10px] dark:bg-gray-800"
        >
          <span :class="['font-medium', row.labelClass]">{{ row.label }}</span>
          <span :data-testid="row.testId" :class="['font-semibold', row.valueClass]">{{ row.value }}</span>
        </span>
      </div>
      <div v-else-if="!usageInfo?.error && loading" class="flex items-center gap-1">
        <div class="h-3 w-[44px] animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
        <div class="h-1.5 w-16 animate-pulse rounded-full bg-gray-200 dark:bg-gray-700"></div>
        <div class="h-3 w-[32px] animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
      </div>
      <div v-else-if="!usageInfo?.error" class="flex flex-wrap items-center gap-1">
        <span v-if="showDefaultCachedUsage" data-testid="usage-cache-empty" class="text-xs text-gray-400">-</span>
        <span v-else class="text-[10px] italic text-gray-500 dark:text-gray-400">
          {{ t('admin.accounts.usageWindow.chatgptInitPending') }}
        </span>
      </div>
      <div
        v-if="!usageInfo?.error && (refreshError || error)"
        data-testid="account-usage-refresh-error"
        class="mt-1 max-w-[200px] truncate text-[10px] text-red-600 dark:text-red-400"
        :title="refreshError || error || undefined"
      >
        {{ truncatedRefreshError }}
      </div>
      <OpenAIQuotaResetCell
        :key="openAIResourceKey"
        :account="openAIResourceAccount"
        :source="siwcUsageSource"
        :shadow-id="siwcUsageSource ? account.id : undefined"
        :can-query="siwcUsageSource?.can_query_quota ?? true"
        :reset-count-stale="resetCountStale"
        class="mt-1"
        @account-updated="handleQuotaResetAccountUpdated"
        @resources-updated="(id, refresh) => emit('resources-updated', id, refresh)"
        @reset-count-stale="(id, stale) => emit('reset-count-stale', id, stale)"
      >
        <template #pre-actions>
          <button
            v-if="account.siwc_usage_refreshable !== false"
            type="button"
            data-testid="openai-usage-active-query-button"
            class="inline-flex items-center gap-0.5 rounded px-1.5 py-0.5 text-[10px] font-medium text-blue-600 transition-colors hover:bg-blue-50 disabled:cursor-not-allowed disabled:opacity-50 dark:text-blue-400 dark:hover:bg-blue-900/30"
            :disabled="activeQueryLoading || loading"
            :title="t('admin.accounts.usageWindow.activeQuery')"
            @click="loadActiveUsage"
          >
            <svg
              class="h-2.5 w-2.5"
              :class="{ 'animate-spin': activeQueryLoading }"
              fill="none"
              stroke="currentColor"
              viewBox="0 0 24 24"
            >
              <path
                stroke-linecap="round"
                stroke-linejoin="round"
                stroke-width="2"
                d="M4 4v5h.582m15.356 2A8.001 8.001 0 004.582 9m0 0H9m11 11v-5h-.581m0 0a8.003 8.003 0 01-15.357-2m15.357 2H15"
              />
            </svg>
            {{ t('admin.accounts.usageWindow.activeQuery') }}
          </button>
        </template>
      </OpenAIQuotaResetCell>
    </template>

    <!-- Anthropic OAuth and Setup Token accounts: fetch real usage data -->
    <template
      v-else-if="
        account.platform === 'anthropic' &&
        (account.type === 'oauth' || account.type === 'setup-token')
      "
    >
      <!-- Loading state -->
      <div v-if="loading && !usageInfo" class="space-y-1.5">
        <!-- OAuth: 3 rows, Setup Token: 1 row -->
        <div class="flex items-center gap-1">
          <div class="h-3 w-[44px] animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-1.5 w-16 animate-pulse rounded-full bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-3 w-[32px] animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
        </div>
        <template v-if="account.type === 'oauth'">
          <div class="flex items-center gap-1">
            <div class="h-3 w-[44px] animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
            <div class="h-1.5 w-16 animate-pulse rounded-full bg-gray-200 dark:bg-gray-700"></div>
            <div class="h-3 w-[32px] animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
          </div>
          <div class="flex items-center gap-1">
            <div class="h-3 w-[44px] animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
            <div class="h-1.5 w-16 animate-pulse rounded-full bg-gray-200 dark:bg-gray-700"></div>
            <div class="h-3 w-[32px] animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
          </div>
        </template>
      </div>


      <!-- Usage data -->
      <div v-else-if="usageInfo" class="max-w-[calc(100vw-3rem)] space-y-1 overflow-x-auto md:max-w-none md:overflow-visible">
        <!-- API error (degraded response) -->
        <div v-if="usageInfo.error" class="text-xs text-amber-600 dark:text-amber-400 truncate max-w-[200px]" :title="usageInfo.error">
          {{ usageInfo.error }}
        </div>
        <!-- Shared windows keep separate cumulative statistics; 7d includes prediction and cycle history. -->
        <div v-if="usageInfo.five_hour" data-testid="claude-five-hour-window" class="space-y-1">
          <UsageProgressBar
            label="5h"
            :utilization="usageInfo.five_hour.utilization"
            :resets-at="usageInfo.five_hour.resets_at"
            :window-stats="usageInfo.five_hour.window_stats"
            :estimated-total-cost="estimateWindowTotalCost(usageInfo.five_hour)"
            :show-empty-stats="Boolean(usageInfo.five_hour.window_stats)"
            color="indigo"
          />
        </div>

        <div v-if="usageInfo.seven_day" data-testid="claude-seven-day-window" class="space-y-1">
          <UsageProgressBar
            label="7d"
            :utilization="usageInfo.seven_day.utilization"
            :resets-at="usageInfo.seven_day.resets_at"
            :window-stats="usageInfo.seven_day.window_stats"
            :estimated-total-cost="estimateWindowTotalCost(usageInfo.seven_day)"
            :show-empty-stats="Boolean(usageInfo.seven_day.window_stats)"
            color="emerald"
          />
          <QuotaWindowPrediction
            :progress="usageInfo.seven_day"
            :fallback-window-minutes="10080"
            :sample-max-age-ms="300000"
            :reset-key="claudePredictionResetKey"
            :history-id="`quota-prediction-history-${account.id}-anthropic-7d`"
            current-test-id="claude-seven-day-prediction"
            history-test-id="claude-seven-day-prediction-history"
          />
        </div>

        <!-- 7d Sonnet Window (OAuth only) -->
        <UsageProgressBar
          v-if="usageInfo.seven_day_sonnet"
          label="7d S"
          :utilization="usageInfo.seven_day_sonnet.utilization"
          :resets-at="usageInfo.seven_day_sonnet.resets_at"
          color="purple"
        />

        <!-- 7d Fable Window (7d_oi) -->
        <UsageProgressBar
          v-if="usageInfo.seven_day_fable"
          label="7d F"
          :utilization="usageInfo.seven_day_fable.utilization"
          :resets-at="usageInfo.seven_day_fable.resets_at"
          color="amber"
        />

      </div>

      <!-- No data yet -->
      <div v-else class="space-y-1">
        <div class="text-xs text-gray-400">-</div>
      </div>
      <!--
        One stable instance for every usage state, so a reset-credit query started
        while usage is still loading survives the usage response. The local query
        button shares its row once usage data exists.
      -->
      <ClaudeResetCreditsCell :account="account" class="mt-1" @redeemed="loadActiveUsage">
        <template v-if="usageInfo" #pre-actions>
          <span
            v-if="usageInfo.source === 'passive'"
            class="text-[9px] text-gray-400 dark:text-gray-500 italic"
          >
            {{ t('admin.accounts.usageWindow.passiveSampled') }}
          </span>
          <button
            type="button"
            class="inline-flex items-center gap-0.5 rounded px-1.5 py-0.5 text-[10px] font-medium text-blue-600 hover:bg-blue-50 dark:text-blue-400 dark:hover:bg-blue-900/30 transition-colors disabled:cursor-not-allowed disabled:opacity-50"
            :disabled="activeQueryLoading || loading"
            @click="loadActiveUsage"
          >
            <svg
              class="h-2.5 w-2.5"
              :class="{ 'animate-spin': activeQueryLoading || loading }"
              fill="none"
              stroke="currentColor"
              viewBox="0 0 24 24"
            >
              <path
                stroke-linecap="round"
                stroke-linejoin="round"
                stroke-width="2"
                d="M4 4v5h.582m15.356 2A8.001 8.001 0 004.582 9m0 0H9m11 11v-5h-.581m0 0a8.003 8.003 0 01-15.357-2m15.357 2H15"
              />
            </svg>
            {{ t('admin.accounts.usageWindow.activeQuery') }}
          </button>
        </template>
      </ClaudeResetCreditsCell>
    </template>

    <!-- OpenAI Codex accounts: usage querying remains OAuth-only. -->
    <template v-else-if="account.platform === 'openai' && (account.type === 'oauth' || account.type === 'setup-token')">
      <div
        v-if="error || refreshError || usageInfo?.error || usageInfo?.error_code"
        role="alert"
        class="mb-1 text-[10px] text-amber-700 dark:text-amber-300"
      >
        {{ t(hasOpenAIQuotaObservation
          ? 'admin.accounts.usageWindow.quotaRefreshFailedCached'
          : 'admin.accounts.usageWindow.quotaRefreshFailedUnknown') }}
      </div>
      <div v-if="hasOpenAIUsageFallback" class="max-w-[calc(100vw-3rem)] space-y-1 overflow-x-auto md:max-w-none md:overflow-visible">
        <UsageProgressBar
          v-if="usageInfo?.five_hour"
          :label="openAIWindowLabel(usageInfo.five_hour.window_minutes, '5h')"
          :show-empty-stats="Boolean(usageInfo.five_hour.window_stats)"
          :utilization="usageInfo.five_hour.utilization"
          :utilization-unknown="usageInfo.five_hour.utilization_unknown"
          :resets-at="usageInfo.five_hour.resets_at"
          :window-stats="usageInfo.five_hour.window_stats"
          :show-now-when-idle="true"
          color="indigo"
        />
        <UsageProgressBar
          v-else-if="account.quota_dimension !== 'spark' && (siwcUsageSource || account.parent_account_id == null || account.upstream_protocol === 'excel')"
          label="5h"
          :utilization="0"
          :utilization-unknown="(isSIWC && !siwcUsageSource) || !usageInfo?.seven_day || usageInfo.seven_day.utilization_unknown"
          :show-now-when-idle="true"
          color="indigo"
        />
        <UsageProgressBar
          v-if="usageInfo?.seven_day"
          :label="openAIWindowLabel(usageInfo.seven_day.window_minutes, '7d')"
          :show-empty-stats="Boolean(usageInfo.seven_day.window_stats)"
          :utilization="usageInfo.seven_day.utilization"
          :utilization-unknown="usageInfo.seven_day.utilization_unknown"
          :resets-at="usageInfo.seven_day.resets_at"
          :window-stats="usageInfo.seven_day.window_stats"
          :estimated-total-cost="openAISevenDayEstimatedTotalCost"
          :show-now-when-idle="true"
          color="emerald"
        />
        <QuotaWindowPrediction
          :progress="usageInfo?.seven_day"
          :fallback-window-minutes="10080"
          :usage-updated-at="usageInfo?.updated_at"
          :enabled="hasOpenAIUsageFallback && predictionUsageRefreshKey === openAIUsageRefreshKey"
          :estimate-enabled="!usageInfo?.seven_day?.utilization_unknown"
          :reset-key="account.id"
          :history-id="`quota-prediction-history-${account.id}`"
        />
        <UsageProgressBar
          v-if="usageInfo?.plus_priority"
          :label="t('admin.accounts.usageWindow.chatgptPlusPriority')"
          :utilization="usageInfo.plus_priority.utilization"
          :resets-at="usageInfo.plus_priority.resets_at"
          :window-stats="usageInfo.plus_priority.window_stats"
          color="purple"
        />
      </div>
      <div v-else-if="usageInfo?.error" class="text-xs text-amber-600 dark:text-amber-400 truncate max-w-[200px]" :title="usageInfo.error">
        {{ usageInfo.error }}
      </div>
      <div v-else-if="loading" class="space-y-1.5">
        <div class="flex items-center gap-1">
          <div class="h-3 w-[44px] animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-1.5 w-16 animate-pulse rounded-full bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-3 w-[32px] animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
        </div>
        <div class="flex items-center gap-1">
          <div class="h-3 w-[44px] animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-1.5 w-16 animate-pulse rounded-full bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-3 w-[32px] animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
        </div>
      </div>
      <div v-else :data-testid="showDefaultCachedUsage ? 'usage-cache-empty' : undefined" class="text-xs text-gray-400">-</div>
      <!-- Keep the resource controls mounted across usage loading and snapshot changes. -->
      <OpenAIQuotaResetCell
        v-if="hasOpenAIOAuthUsageQuery"
        :key="openAIResourceKey"
        :account="openAIResourceAccount"
        :usage-credits-snapshot="usageInfo?.openai_credits_snapshot"
        :source="siwcUsageSource"
        :read-only="isSIWC && !siwcUsageSource"
        :shadow-id="siwcUsageSource ? account.id : undefined"
        :can-query="siwcUsageSource?.can_query_quota ?? (!isSIWC || account.siwc_quota_queryable === true)"
        :reset-count-stale="resetCountStale"
        class="mt-1"
        @account-updated="handleQuotaResetAccountUpdated"
        @resources-updated="(id, refresh) => emit('resources-updated', id, refresh)"
        @reset-count-stale="(id, stale) => emit('reset-count-stale', id, stale)"
      >
        <template #pre-actions>
          <button
            v-if="account.siwc_usage_refreshable !== false"
            type="button"
            data-testid="openai-usage-active-query-button"
            class="inline-flex items-center gap-0.5 rounded px-1.5 py-0.5 text-[10px] font-medium text-blue-600 transition-colors hover:bg-blue-50 disabled:cursor-not-allowed disabled:opacity-50 dark:text-blue-400 dark:hover:bg-blue-900/30"
            :disabled="activeQueryLoading || loading"
            :title="hasOpenAIQuotaObservation
              ? `${t('admin.accounts.usageWindow.activeQuery')}\n${t('admin.accounts.usageWindow.quotaObservedAt')} ${usageInfo?.updated_at ? formatDateTime(usageInfo.updated_at) : t('admin.accounts.usageWindow.quotaObservationUnknown')}`
              : t('admin.accounts.usageWindow.activeQuery')"
            @click="loadActiveUsage"
          >
            <svg
              class="h-2.5 w-2.5"
              :class="{ 'animate-spin': activeQueryLoading || loading }"
              fill="none"
              stroke="currentColor"
              viewBox="0 0 24 24"
            >
              <path
                stroke-linecap="round"
                stroke-linejoin="round"
                stroke-width="2"
                d="M4 4v5h.582m15.356 2A8.001 8.001 0 004.582 9m0 0H9m11 11v-5h-.581m0 0a8.003 8.003 0 01-15.357-2m15.357 2H15"
              />
            </svg>
            {{ t('admin.accounts.usageWindow.activeQuery') }}
          </button>
        </template>
      </OpenAIQuotaResetCell>
    </template>

    <!-- Antigravity OAuth accounts: fetch usage from API -->
    <template v-else-if="account.platform === 'antigravity' && account.type === 'oauth'">
      <div v-if="todayStats" data-testid="antigravity-today-stats" class="mb-1 text-[10px] text-gray-500 dark:text-gray-400">
        {{ formatKeyRequests }} req · {{ formatKeyTokens }} ·
        <span :title="t('usage.accountBilled')">A ${{ formatKeyCost }}</span>
        <span v-if="todayStats.user_cost != null" :title="t('usage.userBilled')"> · U ${{ formatKeyUserCost }}</span>
      </div>
      <div v-if="hasIneligibleTiers" class="mb-1 flex items-center">
        <span
          data-testid="antigravity-ineligible-warning"
          class="group relative cursor-help"
          tabindex="0"
          :aria-label="t('admin.accounts.ineligibleWarning')"
          :title="t('admin.accounts.ineligibleWarning')"
        >
          <svg
            class="h-3.5 w-3.5 text-red-500"
            fill="currentColor"
            viewBox="0 0 20 20"
          >
            <path
              fill-rule="evenodd"
              d="M18 10a8 8 0 11-16 0 8 8 0 0116 0zm-7 4a1 1 0 11-2 0 1 1 0 012 0zm-1-9a1 1 0 00-1 1v4a1 1 0 102 0V6a1 1 0 00-1-1z"
              clip-rule="evenodd"
            />
          </svg>
          <span
            class="pointer-events-none absolute left-0 top-full z-50 mt-1 w-80 whitespace-normal break-words rounded bg-gray-900 px-3 py-2 text-xs leading-relaxed text-white opacity-0 shadow-lg transition-opacity group-hover:opacity-100 dark:bg-gray-700"
          >
            {{ t('admin.accounts.ineligibleWarning') }}
          </span>
        </span>
      </div>

      <!-- Forbidden state (403) -->
      <div v-if="isForbidden" class="space-y-1">
        <span
          :class="[
            'inline-block rounded px-1.5 py-0.5 text-[10px] font-medium',
            forbiddenBadgeClass
          ]"
        >
          {{ forbiddenLabel }}
        </span>
        <div v-if="validationURL" class="flex items-center gap-1">
          <a
            :href="validationURL"
            target="_blank"
            rel="noopener noreferrer"
            class="text-[10px] text-blue-600 hover:text-blue-800 hover:underline dark:text-blue-400 dark:hover:text-blue-300"
            :title="t('admin.accounts.openVerification')"
          >
            {{ t('admin.accounts.openVerification') }}
          </a>
          <button
            type="button"
            class="text-[10px] text-gray-500 hover:text-gray-700 dark:text-gray-400 dark:hover:text-gray-200"
            :title="t('admin.accounts.copyLink')"
            @click="copyValidationURL"
          >
            {{ linkCopied ? t('admin.accounts.linkCopied') : t('admin.accounts.copyLink') }}
          </button>
        </div>
      </div>

      <!-- Needs reauth (401) -->
      <div v-else-if="needsReauth" class="space-y-1">
        <span class="inline-block rounded px-1.5 py-0.5 text-[10px] font-medium bg-orange-100 text-orange-700 dark:bg-orange-900/40 dark:text-orange-300">
          {{ t('admin.accounts.needsReauth') }}
        </span>
      </div>

      <!-- Degraded error (non-403, non-401) -->
      <div v-else-if="usageInfo?.error" class="space-y-1">
        <span class="inline-block rounded px-1.5 py-0.5 text-[10px] font-medium bg-amber-100 text-amber-700 dark:bg-amber-900/40 dark:text-amber-300">
          {{ usageErrorLabel }}
        </span>
      </div>

      <!-- Keep existing windows mounted during refresh; the first load still shows a skeleton. -->
      <div
        v-else-if="loading && !antigravityQuotaGroupBars.length && !antigravityModelFallbackBars.length"
        data-testid="antigravity-usage-skeleton"
        class="space-y-1"
      >
        <template v-for="(row, index) in ['model', 'model', 'stats', 'model', 'model', 'model', 'stats']" :key="index">
          <div v-if="row === 'stats'" data-testid="antigravity-stats-skeleton" class="flex items-center gap-1 text-[9px]">
            <div class="h-[calc(1lh+0.25rem)] w-[44px] shrink-0 animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
            <div class="flex items-center gap-1.5">
              <div
                v-for="(width, metric) in ['w-10', 'w-8', 'w-12', 'w-12']"
                :key="metric"
                :class="width"
                class="h-[calc(1lh+0.25rem)] shrink-0 animate-pulse rounded bg-gray-200 dark:bg-gray-700"
              ></div>
            </div>
          </div>
          <div v-else data-testid="antigravity-model-skeleton" class="flex h-5 items-center gap-1">
            <div class="h-5 w-[44px] animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
            <div class="h-1.5 w-16 animate-pulse rounded-full bg-gray-200 dark:bg-gray-700"></div>
            <div class="h-3 w-[32px] animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
          </div>
        </template>
      </div>

      <!-- Each family prefers real quota windows, keeping model fallback for other families. -->
      <div v-else-if="antigravityVisibleQuotaGroupBars.length || antigravityModelFallbackBars.length" class="min-w-0 max-w-full space-y-1">
        <div
          v-for="period in antigravityQuotaPeriods"
          :key="period.key"
          data-testid="antigravity-quota-period"
          :data-window="period.window"
          :data-account-id="account.id"
          class="space-y-1"
          @mouseleave="leaveAntigravitySource(period.key, 'hover')"
          @focusout="leaveAntigravityPeriodFocus($event, period.key)"
          @focusin="focusAntigravityHistory($event, period.key)"
        >
          <div
            v-if="period.window === 'weekly' || antigravityHasVisibleStats(period.active.progress)"
            data-testid="antigravity-period-stats"
            :data-bucket-id="period.active.progress.bucket_id"
            :title="antigravityStatsTitle(period.active)"
            :aria-label="antigravityStatsTitle(period.active)"
            :data-stale="antigravityStatsStale(period.active.progress)"
            :data-sampled-at="antigravitySnapshot(period.active.progress)?.sampledAt"
            class="flex min-w-0 max-w-full items-start overflow-x-auto"
          >
            <UsageWindowStats
              :source-label="period.active.label"
              :window-stats="antigravityWindowStats(period.active.progress)"
              :show-empty-stats="period.window !== '5h'"
            />
          </div>
          <div
            v-for="bar in period.bars"
            :key="bar.key"
            :data-bucket-id="bar.progress.bucket_id"
            :data-active-source="bar.key === period.active.key"
            :data-highlighted="period.interacting && bar.key === period.active.key"
            data-testid="antigravity-quota-window"
            class="rounded"
          >
            <UsageProgressBar
              :label="bar.label"
              :title="bar.title"
              :utilization="antigravitySnapshot(bar.progress)?.utilization ?? bar.progress.utilization"
              :resets-at="bar.progress.resets_at"
              :color="bar.color"
              :label-width="bar.labelWidth"
              truncate-label
              source-selectable
              :source-label="period.window === 'weekly' ? `${bar.title}\n${t('admin.accounts.usageWindow.predictionHistory')}` : bar.title"
              :source-active="period.interacting && bar.key === period.active.key"
              :source-controls="period.window === 'weekly' ? period.predictionId : undefined"
              @source-select="(intent, event) => selectAntigravitySource(period.key, bar.key, intent, event)"
              @source-activate="activateAntigravitySource($event, period.key, bar.key)"
            />
          </div>
          <div
            v-if="period.window === 'weekly'"
            :id="period.predictionId"
            data-testid="antigravity-period-prediction"
            :aria-label="`${period.active.title}\n${t('admin.accounts.usageWindow.predictionHistory')}`"
            role="group"
            tabindex="-1"
            class="max-w-full overflow-x-auto rounded empty:hidden focus:outline-none focus-visible:outline focus-visible:outline-1 focus-visible:-outline-offset-1 focus-visible:outline-gray-500 dark:focus-visible:outline-gray-400"
          >
            <QuotaWindowPrediction
              :source-label="period.active.label"
              :progress="antigravityPredictionProgress(period.active.progress)"
              :enabled="Boolean(period.active.progress.bucket_id?.trim())"
              :estimate-enabled="period.active.progress.window_minutes === 10080"
              :fallback-window-minutes="10080"
              :sample-max-age-ms="Number.POSITIVE_INFINITY"
              respect-history-stats-stale
              :reset-key="period.active.key"
              :history-id="period.active.historyId"
              current-test-id="antigravity-seven-day-prediction"
              history-test-id="antigravity-seven-day-prediction-history"
            />
          </div>
        </div>
        <UsageProgressBar
          v-for="bar in antigravityModelFallbackBars"
          :key="bar.key"
          :label="bar.label"
          :title="bar.title"
          :utilization="bar.usage.utilization"
          precise-percent
          :resets-at="bar.usage.resetTime"
          :color="bar.color"
          label-width="fixed"
          truncate-label
        />
        <div v-if="aiCreditsDisplay" class="mt-1 text-[10px] text-gray-500 dark:text-gray-400">
          💳 {{ t('admin.accounts.aiCreditsBalance') }}: {{ aiCreditsDisplay }}
        </div>
      </div>
      <div v-else-if="aiCreditsDisplay" class="text-[10px] text-gray-500 dark:text-gray-400">
        💳 {{ t('admin.accounts.aiCreditsBalance') }}: {{ aiCreditsDisplay }}
      </div>
      <div v-else class="text-xs text-gray-400">-</div>

      <!--
        Query the upstream now, bypassing the server's usage cache (force=true), like the Claude
        and OpenAI cells: an account upgraded or reset upstream otherwise shows old figures for
        the cache TTL. Shown in every state, including errors, where a retry matters most.
      -->
      <div v-if="!loading" class="mt-1">
        <button
          type="button"
          class="inline-flex items-center gap-0.5 rounded px-1.5 py-0.5 text-[10px] font-medium text-blue-600 hover:bg-blue-50 dark:text-blue-400 dark:hover:bg-blue-900/30 transition-colors disabled:cursor-not-allowed disabled:opacity-50"
          data-testid="antigravity-active-query"
          :disabled="activeQueryLoading"
          @click="loadActiveUsage"
        >
          <svg
            class="h-2.5 w-2.5"
            :class="{ 'animate-spin': activeQueryLoading }"
            fill="none"
            stroke="currentColor"
            viewBox="0 0 24 24"
          >
            <path
              stroke-linecap="round"
              stroke-linejoin="round"
              stroke-width="2"
              d="M4 4v5h.582m15.356 2A8.001 8.001 0 004.582 9m0 0H9m11 11v-5h-.581m0 0a8.003 8.003 0 01-15.357-2m15.357 2H15"
            />
          </svg>
          {{ t('admin.accounts.usageWindow.activeQuery') }}
        </button>
      </div>
    </template>

    <!-- Grok OAuth accounts: passive xAI quota headers + local Sub2API usage -->
    <template v-else-if="account.platform === 'grok' && account.type === 'oauth'">
      <div v-if="loading && !usageInfo" class="space-y-1.5">
        <div class="flex items-center gap-1">
          <div class="h-3 w-[44px] animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-1.5 w-16 animate-pulse rounded-full bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-3 w-[32px] animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
        </div>
      </div>
      <div v-else-if="needsReauth" class="space-y-1">
        <span class="inline-block rounded px-1.5 py-0.5 text-[10px] font-medium bg-orange-100 text-orange-700 dark:bg-orange-900/40 dark:text-orange-300">
          {{ t('admin.accounts.needsReauth') }}
        </span>
      </div>
      <div v-else-if="isForbidden" class="space-y-1">
        <span class="inline-block rounded px-1.5 py-0.5 text-[10px] font-medium bg-red-100 text-red-700 dark:bg-red-900/40 dark:text-red-300">
          {{ usageInfo?.grok_entitlement_status || t('admin.accounts.forbidden') }}
        </span>
      </div>
      <div v-else-if="usageInfo && !showDefaultCachedUsage" class="space-y-1">
        <!-- Free: only rolling 24h soft-gate bar. Paid: 7d + 30d + prepaid money. -->
        <template v-if="grokIsFree">
          <UsageProgressBar
            v-if="grokFreeTokenBar"
            label="24h"
            :title="t('admin.accounts.usageWindow.grokFreeQuota24hHint', { limit: formatCompactNumber(grokFreeTokenBar.limit) })"
            :utilization="grokFreeTokenBar.utilization"
            :window-stats="grokFreeQuotaUsage"
            :show-now-when-idle="true"
            color="emerald"
          />
          <div v-else-if="grokQuotaUnknown" class="text-[10px] text-gray-500 dark:text-gray-400">
            {{ grokQuotaUnknownLabel }}
          </div>
        </template>
        <template v-else>
          <UsageProgressBar
            v-if="grokWeeklyBillingBar"
            label="7d"
            :utilization="grokWeeklyBillingBar.utilization"
            :resets-at="grokWeeklyBillingBar.resetsAt"
            :window-stats="grokWeeklyBillingBar.windowStats"
            :show-now-when-idle="true"
            color="indigo"
          />
          <UsageProgressBar
            v-if="grokMonthlyBillingBar"
            label="30d"
            :utilization="grokMonthlyBillingBar.utilization"
            :resets-at="grokMonthlyBillingBar.resetsAt"
            :window-stats="grokMonthlyBillingBar.windowStats"
            :show-now-when-idle="true"
            color="indigo"
          />
          <div
            v-if="grokPrepaidMoneyLine"
            class="flex flex-wrap items-center gap-1 text-[10px] text-gray-500 dark:text-gray-400"
          >
            <span
              v-if="grokPrepaidMoneyLine.showPrepaid"
              class="rounded bg-emerald-50 px-1 py-0.5 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300"
              :title="t('admin.accounts.usageWindow.grokPrepaid')"
            >
              {{ t('admin.accounts.usageWindow.grokPrepaid') }} ${{ grokPrepaidMoneyLine.prepaid }}
            </span>
            <span
              v-if="grokPrepaidMoneyLine.showUsedLimit"
              :title="t('admin.accounts.usageWindow.grokMonthlyLimit')"
            >
              {{ t('admin.accounts.usageWindow.grokUsed') }}
              {{ grokPrepaidMoneyLine.used }}/{{ grokPrepaidMoneyLine.limit }}
            </span>
          </div>
          <div v-if="grokQuotaUnknown" class="text-[10px] text-gray-500 dark:text-gray-400">
            {{ grokQuotaUnknownLabel }}
          </div>
        </template>
        <div v-if="usageInfo.error" class="truncate text-xs text-amber-600 dark:text-amber-400 max-w-[200px]" :title="usageInfo.error">
          {{ usageErrorLabel }}
        </div>
        <div v-if="grokRetryAfterLabel" class="text-[10px] text-amber-600 dark:text-amber-400">
          {{ t('admin.accounts.usageWindow.grokRetryAfter', { time: grokRetryAfterLabel }) }}
        </div>
        <GrokQuotaProbeCell :account="account" compact @probed="handleGrokProbed" />
      </div>
      <div v-else class="space-y-1">
        <div :data-testid="showDefaultCachedUsage ? 'usage-cache-empty' : undefined" class="text-xs text-gray-400">-</div>
        <GrokQuotaProbeCell :account="account" compact @probed="handleGrokProbed" />
      </div>
    </template>

    <!-- Multi-protocol API-key providers (CN vendors, OpenCode, Command Code):
         coding-plan / subscription quota windows or balance -->
    <template v-else-if="isMultiProtocolApiKeyPlatform(account.platform)">
      <!-- 挂在 CN 平台下的 Ollama Cloud 账号（资格由后端下发 eligible）：用量由
           Ollama 用量窗口负责。这类账号不是国产厂商订阅，CN 的额度/余额探测端点由
           base_url 衍生，对 ollama.com 会被后端出站 URL 白名单拒绝，渲染出来只会
           给用户一行探测报错，因此不再渲染 CN 子单元格与占位符。 -->
      <OllamaCloudUsageCell
        v-if="account.ollama_cloud_usage?.eligible"
        :account="account"
        @updated="handleOllamaCloudUsageUpdated"
      />
      <!-- 挂在 CN 平台下的 OpenCode Go 账号（资格由后端下发 eligible）：用量展示与
           刷新由本分支的 OpenCode 用量窗口独占。对 platform=opencode_go：上游 CN
           配额链路原生支持该平台（cnQuotaCellVisible 对它返回 true），但其探测
           端点（base_url + "/usage"，默认 base 即官方 Go 基址）与本 cell 刷新的
           是同一端点、同一份数据，抑制 CN 子单元格是为了避免同源双份探测与重复
           展示。对挂载在 kimi/zhipu/deepseek/minimax 下的账号：CN 的额度/余额
           探测端点由 base_url 衍生，对 opencode.ai 会被后端出站 URL 白名单拒绝，
           渲染出来只会给用户一行探测报错。两种情况都不再渲染 CN 子单元格与
           占位符（调度停调仍由上游 CN 触发各自驱动）。 -->
      <OpenCodeGoUsageCell
        v-else-if="account.opencode_go_usage?.eligible"
        :account="account"
        @updated="handleOpenCodeGoUsageUpdated"
      />
      <div v-else class="space-y-1">
        <!-- 子单元格各自按 模式×平台 判定可见；两者都不可见时（智谱 payg 无公开
             余额端点、coding 探测也不适用）才回落到占位符。 -->
        <div
          v-if="!cnQuotaCellVisible && !cnBalanceCellVisible"
          class="text-xs text-gray-400"
          :title="t('admin.accounts.cnProviders.noBalanceEndpoint')"
        >-</div>
        <CNProviderQuotaCell :account="account" />
        <CNProviderBalanceCell :account="account" />
      </div>
    </template>

    <!-- Gemini platform: show quota + local usage window -->
    <template v-else-if="account.platform === 'gemini'">
      <!-- Auth Type + Tier Badge (first line) -->
      <div v-if="geminiAuthTypeLabel" class="mb-1 flex items-center gap-1">
        <span
          :class="[
            'inline-block rounded px-1.5 py-0.5 text-[10px] font-medium',
            geminiTierClass
          ]"
        >
          {{ geminiAuthTypeLabel }}
        </span>
        <!-- Help icon -->
        <span
          v-if="showGeminiQuotaPolicy"
          class="group relative cursor-help"
        >
          <svg
            class="h-3.5 w-3.5 text-gray-400 hover:text-gray-600 dark:text-gray-500 dark:hover:text-gray-300"
            fill="currentColor"
            viewBox="0 0 20 20"
          >
            <path
              fill-rule="evenodd"
              d="M18 10a8 8 0 11-16 0 8 8 0 0116 0zm-8-3a1 1 0 00-.867.5 1 1 0 11-1.731-1A3 3 0 0113 8a3.001 3.001 0 01-2 2.83V11a1 1 0 11-2 0v-1a1 1 0 011-1 1 1 0 100-2zm0 8a1 1 0 100-2 1 1 0 000 2z"
              clip-rule="evenodd"
            />
          </svg>
          <span
            class="pointer-events-none absolute left-0 top-full z-50 mt-1 w-80 whitespace-normal break-words rounded bg-gray-900 px-3 py-2 text-xs leading-relaxed text-white opacity-0 shadow-lg transition-opacity group-hover:opacity-100 dark:bg-gray-700"
          >
            <div class="font-semibold mb-1">{{ t('admin.accounts.gemini.quotaPolicy.title') }}</div>
            <div class="mb-2 text-gray-300">{{ t('admin.accounts.gemini.quotaPolicy.note') }}</div>
            <div class="space-y-1">
              <div><strong>{{ geminiQuotaPolicyChannel }}:</strong></div>
              <div class="pl-2">• {{ geminiQuotaPolicyLimits }}</div>
              <div class="mt-2">
                <a :href="geminiQuotaPolicyDocsUrl" target="_blank" rel="noopener noreferrer" class="text-blue-400 hover:text-blue-300 underline">
                  {{ t('admin.accounts.gemini.quotaPolicy.columns.docs') }} →
                </a>
              </div>
            </div>
          </span>
        </span>
      </div>

      <!-- Usage data or unlimited flow -->
      <div class="space-y-1">
        <div
          v-if="account.type !== 'apikey' && showGeminiTodayStats && todayStats"
          class="mb-0.5 flex items-center"
        >
          <div class="flex items-center gap-1.5 text-[9px] text-gray-500 dark:text-gray-400">
            <span class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800">
              {{ formatKeyRequests }} req
            </span>
            <span class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800">
              {{ formatKeyTokens }}
            </span>
            <span class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800" :title="t('usage.accountBilled')">
              A ${{ formatKeyCost }}
            </span>
            <span
              v-if="todayStats.user_cost != null"
              class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800"
              :title="t('usage.userBilled')"
            >
              U ${{ formatKeyUserCost }}
            </span>
          </div>
        </div>
        <div
          v-else-if="account.type !== 'apikey' && showGeminiTodayStats && todayStatsLoading"
          class="mb-0.5 flex items-center gap-1"
        >
          <div class="h-3 w-10 animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-3 w-8 animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-3 w-12 animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
        </div>
        <!-- Vertex 设置了配额上限：显示配额进度条 -->
        <template v-if="isGeminiVertex">
          <UsageProgressBar
            v-if="quotaDailyBar"
            label="1d"
            :utilization="quotaDailyBar.utilization"
            :resets-at="quotaDailyBar.resetsAt"
            color="indigo"
          />
          <UsageProgressBar
            v-if="quotaWeeklyBar"
            label="7d"
            :utilization="quotaWeeklyBar.utilization"
            :resets-at="quotaWeeklyBar.resetsAt"
            color="emerald"
          />
          <UsageProgressBar
            v-if="quotaTotalBar"
            label="total"
            :utilization="quotaTotalBar.utilization"
            color="purple"
          />
        </template>
        <div v-if="loading && !usageInfo" class="space-y-1">
          <div class="flex items-center gap-1">
            <div class="h-3 w-[44px] animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
            <div class="h-1.5 w-16 animate-pulse rounded-full bg-gray-200 dark:bg-gray-700"></div>
            <div class="h-3 w-[32px] animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
          </div>
        </div>
        <!-- Gemini: show daily usage bars when available -->
        <div v-else-if="geminiUsageAvailable" class="space-y-1">
          <UsageProgressBar
            v-for="bar in geminiUsageBars"
            :key="bar.key"
            :label="bar.label"
            :utilization="bar.utilization"
            :resets-at="bar.resetsAt"
            :window-stats="bar.windowStats"
            :color="bar.color"
          />
          <p class="mt-1 text-[9px] leading-tight text-gray-400 dark:text-gray-500 italic">
            * {{ t('admin.accounts.gemini.quotaPolicy.simulatedNote') || 'Simulated quota' }}
          </p>
        </div>
        <!-- AI Studio Client OAuth: show unlimited flow (no usage tracking) -->
        <div v-else-if="!showGeminiTodayStats" class="text-xs text-gray-400">
          {{ t('admin.accounts.gemini.rateLimit.unlimited') }}
        </div>
      </div>
    </template>

    <!-- Kiro accounts: credit-based usage, not quota windows -->
    <template v-else-if="account.platform === 'kiro'">
      <div v-if="loading && !usageInfo" class="space-y-1.5">
        <div class="flex items-center gap-1">
          <div class="h-3 w-[64px] animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-3 w-[42px] animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
        </div>
      </div>
      <div v-else-if="usageInfo?.error" class="text-xs text-amber-600 dark:text-amber-400 truncate max-w-[200px]" :title="usageInfo.error">
        {{ usageInfo.error }}
      </div>
      <div v-else-if="kiroCredit || todayStats" class="space-y-1">
        <div
          v-if="account.type !== 'apikey' && todayStats"
          class="mb-0.5 flex items-center"
        >
          <div class="flex items-center gap-1.5 text-[9px] text-gray-500 dark:text-gray-400">
            <span class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800">
              {{ formatKeyRequests }} req
            </span>
            <span class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800">
              {{ formatKeyTokens }}
            </span>
            <span class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800" :title="t('usage.accountBilled')">
              A {{ formatKeyCost }}
            </span>
            <span
              v-if="todayStats.user_cost != null"
              class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800"
              :title="t('usage.userBilled')"
            >
              U {{ formatKeyUserCost }}
            </span>
          </div>
        </div>
        <div v-else-if="account.type !== 'apikey' && todayStatsLoading" class="mb-0.5 flex items-center gap-1">
          <div class="h-3 w-10 animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-3 w-8 animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
          <div class="h-3 w-12 animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
        </div>
        <template v-if="kiroCredit">
          <div class="flex flex-wrap items-center gap-1.5 text-[9px] text-gray-500 dark:text-gray-400">
            <span class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800">
              Credit {{ formatKiroCreditUsed }} / {{ formatKiroCreditLimit }}
            </span>
            <span v-if="kiroCredit.subscription_title" class="rounded bg-purple-100 px-1.5 py-0.5 text-purple-700 dark:bg-purple-900/40 dark:text-purple-300">
              {{ kiroCredit.subscription_title }}
            </span>
          </div>
          <UsageProgressBar
            label="1m"
            :utilization="kiroCredit.utilization"
            :resets-at="kiroCredit.resets_at || null"
            color="purple"
          />
        </template>
      </div>
      <div v-else class="text-xs text-gray-400">-</div>
    </template>

    <!-- Other accounts: no usage window -->
    <template v-else>
      <div class="text-xs text-gray-400">-</div>
    </template>

    <div
      v-if="!isFireFlyAdobeAccount && !isOpenAILoginAccount && (refreshError || error)"
      data-testid="account-usage-refresh-error"
      class="mt-1 max-w-[200px] truncate text-[10px] text-red-600 dark:text-red-400"
      :title="refreshError || error || undefined"
    >
      {{ truncatedRefreshError }}
    </div>
    <button
      v-if="!isFireFlyAdobeAccount && !isOpenAILoginAccount && !hasOpenAIOAuthUsageQuery && (usageInfo?.error || error || refreshError)"
      type="button"
      data-testid="account-usage-retry-button"
      class="text-[10px] text-blue-600 disabled:opacity-50 dark:text-blue-400"
      :disabled="activeQueryLoading || loading"
      @click="loadActiveUsage"
    >{{ t('admin.accounts.usageWindow.activeQuery') }}</button>
  </div>

  <!-- Accounts with local usage and optional quota bars -->
  <div ref="rootRef" v-else-if="!isSIWC && usageReadable">
    <!-- Gemini API Key accounts: show quota info -->
    <AccountQuotaInfo v-if="account.platform === 'gemini' && !isGeminiThirdPartyApiKey" :account="account" />
    <!-- Key/Bedrock accounts: show today stats + optional quota bars -->
    <div v-else class="space-y-1">
      <OllamaCloudUsageCell
        v-if="account.ollama_cloud_usage?.eligible"
        :account="account"
        @updated="handleOllamaCloudUsageUpdated"
      />
      <!-- 与上方 CN 分支结构对齐：Ollama 与 OpenCode 用量身份互斥（基址 host 不同），
           v-else-if 提供结构性互斥保证，不改变实际渲染结果。 -->
      <OpenCodeGoUsageCell
        v-else-if="account.opencode_go_usage?.eligible"
        :account="account"
        @updated="handleOpenCodeGoUsageUpdated"
      />
      <!-- Today stats row (requests, tokens, cost, user_cost) -->
      <div
        v-if="account.type !== 'apikey' && todayStats"
        class="mb-0.5 flex items-center"
      >
        <div class="flex items-center gap-1.5 text-[9px] text-gray-500 dark:text-gray-400">
          <span class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800">
            {{ formatKeyRequests }} req
          </span>
          <span class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800">
            {{ formatKeyTokens }}
          </span>
          <span class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800" :title="t('usage.accountBilled')">
            A ${{ formatKeyCost }}
          </span>
          <span
            v-if="todayStats.user_cost != null"
            class="rounded bg-gray-100 px-1.5 py-0.5 dark:bg-gray-800"
            :title="t('usage.userBilled')"
          >
            U ${{ formatKeyUserCost }}
          </span>
        </div>
      </div>
      <!-- Loading skeleton for today stats -->
      <div
        v-else-if="account.type !== 'apikey' && todayStatsLoading"
        class="mb-0.5 flex items-center gap-1"
      >
        <div class="h-3 w-10 animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
        <div class="h-3 w-8 animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
        <div class="h-3 w-12 animate-pulse rounded bg-gray-200 dark:bg-gray-700"></div>
      </div>

      <!-- API Key accounts with quota limits: show progress bars -->
      <UsageProgressBar
        v-if="quotaDailyBar"
        label="1d"
        :utilization="quotaDailyBar.utilization"
        :resets-at="quotaDailyBar.resetsAt"
        color="indigo"
      />
      <UsageProgressBar
        v-if="quotaWeeklyBar"
        label="7d"
        :utilization="quotaWeeklyBar.utilization"
        :resets-at="quotaWeeklyBar.resetsAt"
        color="emerald"
      />
      <UsageProgressBar
        v-if="quotaTotalBar"
        label="total"
        :utilization="quotaTotalBar.utilization"
        color="purple"
      />

      <!-- No data at all -->
      <div
        v-if="account.type !== 'apikey' && !todayStats && !todayStatsLoading && !hasApiKeyQuota && !account.ollama_cloud_usage?.eligible && !account.opencode_go_usage?.eligible"
        class="text-xs text-gray-400"
      >-</div>
    </div>
  </div>
  </div>
</template>

<script lang="ts">
// Keep the cache outside setup so remounted cells share account-scoped entries.
const _usageCache = new Map<number, { data: import('@/types').AccountUsageInfo; ts: number; refreshKey: string; version?: string }>()
export function invalidateAccountUsageCellCache(id: number) {
  _usageCache.delete(id)
}
const USAGE_CACHE_TTL = 5 * 60 * 1000 // 5 minutes
const USAGE_CACHE_MAX_ENTRIES = 500
const fireflyUsageRequests = new Map<string, Promise<import('@/types').AccountUsageInfo>>()
function fetchFireflyUsage(key: string, fetch: () => Promise<import('@/types').AccountUsageInfo>) {
  const pending = fireflyUsageRequests.get(key)
  if (pending) return pending
  const request = Promise.resolve().then(fetch).finally(() => {
    if (fireflyUsageRequests.get(key) === request) fireflyUsageRequests.delete(key)
  })
  fireflyUsageRequests.set(key, request)
  return request
}

function pruneUsageCache(now = Date.now()) {
  for (const [id, entry] of _usageCache) {
    if (now - entry.ts >= USAGE_CACHE_TTL) _usageCache.delete(id)
  }
}

function cacheSuccessfulUsage(id: number, data: import('@/types').AccountUsageInfo, refreshKey: string, version?: string) {
  if (data.error) return
  const now = Date.now()
  pruneUsageCache(now)
  _usageCache.delete(id)
  _usageCache.set(id, { data, ts: now, refreshKey, version })
  if (_usageCache.size > USAGE_CACHE_MAX_ENTRIES) {
    const oldestId = _usageCache.keys().next().value
    if (oldestId !== undefined) _usageCache.delete(oldestId)
  }
}
</script>

<script setup lang="ts">
import { ref, computed, nextTick, onMounted, onBeforeUnmount, onUnmounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import { normalizeAntigravityQuotaIdentifier, normalizeAntigravityQuotaTagPrefix, type AntigravityHiddenQuotaWindow, type AntigravityQuotaTagPrefix } from '@/api/admin/settings'
import type { GrokQuotaProbeResult } from '@/api/admin/grok'
import type { Account, AccountUsageInfo, AntigravityQuotaWindow, GeminiCredentials, UsageProgress, WindowStats } from '@/types'
import { buildAccountUsageRefreshKey, buildOpenAIUsageRefreshKey } from '@/utils/accountUsageRefresh'
import { extractUsageErrorMessage } from '@/utils/apiError'
import { isOpenAIWebAccount } from '@/utils/openaiWebAccount'
import { isOpenAISiwcAccount } from '@/utils/openaiSiwc'
import { accountBatchUsageSession } from '@/utils/accountBatchUsageCache'
import { enqueueUsageRequest } from '@/utils/usageLoadQueue'
import { formatCompactNumber, formatDateTime } from '@/utils/format'
import { isOfficialGeminiBaseUrl } from '@/utils/geminiExplicitCache'
import { supportsAccountQuota } from '@/utils/accountQuota'
import FireFlyAdobeUsage from './FireFlyAdobeUsage.vue'
import UsageProgressBar from './UsageProgressBar.vue'
import UsageWindowStats from './UsageWindowStats.vue'
import QuotaWindowPrediction from './QuotaWindowPrediction.vue'
import ApiKeyRecentUsage from './ApiKeyRecentUsage.vue'
import AccountQuotaInfo from './AccountQuotaInfo.vue'
import ClaudeResetCreditsCell from './ClaudeResetCreditsCell.vue'
import OpenAIQuotaResetCell from './OpenAIQuotaResetCell.vue'
import GrokQuotaProbeCell from './GrokQuotaProbeCell.vue'
import CNProviderQuotaCell from './CNProviderQuotaCell.vue'
import CNProviderBalanceCell from './CNProviderBalanceCell.vue'
import OllamaCloudUsageCell from './OllamaCloudUsageCell.vue'
import {
  cnQuotaCellVisible as cnQuotaCellVisibleFn,
  cnBalanceCellVisible as cnBalanceCellVisibleFn,
  isMultiProtocolApiKeyPlatform
} from './credentialsBuilder'
import OpenCodeGoUsageCell from './OpenCodeGoUsageCell.vue'

const props = withDefaults(
  defineProps<{
    account: Account
    todayStats?: WindowStats | null
    todayStatsLoading?: boolean
    antigravityHiddenQuotaWindows?: AntigravityHiddenQuotaWindow[]
    antigravityQuotaTagPrefixes?: AntigravityQuotaTagPrefix[]
    manualRefreshToken?: number
    sharedUsageRefreshToken?: number
    resetCountStale?: boolean
    batchedUsage?: AccountUsageInfo | null
    batchedUsageError?: string | null
    batchedUsageLoading?: boolean
    requestBatchedUsage?: ((account: Account, options?: { force?: boolean; bypassCache?: boolean }) => void) | null
  }>(),
  {
    todayStats: null,
    todayStatsLoading: false,
    antigravityHiddenQuotaWindows: () => [],
    antigravityQuotaTagPrefixes: () => [],
    manualRefreshToken: 0,
    batchedUsage: null,
    batchedUsageError: null,
    batchedUsageLoading: false,
    requestBatchedUsage: null
  }
)

const emit = defineEmits<{
  'account-updated': [account: Account]
  'usage-loaded': [usage: AccountUsageInfo]
  'usage-refreshed': []
  'resources-updated': [parentID: number, refreshUsage: boolean]
  'reset-count-stale': [parentID: number, stale: boolean]
}>()

const { t } = useI18n()
const desktopViewportQuery = '(min-width: 768px)'

const unmounted = ref(false)
onBeforeUnmount(() => { unmounted.value = true })

const loading = ref(false)
const activeQueryLoading = ref(false)
const error = ref<string | null>(null)
const refreshError = ref<string | null>(null)
const usageInfo = ref<AccountUsageInfo | null>(null)
const antigravityRetainedWindows = ref(new Set<string>())
watch(usageInfo, (usage) => {
  if (usage) emit('usage-loaded', usage)
})
const rootRef = ref<HTMLElement | null>(null)
const isDesktopViewport = ref(
  typeof window === 'undefined' ? true : window.matchMedia(desktopViewportQuery).matches
)
const hasEnteredViewport = ref(false)
const pendingAutoLoad = ref(false)
const pendingAutoLoadSource = ref<'passive' | 'active' | undefined>(undefined)
const pendingAutoLoadBypassCache = ref(false)

const truncatedRefreshError = computed(() => {
  const message = refreshError.value || error.value
  if (!message) return ''
  return message.length > 80 ? `${message.slice(0, 80)}…` : message
})

let desktopViewportMediaQuery: MediaQueryList | null = null
let desktopViewportListener: ((event: MediaQueryListEvent) => void) | null = null
let visibilityObserver: IntersectionObserver | null = null
let latestUsageRequestSequence = 0
let latestActiveQuerySequence = 0
let activeQueryBatchPending = false
let activeQueryBatchLoadingObserved = false

// Gemini 第三方上游 API Key：没有 AI Studio 等级与本地模拟配额
const isGeminiThirdPartyApiKey = computed(() => {
  if (props.account.platform !== 'gemini' || props.account.type !== 'apikey') return false
  const creds = props.account.credentials as GeminiCredentials | undefined
  return !isOfficialGeminiBaseUrl(creds?.base_url)
})

const isGeminiVertex = computed(() => {
  return props.account.platform === 'gemini' && props.account.type === 'service_account'
})

// Show usage windows for OAuth and Setup Token accounts
const isSIWC = computed(() => isOpenAISiwcAccount(props.account))
const siwcUsageSource = computed(() => {
  const source = props.account.siwc_usage_source
  return isSIWC.value && props.account.siwc_usage_readable === true && source?.id === props.account.parent_account_id ? source : undefined
})
const openAIResourceAccount = computed(() => siwcUsageSource.value
  ? { ...siwcUsageSource.value, platform: 'openai' as const }
  : props.account)
const openAIResourceKey = computed(() => isSIWC.value
  ? `${openAIResourceAccount.value.id}:${props.account.siwc_usage_quota_readable}:${accountBatchUsageSession.value}`
  : openAIResourceAccount.value.id)
const isOpenAILoginAccount = computed(() => isOpenAIWebAccount(openAIResourceAccount.value))
const isFireFlyAdobeAccount = computed(() => props.account.platform === 'openai' && props.account.type === 'firefly' && props.account.credentials?.auth_mode === 'adobe')
const hasOpenAIOAuthUsageQuery = computed(() =>
  props.account.platform === 'openai' && props.account.type === 'oauth' &&
  !isFireFlyAdobeAccount.value && !isOpenAILoginAccount.value
)

const usageRequestVersion = computed(() => {
  if (isFireFlyAdobeAccount.value) return JSON.stringify([props.account.updated_at, props.account.proxy_id, props.account.credentials?.auth_checked_at])
  if (!isSIWC.value && !props.account.siwc_shadow_id) return undefined
  const source = siwcUsageSource.value
  return JSON.stringify([accountBatchUsageSession.value, props.account.updated_at,
    source?.id, source?.type, source?.can_read_stats, source?.updated_at,
    props.account.siwc_usage_stats_readable, props.account.siwc_usage_quota_readable])
})

const openAILoginMediaImageCount = computed(() => {
  if (!isOpenAILoginAccount.value) return null
  const count = usageInfo.value?.media_usage?.image_gen
  return typeof count === 'number' && Number.isFinite(count) ? Math.max(0, count) : null
})

const usageReadable = computed(() => !isSIWC.value || props.account.siwc_usage_readable === true)
const showUsageWindows = computed(() => {
  if (isOpenAILoginAccount.value || isFireFlyAdobeAccount.value) return true
  // Gemini: we can always compute local usage windows from DB logs (simulated quotas).
  // 第三方上游 API Key 没有模拟配额，按普通 Key 账号展示今日统计与额度进度条。
  if (props.account.platform === 'gemini') return !isGeminiThirdPartyApiKey.value
  // 多协议 API Key 供应商：apikey 账号也有滚动用量窗口（coding plan / 订阅）或余额，
  // 由 CNProviderQuotaCell / CNProviderBalanceCell 自行探测与展示。
  if (isMultiProtocolApiKeyPlatform(props.account.platform)) {
    return true
  }
  if (props.account.platform === 'kiro') return true
  return props.account.type === 'oauth' || props.account.type === 'setup-token'
})

const shouldFetchUsage = computed(() => {
  if (!usageReadable.value) return false
  if (props.account.platform === 'anthropic') {
    return props.account.type === 'oauth' || props.account.type === 'setup-token'
  }
  if (props.account.platform === 'gemini') {
    return !isGeminiThirdPartyApiKey.value && !isGeminiVertex.value
  }
  if (props.account.platform === 'antigravity') {
    return props.account.type === 'oauth'
  }
  if (props.account.platform === 'grok') {
    return props.account.type === 'oauth'
  }
  if (props.account.platform === 'openai') {
    // OpenAI OAuth: 非 login 走 /usage API 获取 5h / 7d
    // OpenAI Login（免费账号）：/usage API 返回 image_gen / file_upload 额度
    return props.account.type === 'oauth' || isOpenAILoginAccount.value || isFireFlyAdobeAccount.value
  }
  if (props.account.platform === 'kiro') {
    return props.account.type === 'oauth' || props.account.type === 'apikey'
  }
  return false
})

// CN 供应商子单元格可见性（与 CNProviderQuotaCell / CNProviderBalanceCell 共用
// credentialsBuilder 的单一实现）：都不可见时显示 `-` 占位符。
const cnQuotaCellVisible = computed(() => cnQuotaCellVisibleFn(props.account))
const cnBalanceCellVisible = computed(() => cnBalanceCellVisibleFn(props.account))

const isBatchManaged = computed(() => typeof props.requestBatchedUsage === 'function')

const shouldAutoFetchUsage = computed(() => {
  return shouldFetchUsage.value && props.account.status === 'active'
})

const showDefaultCachedUsage = computed(() => {
  if ((siwcUsageSource.value?.status ?? props.account.status) === 'active' || loading.value || error.value || !usageInfo.value) return false
  // 缓存未命中的响应只有元信息（five_hour 可能显式为 null）。
  return Object.entries(usageInfo.value).every(([key, value]) =>
    value == null || key === 'updated_at' || key === 'source' || key === 'update_method'
  )
})

// Vertex 没有本地模拟配额，用量窗口展示今日统计
const showGeminiTodayStats = computed(() => {
  return isGeminiVertex.value
})

const geminiUsageAvailable = computed(() => {
  return (
    !!usageInfo.value?.gemini_shared_daily ||
    !!usageInfo.value?.gemini_pro_daily ||
    !!usageInfo.value?.gemini_flash_daily ||
    !!usageInfo.value?.gemini_shared_minute ||
    !!usageInfo.value?.gemini_pro_minute ||
    !!usageInfo.value?.gemini_flash_minute
  )
})

const hasOpenAIUsageFallback = computed(() => {
  if (props.account.platform !== 'openai' || props.account.type !== 'oauth' || isOpenAILoginAccount.value) return false
  return !!usageInfo.value?.five_hour || !!usageInfo.value?.seven_day || !!usageInfo.value?.plus_priority
})

const hasOpenAIQuotaObservation = computed(() => {
  const windows = [usageInfo.value?.five_hour, usageInfo.value?.seven_day]
  return windows.some(window => window && !window.utilization_unknown)
})

function estimateWindowTotalCost(window?: AccountUsageInfo['seven_day']) {
  const utilization = window?.utilization
  const currentCost = window?.window_stats?.cost
  if (
    window?.utilization_unknown ||
    typeof utilization !== 'number' ||
    typeof currentCost !== 'number' ||
    !Number.isFinite(utilization) ||
    !Number.isFinite(currentCost) ||
    utilization <= 0 ||
    currentCost <= 0
  ) {
    return null
  }

  const estimate = (currentCost * 100) / utilization
  return Number.isFinite(estimate) && estimate > 0 ? estimate : null
}

const openAISevenDayEstimatedTotalCost = computed(() =>
  estimateWindowTotalCost(usageInfo.value?.seven_day)
)

const usageRefreshKey = computed(() => buildAccountUsageRefreshKey(props.account))

interface OpenAILoginFreeQuotaRow {
  key: 'image_gen' | 'file_upload'
  label: string
  value: string
  testId: string
  labelClass: string
  valueClass: string
}

const hasOpenAIChatGPTInitSnapshot = computed(() => {
  if (!isOpenAILoginAccount.value) return false
  return !!usageInfo.value?.openai_chatgpt_init_updated_at
})

const formatOpenAILoginQuotaCount = (value: number): string => {
  if (!Number.isFinite(value)) return '0'
  const normalized = Math.max(0, value)
  return Number.isInteger(normalized) ? normalized.toFixed(0) : normalized.toFixed(2)
}

const buildOpenAILoginFreeQuotaRow = (
  key: 'image_gen' | 'file_upload',
  label: string,
  progress: UsageProgress | null | undefined,
  showUnlimitedWhenMissing: boolean,
): OpenAILoginFreeQuotaRow | null => {
  if (!progress && !showUnlimitedWhenMissing) return null

  const remaining = progress?.remaining_requests
  const limit = progress?.limit_requests
  const used = progress?.used_requests
  const hasFiniteRemaining = typeof remaining === 'number' && Number.isFinite(remaining)
  const hasFiniteLimit = typeof limit === 'number' && Number.isFinite(limit) && limit > 0
  const hasFiniteUsed = typeof used === 'number' && Number.isFinite(used)
  const remainingCount = hasFiniteRemaining
    ? remaining
    : hasFiniteLimit && hasFiniteUsed
      ? limit - used
      : null
  const hasRemainingCount = typeof remainingCount === 'number' && Number.isFinite(remainingCount)
  const value = hasRemainingCount
    ? t('admin.accounts.usageWindow.chatgptRemaining', {
      count: formatOpenAILoginQuotaCount(remainingCount),
    })
    : progress
      ? t('admin.accounts.usageWindow.chatgptLimitUnknown')
      : t('admin.accounts.usageWindow.chatgptUnlimited')

  return {
    key,
    label,
    value,
    testId: `openai-login-${key.replace('_', '-')}-quota-value`,
    labelClass: key === 'image_gen'
      ? 'text-indigo-700 dark:text-indigo-300'
      : 'text-emerald-700 dark:text-emerald-300',
    valueClass: hasRemainingCount && remainingCount <= 0
      ? 'text-red-600 dark:text-red-400'
      : 'text-gray-700 dark:text-gray-300',
  }
}

const openAILoginFreeQuotaRows = computed<OpenAILoginFreeQuotaRow[]>(() => {
  if (!isOpenAILoginAccount.value || !usageInfo.value) return []
  const rows: OpenAILoginFreeQuotaRow[] = []
  const imageGenRow = buildOpenAILoginFreeQuotaRow(
    'image_gen',
    t('admin.accounts.usageWindow.chatgptImageGen'),
    usageInfo.value.openai_image_gen,
    hasOpenAIChatGPTInitSnapshot.value,
  )
  if (imageGenRow) rows.push(imageGenRow)

  const fileUploadRow = buildOpenAILoginFreeQuotaRow(
    'file_upload',
    t('admin.accounts.usageWindow.chatgptFileUpload'),
    usageInfo.value.openai_file_upload,
    hasOpenAIChatGPTInitSnapshot.value,
  )
  if (fileUploadRow) rows.push(fileUploadRow)
  return rows
})

// ChatGPT Login（免费账号）：有额度数据或 init 已确认没有 image_gen 限制时展示
const hasOpenAILoginFreeQuota = computed(() => openAILoginFreeQuotaRows.value.length > 0)

const openAIUsageRefreshKey = computed(() => (isOpenAILoginAccount.value ? '' : buildOpenAIUsageRefreshKey(props.account)))

// Only absent metadata retains the legacy duration; explicit invalid values do not.
const openAIWindowMinutes = (minutes: number | undefined, fallback: number): number | null => {
  const value = minutes === undefined ? fallback : minutes
  return Number.isSafeInteger(value) && value > 0 && Number.isSafeInteger(value * 60000) ? value : null
}
const openAIWindowLabel = (minutes: number | undefined, fallback: '5h' | '7d'): string => {
  const value = openAIWindowMinutes(minutes, 0)
  if (value === null) return fallback
  if (value % 1440 === 0) return `${value / 1440}d`
  if (value % 60 === 0) return `${value / 60}h`
  return `${value}m`
}
const predictionUsageRefreshKey = ref('')
const claudePredictionResetKey = computed(() => [props.account.id, props.manualRefreshToken, usageInfo.value])

watch(usageInfo, () => {
  predictionUsageRefreshKey.value = openAIUsageRefreshKey.value
}, { flush: 'sync' })

// Account PUT responses do not contain usage. Carry an already valid usage
// binding across metadata edits; keep runtime changes invalid until usage loads.
// This also works when the independent batch cache returns the same object.
watch(
  [openAIUsageRefreshKey, () => buildOpenAIUsageRefreshKey({ ...props.account, updated_at: '' })],
  ([nextKey, nextInputs], [previousKey, previousInputs]) => {
    if (previousKey && previousInputs === nextInputs && predictionUsageRefreshKey.value === previousKey) {
      predictionUsageRefreshKey.value = nextKey
    }
  },
  { flush: 'sync' }
)

const shouldAutoLoadUsageOnMount = computed(() => {
  return shouldAutoFetchUsage.value
})

const shouldLazyLoadOnMobile = computed(() => {
  return shouldAutoFetchUsage.value && !isDesktopViewport.value
})

// Antigravity quota types (用于 API 返回的数据)
interface AntigravityUsageResult {
  utilization: number
  resetTime: string | null
}

// ===== Antigravity quota groups (usageInfo.antigravity_quota_groups) =====
type AntigravityQuotaFamily = 'Gemini' | 'Argon' | 'Other'
type AntigravityQuotaColor = 'indigo' | 'emerald' | 'purple' | 'amber'
const antigravityQuotaFamily = (key: string): AntigravityQuotaFamily | null => key === 'gemini' ? 'Gemini'
  : /^gemini-(?:4-)?argon(?:-|$)/.test(key) ? 'Argon' : key === '3p' ? 'Other' : null
const antigravityHiddenPairs = computed(() => {
  const pairs = new Set<string>()
  for (const entry of props.antigravityHiddenQuotaWindows) {
    try {
      pairs.add(JSON.stringify([normalizeAntigravityQuotaIdentifier(entry.group_key), normalizeAntigravityQuotaIdentifier(entry.window)]))
    } catch { /* Invalid identifiers never hide upstream data. */ }
  }
  return pairs
})
const antigravityHiddenFamilies = computed(() => new Set([...antigravityHiddenPairs.value].map(pair =>
  antigravityQuotaFamily((JSON.parse(pair) as [string, string])[0])
).filter(family => family !== null)))
const antigravityTagPrefixes = computed(() => {
  const prefixes = new Map<string, string>()
  for (const entry of props.antigravityQuotaTagPrefixes) {
    try {
      const prefix = normalizeAntigravityQuotaTagPrefix(entry.tag_prefix)
      if (prefix) prefixes.set(JSON.stringify([normalizeAntigravityQuotaIdentifier(entry.group_key), normalizeAntigravityQuotaIdentifier(entry.window)]), prefix)
    } catch { /* Invalid display settings retain the original label. */ }
  }
  return prefixes
})
const antigravityQuotaGroupBars = computed(() => {
  const bars: Array<{
    key: string
    historyId: string
    groupKey: string
    family: AntigravityQuotaFamily | null
    label: string
    title: string
    progress: AntigravityQuotaWindow
    labelWidth: 'auto' | 'fixed'
    color: AntigravityQuotaColor
  }> = []
  for (const group of usageInfo.value?.antigravity_quota_groups || []) {
    const groupKey = group.key.trim().toLowerCase()
    const family = antigravityQuotaFamily(groupKey)
    const familyLabel = family === 'Other' ? 'Claude' : family || group.name || group.key
    for (const window of group.windows || []) {
      if (antigravityRetainedWindows.value.size &&
        antigravityRetainedWindows.value.has(antigravityStatsKey(window) ?? '') &&
        Date.parse(window.resets_at ?? '') <= Math.max(antigravityStatsNow.value, Date.now())) continue
      // Missing/null quota is unknown, while an explicit zero is a valid empty usage sample.
      if (typeof window.utilization !== 'number' || !Number.isFinite(window.utilization) ||
        window.utilization < 0 || !window.window) continue
      const weekly = window.window === 'weekly'
      const identity = window.bucket_id || `${group.key}:${window.window}`
      const detail = group.description ? `${group.name}\n${group.description}` : group.name || group.key
      let label = familyLabel
      try {
        label = antigravityTagPrefixes.value.get(JSON.stringify([normalizeAntigravityQuotaIdentifier(group.key), normalizeAntigravityQuotaIdentifier(window.window)])) ?? familyLabel
      } catch { /* Unidentified buckets keep their upstream display name. */ }
      bars.push({
        key: JSON.stringify([props.account.id, window.window, identity]),
        historyId: `quota-prediction-history-${props.account.id}-antigravity-${encodeURIComponent(window.window)}-${encodeURIComponent(identity)}`,
        groupKey: group.key,
        family,
        label,
        title: `${label} · ${weekly ? '7d' : window.window}\n${detail}`,
        progress: window,
        labelWidth: 'fixed',
        color: family === 'Gemini' ? (weekly ? 'indigo' : 'emerald')
          : family === 'Argon' ? 'indigo' : weekly ? 'purple' : 'amber'
      })
    }
  }
  return bars
})

const antigravityVisibleQuotaGroupBars = computed(() => antigravityQuotaGroupBars.value.filter(bar => {
  try {
    const pair = JSON.stringify([normalizeAntigravityQuotaIdentifier(bar.groupKey), normalizeAntigravityQuotaIdentifier(bar.progress.window)])
    return !antigravityHiddenPairs.value.has(pair)
  } catch {
    return true
  }
}))

type AntigravitySourceIntent = 'hover' | 'focus' | 'touch'
type AntigravitySourceSelection = Partial<Record<AntigravitySourceIntent, string>> & { current: AntigravitySourceIntent }
const antigravitySourceIntents = ref<Record<string, AntigravitySourceSelection>>({})
const antigravityHoverAnchors = new Map<string, { sourceKey: string; rect: DOMRect }>()
const antigravityPeriodGroups = computed(() => {
  const groups = new Map<string, typeof antigravityQuotaGroupBars.value>()
  for (const bar of antigravityVisibleQuotaGroupBars.value) {
    const period = bar.progress.window
    if (!groups.has(period)) groups.set(period, [])
    groups.get(period)!.push(bar)
  }
  const periodOrder = (period: string) => period === '5h' ? 0 : period === 'weekly' ? 1 : 2
  const familyOrder = (family: AntigravityQuotaFamily | null) => family === 'Gemini' ? 0 : family === 'Other' ? 1 : 2
  return [...groups].sort(([a], [b]) => periodOrder(a) - periodOrder(b)).map(([window, bars]) => ({
    key: JSON.stringify([props.account.id, window]),
    predictionId: `quota-prediction-${props.account.id}-antigravity-${encodeURIComponent(window)}`,
    window,
    bars: bars.sort((a, b) => familyOrder(a.family) - familyOrder(b.family))
  }))
})
const antigravityQuotaPeriods = computed(() => antigravityPeriodGroups.value.map(period => {
  const intents = antigravitySourceIntents.value[period.key]
  const selected = intents && (intents[intents.current] || intents.focus || intents.hover || intents.touch)
  const active = period.bars.find(bar => bar.key === selected)
  return { ...period, active: active || period.bars[0]!, interacting: Boolean(active) }
}))
// Reordering and refreshed samples keep both input intents; removed buckets and accounts do not.
watch(antigravityPeriodGroups, periods => {
  const sources: Record<string, AntigravitySourceSelection> = {}
  for (const period of periods) {
    const previous = antigravitySourceIntents.value[period.key]
    if (!previous) continue
    const valid = (key?: string) => period.bars.some(bar => bar.key === key) ? key : undefined
    const hover = valid(previous.hover)
    const focus = valid(previous.focus)
    const touch = valid(previous.touch)
    if (hover || focus || touch) sources[period.key] = { hover, focus, touch, current: previous.current }
  }
  antigravitySourceIntents.value = sources
  for (const [key, anchor] of antigravityHoverAnchors) {
    if (!periods.some(period => period.key === key && period.bars.some(bar => bar.key === anchor.sourceKey))) {
      antigravityHoverAnchors.delete(key)
    }
  }
  void nextTick(() => periods.forEach(period => validateAntigravityFocus(period.key)))
})
const hasAntigravityPeriodFocus = (periodKey: string) => {
  const period = antigravityPeriodGroups.value.find(period => period.key === periodKey)
  const focused = document.activeElement
  const element = focused instanceof HTMLElement ? focused.closest('[data-testid="antigravity-quota-period"]') : null
  return !!period && !!element && !!rootRef.value?.contains(element) &&
    element.getAttribute('data-window') === period.window
}
const selectAntigravitySource = (periodKey: string, barKey: string, intent: AntigravitySourceIntent, event?: MouseEvent) => {
  if (intent === 'hover' && event) {
    const anchor = antigravityHoverAnchors.get(periodKey)
    if (anchor && barKey !== anchor.sourceKey && event.clientX >= anchor.rect.left && event.clientX <= anchor.rect.right &&
      event.clientY >= anchor.rect.top && event.clientY <= anchor.rect.bottom) return
    if (anchor && (event.clientX < anchor.rect.left || event.clientX > anchor.rect.right ||
      event.clientY < anchor.rect.top || event.clientY > anchor.rect.bottom)) antigravityHoverAnchors.delete(periodKey)
    const period = antigravityQuotaPeriods.value.find(period => period.key === periodKey)
    const target = period?.bars.find(bar => bar.key === barKey)
    // A conditional 5h statistics row can move another bucket under a stationary pointer.
    if (period?.window === '5h' && target && period.active.key !== barKey && event.currentTarget instanceof HTMLElement &&
      antigravityHasVisibleStats(period.active.progress) !== antigravityHasVisibleStats(target.progress)) {
      const rect = event.currentTarget.getBoundingClientRect()
      if (rect.width > 0 && rect.height > 0) antigravityHoverAnchors.set(periodKey, { sourceKey: barKey, rect })
    }
  } else if (intent !== 'hover') antigravityHoverAnchors.delete(periodKey)
  const previous = antigravitySourceIntents.value[periodKey]
  if (previous?.current === intent && previous[intent] === barKey) return
  const selection = intent === 'touch' ? { touch: barKey, current: intent }
    : { hover: previous?.hover, focus: previous?.focus, [intent]: barKey, current: intent }
  antigravitySourceIntents.value = { ...antigravitySourceIntents.value, [periodKey]: selection }
  // A source switch may unmount the focused history without a focusout event.
  void nextTick(() => validateAntigravityFocus(periodKey))
}
const leaveAntigravitySource = (periodKey: string, intent: AntigravitySourceIntent) => {
  if (intent === 'hover') antigravityHoverAnchors.delete(periodKey)
  const previous = antigravitySourceIntents.value[periodKey]
  if (!previous) return
  const sources = { ...antigravitySourceIntents.value }
  const remaining = { ...previous }
  delete remaining[intent]
  if (intent === 'hover' && !hasAntigravityPeriodFocus(periodKey)) delete remaining.focus
  if (remaining.hover || remaining.focus || remaining.touch) sources[periodKey] = remaining
  else delete sources[periodKey]
  antigravitySourceIntents.value = sources
}
const validateAntigravityFocus = (periodKey: string) => {
  if (!unmounted.value && antigravitySourceIntents.value[periodKey]?.focus && !hasAntigravityPeriodFocus(periodKey)) {
    leaveAntigravitySource(periodKey, 'focus')
  }
}
const leaveAntigravityPeriodFocus = (event: FocusEvent, periodKey: string) => {
  if (event.currentTarget instanceof HTMLElement && event.relatedTarget instanceof Node &&
    event.currentTarget.contains(event.relatedTarget)) return
  leaveAntigravitySource(periodKey, 'focus')
}
const focusAntigravityHistory = (event: FocusEvent, periodKey: string) => {
  if (!(event.target instanceof HTMLElement) ||
    !event.target.closest('[data-testid="antigravity-period-prediction"]')) return
  const period = antigravityQuotaPeriods.value.find(period => period.key === periodKey)
  if (period && !antigravitySourceIntents.value[periodKey]?.touch) selectAntigravitySource(periodKey, period.active.key, 'focus')
}
const activateAntigravitySource = async (origin: HTMLElement, periodKey: string, barKey: string) => {
  if (!origin.isConnected) return
  const periodElement = origin.closest('[data-testid="antigravity-quota-period"]')
  // Assistive click activation need not be preceded by pointer or keyboard events.
  origin.focus({ preventScroll: true })
  selectAntigravitySource(periodKey, barKey, 'focus')
  // The shared prediction must finish switching buckets before its control receives focus.
  await nextTick()
  const period = antigravityQuotaPeriods.value.find(period => period.key === periodKey)
  if (unmounted.value || period?.window !== 'weekly' || period.active.key !== barKey || !origin.isConnected) return
  const prediction = periodElement?.querySelector<HTMLElement>('[data-testid="antigravity-period-prediction"]')
  const trigger = prediction?.querySelector<HTMLButtonElement>(
    'button[data-testid="antigravity-seven-day-prediction"], button[data-testid="prediction-history-latest"]'
  )
  if (trigger) trigger.focus()
  else if (prediction?.querySelector('[data-testid="prediction-history-latest"]')) prediction.focus()
}

// Keep each complete quota/statistics pair until its real window ends.
const antigravityStatsNow = ref(Date.now())
const antigravityStatsDeadline = (window: AntigravityQuotaWindow, at: number): number | null => {
  const minutes = window.window_minutes
  if (!window.window_stats || !window.bucket_id?.trim() || !Number.isSafeInteger(minutes) ||
    minutes === undefined || minutes <= 0 || !Number.isSafeInteger(minutes * 60000) ||
    (window.window === '5h' && minutes !== 300) || (window.window === 'weekly' && minutes !== 10080)) return null
  const end = Date.parse(window.resets_at ?? '')
  const start = end - minutes * 60000
  const sampled = Date.parse(window.utilization_sampled_at ?? '')
  return Number.isFinite(end) && Number.isFinite(sampled) && start <= sampled && sampled < end &&
    sampled <= at && at < end ? end : null
}
interface AntigravityStatsSnapshot {
  stats: WindowStats
  utilization: number
  sampledAt: string
  sampledMs: number
  resetAt: number
  stale: boolean
}
const antigravityStatsSnapshots = ref<Record<string, AntigravityStatsSnapshot>>({})
const antigravityStatsKey = (window: AntigravityQuotaWindow): string | null => {
  const minutes = window.window_minutes
  const reset = Date.parse(window.resets_at ?? '')
  if (!window.bucket_id?.trim() || !Number.isSafeInteger(minutes) || minutes === undefined || minutes <= 0 ||
    !Number.isSafeInteger(minutes * 60000) || !Number.isFinite(reset) ||
    (window.window === '5h' && minutes !== 300) || (window.window === 'weekly' && minutes !== 10080)) return null
  return JSON.stringify([props.account.id, window.bucket_id, window.window, reset, minutes])
}
const antigravitySnapshot = (window: AntigravityQuotaWindow) => {
  const key = antigravityStatsKey(window)
  const snapshot = key ? antigravityStatsSnapshots.value[key] : null
  return snapshot && Math.max(antigravityStatsNow.value, Date.now()) < snapshot.resetAt ? snapshot : null
}
const antigravityWindowStats = (window: AntigravityQuotaWindow) => antigravitySnapshot(window)?.stats ?? null
const antigravityHasVisibleStats = (window: AntigravityQuotaWindow) => {
  const stats = antigravityWindowStats(window)
  return !!stats && (window.window !== '5h' || stats.requests > 0 || stats.tokens > 0)
}
const antigravityStatsStale = (window: AntigravityQuotaWindow) => Boolean(antigravitySnapshot(window)?.stale)
const antigravityPredictionProgress = (window: AntigravityQuotaWindow): AntigravityQuotaWindow => {
  const snapshot = antigravitySnapshot(window)
  return snapshot ? { ...window, utilization: snapshot.utilization,
    utilization_sampled_at: snapshot.sampledAt, window_stats: snapshot.stats } : { ...window, window_stats: null }
}
const antigravityStatsTitle = (bar: { title: string; progress: AntigravityQuotaWindow }) => {
  const snapshot = antigravitySnapshot(bar.progress)
  if (!snapshot) return `${bar.title}\n${t('common.noData')}`
  return antigravityStatsStale(bar.progress)
    ? `${bar.title}\n${t('admin.accounts.usageWindow.statsPendingRefresh', { sampledAt: formatDateTime(snapshot.sampledAt) || snapshot.sampledAt })}`
    : bar.title
}
let antigravityStatsTimer: ReturnType<typeof setTimeout> | null = null
const clearAntigravityStatsExpiry = () => {
  if (antigravityStatsTimer !== null) clearTimeout(antigravityStatsTimer)
  antigravityStatsTimer = null
}
const scheduleAntigravityStatsExpiry = () => {
  clearAntigravityStatsExpiry()
  const at = Math.max(antigravityStatsNow.value, Date.now())
  antigravityStatsNow.value = at
  const next: Record<string, AntigravityStatsSnapshot> = {}
  let deadline = Infinity
  if (props.account.platform === 'antigravity' && props.account.type === 'oauth') {
    for (const bar of antigravityQuotaGroupBars.value) {
      const window = bar.progress
      const key = antigravityStatsKey(window)
      if (!key || Date.parse(window.resets_at ?? '') <= at) continue
      const previous = next[key] || antigravityStatsSnapshots.value[key]
      const sampled = Date.parse(window.utilization_sampled_at ?? '')
      // A sample identifies its percentage; corrections to its statistics keep that pairing.
      if (previous && Number.isFinite(sampled) &&
        (sampled < previous.sampledMs || (sampled === previous.sampledMs && window.utilization !== previous.utilization))) {
        next[key] = { ...previous, stale: true }
      } else {
        const resetAt = antigravityStatsDeadline(window, at)
        if (resetAt !== null) {
          next[key] = { stats: { ...window.window_stats! }, utilization: window.utilization,
            sampledAt: window.utilization_sampled_at!, sampledMs: sampled, resetAt, stale: false }
        } else if (previous) {
          next[key] = { ...previous, stale: true }
        }
      }
      const snapshot = next[key]
      if (snapshot) deadline = Math.min(deadline, snapshot.resetAt)
    }
  }
  antigravityStatsSnapshots.value = next
  if (Number.isFinite(deadline)) {
    antigravityStatsTimer = setTimeout(scheduleAntigravityStatsExpiry, Math.min(deadline - at, 2 ** 31 - 1))
  }
  void nextTick(() => antigravityPeriodGroups.value.forEach(period => validateAntigravityFocus(period.key)))
}
// Ingest source fields after account/batch synchronization, independently of the display clock.
watch([
  () => props.account.id, () => props.account.platform, () => props.account.type,
  () => (usageInfo.value?.antigravity_quota_groups || []).flatMap(group =>
    (group.windows || []).map(window => [group.key, window.bucket_id, window.window, window.resets_at,
      window.utilization, window.window_minutes, window.utilization_sampled_at, window.window_stats,
      window.window_stats?.requests, window.window_stats?.tokens, window.window_stats?.cost,
      window.window_stats?.standard_cost, window.window_stats?.user_cost]))
], scheduleAntigravityStatsExpiry, { immediate: true, flush: 'post' })
const refreshAntigravityStatsWhenVisible = () => {
  if (!document.hidden) scheduleAntigravityStatsExpiry()
}
onMounted(() => document.addEventListener('visibilitychange', refreshAntigravityStatsWhenVisible))
onBeforeUnmount(() => {
  clearAntigravityStatsExpiry()
  antigravityStatsSnapshots.value = {}
  document.removeEventListener('visibilitychange', refreshAntigravityStatsWhenVisible)
})

// ===== Antigravity quota from API (usageInfo.antigravity_quota) =====

// 从 API 配额数据中获取使用率（多模型取最高使用率）
const getAntigravityUsageFromAPI = (
  models: string[] | ((model: string) => boolean)
): AntigravityUsageResult | null => {
  const quota = usageInfo.value?.antigravity_quota
  if (!quota) return null
  const matches = typeof models === 'function' ? models : (model: string) => models.includes(model)
  let found = false
  let maxUtilization = 0
  let earliestReset: string | null = null

  for (const [model, modelQuota] of Object.entries(quota)) {
    if (!matches(model.trim().toLowerCase()) || !modelQuota ||
      typeof modelQuota.utilization !== 'number' || !Number.isFinite(modelQuota.utilization) ||
      modelQuota.utilization < 0) continue
    found = true
    maxUtilization = Math.max(maxUtilization, modelQuota.utilization)
    if (modelQuota.reset_time && Number.isFinite(Date.parse(modelQuota.reset_time)) &&
      (!earliestReset || Date.parse(modelQuota.reset_time) < Date.parse(earliestReset))) {
      earliestReset = modelQuota.reset_time
    }
  }

  return found ? { utilization: maxUtilization, resetTime: earliestReset } : null
}

// Gemini 3 Pro from API
const antigravity3ProUsageFromAPI = computed(() =>
  getAntigravityUsageFromAPI(['gemini-3-pro-low', 'gemini-3-pro-high', 'gemini-3-pro-preview'])
)

// Argon has an independent quota across all current and future model variants.
const antigravityArgonUsageFromAPI = computed(() =>
  getAntigravityUsageFromAPI(model => model.startsWith('gemini-4-argon'))
)

// Gemini 3 Flash from API
const antigravity3FlashUsageFromAPI = computed(() => getAntigravityUsageFromAPI(['gemini-3-flash']))

// Gemini Image from API
const antigravity3ImageUsageFromAPI = computed(() =>
  getAntigravityUsageFromAPI(['gemini-2.5-flash-image', 'gemini-3.1-flash-image', 'gemini-3-pro-image'])
)

// Claude from API (all Claude model variants)
const antigravityClaudeUsageFromAPI = computed(() =>
  getAntigravityUsageFromAPI([
    'claude-fable-5-1',
    'claude-fable-5',
    'claude-sonnet-4-5', 'claude-opus-4-5-thinking',
    'claude-sonnet-4-6', 'claude-opus-4-6', 'claude-opus-4-6-thinking',
    'claude-opus-4-7', 'claude-opus-4-8',
  ])
)

const antigravityModelFallbackBars = computed(() => {
  const familiesWithWindows = new Set(antigravityQuotaGroupBars.value.map(bar => bar.family))
  const models: Array<{
    key: string
    family: AntigravityQuotaFamily
    color: AntigravityQuotaColor
    usage: AntigravityUsageResult | null
    title?: string
  }> = [
    { key: 'gemini3Pro', family: 'Gemini', color: 'indigo', usage: antigravity3ProUsageFromAPI.value },
    { key: 'gemini4Argon', family: 'Argon', color: 'indigo', usage: antigravityArgonUsageFromAPI.value,
      title: t('admin.accounts.usageWindow.gemini4ArgonHint') },
    { key: 'gemini3Flash', family: 'Gemini', color: 'emerald', usage: antigravity3FlashUsageFromAPI.value },
    { key: 'gemini3Image', family: 'Gemini', color: 'purple', usage: antigravity3ImageUsageFromAPI.value },
    { key: 'claude', family: 'Other', color: 'amber', usage: antigravityClaudeUsageFromAPI.value }
  ]
  return models.filter((bar): bar is typeof bar & { usage: AntigravityUsageResult } =>
    !familiesWithWindows.has(bar.family) && !antigravityHiddenFamilies.value.has(bar.family) && bar.usage !== null
  ).map(bar => ({ ...bar, label: t(`admin.accounts.usageWindow.${bar.key}`) }))
})

const aiCreditsDisplay = computed(() => {
  const credits = usageInfo.value?.ai_credits
  if (!credits || credits.length === 0) return null
  const total = credits.reduce((sum, credit) => sum + (credit.amount ?? 0), 0)
  if (total <= 0) return null
  return total.toFixed(0)
})

const kiroCredit = computed(() => usageInfo.value?.kiro_credit ?? null)
const formatKiroCreditValue = (value?: number | null) => {
  if (value == null || Number.isNaN(value)) return '-'
  return Number.isInteger(value) ? value.toFixed(0) : value.toFixed(2)
}
const formatKiroCreditUsed = computed(() => formatKiroCreditValue(kiroCredit.value?.used))
const formatKiroCreditLimit = computed(() => formatKiroCreditValue(kiroCredit.value?.limit))

// Gemini 账户类型（从 credentials 中提取）
const geminiTier = computed(() => {
  if (props.account.platform !== 'gemini') return null
  const creds = props.account.credentials as GeminiCredentials | undefined
  return creds?.tier_id || null
})

const geminiOAuthType = computed(() => {
  if (props.account.platform !== 'gemini') return null
  const creds = props.account.credentials as GeminiCredentials | undefined
  return (creds?.oauth_type || '').trim() || null
})

const showGeminiQuotaPolicy = computed(() => {
  return !isGeminiVertex.value
})

// Gemini 是否为 Code Assist OAuth
const isGeminiCodeAssist = computed(() => {
  if (props.account.platform !== 'gemini') return false
  const creds = props.account.credentials as GeminiCredentials | undefined
  return creds?.oauth_type === 'code_assist' || (!creds?.oauth_type && !!creds?.project_id)
})

const geminiChannelShort = computed((): 'ai studio' | 'vertex' | 'gcp' | 'google one' | 'client' | null => {
  if (props.account.platform !== 'gemini') return null

  if (isGeminiVertex.value) return 'vertex'
  // API Key accounts are AI Studio.
  if (props.account.type === 'apikey') return 'ai studio'

  if (geminiOAuthType.value === 'google_one') return 'google one'
  if (isGeminiCodeAssist.value) return 'gcp'
  if (geminiOAuthType.value === 'ai_studio') return 'client'

  // Fallback (unknown legacy data): treat as AI Studio.
  return 'ai studio'
})

const geminiUserLevel = computed((): string | null => {
  if (props.account.platform !== 'gemini') return null
  if (isGeminiVertex.value) return null

  const tier = (geminiTier.value || '').toString().trim()
  const tierLower = tier.toLowerCase()
  const tierUpper = tier.toUpperCase()

  // Google One: free / pro / ultra
  if (geminiOAuthType.value === 'google_one') {
    if (tierLower === 'google_one_free') return 'free'
    if (tierLower === 'google_ai_pro') return 'pro'
    if (tierLower === 'google_ai_ultra') return 'ultra'

    // Backward compatibility (legacy tier markers)
    if (tierUpper === 'AI_PREMIUM' || tierUpper === 'GOOGLE_ONE_STANDARD') return 'pro'
    if (tierUpper === 'GOOGLE_ONE_UNLIMITED') return 'ultra'
    if (tierUpper === 'FREE' || tierUpper === 'GOOGLE_ONE_BASIC' || tierUpper === 'GOOGLE_ONE_UNKNOWN' || tierUpper === '') return 'free'

    return null
  }

  // GCP Code Assist: standard / enterprise
  if (isGeminiCodeAssist.value) {
    if (tierLower === 'gcp_enterprise') return 'enterprise'
    if (tierLower === 'gcp_standard') return 'standard'

    // Backward compatibility
    if (tierUpper.includes('ULTRA') || tierUpper.includes('ENTERPRISE')) return 'enterprise'
    return 'standard'
  }

  // AI Studio (API Key) and Client OAuth: free / paid
  if (props.account.type === 'apikey' || geminiOAuthType.value === 'ai_studio') {
    if (tierLower === 'aistudio_paid') return 'paid'
    if (tierLower === 'aistudio_free') return 'free'

    // Backward compatibility
    if (tierUpper.includes('PAID') || tierUpper.includes('PAYG') || tierUpper.includes('PAY')) return 'paid'
    if (tierUpper.includes('FREE')) return 'free'
    if (props.account.type === 'apikey') return 'free'
    return null
  }

  return null
})

// Gemini 认证类型（按要求：授权方式简称 + 用户等级）
const geminiAuthTypeLabel = computed(() => {
  if (props.account.platform !== 'gemini') return null
  if (!geminiChannelShort.value) return null
  return geminiUserLevel.value ? `${geminiChannelShort.value} ${geminiUserLevel.value}` : geminiChannelShort.value
})

// Gemini 账户类型徽章样式（统一样式）
const geminiTierClass = computed(() => {
  // Use channel+level to choose a stable color without depending on raw tier_id variants.
  const channel = geminiChannelShort.value
  const level = geminiUserLevel.value

  if (channel === 'client' || channel === 'ai studio' || channel === 'vertex') {
    return 'bg-blue-100 text-blue-600 dark:bg-blue-900/40 dark:text-blue-300'
  }

  if (channel === 'google one') {
    if (level === 'ultra') return 'bg-purple-100 text-purple-600 dark:bg-purple-900/40 dark:text-purple-300'
    if (level === 'pro') return 'bg-blue-100 text-blue-600 dark:bg-blue-900/40 dark:text-blue-300'
    return 'bg-gray-100 text-gray-600 dark:bg-gray-700 dark:text-gray-300'
  }

  if (channel === 'gcp') {
    if (level === 'enterprise') return 'bg-purple-100 text-purple-600 dark:bg-purple-900/40 dark:text-purple-300'
    return 'bg-blue-100 text-blue-600 dark:bg-blue-900/40 dark:text-blue-300'
  }

  return ''
})

// Gemini 配额政策信息
const geminiQuotaPolicyChannel = computed(() => {
  if (geminiOAuthType.value === 'google_one') {
    return t('admin.accounts.gemini.quotaPolicy.rows.googleOne.channel')
  }
  if (isGeminiCodeAssist.value) {
    return t('admin.accounts.gemini.quotaPolicy.rows.gcp.channel')
  }
  return t('admin.accounts.gemini.quotaPolicy.rows.aiStudio.channel')
})

const geminiQuotaPolicyLimits = computed(() => {
  const tierLower = (geminiTier.value || '').toString().trim().toLowerCase()

  if (geminiOAuthType.value === 'google_one') {
    if (tierLower === 'google_ai_ultra' || geminiUserLevel.value === 'ultra') {
      return t('admin.accounts.gemini.quotaPolicy.rows.googleOne.limitsUltra')
    }
    if (tierLower === 'google_ai_pro' || geminiUserLevel.value === 'pro') {
      return t('admin.accounts.gemini.quotaPolicy.rows.googleOne.limitsPro')
    }
    return t('admin.accounts.gemini.quotaPolicy.rows.googleOne.limitsFree')
  }

  if (isGeminiCodeAssist.value) {
    if (tierLower === 'gcp_enterprise' || geminiUserLevel.value === 'enterprise') {
      return t('admin.accounts.gemini.quotaPolicy.rows.gcp.limitsEnterprise')
    }
    return t('admin.accounts.gemini.quotaPolicy.rows.gcp.limitsStandard')
  }

  // AI Studio (API Key / custom OAuth)
  if (tierLower === 'aistudio_paid' || geminiUserLevel.value === 'paid') {
    return t('admin.accounts.gemini.quotaPolicy.rows.aiStudio.limitsPaid')
  }
  return t('admin.accounts.gemini.quotaPolicy.rows.aiStudio.limitsFree')
})

const geminiQuotaPolicyDocsUrl = computed(() => {
  if (geminiOAuthType.value === 'google_one' || isGeminiCodeAssist.value) {
    return 'https://developers.google.com/gemini-code-assist/resources/quotas'
  }
  return 'https://ai.google.dev/pricing'
})

const geminiUsesSharedDaily = computed(() => {
  if (props.account.platform !== 'gemini') return false
  // Per requirement: Google One & GCP are shared RPD pools (no per-model breakdown).
  return (
    !!usageInfo.value?.gemini_shared_daily ||
    !!usageInfo.value?.gemini_shared_minute ||
    geminiOAuthType.value === 'google_one' ||
    isGeminiCodeAssist.value
  )
})

const geminiUsageBars = computed(() => {
  if (props.account.platform !== 'gemini') return []
  if (!usageInfo.value) return []

  const bars: Array<{
    key: string
    label: string
    utilization: number
    resetsAt: string | null
    windowStats?: WindowStats | null
    color: 'indigo' | 'emerald'
  }> = []

  if (geminiUsesSharedDaily.value) {
    const sharedDaily = usageInfo.value.gemini_shared_daily
    if (sharedDaily) {
      bars.push({
        key: 'shared_daily',
        label: '1d',
        utilization: sharedDaily.utilization,
        resetsAt: sharedDaily.resets_at,
        windowStats: sharedDaily.window_stats,
        color: 'indigo'
      })
    }
    return bars
  }

  const pro = usageInfo.value.gemini_pro_daily
  if (pro) {
    bars.push({
      key: 'pro_daily',
      label: 'pro',
      utilization: pro.utilization,
      resetsAt: pro.resets_at,
      windowStats: pro.window_stats,
      color: 'indigo'
      })
  }

  const flash = usageInfo.value.gemini_flash_daily
  if (flash) {
    bars.push({
      key: 'flash_daily',
      label: 'flash',
      utilization: flash.utilization,
      resetsAt: flash.resets_at,
      windowStats: flash.window_stats,
      color: 'emerald'
    })
  }

  return bars
})

interface GrokQuotaBarInfo {
  utilization: number
  resetsAt: string | null
  windowStats?: WindowStats | null
}

const grokBilling = computed(() => usageInfo.value?.grok_billing || null)
const grokLocalUsage7d = computed(() => (
  usageInfo.value?.grok_local_usage_7d || usageInfo.value?.seven_day?.window_stats || null
))
const grokLocalUsageMonthly = computed(() => (
  usageInfo.value?.grok_local_usage_monthly || usageInfo.value?.thirty_day?.window_stats || null
))
const grokWeeklyBillingBar = computed((): GrokQuotaBarInfo | null => {
  const billing = grokBilling.value
  if (billing?.period_type?.toLowerCase() !== 'weekly' || billing.usage_percent == null) {
    return null
  }
  return {
    utilization: Math.min(100, Math.max(0, billing.usage_percent)),
    resetsAt: billing.period_end || null,
    windowStats: grokLocalUsage7d.value
  }
})
// Monthly used/limit % from billing probe (used_percent or derived from cents).
const grokMonthlyBillingBar = computed((): GrokQuotaBarInfo | null => {
  const billing = grokBilling.value
  if (!billing) return null
  let utilization: number | null = null
  if (billing.used_percent != null && Number.isFinite(billing.used_percent)) {
    utilization = billing.used_percent
  } else if (
    billing.monthly_limit_cents != null &&
    billing.monthly_limit_cents > 0 &&
    billing.used_cents != null
  ) {
    utilization = (billing.used_cents / billing.monthly_limit_cents) * 100
  }
  if (utilization == null) return null
  // Avoid duplicating the weekly bar when period_type is weekly-only without monthly.
  if (billing.period_type?.toLowerCase() === 'weekly' && billing.monthly_limit_cents == null) {
    return null
  }
  return {
    utilization: Math.min(100, Math.max(0, utilization)),
    resetsAt: billing.billing_period_end || billing.period_end || null,
    windowStats: grokLocalUsageMonthly.value
  }
})
const formatGrokMoney = (value?: number | null) => {
  if (value == null || Number.isNaN(value)) return '0'
  if (value >= 1000) return formatCompactNumber(value)
  if (value >= 100) return value.toFixed(0)
  if (value >= 10) return value.toFixed(1)
  return value.toFixed(2)
}
// Prepaid chip only when there is a positive prepaid balance.
// Used/limit only when monthly limit is a positive number (0 means unlimited / unset).
const grokPrepaidMoneyLine = computed(() => {
  const billing = grokBilling.value
  if (!billing) return null
  const prepaid = billing.prepaid_balance
  const showPrepaid = prepaid != null && Number.isFinite(prepaid) && prepaid > 0
  const limitRaw =
    billing.monthly_limit != null
      ? billing.monthly_limit
      : billing.monthly_limit_cents != null
        ? billing.monthly_limit_cents / 100
        : null
  const showUsedLimit = limitRaw != null && Number.isFinite(limitRaw) && limitRaw > 0
  if (!showPrepaid && !showUsedLimit) return null
  const used =
    billing.monthly_used != null
      ? billing.monthly_used
      : billing.used_cents != null
        ? billing.used_cents / 100
        : 0
  return {
    showPrepaid,
    showUsedLimit,
    prepaid: showPrepaid ? formatGrokMoney(prepaid) : null,
    used: showUsedLimit ? formatGrokMoney(used) : null,
    limit: showUsedLimit ? formatGrokMoney(limitRaw) : null
  }
})
const grokPlanLabelIsFree = (value: string) => value.includes('free') || value.includes('basic')
const grokPlanLabelIsPaid = (value: string) => {
  return value !== '' && !grokPlanLabelIsFree(value) && !value.includes('unknown')
}
const grokIsFree = computed(() => {
  if (props.account.platform !== 'grok' || props.account.type !== 'oauth') return false
  const billing = grokBilling.value
  const plan = (billing?.plan || '').trim().toLowerCase()
  const tier = (usageInfo.value?.subscription_tier || '').trim().toLowerCase()
  const entitlement = (usageInfo.value?.grok_entitlement_status || '').toLowerCase()
  if (grokPlanLabelIsFree(tier)) return true
  if (grokPlanLabelIsPaid(tier)) return false
  if (
    billing?.usage_percent != null ||
    billing?.used_percent != null ||
    (billing?.monthly_limit_cents != null && billing.monthly_limit_cents > 0)
  ) return false
  if (grokPlanLabelIsPaid(plan)) return false
  if (
    grokPlanLabelIsFree(plan) ||
    grokPlanLabelIsFree(entitlement)
  ) return true
  return billing != null
})
const grokFreeQuotaUsage = computed(() => usageInfo.value?.grok_local_usage_24h || null)
const grokFreeTokenBar = computed(() => {
  if (!grokIsFree.value || !grokFreeQuotaUsage.value) return null
  const limit = usageInfo.value?.grok_free_token_limit
  if (typeof limit !== 'number' || limit <= 0) return null
  const used = Math.max(0, grokFreeQuotaUsage.value.tokens || 0)
  return { utilization: Math.min(100, (used / limit) * 100), limit }
})
const grokQuotaUnknown = computed(() => {
  if (props.account.platform !== 'grok') return false
  if (grokIsFree.value) {
    return !grokFreeTokenBar.value
  }
  if (grokWeeklyBillingBar.value || grokMonthlyBillingBar.value || grokPrepaidMoneyLine.value) {
    return false
  }
  return usageInfo.value?.grok_quota_snapshot_state !== 'observed'
})
const grokQuotaUnknownLabel = computed(() => {
  return usageInfo.value?.grok_quota_snapshot_state === 'no_headers'
    ? t('admin.accounts.usageWindow.grokNoHeaders')
    : t('admin.accounts.usageWindow.grokUnknown')
})
const grokRetryAfterLabel = computed(() => {
  const seconds = usageInfo.value?.grok_retry_after_seconds
  if (seconds == null || seconds <= 0) return null
  if (seconds < 60) return `${seconds}s`
  const minutes = Math.ceil(seconds / 60)
  return `${minutes}m`
})

// 检测账户是否有不合格状态（ineligibleTiers）
const hasIneligibleTiers = computed(() => {
  const extra = props.account.extra as Record<string, unknown> | undefined
  if (!extra) return false

  const loadCodeAssist = extra.load_code_assist as Record<string, unknown> | undefined
  if (!loadCodeAssist) return false

  const ineligibleTiers = loadCodeAssist.ineligibleTiers as unknown[] | undefined
  return Array.isArray(ineligibleTiers) && ineligibleTiers.length > 0
})

// Antigravity 403 forbidden 状态
const isForbidden = computed(() => !!usageInfo.value?.is_forbidden)
const forbiddenType = computed(() => usageInfo.value?.forbidden_type || 'forbidden')
const validationURL = computed(() => usageInfo.value?.validation_url || '')

// 需要重新授权（401）
const needsReauth = computed(() => !!usageInfo.value?.needs_reauth)

// 降级错误标签（rate_limited / network_error）
const usageErrorLabel = computed(() => {
  const code = usageInfo.value?.error_code
  if (code === 'rate_limited') return t('admin.accounts.rateLimited')
  return t('admin.accounts.usageError')
})

const forbiddenLabel = computed(() => {
  switch (forbiddenType.value) {
    case 'validation':
      return t('admin.accounts.forbiddenValidation')
    case 'violation':
      return t('admin.accounts.forbiddenViolation')
    default:
      return t('admin.accounts.forbidden')
  }
})

const forbiddenBadgeClass = computed(() => {
  if (forbiddenType.value === 'validation') {
    return 'bg-yellow-100 text-yellow-700 dark:bg-yellow-900/40 dark:text-yellow-300'
  }
  return 'bg-red-100 text-red-700 dark:bg-red-900/40 dark:text-red-300'
})

const linkCopied = ref(false)
const copyValidationURL = async () => {
  if (!validationURL.value) return
  try {
    await navigator.clipboard.writeText(validationURL.value)
    linkCopied.value = true
    setTimeout(() => { linkCopied.value = false }, 2000)
  } catch {
    // fallback: ignore
  }
}

const isAnthropicOAuthOrSetupToken = computed(() => {
  return props.account.platform === 'anthropic' && (props.account.type === 'oauth' || props.account.type === 'setup-token')
})

const requestParentBatchUsage = (options?: { force?: boolean; bypassCache?: boolean }) => {
  if (!isBatchManaged.value || !shouldFetchUsage.value) return
  props.requestBatchedUsage?.(props.account, options)
}

const mergeAntigravityPartialUsage = (nextUsage: AccountUsageInfo): AccountUsageInfo => {
  if (nextUsage === usageInfo.value) return nextUsage
  if (props.account.platform !== 'antigravity' || props.account.type !== 'oauth') {
    antigravityRetainedWindows.value = new Set()
    return nextUsage
  }
  if (nextUsage.antigravity_quota_groups != null) {
    // Preserve retained-window identity when the parent echoes a partial snapshot.
    const retained = new Set<string>()
    for (const group of nextUsage.antigravity_quota_groups) {
      for (const window of group.windows || []) {
        const key = antigravityStatsKey(window)
        if (key && !window.window_stats && antigravityRetainedWindows.value.has(key)) retained.add(key)
      }
    }
    antigravityRetainedWindows.value = retained
    return nextUsage
  }
  const retained = new Set<string>()
  const groups = (usageInfo.value?.antigravity_quota_groups || []).map(group => ({ ...group,
    windows: group.windows.filter(window => Boolean(antigravitySnapshot(window))).map(window => {
      retained.add(antigravityStatsKey(window)!)
      return { ...window, window_stats: null }
    })
  })).filter(group => group.windows.length)
  antigravityRetainedWindows.value = retained
  return groups.length ? { ...nextUsage, antigravity_quota_groups: groups } : nextUsage
}

const syncManagedUsageState = () => {
  if (!isBatchManaged.value) return

  const nextUsage = props.batchedUsage ?? null
  if (nextUsage?.siwc_parent_unavailable) {
    usageInfo.value = nextUsage
    loading.value = false
    error.value = null
    refreshError.value = null
    return
  }
  const rawError = props.batchedUsageError || nextUsage?.error
  const nextError = rawError ? extractUsageErrorMessage(rawError, t('common.error')) : null

  if (nextError) {
    const hasDegradedOpenAIUsage = props.account.platform === 'openai' &&
      props.account.type === 'oauth' && !isOpenAILoginAccount.value &&
      Boolean(nextUsage?.five_hour || nextUsage?.seven_day || nextUsage?.plus_priority)
    const lastSuccessfulUsage = nextUsage?.firefly_adobe ? nextUsage : usageInfo.value ??
      (nextUsage && (!nextUsage.error || hasDegradedOpenAIUsage) ? nextUsage : null)
    if (lastSuccessfulUsage) {
      usageInfo.value = lastSuccessfulUsage
      refreshError.value = nextError
      error.value = null
    } else {
      error.value = nextError
      refreshError.value = null
    }
  } else if (nextUsage && !nextUsage.error) {
    usageInfo.value = mergeAntigravityPartialUsage(nextUsage)
    error.value = null
    refreshError.value = null
  } else if (isSIWC.value) {
    usageInfo.value = null
    error.value = null
    refreshError.value = null
  }

  loading.value = props.batchedUsageLoading === true
}

const getAutoLoadSource = (): 'passive' | undefined => {
  return isAnthropicOAuthOrSetupToken.value ? 'passive' : undefined
}

interface LoadUsageOptions {
  source?: 'passive' | 'active'
  bypassCache?: boolean
  force?: boolean
  useGlobalLoading?: boolean
  errorTarget?: 'primary' | 'refresh'
}

const loadUsage = async (options?: LoadUsageOptions) => {
  if (!shouldFetchUsage.value) return

  const errorTarget = options?.errorTarget ?? 'primary'
  if (errorTarget === 'refresh') refreshError.value = null

  if (isBatchManaged.value) {
    requestParentBatchUsage(options?.force
      ? { force: true }
      : { force: false, bypassCache: options?.bypassCache === true })
    return
  }

  const requestAccount = props.account
  const requestAccountId = requestAccount.id
  const requestVersion = usageRequestVersion.value
  const useGlobalLoading = options?.useGlobalLoading !== false

  pruneUsageCache()
  if (!options?.bypassCache || requestAccount.status !== 'active') {
    const cached = _usageCache.get(requestAccountId)
    if (
      cached &&
      cached.refreshKey === usageRefreshKey.value &&
      cached.version === requestVersion &&
      Date.now() - cached.ts < (isFireFlyAdobeAccount.value ? 3 * 60 * 1000 : USAGE_CACHE_TTL)
    ) {
      usageInfo.value = mergeAntigravityPartialUsage(cached.data)
      if (useGlobalLoading) loading.value = false
      return
    }
  }

  const requestSequence = ++latestUsageRequestSequence
  const isCurrentRequest = () => {
    return !unmounted.value &&
      props.account.id === requestAccountId &&
      usageRequestVersion.value === requestVersion &&
      requestSequence === latestUsageRequestSequence
  }

  if (useGlobalLoading) loading.value = true
  error.value = null
  const refreshKey = usageRefreshKey.value

  const setUsageError = (cause: unknown, fallbackUsage?: AccountUsageInfo) => {
    const message = extractUsageErrorMessage(cause, t('common.error'))
    if (errorTarget === 'refresh' || usageInfo.value) {
      refreshError.value = message
    } else if (fallbackUsage) {
      // Keep useful degraded usage visible, without mutating or caching the response.
      usageInfo.value = { ...fallbackUsage, error: message }
      refreshError.value = message
    } else {
      error.value = message
    }
  }

  try {
    const fetchFn = () => options?.force
      ? adminAPI.accounts.getUsage(requestAccountId, options?.source, { force: true })
      : options?.source
        ? adminAPI.accounts.getUsage(requestAccountId, options.source)
        : adminAPI.accounts.getUsage(requestAccountId)
    const result = await (isFireFlyAdobeAccount.value
      ? fetchFireflyUsage(`${requestAccountId}:${requestVersion}`, fetchFn)
      : enqueueUsageRequest(requestAccount, fetchFn))
    if (!isCurrentRequest()) return

    if (result.siwc_parent_unavailable) {
      _usageCache.delete(requestAccountId)
      usageInfo.value = result
      return
    }
    if (result.error) {
      if (result.firefly_adobe) usageInfo.value = result
      setUsageError(result.error, result)
      return
    }
    usageInfo.value = mergeAntigravityPartialUsage(result)
    cacheSuccessfulUsage(requestAccountId, result, refreshKey, requestVersion)
    refreshError.value = null
  } catch (e: unknown) {
    if (!isCurrentRequest()) return

    const status = (e as { status?: number })?.status
    if (isSIWC.value && (status === 403 || status === 404)) {
      _usageCache.delete(requestAccountId)
      usageInfo.value = { siwc_parent_unavailable: true, updated_at: null, five_hour: null, seven_day: null, seven_day_sonnet: null }
      return
    }
    setUsageError(e)
    console.error('Failed to load usage:', e)
  } finally {
    if (isCurrentRequest() && useGlobalLoading) loading.value = false
  }
}

const loadActiveUsage = async () => {
  if (activeQueryLoading.value || props.account.siwc_usage_refreshable === false) return
  const accountId = props.account.id
  const activeQuerySequence = ++latestActiveQuerySequence
  const batchManaged = isBatchManaged.value
  let batchRequestQueued = false
  activeQueryLoading.value = true
  try {
    await loadUsage({
      source: 'active',
      force: true,
      bypassCache: true,
      useGlobalLoading: false,
      errorTarget: 'refresh'
    })
    if (batchManaged) {
      batchRequestQueued = true
      activeQueryBatchPending = true
      activeQueryBatchLoadingObserved = props.batchedUsageLoading === true
      setTimeout(() => {
        if (
          activeQueryBatchPending &&
          !activeQueryBatchLoadingObserved &&
          props.batchedUsageLoading !== true &&
          !unmounted.value &&
          props.account.id === accountId &&
          activeQuerySequence === latestActiveQuerySequence
        ) {
          activeQueryBatchPending = false
          activeQueryLoading.value = false
        }
      }, 0)
    } else if (!unmounted.value && activeQuerySequence === latestActiveQuerySequence && !error.value && !refreshError.value && !usageInfo.value?.siwc_parent_unavailable) {
      emit('usage-refreshed')
    }
  } finally {
    if (
      !batchRequestQueued &&
      !unmounted.value &&
      props.account.id === accountId &&
      activeQuerySequence === latestActiveQuerySequence
    ) {
      activeQueryLoading.value = false
    }
  }
}

const clearPendingAutoLoad = () => {
  pendingAutoLoad.value = false
  pendingAutoLoadSource.value = undefined
  pendingAutoLoadBypassCache.value = false
}

const flushPendingAutoLoad = () => {
  if (!shouldAutoFetchUsage.value) {
    clearPendingAutoLoad()
    return
  }
  if (!pendingAutoLoad.value) return
  const source = pendingAutoLoadSource.value
  const bypassCache = pendingAutoLoadBypassCache.value
  clearPendingAutoLoad()
  loadUsage({ source, bypassCache }).catch((e) => {
    console.error('Failed to load deferred usage:', e)
  })
}

const requestAutoLoad = (options?: LoadUsageOptions) => {
  if (!shouldAutoFetchUsage.value) {
    clearPendingAutoLoad()
    return
  }
  if (shouldLazyLoadOnMobile.value && !hasEnteredViewport.value) {
    pendingAutoLoad.value = true
    pendingAutoLoadSource.value = options?.source
    pendingAutoLoadBypassCache.value = pendingAutoLoadBypassCache.value || !!options?.bypassCache
    return
  }
  loadUsage(options).catch((e) => {
    console.error('Failed to auto load usage:', e)
  })
}

const detachVisibilityObserver = () => {
  visibilityObserver?.disconnect()
  visibilityObserver = null
}

const attachVisibilityObserver = () => {
  detachVisibilityObserver()
  if (!shouldLazyLoadOnMobile.value || hasEnteredViewport.value) return
  if (typeof window === 'undefined' || typeof IntersectionObserver === 'undefined') {
    hasEnteredViewport.value = true
    flushPendingAutoLoad()
    return
  }
  if (!rootRef.value) return

  const observer = new IntersectionObserver((entries) => {
    if (visibilityObserver !== observer || !shouldLazyLoadOnMobile.value) return
    if (!entries.some((entry) => entry.isIntersecting)) return
    hasEnteredViewport.value = true
    observer.disconnect()
    visibilityObserver = null
    flushPendingAutoLoad()
  }, {
    root: null,
    rootMargin: '200px 0px',
    threshold: 0.01
  })
  visibilityObserver = observer
  observer.observe(rootRef.value)
}

// The probe persists upstream quota state. Merge the observed snapshot immediately,
// then refresh through the same queued/batched usage path used by the rest of the cell.
const handleGrokProbed = async (result: GrokQuotaProbeResult) => {
  const current = usageInfo.value
  if (current) {
    const snapshot = result.snapshot
    const statusCode = snapshot?.status_code ?? result.status_code
    const hasActiveProbeSnapshot = snapshot != null && (
      result.source === 'active_probe' ||
      result.source === 'hybrid_probe' ||
      snapshot.observation_source === 'active_probe'
    )
    const probeSucceeded = hasActiveProbeSnapshot &&
      statusCode != null && statusCode >= 200 && statusCode < 300
    const snapshotEntitlement = snapshot?.entitlement_status?.trim()
    const currentEntitlement = current.grok_entitlement_status?.trim()
    const entitlementStatus = snapshotEntitlement || (
      probeSucceeded && currentEntitlement?.toLowerCase() === 'forbidden'
        ? undefined
        : current.grok_entitlement_status
    )
    const merged: AccountUsageInfo = {
      ...current,
      grok_billing: result.billing ?? current.grok_billing,
      grok_local_usage_24h: result.local_usage_24h ?? current.grok_local_usage_24h,
      grok_local_usage_7d: result.local_usage_7d ?? current.grok_local_usage_7d,
      grok_local_usage_monthly: result.local_usage_monthly ?? current.grok_local_usage_monthly,
      grok_request_quota: snapshot?.requests ?? current.grok_request_quota,
      grok_token_quota: snapshot?.tokens ?? current.grok_token_quota,
      grok_retry_after_seconds: snapshot?.retry_after_seconds ?? current.grok_retry_after_seconds,
      grok_entitlement_status: entitlementStatus,
      grok_quota_snapshot_state: result.billing
        ? 'billing_observed'
        : snapshot?.headers_observed
          ? 'observed'
          : current.grok_quota_snapshot_state,
      grok_last_quota_probe_at: result.billing?.fetched_at ?? snapshot?.last_probe_at ?? current.grok_last_quota_probe_at,
      grok_last_headers_seen_at: snapshot?.last_headers_seen_at ?? current.grok_last_headers_seen_at,
      grok_last_status_code: result.status_code ?? snapshot?.status_code ?? current.grok_last_status_code,
      is_forbidden: probeSucceeded ? false : current.is_forbidden,
      forbidden_reason: probeSucceeded ? undefined : current.forbidden_reason,
      forbidden_type: probeSucceeded ? undefined : current.forbidden_type,
      validation_url: probeSucceeded ? undefined : current.validation_url,
      needs_verify: probeSucceeded ? false : current.needs_verify,
      is_banned: probeSucceeded ? false : current.is_banned,
      error: result.billing || snapshot ? undefined : current.error,
      error_code: result.billing || snapshot ? undefined : current.error_code
    }
    usageInfo.value = merged
    cacheSuccessfulUsage(props.account.id, merged, usageRefreshKey.value, usageRequestVersion.value)
  }

  if (isBatchManaged.value) {
    requestParentBatchUsage({ force: true })
    return
  }
  await loadUsage({
    source: 'active',
    force: true,
    bypassCache: true,
    useGlobalLoading: false,
    errorTarget: 'refresh'
  })
}

// ===== API Key quota progress bars =====

interface QuotaBarInfo {
  utilization: number
  resetsAt: string | null
}

const makeQuotaBar = (
  used: number,
  limit: number,
  startKey?: string
): QuotaBarInfo => {
  const utilization = limit > 0 ? (used / limit) * 100 : 0
  let resetsAt: string | null = null
  if (startKey) {
    const extra = props.account.extra as Record<string, unknown> | undefined
    const isDaily = startKey.includes('daily')
    const mode = isDaily
      ? (extra?.quota_daily_reset_mode as string) || 'rolling'
      : (extra?.quota_weekly_reset_mode as string) || 'rolling'

    if (mode === 'fixed') {
      // Use pre-computed next reset time for fixed mode
      const resetAtKey = isDaily ? 'quota_daily_reset_at' : 'quota_weekly_reset_at'
      resetsAt = (extra?.[resetAtKey] as string) || null
    } else {
      // Rolling mode: compute from start + period
      const startStr = extra?.[startKey] as string | undefined
      if (startStr) {
        const startDate = new Date(startStr)
        const periodMs = isDaily ? 24 * 60 * 60 * 1000 : 7 * 24 * 60 * 60 * 1000
        resetsAt = new Date(startDate.getTime() + periodMs).toISOString()
      }
    }
  }
  return { utilization, resetsAt }
}

const hasApiKeyQuota = computed(() => {
  if (!supportsAccountQuota(props.account.type)) return false
  return (
    (props.account.quota_daily_limit ?? 0) > 0 ||
    (props.account.quota_weekly_limit ?? 0) > 0 ||
    (props.account.quota_limit ?? 0) > 0
  )
})

const quotaDailyBar = computed((): QuotaBarInfo | null => {
  const limit = props.account.quota_daily_limit ?? 0
  if (limit <= 0) return null
  return makeQuotaBar(props.account.quota_daily_used ?? 0, limit, 'quota_daily_start')
})

const quotaWeeklyBar = computed((): QuotaBarInfo | null => {
  const limit = props.account.quota_weekly_limit ?? 0
  if (limit <= 0) return null
  return makeQuotaBar(props.account.quota_weekly_used ?? 0, limit, 'quota_weekly_start')
})

const quotaTotalBar = computed((): QuotaBarInfo | null => {
  const limit = props.account.quota_limit ?? 0
  if (limit <= 0) return null
  return makeQuotaBar(props.account.quota_used ?? 0, limit)
})

const handleQuotaResetAccountUpdated = (account: Account) => {
  emit('account-updated', account)
}

const handleOllamaCloudUsageUpdated = (state: NonNullable<Account['ollama_cloud_usage']>) => {
  emit('account-updated', { ...props.account, ollama_cloud_usage: state })
}

const handleOpenCodeGoUsageUpdated = (state: NonNullable<Account['opencode_go_usage']>) => {
  emit('account-updated', { ...props.account, opencode_go_usage: state })
}

// ===== Key account today stats formatters =====

const formatKeyRequests = computed(() => {
  if (!props.todayStats) return ''
  return formatCompactNumber(props.todayStats.requests, { allowBillions: false })
})

const formatKeyTokens = computed(() => {
  if (!props.todayStats) return ''
  return formatCompactNumber(props.todayStats.tokens)
})

const formatKeyCost = computed(() => {
  if (!props.todayStats) return '0.00'
  return props.todayStats.cost.toFixed(2)
})

const formatKeyUserCost = computed(() => {
  if (!props.todayStats || props.todayStats.user_cost == null) return '0.00'
  return props.todayStats.user_cost.toFixed(2)
})

onMounted(() => {
  if (typeof window !== 'undefined') {
    desktopViewportMediaQuery = window.matchMedia(desktopViewportQuery)
    isDesktopViewport.value = desktopViewportMediaQuery.matches
    desktopViewportListener = (event: MediaQueryListEvent) => {
      isDesktopViewport.value = event.matches
    }
    if (typeof desktopViewportMediaQuery.addEventListener === 'function') {
      desktopViewportMediaQuery.addEventListener('change', desktopViewportListener)
    } else {
      desktopViewportMediaQuery.addListener(desktopViewportListener)
    }
  }

  if (isBatchManaged.value) {
    syncManagedUsageState()
    requestParentBatchUsage()
    return
  }

  if (shouldFetchUsage.value && !shouldAutoFetchUsage.value) {
    // 先读前端缓存，未命中再读取后端缓存；异常账号不会触发上游获取。
    void loadUsage({ source: getAutoLoadSource() })
    return
  }
  if (!shouldAutoLoadUsageOnMount.value) return
  requestAutoLoad({ source: getAutoLoadSource() })
})

watch(
  [() => props.account.id, shouldAutoFetchUsage],
  ([nextAccountId, isEligible], [prevAccountId, wasEligible]) => {
    if (nextAccountId === prevAccountId) return

    latestUsageRequestSequence += 1
    latestActiveQuerySequence += 1
    loading.value = false
    activeQueryLoading.value = false
    activeQueryBatchPending = false
    activeQueryBatchLoadingObserved = false
    error.value = null
    refreshError.value = null
    usageInfo.value = null
    linkCopied.value = false
    clearPendingAutoLoad()

    if (!isBatchManaged.value && shouldFetchUsage.value && !isEligible) {
      void loadUsage({ source: getAutoLoadSource() })
    } else if (!isBatchManaged.value && isEligible && wasEligible) {
      requestAutoLoad({ source: getAutoLoadSource() })
    }
  }
)

watch(
  () => [props.batchedUsage, props.batchedUsageError, props.batchedUsageLoading, isBatchManaged.value] as const,
  ([, , batchedUsageLoading, managed]) => {
    syncManagedUsageState()

    if (!activeQueryBatchPending) return
    if (!managed) {
      activeQueryBatchPending = false
      activeQueryBatchLoadingObserved = false
      activeQueryLoading.value = false
      return
    }
    if (batchedUsageLoading) {
      activeQueryBatchLoadingObserved = true
      return
    }
    if (activeQueryBatchLoadingObserved) {
      activeQueryBatchPending = false
      activeQueryBatchLoadingObserved = false
      activeQueryLoading.value = false
    }
  },
  { immediate: true, deep: true }
)

watch(isBatchManaged, (managed, wasManaged) => {
  if (managed && !wasManaged) {
    syncManagedUsageState()
    requestParentBatchUsage()
  }
})

watch(
  () => [props.account.id, props.account.platform, props.account.type, isBatchManaged.value] as const,
  ([accountID, platform, accountType, managed], [previousAccountID, previousPlatform, previousAccountType]) => {
    if (
      accountID === previousAccountID &&
      platform === previousPlatform &&
      accountType === previousAccountType
    ) {
      return
    }
    if (!managed || !shouldFetchUsage.value) return
    syncManagedUsageState()
    requestParentBatchUsage()
  },
  { flush: 'post' }
)

watch(
  [() => props.account.id, usageRefreshKey, shouldAutoFetchUsage],
  ([nextAccountId, nextKey, isEligible], [prevAccountId, prevKey, wasEligible]) => {
    if (nextAccountId !== prevAccountId) return
    if (!prevKey || nextKey === prevKey) return
    if (!isEligible || !wasEligible) return

    if (isBatchManaged.value) {
      requestParentBatchUsage(props.account.platform === 'openai'
        ? { force: false, bypassCache: true }
        : undefined)
      return
    }

    // Keep the last successful snapshot until its replacement succeeds.
    requestAutoLoad({ source: getAutoLoadSource(), bypassCache: true, errorTarget: 'refresh' })
  }
)

watch(usageRequestVersion, (next, previous) => {
  if (next === previous || (!isFireFlyAdobeAccount.value && !isSIWC.value && !props.account.siwc_shadow_id)) return
  latestUsageRequestSequence++
  _usageCache.delete(props.account.id)
  usageInfo.value = null
  error.value = null
  refreshError.value = null
  if (shouldFetchUsage.value) void loadUsage({ bypassCache: true })
})

watch(() => props.sharedUsageRefreshToken, () => {
  if (!isBatchManaged.value && shouldFetchUsage.value) {
    _usageCache.delete(props.account.id)
    void loadUsage({ bypassCache: true })
  }
})

watch(
  () => props.manualRefreshToken,
  (nextToken, prevToken) => {
    if (nextToken === prevToken) return
    if (!shouldAutoFetchUsage.value) return

    if (isBatchManaged.value) {
      requestParentBatchUsage({ force: true })
      return
    }

    const source = getAutoLoadSource()
    loadUsage({ source, bypassCache: true }).catch((e) => {
      console.error('Failed to refresh usage after manual refresh:', e)
    })
  }
)

watch(() => props.account.siwc_usage_readable, (readable) => {
  if (readable !== false) return
  latestUsageRequestSequence++
  _usageCache.delete(props.account.id)
  usageInfo.value = null
  loading.value = false
  error.value = null
  refreshError.value = null
})

watch(shouldAutoFetchUsage, (isEligible, wasEligible) => {
  if (!isEligible) {
    clearPendingAutoLoad()
    return
  }
  if (!wasEligible) {
    requestAutoLoad({ source: getAutoLoadSource(), bypassCache: true })
  }
})

watch(
  [rootRef, shouldLazyLoadOnMobile],
  () => {
    if (shouldLazyLoadOnMobile.value) {
      attachVisibilityObserver()
      return
    }
    detachVisibilityObserver()
  },
  { immediate: true, flush: 'post' }
)

watch(isDesktopViewport, (isDesktop) => {
  if (isDesktop) {
    detachVisibilityObserver()
    hasEnteredViewport.value = true
    flushPendingAutoLoad()
    return
  }
  hasEnteredViewport.value = false
  attachVisibilityObserver()
})

onUnmounted(() => {
  detachVisibilityObserver()
  if (desktopViewportMediaQuery && desktopViewportListener) {
    if (typeof desktopViewportMediaQuery.removeEventListener === 'function') {
      desktopViewportMediaQuery.removeEventListener('change', desktopViewportListener)
    } else {
      desktopViewportMediaQuery.removeListener(desktopViewportListener)
    }
  }
  desktopViewportListener = null
  desktopViewportMediaQuery = null
})
</script>
