<template>
  <AppLayout>
    <TablePageLayout>
      <template #filters>
        <div class="flex flex-wrap-reverse items-start justify-between gap-3">
          <AccountTableFilters
            ref="accountTableFiltersRef"
            v-model:searchQuery="params.search"
            :filters="params"
            :groups="groups"
            @update:filters="(newFilters) => Object.assign(params, newFilters)"
            @change="debouncedReload"
          />
          <AccountTableActions
            :loading="loading"
            :disabled="isAnyBulkOperationRunning"
            @refresh="handleManualRefresh"
            @create="openCreateModal"
          >
            <template #after>
              <!-- Auto Refresh Dropdown -->
              <div class="relative" ref="autoRefreshDropdownRef">
                <button
                  @click="
                    showAutoRefreshDropdown = !showAutoRefreshDropdown;
                    showAccountToolsDropdown = false;
                    showColumnDropdown = false
                  "
                  class="btn btn-secondary px-2 md:px-3"
                  data-test="account-auto-refresh-toggle"
                  :title="t('admin.accounts.autoRefresh')"
                >
                  <Icon name="refresh" size="sm" :class="[autoRefreshEnabled ? 'animate-spin' : '']" />
                  <span class="hidden md:inline">
                    {{
                      autoRefreshEnabled
                        ? t('admin.accounts.autoRefreshCountdown', { seconds: autoRefreshCountdown })
                        : t('admin.accounts.autoRefresh')
                    }}
                  </span>
                </button>
                <div
                  v-if="showAutoRefreshDropdown"
                  class="absolute right-0 z-50 mt-2 w-56 origin-top-right rounded-lg border border-gray-200 bg-white shadow-lg dark:border-dark-700 dark:bg-dark-800"
                >
                  <div class="p-2">
                    <button
                      data-test="account-auto-refresh-enable"
                      @click="setAutoRefreshEnabled(!autoRefreshEnabled)"
                      class="flex w-full items-center justify-between rounded-md px-3 py-2 text-sm text-gray-700 hover:bg-gray-100 dark:text-gray-200 dark:hover:bg-dark-700"
                    >
                      <span>{{ t('admin.accounts.enableAutoRefresh') }}</span>
                      <Icon v-if="autoRefreshEnabled" name="check" size="sm" class="text-primary-500" />
                    </button>
                    <div class="my-1 border-t border-gray-100 dark:border-dark-700"></div>
                    <button
                      v-for="sec in autoRefreshIntervals"
                      :key="sec"
                      @click="setAutoRefreshInterval(sec)"
                      class="flex w-full items-center justify-between rounded-md px-3 py-2 text-sm text-gray-700 hover:bg-gray-100 dark:text-gray-200 dark:hover:bg-dark-700"
                    >
                      <span>{{ autoRefreshIntervalLabel(sec) }}</span>
                      <Icon v-if="autoRefreshIntervalSeconds === sec" name="check" size="sm" class="text-primary-500" />
                    </button>
                  </div>
                </div>
              </div>


              <!-- Column Settings Dropdown -->
              <div class="relative" ref="columnDropdownRef">
                <button
                  type="button"
                  data-test="account-column-settings-toggle"
                  @click="
                    showColumnDropdown = !showColumnDropdown;
                    showAutoRefreshDropdown = false;
                    showAccountToolsDropdown = false
                  "
                  class="btn btn-secondary px-2 md:px-3"
                  :title="t('admin.accounts.viewColumns')"
                >
                  <Icon name="grid" size="sm" class="md:mr-1.5" />
                  <span class="hidden md:inline">{{ t('admin.accounts.viewColumns') }}</span>
                </button>
                <div
                  v-if="showColumnDropdown"
                  data-test="account-column-settings-menu"
                  class="fixed z-50 overflow-y-auto rounded-lg border border-gray-200 bg-white py-1 shadow-lg dark:border-dark-600 dark:bg-dark-800"
                  :style="columnDropdownStyle"
                >
                  <button
                    v-for="col in toggleableColumns"
                    :key="col.key"
                    :data-test="`account-column-toggle-${col.key}`"
                    @click="toggleColumn(col.key)"
                    class="flex w-full items-center justify-between px-4 py-2 text-left text-sm text-gray-700 hover:bg-gray-100 dark:text-gray-300 dark:hover:bg-dark-700"
                  >
                    <span>{{ col.label }}</span>
                    <Icon v-if="isColumnVisible(col.key)" name="check" size="sm" class="text-primary-500" />
                  </button>
                </div>
              </div>

              <!-- More Tools Dropdown -->
              <div class="relative" ref="accountToolsDropdownRef">
                <button
                  ref="accountToolsTriggerRef"
                  data-test="account-tools-toggle"
                  @click="toggleAccountToolsDropdown"
                  class="btn btn-secondary px-2 md:px-3"
                  :title="t('admin.accounts.moreActions')"
                  :aria-expanded="showAccountToolsDropdown"
                >
                  <Icon name="more" size="sm" class="md:mr-1.5" />
                  <span class="hidden md:inline">{{ t('admin.accounts.moreActions') }}</span>
                  <Icon name="chevronDown" size="xs" class="ml-1 hidden md:inline" />
                </button>
                <Teleport to="body">
                  <div
                    v-if="showAccountToolsDropdown"
                    ref="accountToolsMenuRef"
                    data-test="account-tools-menu"
                    class="fixed z-[9999] origin-top-right overflow-y-auto break-words rounded-xl bg-white py-1 shadow-lg ring-1 ring-black/5 dark:bg-dark-800 [&_svg]:shrink-0 [&_span]:min-w-0"
                    :style="accountToolsDropdownStyle"
                    @click.stop
                  >
                    <button type="button" class="account-tools-menu-item" @click="openSyncFromCrs">
                      <Icon name="sync" size="sm" class="text-blue-600 dark:text-blue-300" />
                      <span>{{ t('admin.accounts.syncFromCrs') }}</span>
                    </button>
                    <button type="button" class="account-tools-menu-item" @click="openErrorPassthrough">
                      <Icon name="shield" size="sm" class="text-amber-600 dark:text-amber-300" />
                      <span>{{ t('admin.errorPassthrough.title') }}</span>
                    </button>
                    <button type="button" class="account-tools-menu-item" @click="openTLSFingerprintProfiles">
                      <Icon name="lock" size="sm" class="text-slate-600 dark:text-slate-200" />
                      <span>{{ t('admin.tlsFingerprintProfiles.title') }}</span>
                    </button>
                  </div>
                </Teleport>
              </div>
          </template>

          <template #beforeCreate>
            <AccountBulkOperationsPanel
              :filtered-count="pagination.total"
              :disabled="isAnyBulkOperationRunning"
              @edit-filtered="openBulkEditFiltered"
              @delete-filtered="openBulkDeleteFiltered"
              @test-filtered="openBatchTestFiltered"
              @reauth-filtered="openBulkReauthFiltered"
              @refresh-usage-filtered="refreshUsageFiltered"
              @enable-scheduling-filtered="toggleSchedulingFiltered(true)"
              @disable-scheduling-filtered="toggleSchedulingFiltered(false)"
            />
            <button
              type="button"
              class="btn btn-secondary px-2 md:px-3 disabled:cursor-not-allowed disabled:opacity-60"
              data-test="account-data-import-action"
              :disabled="isAnyBulkOperationRunning"
              :title="t('admin.accounts.dataImport')"
              @click="openImportData"
            >
              <Icon name="upload" size="sm" class="md:mr-1.5" />
              <span class="hidden md:inline">{{ t('admin.accounts.dataImport') }}</span>
            </button>
            <button
              type="button"
              class="btn btn-secondary px-2 md:px-3 disabled:cursor-not-allowed disabled:opacity-60"
              data-test="account-data-export-action"
              :disabled="isAnyBulkOperationRunning"
              :title="selIds.length ? t('admin.accounts.dataExportSelected') : t('admin.accounts.dataExport')"
              @click="openExportDataDialog"
            >
              <Icon name="download" size="sm" class="md:mr-1.5" />
              <span class="hidden md:inline">
                {{ selIds.length ? t('admin.accounts.dataExportSelected') : t('admin.accounts.dataExport') }}
              </span>
              <span
                v-if="selIds.length"
                class="ml-1 rounded-full bg-primary-100 px-2 py-0.5 text-xs font-medium text-primary-700 dark:bg-primary-900/40 dark:text-primary-300"
              >
                {{ selIds.length }}
              </span>
            </button>
          </template>
            <template #afterCreate>
              <button
                type="button"
                data-test="account-filter-reset"
                class="btn btn-secondary"
                :title="t('common.reset')"
                @click="handleResetAccountListState"
              >
                <span data-test="account-filter-reset-label">
                  {{ t('common.reset') }}
                </span>
              </button>
            </template>
          </AccountTableActions>
        </div>
        <div
          v-if="hasPendingListSync"
          class="mt-2 flex items-center justify-between rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-800 dark:border-amber-700/40 dark:bg-amber-900/20 dark:text-amber-200"
        >
          <span>{{ t('admin.accounts.listPendingSyncHint') }}</span>
          <button
            class="btn btn-secondary px-2 py-1 text-xs"
            @click="syncPendingListChanges"
          >
            {{ t('admin.accounts.listPendingSyncAction') }}
          </button>
        </div>
        <div v-if="visibleProgressItems.length > 0" data-test="account-page-top-progress" class="mt-3">
          <AccountBulkOperationProgressList
            :items="visibleProgressItems"
            :cancelable-item="cancelableLoginProgressItem"
            @view-details="openBulkOperationDetails"
            @dismiss="handleDismissBulkOperationProgress"
          />
        </div>
      </template>
      <template #table>
        <AccountBulkActionsBar
          :selected-ids="selIds"
          :disabled="isAnyBulkOperationRunning"
          @delete="handleBulkDelete"
          @reset-status="handleBulkResetStatus"
          @refresh-selected="handleBulkRefreshToken"
          @probe-upstream-billing="handleBulkProbeUpstreamBilling"
          @edit-selected="openBulkEditSelected"
          @test-selected="openBatchTestSelected"
          @reauth-selected="openBulkReauthSelected"
          @refresh-usage-selected="refreshUsageSelected"
          @set-privacy="setPrivacySelected"
          @create-spark-shadow="handleBulkCreateShadow('spark')"
          @create-excel-shadow="handleBulkCreateShadow('excel')"
          @clear-selected="clearSelection"
          @select-page="selectPage"
          @toggle-schedulable="handleBulkToggleSchedulable"
        />
        <div ref="accountTableRef" class="flex min-h-0 flex-1 flex-col overflow-hidden" :aria-busy="loading" :inert="loading && accounts.length > 0">
        <DataTable
          ref="dataTableRef"
          :columns="cols"
          :data="accounts"
          :loading="loading && accounts.length === 0"
          row-key="id"
          server-side-sort
          multi-sort
          clearable-sort
          :default-sorts="ACCOUNT_DEFAULT_SORTS"
          :sort-storage-key="ACCOUNT_SORT_STORAGE_KEY"
          @sort-state-change="handleSortStateChange"
          :estimate-row-height="156"
          :overscan="5"
          :virtualize-threshold="50"
        >
          <template #header-select>
            <input
              type="checkbox"
              class="h-4 w-4 cursor-pointer rounded border-gray-300 text-primary-600 focus:ring-primary-500"
              :checked="allVisibleSelected"
              @click.stop
              @change="toggleSelectAllVisible($event)"
            />
          </template>
          <template #cell-select="{ row }">
            <input type="checkbox" :checked="isSelected(row.id)" @change="toggleSel(row)" class="rounded border-gray-300 text-primary-600 focus:ring-primary-500" />
          </template>
          <template #cell-id="{ value }">
            <span class="font-mono text-xs text-gray-500 dark:text-gray-400">#{{ value }}</span>
          </template>
          <template #cell-name="{ row, value }">
            <div class="flex flex-col">
              <div class="flex items-center gap-1">
                <HelpTooltip
                  v-if="accountHomepageUrl(row)"
                  :content="accountHomepageUrl(row)"
                  width-class="w-max max-w-sm break-all"
                  class="-ml-1 self-start"
                >
                  <template #trigger>
                    <a
                      :href="accountHomepageUrl(row)"
                      target="_blank"
                      rel="noopener noreferrer"
                      class="border-b border-dotted border-gray-300 font-medium text-gray-900 dark:border-dark-600 dark:text-white"
                    >
                      {{ value }}
                    </a>
                  </template>
                </HelpTooltip>
                <span v-else class="font-medium text-gray-900 dark:text-white">{{ value }}</span>
                <button
                  v-if="row.type === 'apikey' || (row.platform === 'antigravity' && row.type === 'upstream')"
                  type="button"
                  class="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded text-blue-600 hover:bg-blue-50 disabled:opacity-50 dark:text-blue-400 dark:hover:bg-blue-900/30"
                  :title="t('admin.accounts.upstreamBilling.saveGroup')"
                  :aria-label="t('admin.accounts.upstreamBilling.saveGroup')"
                  :disabled="syncingUpstreamGroup.has(row.id)"
                  @click.stop="syncUpstreamGroup(row)"
                >
                  <Icon name="refresh" size="xs" :class="{ 'animate-spin': syncingUpstreamGroup.has(row.id) }" />
                </button>
              </div>
              <span
                v-if="accountDisplayEmail(row)"
                class="text-xs text-gray-500 dark:text-gray-400 truncate max-w-[200px]"
                :title="accountDisplayEmail(row) + (row.parent_chatgpt_account_id ? ' · ' + row.parent_chatgpt_account_id : '')"
              >
                {{ accountDisplayEmail(row) }}
              </span>
              <span v-if="row.parent_account_id != null" class="text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.accounts.parentAccount') }}: #{{ row.parent_account_id }}
              </span>
            </div>
          </template>
          <template #cell-notes="{ value }">
            <span v-if="value" :title="value" class="block max-w-xs truncate text-sm text-gray-600 dark:text-gray-300">{{ value }}</span>
            <span v-else class="text-sm text-gray-400 dark:text-dark-500">-</span>
          </template>
          <template #cell-platform_type="{ row }">
            <div class="flex min-w-0 flex-col gap-1">
              <div class="flex flex-wrap items-center gap-1">
                <PlatformTypeBadge
                  :platform="row.platform"
                  :type="row.type"
                  :auth-mode="getOpenAIAuthMode(row)"
                  :client-id="getOpenAIWebClientId(row.credentials)"
                  :plan-type="getAccountPlanType(row)"
                  :kiro-overage-status="getKiroOverageStatus(row)"
                  :privacy-mode="accountUsesParentAttributes(row) ? row.parent_privacy_mode : row.extra?.privacy_mode || row.parent_privacy_mode"
                  :subscription-expires-at="accountUsesParentAttributes(row) ? row.parent_subscription_expires_at : row.credentials?.subscription_expires_at || row.parent_subscription_expires_at"
                  :compact-state="getOpenAICompactState(row)"
                  :compact-class="getOpenAICompactClass(row)"
                  :compact-title="getOpenAICompactTitle(row)"
                  :upstream-protocol="row.upstream_protocol"
                />
                <span v-if="getSIWCAuthorizationWarningKey(row)" class="rounded bg-amber-100 px-1.5 py-0.5 text-[10px] text-amber-800 dark:bg-amber-900/30 dark:text-amber-200" :title="t(siwcInferenceHintKey(row))">
                  {{ t(getSIWCAuthorizationWarningKey(row)!) }}
                </span>
                <span
                  v-if="getAntigravityTierLabel(row)"
                  :class="['inline-block rounded px-1.5 py-0.5 text-[10px] font-medium', getAntigravityTierClass(row)]"
                >
                  {{ getAntigravityTierLabel(row) }}
                </span>
              </div>
            </div>
          </template>
          <template #cell-capacity="{ row }">
            <AccountCapacityCell :account="row" :snapshot-scope="accountSnapshotScope" @test-intelligence="openIntelligenceTest" @refresh-intelligence="refreshIntelligenceAccount" @intelligence-terminal="finishIntelligenceObservation" @intelligence-terminal-pending="beginIntelligenceCompletion" @merge-capacity="mergeCapacitySnapshot" @merge-intelligence="mergeIntelligenceSnapshot" />
          </template>
          <template #cell-status="{ row }">
            <div class="flex flex-wrap items-center gap-1.5">
              <AccountStatusIndicator :account="row" @show-temp-unsched="handleShowTempUnsched" />
            </div>
          </template>
          <template #cell-schedulable="{ row }">
            <button role="switch" :aria-checked="row.schedulable" :aria-label="t('admin.accounts.columns.schedulable')" @click="handleToggleSchedulable(row)" :disabled="togglingSchedulable === row.id || (!row.schedulable && !canUseAccountInference(row))" class="relative inline-flex h-5 w-9 flex-shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-none focus:ring-2 focus:ring-primary-500 focus:ring-offset-2 disabled:cursor-not-allowed disabled:opacity-50 dark:focus:ring-offset-dark-800" :class="[row.schedulable ? 'bg-primary-500 hover:bg-primary-600' : 'bg-gray-200 hover:bg-gray-300 dark:bg-dark-600 dark:hover:bg-dark-500']" :title="!row.schedulable && !canUseAccountInference(row) ? t(siwcInferenceHintKey(row)) : row.schedulable ? t('admin.accounts.schedulableEnabled') : t('admin.accounts.schedulableDisabled')">
              <span class="pointer-events-none inline-block h-4 w-4 transform rounded-full bg-white shadow ring-0 transition duration-200 ease-in-out" :class="[row.schedulable ? 'translate-x-4' : 'translate-x-0']" />
            </button>
          </template>
          <template #cell-today_stats="{ row }">
            <AccountTodayStatsCell
              :stats="todayStatsByAccountId[String(row.id)] ?? null"
              :loading="todayStatsLoading"
              :error="todayStatsError"
            />
          </template>
          <template #cell-groups="{ row }">
            <AccountGroupsCell :groups="accountGroupsForRow(row)" :max-display="4" editable @edit="handleEditGroups(row)" />
          </template>
          <template #header-usage_7d_remaining="{ column }">
            <div class="flex items-center">
              <span>{{ column.label }}</span>
              <HelpTooltip :content="t('admin.accounts.usageWindowsHint')" width-class="w-72" />
            </div>
          </template>
          <template #cell-usage_7d_remaining="{ row }">
            <AccountUsageCell
              :class="{ 'antigravity-usage-cell': row.platform === 'antigravity' && row.type === 'oauth' }"
              :account="row"
              :today-stats="!isOpenAISiwcAccount(row) || row.siwc_usage_source?.can_read_stats ? todayStatsByAccountId[String(row.id)] ?? null : null"
              :today-stats-loading="todayStatsLoading && (!isOpenAISiwcAccount(row) || row.siwc_usage_source?.can_read_stats === true)"
              :antigravity-hidden-quota-windows="antigravityHiddenQuotaWindows"
              :antigravity-quota-tag-prefixes="antigravityQuotaTagPrefixes"
              :manual-refresh-token="usageManualRefreshToken"
              :shared-usage-refresh-token="sharedUsageRefreshByAccountId[String(row.id)]"
              :reset-count-stale="staleSIWCResetCounts.has(row.siwc_usage_source?.id ?? row.id)"
              :batched-usage="usageBatchByAccountId[String(row.id)] ?? null"
              :batched-usage-error="usageBatchErrorByAccountId[String(row.id)] ?? null"
              :batched-usage-loading="usageBatchLoadingByAccountId[String(row.id)] === true"
              :request-batched-usage="isDesktopViewport ? queueBatchedUsage : null"
              @account-updated="handleAccountUpdated"
              @usage-loaded="handleAccountUsageLoaded(row.id, $event)"
              @usage-refreshed="syncSIWCPairedUsage(row.id)"
              @resources-updated="handleSIWCUsageResourcesUpdated"
              @reset-count-stale="handleSIWCResetCountStale"
            />
          </template>
          <template #cell-proxy="{ row }">
            <div class="flex flex-col gap-1">
              <div v-if="row.proxy" class="flex items-center gap-2">
                <span class="text-sm text-gray-700 dark:text-gray-300">{{ row.proxy.name }}</span>
                <span v-if="row.proxy.country_code" class="text-xs text-gray-500 dark:text-gray-400">
                  ({{ row.proxy.country_code }})
                </span>
              </div>
              <span v-else class="text-sm text-gray-400 dark:text-dark-500">-</span>
              <div v-if="row.proxy && row.proxy.expires_at" class="flex items-center gap-2 text-xs">
                <span class="text-gray-600 dark:text-gray-300">{{ formatDateTime(row.proxy.expires_at) }}</span>
                <span :class="proxyExpiryBadge(row.proxy)">{{ proxyExpiryText(row.proxy) }}</span>
              </div>
              <div v-if="row.proxy_fallback_origin_id" class="flex items-center gap-1">
                <span class="inline-flex items-center px-1.5 py-0.5 rounded text-xs font-medium bg-yellow-100 text-yellow-800 dark:bg-yellow-900 dark:text-yellow-200" :title="t('admin.accounts.fallbackActiveTip', { origin: row.proxy_fallback_origin_name })">
                  {{ t('admin.accounts.fallbackActive') }}
                </span>
                <button class="text-xs px-1.5 py-0.5 rounded border border-gray-300 dark:border-dark-600 text-gray-600 dark:text-gray-300 hover:bg-gray-100 dark:hover:bg-dark-700" @click="onRevertFallback(row)">{{ t('admin.accounts.revertProxy') }}</button>
              </div>
            </div>
          </template>
          <template #cell-rate_multiplier="{ row }">
            <span class="inline-flex items-center gap-1 text-sm font-mono text-gray-700 dark:text-gray-300">
              <span>{{ formatMultiplier(row.rate_multiplier ?? 1) }}x</span>
              <span
                v-if="row.extra?.upstream_billing_rate_sync_enabled === true"
                class="inline-flex cursor-help text-emerald-600 dark:text-emerald-400"
                :aria-label="t('admin.accounts.upstreamBilling.syncedRateTooltip')"
                :title="t('admin.accounts.upstreamBilling.syncedRateTooltip')"
                data-testid="account-rate-sync-indicator"
              >
                <Icon name="sync" size="xs" />
              </span>
            </span>
          </template>
          <template #header-upstream_billing_rate="{ column }">
            <div class="flex items-center gap-1">
              <span>{{ column.label }}</span>
              <span @click.stop>
                <HelpTooltip :content="t('admin.accounts.upstreamBilling.trustWarning')" width-class="w-80" />
              </span>
            </div>
          </template>
          <template #cell-upstream_billing_rate="{ row }">
            <UpstreamBillingRateCell
              :account="row"
              :global-probe-enabled="upstreamBillingProbeGloballyEnabled"
              :now="upstreamBillingNow"
              :probing="probingUpstreamBilling.has(row.id)"
              @probe="handleProbeUpstreamBilling(row)"
            />
          </template>
          <template #cell-priority="{ row }">
            <AccountPriorityCell
              :account="row"
              @updated="handleAccountUpdated"
              @error="(message: string) => appStore.showError(message)"
            />
          </template>
          <template #header-scheduler_score="{ column }">
            <div class="flex items-center">
              <span>{{ column.label }}</span>
              <HelpTooltip :content="t('admin.accounts.schedulerScore.hint')" width-class="w-80" />
            </div>
          </template>
          <template #cell-scheduler_score="{ row }">
            <div v-if="getSchedulerScoreRows(row).length" class="flex min-w-[7rem] flex-col gap-0.5 font-mono text-[11px] leading-4">
              <div
                v-for="score in getSchedulerScoreRows(row)"
                :key="String(score.group_id)"
                class="flex items-center gap-1 whitespace-nowrap text-gray-700 dark:text-gray-300"
                :title="`${formatSchedulerScoreGroup(score)} / ${formatSchedulerScore(score.base_score)} / ${formatStickySchedulerScore(score)}`"
              >
                <span class="max-w-[4.75rem] truncate text-gray-500 dark:text-dark-400">{{ formatSchedulerScoreGroup(score) }}</span>
                <span class="text-gray-300 dark:text-gray-600">/</span>
                <span>{{ formatSchedulerScore(score.base_score) }}</span>
                <span class="text-gray-300 dark:text-gray-600">/</span>
                <span class="text-primary-700 dark:text-primary-300">{{ formatStickySchedulerScore(score) }}</span>
              </div>
            </div>
            <span v-else class="text-sm text-gray-400 dark:text-dark-500">-</span>
          </template>
          <template #cell-last_used_at="{ value }">
            <span class="text-sm text-gray-500 dark:text-dark-400">{{ formatRelativeTime(value) }}</span>
          </template>
          <template #cell-created_at="{ value }">
            <span class="text-sm text-gray-500 dark:text-dark-400">{{ formatDateTime(value) }}</span>
          </template>
          <template #cell-expires_at="{ row, value }">
            <div class="flex flex-col items-start gap-1">
              <span class="text-sm text-gray-500 dark:text-dark-400">{{ formatExpiresAt(value) }}</span>
              <div v-if="isExpired(value) || (row.auto_pause_on_expired && value)" class="flex items-center gap-1">
                <span
                  v-if="isExpired(value)"
                  class="inline-flex items-center rounded-md bg-amber-100 px-2 py-0.5 text-xs font-medium text-amber-700 dark:bg-amber-900/30 dark:text-amber-300"
                >
                  {{ t('admin.accounts.expired') }}
                </span>
                <span
                  v-if="row.auto_pause_on_expired && value"
                  class="inline-flex items-center rounded-md bg-emerald-100 px-2 py-0.5 text-xs font-medium text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300"
                >
                  {{ t('admin.accounts.autoPauseOnExpired') }}
                </span>
              </div>
            </div>
          </template>
          <template #cell-actions="{ row }">
            <div class="flex items-center gap-1">
              <button @click="handleEdit(row)" class="flex flex-col items-center gap-0.5 rounded-lg p-1.5 text-gray-500 transition-colors hover:bg-gray-100 hover:text-primary-600 dark:hover:bg-dark-700 dark:hover:text-primary-400">
                <svg class="h-4 w-4" fill="none" stroke="currentColor" viewBox="0 0 24 24" stroke-width="1.5"><path stroke-linecap="round" stroke-linejoin="round" d="M16.862 4.487l1.687-1.688a1.875 1.875 0 112.652 2.652L10.582 16.07a4.5 4.5 0 01-1.897 1.13L6 18l.8-2.685a4.5 4.5 0 011.13-1.897l8.932-8.931zm0 0L19.5 7.125M18 14v4.75A2.25 2.25 0 0115.75 21H5.25A2.25 2.25 0 013 18.75V8.25A2.25 2.25 0 015.25 6H10" /></svg>
                <span class="text-xs">{{ t('common.edit') }}</span>
              </button>
              <button @click="handleDelete(row)" class="flex flex-col items-center gap-0.5 rounded-lg p-1.5 text-gray-500 transition-colors hover:bg-red-50 hover:text-red-600 dark:hover:bg-red-900/20 dark:hover:text-red-400">
                <svg class="h-4 w-4" fill="none" stroke="currentColor" viewBox="0 0 24 24" stroke-width="1.5"><path stroke-linecap="round" stroke-linejoin="round" d="M14.74 9l-.346 9m-4.788 0L9.26 9m9.968-3.21c.342.052.682.107 1.022.166m-1.022-.165L18.16 19.673a2.25 2.25 0 01-2.244 2.077H8.084a2.25 2.25 0 01-2.244-2.077L4.772 5.79m14.456 0a48.108 48.108 0 00-3.478-.397m-12 .562c.34-.059.68-.114 1.022-.165m0 0a48.11 48.11 0 013.478-.397m7.5 0v-.916c0-1.18-.91-2.164-2.09-2.201a51.964 51.964 0 00-3.32 0c-1.18.037-2.09 1.022-2.09 2.201v.916m7.5 0a48.667 48.667 0 00-7.5 0" /></svg>
                <span class="text-xs">{{ t('common.delete') }}</span>
              </button>
              <button @click="openMenu(row, $event)" class="flex flex-col items-center gap-0.5 rounded-lg p-1.5 text-gray-500 transition-colors hover:bg-gray-100 hover:text-gray-900 dark:hover:bg-dark-700 dark:hover:text-white">
                <svg class="h-4 w-4" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="1.5"><path stroke-linecap="round" stroke-linejoin="round" d="M6.75 12a.75.75 0 11-1.5 0 .75.75 0 011.5 0zM12.75 12a.75.75 0 11-1.5 0 .75.75 0 011.5 0zM18.75 12a.75.75 0 11-1.5 0 .75.75 0 011.5 0z" /></svg>
                <span class="text-xs">{{ t('common.more') }}</span>
              </button>
            </div>
          </template>
        </DataTable>
        </div>
      </template>
      <template #pagination>
        <Pagination
          v-if="pagination.total > 0"
          :page="pagination.page"
          :total="pagination.total"
          :page-size="pagination.page_size"
          @update:page="handlePageChange"
          @update:pageSize="handlePageSizeChange"
        />
      </template>
    </TablePageLayout>
    <CreateAccountModal :show="showCreate" :proxies="proxies" :groups="groups" :bulk-operation-running="isAnyBulkOperationRunning" @close="closeCreateModal" @created="handleAccountsCreated" @batch-login="handleBatchCreateLogin" />
    <BaseDialog :show="!!siwcShadowTarget" :title="t('admin.accounts.siwc.createShadow')" width="wide" @close="closeSIWCShadowDialog">
      <OpenAISiwcAuthorizationPanel
        v-if="siwcShadowTarget"
        :key="siwcShadowTarget.createShadow.parent_account_id"
        :create-shadow="siwcShadowTarget.createShadow"
        :parent-login="siwcShadowTarget.parentLogin"
        :parent-workspace="siwcShadowTarget.parentWorkspace"
        :proxies="proxies"
        @creation-interrupted="handleSIWCShadowCreationInterrupted"
        @created="handleSIWCShadowCreated"
      />
    </BaseDialog>
    <EditAccountModal :show="showEdit" :account="edAcc" :proxies="proxies" :groups="groups" @close="showEdit = false" @updated="handleAccountUpdated" />
    <AccountGroupsEditModal
      :show="groupEditAccount !== null"
      :account="groupEditAccount"
      :groups="groups"
      :loading="groupsLoading"
      :load-error="groupsLoadError"
      @close="groupEditAccount = null"
      @updated="handleAccountGroupsUpdated"
      @retry="loadGroups"
    />
    <ReAuthAccountModal :show="showReAuth" :account="reAuthAcc" :proxies="proxies" managed-s-i-w-c :siwc-login-active="siwcLogin.active" :siwc-login-running="siwcLogin.running" :siwc-login-account-id="siwcLogin.account?.id" @start-siwc-login="startSIWCLogin" @view-siwc-login="siwcLogin.visible = true" @close="closeReAuthModal" @updated="handleAccountUpdated" @reauthorized="handleAccountReauthorized" />
    <button v-if="siwcLogin.active && !siwcLogin.visible" type="button" class="btn btn-primary fixed bottom-6 right-6 z-40" data-testid="siwc-view-progress" @click="siwcLogin.visible = true">{{ t('admin.accounts.siwc.viewProgress') }}</button>
    <OpenAILoginFlowLogModal v-if="siwcLogin.active && siwcLogin.account" :key="siwcLogin.runKey" :run-key="siwcLogin.runKey" managed :show="siwcLogin.visible" mode="reauthorize-oauth" :payload="siwcLogin.payload" :account-id="siwcLogin.account.id" :siwc-parent-account-id="siwcLogin.account.parent_account_id ?? undefined" :credentials-status="siwcLogin.account.credentials_status" :validate-account="validateSIWCLoginResult" @close="closeSIWCLogin" @completed="completeSIWCLogin" @settled="settleSIWCLogin" @retry="retrySIWCLogin" />
    <AccountTestModal :show="showTest" :account="testingAcc" @close="closeTestModal" />
    <IntelligenceTip :tip="intelligenceTip" />
    <AccountIntelligenceTestModal :show="!!intelligenceAccount" :account="intelligenceAccount" :request-model="intelligenceRequestModel" :selected-round="intelligenceSelectedRound" :initial-snapshot="intelligenceInitialSnapshot" :upstream-model="intelligenceUpstreamModel" :snapshot-scope="accountSnapshotScope" @close="intelligenceAccount = null" @open-source="(request, upstream) => intelligenceAccount && openIntelligenceTest(intelligenceAccount, request, undefined, upstream)" @terminal="finishIntelligenceObservation" @terminal-pending="beginIntelligenceCompletion" @refresh="refreshIntelligenceAccount" />
    <AccountBatchTestModal
      :show="showBatchTest"
      :account-ids="batchTestAccountIds"
      :scope="batchTestScope"
      @close="closeBatchTest"
      @completed="handleBatchTestCompleted"
      @running-change="handleBatchTestRunningChange"
    />
    <AccountStatsModal :show="showStats" :account="statsAcc" @close="closeStatsModal" />
    <ScheduledTestsPanel :show="showSchedulePanel" :account-id="scheduleAcc?.id ?? null" :model-options="scheduleModelOptions" @close="closeSchedulePanel" />
    <AccountActionMenu :show="menu.show" :account="menu.acc" :anchor-rect="menu.anchorRect" :refreshing-account-id="refreshingAccountId" :refreshing-usage-window-account-id="refreshingUsageWindowAccountId" :bulk-refreshing-token="bulkRefreshingTokens" :bulk-refreshing-usage-window="bulkRefreshingUsageWindows" :bulk-operation-running="isAnyBulkOperationRunning" @close="menu.show = false" @test="handleTest" @stats="handleViewStats" @schedule="handleSchedule" @duplicate="handleDuplicateAccount" @reauth="handleReAuth" @refresh-token="handleRefresh" @revoke="handleSIWCRevoke" @refresh-usage-window="handleRefreshUsageWindow" @recover-state="handleRecoverState" @reset-quota="handleResetQuota" @set-privacy="handleSetPrivacy" @create-spark-shadow="handleCreateSparkShadow" @create-excel-shadow="handleCreateExcelShadow" @create-siwc-shadow="handleCreateSIWCShadow" />
    <SyncFromCrsModal :show="showSync" @close="showSync = false" @synced="reload" />
    <ImportDataModal :show="showImportData" @close="showImportData = false" @imported="handleDataImported" />
    <BulkEditAccountModal
      :show="showBulkEdit"
      :account-ids="selIds"
      :selected-accounts="selectedAccountMetadataValues"
      :selected-platforms="selPlatforms"
      :selected-types="selTypes"
      :target="bulkEditTarget ?? undefined"
      :proxies="proxies"
      :groups="groups"
      @close="showBulkEdit = false"
      @updated="handleBulkUpdated"
      @refresh-capabilities="refreshBulkEditCapabilities"
    />
    <AccountBulkOperationOptionsModal
      v-if="operationOptionsView"
      :key="operationOptionsTarget?.kind ?? 'bulk-operation-options'"
      :show="showOperationOptions"
      :title="operationOptionsView.title"
      :scope-label="operationOptionsView.scopeLabel"
      :action-label="operationOptionsView.actionLabel"
      :target-count="operationOptionsView.targetCount"
      :default-concurrency="operationOptionsView.defaultConcurrency"
      :max-concurrency="operationOptionsView.maxConcurrency"
      @close="closeOperationOptions"
      @confirm="confirmOperationOptions"
    />
    <AccountBulkReauthOptionsModal
      v-if="bulkReauthOptionsView"
      :show="showBulkReauthOptions"
      :scope-label="bulkReauthOptionsView.scopeLabel"
      :target-count="bulkReauthOptionsView.targetCount"
      :mode="bulkReauthOptionsView.mode"
      :create-settings="bulkReauthOptionsView.createSettings"
      :proxies="proxies"
      :default-concurrency="bulkReauthOptionsView.defaultConcurrency"
      :max-concurrency="bulkReauthOptionsView.maxConcurrency"
      @close="closeBulkReauthOptions"
      @confirm="handleConfirmBulkReauthOptions"
    />
    <AccountBulkOperationDetailsModal
      :show="Boolean(bulkOperationDetailsItem)"
      :item="bulkOperationDetailsItem"
      :retry-count="bulkOperationDetailsRetryState.count"
      :retry-disabled="bulkOperationDetailsRetryState.disabled"
      :retrying="bulkOperationDetailsRetryState.retrying"
      :retry-needs-credentials="bulkOperationDetailsRetryState.needsCredentials"
      @retry="handleRetryBulkOperation"
      @close="closeBulkOperationDetails"
      @open-auth="openBulkReauthAuthorization"
    />
    <AccountBulkReauthAuthorizationModal
      :show="Boolean(bulkReauthAuthorizationState)"
      :state="bulkReauthAuthorizationState"
      @close="closeBulkReauthAuthorization"
      @cancel="cancelBulkReauthAccount"
      @submit-credentials="submitBulkReauthCredentials"
      @submit-otp="submitBulkReauthOTP"
      @submit-workspace="submitBulkReauthWorkspace"
    />
    <TempUnschedStatusModal :show="showTempUnsched" :account="tempUnschedAcc" @close="showTempUnsched = false" @reset="handleTempUnschedReset" />
    <AccountBulkDeletePreviewDialog
      :show="showBulkDeleteFilteredDialog"
      :preview="bulkDeleteFilteredPreview"
      :previewing="bulkDeleteFilteredPreviewing"
      :confirming="bulkDeleteFilteredConfirming"
      :preview-error="bulkDeleteFilteredPreviewError"
      @close="closeBulkDeleteFiltered"
      @preview="previewBulkDeleteFiltered"
      @confirm="confirmBulkDeleteFiltered"
    />
    <ConfirmDialog :show="showDeleteDialog" :title="t('admin.accounts.deleteAccount')" :message="t('admin.accounts.deleteConfirm', { name: deletingAcc?.name })" :confirm-text="t('common.delete')" :cancel-text="t('common.cancel')" :danger="true" @confirm="confirmDelete" @cancel="showDeleteDialog = false" />
    <ConfirmDialog :show="showCreateShadowDialog" :title="t('admin.accounts.createSparkShadow')" :message="shadowCreationTarget?.kind === 'spark' ? t('admin.accounts.bulkShadow.confirm', { count: shadowCreationTarget.accounts.length, kind: 'Spark' }) : t('admin.accounts.createSparkShadowConfirm', { name: creatingShadowAcc?.name })" :loading="creatingSparkShadow || creatingShadows" :disabled="creatingSparkShadow || creatingShadows" @confirm="confirmCreateSparkShadow" @cancel="cancelCreateSparkShadow" />
    <ConfirmDialog :show="showCreateExcelShadowDialog" :title="t('admin.accounts.createExcelShadow')" :message="shadowCreationTarget?.kind === 'excel' ? t('admin.accounts.bulkShadow.confirm', { count: shadowCreationTarget.accounts.length, kind: 'Excel' }) : t('admin.accounts.createExcelShadowConfirm', { name: creatingExcelShadowAcc?.name })" :loading="creatingExcelShadow" :disabled="creatingExcelShadow" @confirm="confirmCreateExcelShadow" @cancel="cancelCreateExcelShadow">
      <fieldset :disabled="creatingExcelShadow" class="space-y-3" data-testid="excel-create-proxy-settings">
        <label class="input-label">{{ t('admin.accounts.proxy') }}</label>
        <ProxySelector v-model="excelShadowProxyId" :proxies="proxies" :disabled="creatingExcelShadow" />
        <div v-if="excelShadowSelectedProxy?.protocol === 'pool'" class="grid grid-cols-2 gap-3">
          <div>
            <label class="input-label">{{ t('admin.accounts.proxyPool.count') }}</label>
            <input v-model.number="excelShadowProxyPoolCount" data-testid="excel-create-pool-count" type="number" min="0" max="256" class="input" @input="excelShadowProxyPoolCount = normalizeProxyPoolConfigValue(excelShadowProxyPoolCount)" />
          </div>
          <div>
            <label class="input-label">{{ t('admin.accounts.proxyPool.concurrency') }}</label>
            <input v-model.number="excelShadowProxyPoolConcurrency" data-testid="excel-create-pool-concurrency" type="number" min="0" max="256" class="input" @input="excelShadowProxyPoolConcurrency = normalizeProxyPoolConfigValue(excelShadowProxyPoolConcurrency)" />
          </div>
        </div>
      </fieldset>
    </ConfirmDialog>
    <ConfirmDialog :show="showExportDataDialog" :title="t('admin.accounts.dataExport')" :message="t('admin.accounts.dataExportConfirmMessage')" :confirm-text="t('admin.accounts.dataExportConfirm')" :cancel-text="t('common.cancel')" @confirm="handleExportData" @cancel="showExportDataDialog = false">
      <label class="flex items-center gap-2 text-sm text-gray-700 dark:text-gray-300">
        <input type="checkbox" class="h-4 w-4 rounded border-gray-300 text-primary-600 focus:ring-primary-500" v-model="includeProxyOnExport" />
        <span>{{ t('admin.accounts.dataExportIncludeProxies') }}</span>
      </label>
    </ConfirmDialog>
    <ErrorPassthroughRulesModal :show="showErrorPassthrough" @close="showErrorPassthrough = false" />
    <TLSFingerprintProfilesModal :show="showTLSFingerprintProfiles" @close="showTLSFingerprintProfiles = false" />
    <TotpStepUpDialog :controller="accountExportStepUp" />
  </AppLayout>
</template>

<script setup lang="ts">
import { ref, shallowRef, reactive, computed, onMounted, onActivated, onUnmounted, toRaw, watch, provide } from 'vue'
import { useGoogleSettingsStore } from '@/stores/googleSettings'
import { preserveIntelligenceHistory } from '@/utils/intelligenceHistory'
import { activeIntelligenceEngine, findIntelligenceEngine, setActiveIntelligenceEngine } from '@/utils/intelligenceEngine'
import { createIntelligenceTip, intelligenceTipKey } from '@/composables/useIntelligenceTip'
import IntelligenceTip from '@/components/account/IntelligenceTip.vue'
const intelligenceTip = createIntelligenceTip()
provide(intelligenceTipKey, intelligenceTip)
import { useIntervalFn } from '@vueuse/core'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { accountBatchUsageCache as usageBatchCache, accountBatchUsageSession } from '@/utils/accountBatchUsageCache'
import { adminAPI } from '@/api/admin'
import { CONCRETE_PLATFORM_OPTIONS } from '@/constants/platforms'
import { useTableLoader } from '@/composables/useTableLoader'
import { useSwipeSelect, type SwipeSelectVirtualContext } from '@/composables/useSwipeSelect'
import { useTableSelection } from '@/composables/useTableSelection'
import { useStepUp, isStepUpBlocked, isStepUpCancelled, stepUpBlockReason } from '@/composables/useStepUp'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import AppLayout from '@/components/layout/AppLayout.vue'
import TablePageLayout from '@/components/layout/TablePageLayout.vue'
import DataTable from '@/components/common/DataTable.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import Pagination from '@/components/common/Pagination.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import ProxySelector from '@/components/common/ProxySelector.vue'
import { normalizeProxyPoolConfigValue } from '@/components/account/proxyPoolConcurrency'
import { isExcelAccount } from '@/utils/accountEditCapabilities'
import { CreateAccountModal, EditAccountModal, BulkEditAccountModal, SyncFromCrsModal, TempUnschedStatusModal } from '@/components/account'
import AccountTableActions from '@/components/admin/account/AccountTableActions.vue'
import AccountTableFilters from '@/components/admin/account/AccountTableFilters.vue'
import AccountBulkActionsBar from '@/components/admin/account/AccountBulkActionsBar.vue'
import AccountBulkOperationsPanel from '@/components/admin/account/AccountBulkOperationsPanel.vue'
import AccountBulkDeletePreviewDialog from '@/components/admin/account/AccountBulkDeletePreviewDialog.vue'
import AccountBulkOperationProgressList from '@/components/admin/account/AccountBulkOperationProgressList.vue'
import AccountBulkOperationOptionsModal from '@/components/admin/account/AccountBulkOperationOptionsModal.vue'
import AccountBulkReauthOptionsModal from '@/components/admin/account/AccountBulkReauthOptionsModal.vue'
import AccountBulkReauthAuthorizationModal from '@/components/admin/account/AccountBulkReauthAuthorizationModal.vue'
import AccountBulkOperationDetailsModal from '@/components/admin/account/AccountBulkOperationDetailsModal.vue'
import AccountActionMenu from '@/components/admin/account/AccountActionMenu.vue'
import OpenAISiwcAuthorizationPanel from '@/components/account/OpenAISiwcAuthorizationPanel.vue'
import ImportDataModal from '@/components/admin/account/ImportDataModal.vue'
import ReAuthAccountModal from '@/components/admin/account/ReAuthAccountModal.vue'
import OpenAILoginFlowLogModal from '@/components/admin/account/OpenAILoginFlowLogModal.vue'
import AccountTestModal from '@/components/admin/account/AccountTestModal.vue'
import AccountIntelligenceTestModal from '@/components/admin/account/AccountIntelligenceTestModal.vue'
import AccountBatchTestModal from '@/components/admin/account/AccountBatchTestModal.vue'
import AccountStatsModal from '@/components/admin/account/AccountStatsModal.vue'
import ScheduledTestsPanel from '@/components/admin/account/ScheduledTestsPanel.vue'
import type { SelectOption } from '@/components/common/Select.vue'
import type { SortDescriptor } from '@/components/common/types'
import AccountStatusIndicator from '@/components/account/AccountStatusIndicator.vue'
import AccountUsageCell, { invalidateAccountUsageCellCache } from '@/components/account/AccountUsageCell.vue'
import AccountTodayStatsCell from '@/components/account/AccountTodayStatsCell.vue'
import AccountGroupsCell from '@/components/account/AccountGroupsCell.vue'
import AccountGroupsEditModal from '@/components/account/AccountGroupsEditModal.vue'
import AccountCapacityCell from '@/components/account/AccountCapacityCell.vue'
import { refreshIntelligenceAccount as refreshObservedIntelligenceAccount } from '@/utils/intelligenceObserver'
import { type AccountCapacitySnapshot } from '@/api/admin/accounts'
import { getOpenAISettings } from '@/api/admin/settings'
async function loadIntelligenceEngine() {
  try {
    const settings = await getOpenAISettings()
    if (accountSnapshotsDisposed) return
    const selection = findIntelligenceEngine(settings.openai_intelligence_detection?.engine)
    if (selection) setActiveIntelligenceEngine(selection.id)
  } catch { /* Account management remains available when settings cannot be read. */ }
}
const intelligenceAccount = ref<Account | null>(null)
const intelligenceRequestModel = ref('')
const intelligenceSelectedRound = ref<IntelligenceResult>()
const intelligenceUpstreamModel = ref<string>()
const intelligenceInitialSnapshot = shallowRef<IntelligenceTaskSnapshot>()
function openIntelligenceTest(account: Account, requestModel: string, round?: IntelligenceResult, upstream?: string, initialSnapshot?: IntelligenceTaskSnapshot) {
  intelligenceAccount.value = account
  intelligenceRequestModel.value = requestModel
  intelligenceSelectedRound.value = round
  intelligenceUpstreamModel.value = upstream
  intelligenceInitialSnapshot.value = initialSnapshot
  void refreshIntelligenceAccount(account.id)
}
const intelligenceRefreshGenerations = new Map<number, number>()
function beginIntelligenceCompletion(accountId: number, scope: number | undefined, previous: Account['intelligence_status']) {
  if (accountSnapshotsDisposed || scope !== accountSnapshotScope.value) return
  if (accounts.value.find(row => row.id === accountId)?.intelligence_status !== previous) return
  intelligenceRefreshGenerations.set(accountId, (intelligenceRefreshGenerations.get(accountId) || 0) + 1)
}
async function refreshIntelligenceAccount(accountId: number) {
  const generation = intelligenceRefreshGenerations.get(accountId) || 0
  const scope = accountSnapshotScope.value
  const previous = accounts.value.find(row => row.id === accountId)?.intelligence_status
  const updated = await refreshObservedIntelligenceAccount(accountId).catch(() => {
    if (!accountSnapshotsDisposed && scope === accountSnapshotScope.value && generation === (intelligenceRefreshGenerations.get(accountId) || 0)) appStore.showError(t('admin.accounts.intelligence.refreshFailed'))
    return null
  })
  if (updated && generation === (intelligenceRefreshGenerations.get(accountId) || 0)) mergeIntelligenceSnapshot(accountId, updated.intelligence_status, scope, previous)
}
function finishIntelligenceObservation(accountId: number, updated: Account | undefined, scope: number | undefined, previous: Account['intelligence_status']) {
  if (accountSnapshotsDisposed || scope !== accountSnapshotScope.value) return
  const current = accounts.value.find(row => row.id === accountId)
  if (!current || current.intelligence_status !== previous) return
  if (!updated || updated.id !== accountId || !updated.intelligence_status) {
    appStore.showError(t('admin.accounts.intelligence.refreshFailed'))
    return
  }
  mergeIntelligenceSnapshot(accountId, updated.intelligence_status, scope, previous)
}
function mergeIntelligenceSnapshot(accountId: number, status: Account['intelligence_status'], scope: number | undefined, previous: Account['intelligence_status']) {
  if (accountSnapshotsDisposed || scope !== accountSnapshotScope.value) return
  const current = accounts.value.find(row => row.id === accountId)
  if (!current || current.intelligence_status !== previous) return
  const patch = { intelligence_status: preserveIntelligenceHistory(status, current.intelligence_status) }
  pendingAutoRefreshCapacityPatches?.set(accountId, { ...pendingAutoRefreshCapacityPatches.get(accountId), ...patch })
  accounts.value = accounts.value.map(row => row.id === accountId ? { ...row, ...patch } : row)
  if (intelligenceAccount.value?.id === accountId) intelligenceAccount.value = { ...intelligenceAccount.value, ...patch }
  if (menu.show && menu.acc?.id === accountId) menu.acc = { ...menu.acc, ...patch }
}
const accountSnapshotScope = ref(0)
let accountSnapshotsDisposed = false
function clearAccountSnapshots() {
  ++accountSnapshotScope.value
  intelligenceRefreshGenerations.clear()
}
const capacitySnapshotFields = [
  'current_concurrency', 'proxy_pool_assignment', 'active_sessions', 'current_rpm'
] as const
// Targeted snapshots received during a list request take precedence over that
// request's older runtime fields, without freezing unrelated fields or rows.
let pendingAutoRefreshCapacityPatches: Map<number, Partial<Account>> | undefined

function mergeCapacitySnapshot(accountId: number, account: AccountCapacitySnapshot, scope: number | undefined) {
  if (accountSnapshotsDisposed || scope !== accountSnapshotScope.value) return
  const current = accounts.value.find(row => row.id === accountId)
  if (!current) return
  const patch = Object.fromEntries(capacitySnapshotFields
    .filter(field => account[field] !== undefined)
    .map(field => [field, account[field]])) as Partial<Account>
  if (!Object.keys(patch).length) return
  pendingAutoRefreshCapacityPatches?.set(accountId, {
    ...pendingAutoRefreshCapacityPatches.get(accountId), ...patch
  })
  const next = normalizeAutoRefreshRuntimeSnapshot({ ...current, ...patch })
  accounts.value = accounts.value.map(row => row.id === next.id ? next : row)
  syncAccountRefs(next)
}
import UpstreamBillingRateCell from '@/components/account/UpstreamBillingRateCell.vue'
import AccountPriorityCell from '@/components/account/AccountPriorityCell.vue'
import PlatformTypeBadge from '@/components/common/PlatformTypeBadge.vue'
import { canCreateSIWCShadow, canManageSIWCAuthorization, canUseAccountInference, getOpenAIParentCompactState, getSIWCAuthorizationWarningKey, getSIWCParentWorkspace, isOpenAISiwcAccount, isOpenAISiwcShadow, isUnboundSIWCAccount, siwcInferenceHintKey, siwcParentErrorKey, type OpenAISiwcParentWorkspace } from '@/utils/openaiSiwc'
import Icon from '@/components/icons/Icon.vue'
import ErrorPassthroughRulesModal from '@/components/admin/ErrorPassthroughRulesModal.vue'
import TLSFingerprintProfilesModal from '@/components/admin/TLSFingerprintProfilesModal.vue'
import { buildGrokUsageRefreshKey, buildAccountUsageRefreshKey, buildOpenAIUsageRefreshKey } from '@/utils/accountUsageRefresh'
import { extractApiErrorCode, extractApiErrorMessage, extractLocalizedApiErrorMessage, extractUsageErrorMessage } from '@/utils/apiError'
import { getOpenAIWebClientId, isOpenAIWebAccount } from '@/utils/openaiWebAccount'
import { formatDateTime, formatRelativeTime } from '@/utils/format'
import { proxyExpiryBadgeClass, proxyExpiryLabelKey } from '@/utils/proxyExpiry'
import { sanitizeUrl } from '@/utils/url'
import { useAccountDropdownPosition } from '@/composables/useAccountDropdownPosition'
import { formatMultiplier } from '@/utils/formatters'
import { buildAccountListFilters, buildBulkAccountFilters } from './accounts/query'
import { getAccountOpenAIPlanType } from './accounts/localFilters'
import { OPENAI_COMPACT_BADGE_APPEARANCE } from '@/utils/platformColors'
import type { AccountBatchDeletePreview, BulkAccountFilters } from '@/api/admin/accounts'
import { applyAccountUpdateToList, mergeRuntimeAccountFields } from './accounts/listState'
import { useAccountBulkOperations, type AccountBulkOperationProgressItem, type AccountBulkReauthConfirmOptions } from './accounts/useAccountBulkOperations'
import type { OpenAILoginBatchRow, OpenAILoginCreateSettings, OpenAILoginMethod } from '@/composables/useOpenAILogin'
import type { IntelligenceResult, IntelligenceTaskSnapshot, Account, AccountListItem, AccountPlatform, AccountSchedulerGroupScore, AccountType, AccountUsageInfo, Proxy as AccountProxy, AdminGroup, WindowStats, ClaudeModel, OpenAISiwcCreateShadowOptions, OpenAISiwcParentLogin, UpstreamBillingProbeSnapshot } from '@/types'

const { t } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()
const googleSettingsStore = useGoogleSettingsStore()
const antigravityHiddenQuotaWindows = computed(() => googleSettingsStore.loadState === 'error'
  ? [] : googleSettingsStore.settings?.antigravity_hidden_quota_windows ?? [])
const antigravityQuotaTagPrefixes = computed(() => googleSettingsStore.loadState === 'error'
  ? [] : googleSettingsStore.settings?.antigravity_quota_tag_prefixes ?? [])
const loadGoogleUsageDisplaySettings = () => {
  void googleSettingsStore.load({ force: googleSettingsStore.loadState !== 'loading' }).catch(() => {
    // Keep all usage visible when shared display settings cannot be read.
  })
}
let googleSettingsActivatedOnce = false
onActivated(() => {
  if (!googleSettingsActivatedOnce) {
    googleSettingsActivatedOnce = true
    return
  }
  loadGoogleUsageDisplaySettings()
})

const proxies = ref<AccountProxy[]>([])
const groups = ref<AdminGroup[]>([])
const groupsLoading = ref(false)
const groupsLoadError = ref('')
const loadGroups = async () => {
  if (groupsLoading.value) return
  groupsLoading.value = true
  groupsLoadError.value = ''
  try {
    groups.value = await adminAPI.groups.getAll({ include_inactive: true })
  } catch (error) {
    groupsLoadError.value = extractApiErrorMessage(error, t('admin.accounts.failedToLoadGroups'))
  } finally {
    groupsLoading.value = false
  }
}
const groupsByID = computed(() => new Map(groups.value.map(group => [group.id, group])))
const accountGroupsForRow = (account: Pick<Account, 'group_ids' | 'groups'>) => (
  (account.group_ids ?? [])
    .map(id => groupsByID.value.get(id) ?? account.groups?.find(group => group.id === id))
    .filter(group => group !== undefined)
)
const accountTableRef = ref<HTMLElement | null>(null)
const accountTableFiltersRef = ref<InstanceType<typeof AccountTableFilters> | null>(null)
const dataTableRef = ref<InstanceType<typeof DataTable> | null>(null)
type SelectedAccountMetadata = Pick<Account, 'id' | 'platform' | 'type'> & Partial<Pick<Account, 'name' | 'credentials' | 'extra' | 'parent_account_id' | 'upstream_protocol' | 'quota_dimension'>>
const selectedAccountMetadata = ref(new Map<number, SelectedAccountMetadata>())
const showCreate = ref(false)
const openCreateModal = () => { showCreate.value = true }
const closeCreateModal = () => { showCreate.value = false }
const siwcShadowTarget = ref<{
  createShadow: OpenAISiwcCreateShadowOptions
  parentLogin: OpenAISiwcParentLogin
  parentWorkspace?: OpenAISiwcParentWorkspace
} | null>(null)
const closeSIWCShadowDialog = () => { siwcShadowTarget.value = null }
const showEdit = ref(false)
const showSync = ref(false)
const showImportData = ref(false)
const showExportDataDialog = ref(false)
const includeProxyOnExport = ref(true)
const showTempUnsched = ref(false)
const showDeleteDialog = ref(false)
const showBulkDeleteFilteredDialog = ref(false)
const bulkDeleteFilteredPreview = ref<AccountBatchDeletePreview | null>(null)
const bulkDeleteFilteredPreviewing = ref(false)
const bulkDeleteFilteredConfirming = ref(false)
const bulkDeleteFilteredPreviewError = ref('')
const bulkDeleteFilteredFilters = ref<BulkAccountFilters | null>(null)
const showCreateShadowDialog = ref(false)
const showCreateExcelShadowDialog = ref(false)
const showReAuth = ref(false)
const showTest = ref(false)
const showStats = ref(false)
const showErrorPassthrough = ref(false)
const showTLSFingerprintProfiles = ref(false)

// Proxy account counts change whenever accounts are created, deleted, imported
// or rebound, so reload them each time a proxy-picking dialog opens. Only a
// response newer than the last applied one is used, so a slow older response
// never overwrites fresher counts, while a failed newer request does not
// discard an older success; a failed refresh keeps the previous list.
let proxiesLoadSeq = 0
let proxiesAppliedSeq = 0
const loadProxies = async (): Promise<void> => {
  const seq = ++proxiesLoadSeq
  try {
    const list: AccountProxy[] = await adminAPI.proxies.getAllWithCount()
    if (seq > proxiesAppliedSeq) {
      proxiesAppliedSeq = seq
      proxies.value = list
    }
  } catch (error: unknown) {
    console.error('Failed to load proxies:', error)
  }
}
// Batch creation can partially succeed and keep the dialog open for the
// remaining items, so refresh counts on every successful creation too.
const handleAccountsCreated = (): void => {
  void reload()
  void loadProxies()
}

const edAcc = ref<Account | null>(null)
const groupEditAccount = ref<Account | null>(null)
const tempUnschedAcc = ref<Account | null>(null)
const deletingAcc = ref<Account | null>(null)
const creatingSparkShadow = ref(false)
const creatingShadowAcc = ref<Account | null>(null)
const creatingExcelShadowAcc = ref<Account | null>(null)
const creatingExcelShadowAccountIds = reactive(new Set<number>())
const creatingExcelShadow = computed(() =>
  (creatingShadows.value && shadowCreationTarget.value?.kind === 'excel') ||
  (creatingExcelShadowAcc.value !== null && creatingExcelShadowAccountIds.has(creatingExcelShadowAcc.value.id))
)
let createExcelShadowDialogVersion = 0
const excelShadowProxyId = ref<number | null>(null)
const excelShadowProxyPoolCount = ref(1)
const excelShadowProxyPoolConcurrency = ref(0)
const excelShadowSelectedProxy = computed(() => proxies.value.find(proxy => proxy.id === excelShadowProxyId.value))
const reAuthAcc = ref<Account | null>(null)
let siwcLoginSequence = 0
const siwcLogin = ref({
  active: false, visible: false, running: false, runKey: 0,
  account: null as Account | null,
  registration: '',
  payload: null as Record<string, unknown> | null
})
function disposeSIWCLogin() {
  siwcLogin.value = { active: false, visible: false, running: false, runKey: ++siwcLoginSequence, account: null, registration: '', payload: null }
}
function startSIWCLogin(request: { account: Account; payload: Record<string, unknown> }) {
  if (siwcLogin.value.running) {
    if (siwcLogin.value.account?.id === request.account.id) siwcLogin.value.visible = true
    return
  }
  const account = reAuthAcc.value
  if (!account || !canManageSIWCAuthorization(account) || request.account.id !== account.id ||
    request.payload.account_id !== account.id || request.payload.oauth_flow !== 'siwc' || request.payload.create_shadow != null) return
  siwcLogin.value = {
    active: true, visible: true, running: true, runKey: ++siwcLoginSequence,
    account,
    registration: typeof account.credentials?.client_id === 'string' ? account.credentials.client_id : '',
    payload: request.payload
  }
  closeReAuthModal()
}
function closeSIWCLogin() {
  if (siwcLogin.value.running) siwcLogin.value.visible = false
  else disposeSIWCLogin()
}
function settleSIWCLogin(_status: string, runKey?: number) {
  if (!siwcLogin.value.active || runKey !== siwcLogin.value.runKey) return
  siwcLogin.value.running = false
  siwcLogin.value.payload = null
}
function matchesHostedSIWCAccount(account: Account) {
  const hosted = siwcLogin.value
  return account.id === hosted.account?.id && isOpenAISiwcShadow(account) &&
    isOpenAISiwcShadow(hosted.account) && account.parent_account_id === hosted.account.parent_account_id &&
    (!hosted.registration || account.credentials?.client_id === hosted.registration) &&
    (!hosted.account.credentials?.client_id || account.credentials?.client_id === hosted.account.credentials.client_id)
}
function validateSIWCLoginResult(account: Account | undefined): string | undefined {
  if (!account || !matchesHostedSIWCAccount(account)) return t('admin.accounts.oauth.authFailed')
  if (!canUseAccountInference(account)) return t(siwcInferenceHintKey(account))
}
async function completeSIWCLogin(account: Account, runKey?: number) {
  const hosted = siwcLogin.value
  if (!hosted.active || !hosted.running || runKey !== hosted.runKey || !matchesHostedSIWCAccount(account)) return
  await handleAccountUpdated(account)
  if (!siwcLogin.value.active || runKey !== siwcLogin.value.runKey) return
  if (canUseAccountInference(account)) appStore.showSuccess(t('admin.accounts.siwc.authorizationComplete'))
}
function retrySIWCLogin() {
  const account = siwcLogin.value.account
  if (!account || siwcLogin.value.running) return
  disposeSIWCLogin()
  void handleReAuth(account)
}
async function checkHostedAccountDeleted() {
  const { account, runKey, active } = siwcLogin.value
  if (!active || !account) return
  try { await adminAPI.accounts.getById(account.id) }
  catch (error) {
    const failure = error as { status?: number; response?: { status?: number } }
    if ((failure.status === 404 || failure.response?.status === 404) && siwcLogin.value.runKey === runKey) disposeSIWCLogin()
  }
}
onUnmounted(disposeSIWCLogin)
let reAuthFromExcel = false
let reAuthRequestVersion = 0
onUnmounted(() => { reAuthRequestVersion++ })
const testingAcc = ref<Account | null>(null)
const statsAcc = ref<Account | null>(null)
const showSchedulePanel = ref(false)
const scheduleAcc = ref<Account | null>(null)
const scheduleModelOptions = ref<SelectOption[]>([])
const togglingSchedulable = ref<number | null>(null)
const refreshingAccountId = ref<number | null>(null)
const refreshingUsageWindowAccountId = ref<number | null>(null)
const bulkDeletingAccounts = ref(false)
const bulkResettingStatus = ref(false)
const bulkTogglingSchedulable = ref(false)
const bulkProbingUpstreamBilling = ref(false)
const menu = reactive<{show:boolean, acc:Account|null, anchorRect:DOMRect|null}>({ show: false, acc: null, anchorRect: null })
const exportingData = ref(false)
const probingUpstreamBilling = reactive(new Set<number>())
const syncingUpstreamGroup = reactive(new Set<number>())
const upstreamBillingProbeGloballyEnabled = ref<boolean | undefined>(undefined)
const upstreamBillingNow = ref(Date.now())
const upstreamBillingRateETag = ref<string | null>(null)
let upstreamBillingRateAbortController: AbortController | null = null
let upstreamBillingSnapshotVersion = 0
type UpstreamBillingRateRefreshState = {
  snapshotVersion: number
  promise: Promise<void>
}
let upstreamBillingRateRefreshInFlight: UpstreamBillingRateRefreshState | null = null
useIntervalFn(() => { upstreamBillingNow.value = Date.now() }, 60_000)
const bulkOperationDetailsItem = ref<AccountBulkOperationProgressItem | null>(null)

// Account tools dropdown
const showAccountToolsDropdown = ref(false)
const accountToolsDropdownRef = ref<HTMLElement | null>(null)
const accountToolsTriggerRef = ref<HTMLElement | null>(null)
const accountToolsMenuRef = ref<HTMLElement | null>(null)
const accountToolsDropdownStyle = useAccountDropdownPosition(
  showAccountToolsDropdown,
  accountToolsTriggerRef,
  { mode: 'content', menu: accountToolsMenuRef }
)
const showColumnDropdown = ref(false)
const columnDropdownRef = ref<HTMLElement | null>(null)
const columnDropdownStyle = useAccountDropdownPosition(showColumnDropdown, columnDropdownRef, 192, 320)
const hiddenColumns = reactive<Set<string>>(new Set())
const DEFAULT_HIDDEN_COLUMNS = ['today_stats', 'proxy', 'notes', 'scheduler_score', 'rate_multiplier']
const HIDDEN_COLUMNS_KEY = 'account-hidden-columns'
// One-time migration: hide scheduler score for existing admins too, because showing it opt-ins to heavy backend scoring.
const HIDDEN_COLUMNS_VERSION_KEY = 'account-hidden-columns-version'
const HIDDEN_COLUMNS_CURRENT_VERSION = 'scheduler-score-hidden-by-default'

// Account filter settings
const ACCOUNT_FILTER_STORAGE_KEY = 'account-filter-values'
type AccountFilterValues = {
  platform: string
  status: string
}
const loadInitialAccountFilterValues = (): AccountFilterValues => {
  const fallback: AccountFilterValues = { platform: '', status: '' }
  try {
    const raw = localStorage.getItem(ACCOUNT_FILTER_STORAGE_KEY)
    if (!raw) return fallback
    const parsed: unknown = JSON.parse(raw)
    if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) return fallback
    const values = parsed as Record<string, unknown>
    return {
      platform: typeof values.platform === 'string' && CONCRETE_PLATFORM_OPTIONS.some(option => option.value === values.platform)
        ? values.platform : '',
      status: typeof values.status === 'string' && ['active', 'inactive', 'error', 'rate_limited', 'temp_unschedulable', 'unschedulable'].includes(values.status)
        ? values.status : ''
    }
  } catch {
    return fallback
  }
}

// Sorting settings
const ACCOUNT_SORT_STORAGE_KEY = 'account-table-sort-v4'
const ACCOUNT_DEFAULT_SORTS: SortDescriptor[] = [{ key: 'id', order: 'desc' }]
const ACCOUNT_SORTABLE_KEYS = new Set([
  'id',
  'name',
  'status',
  'schedulable',
  'usage_7d_remaining',
  'priority',
  'rate_multiplier',
  'upstream_billing_rate',
  'last_used_at',
  'created_at',
  'expires_at'
])

const normalizeAccountSorts = (candidates: unknown): SortDescriptor[] => {
  if (!Array.isArray(candidates)) return []
  const result: SortDescriptor[] = []
  const seen = new Set<string>()
  for (const candidate of candidates) {
    const item = candidate as Partial<SortDescriptor> | null | undefined
    const key = typeof item?.key === 'string' ? item.key.trim() : ''
    const order = item?.order
    if (!key || !ACCOUNT_SORTABLE_KEYS.has(key) || (order !== 'asc' && order !== 'desc') || seen.has(key)) {
      continue
    }
    seen.add(key)
    result.push({ key, order })
  }
  return result
}

const readInitialAccountSorts = (): SortDescriptor[] => {
  try {
    if (typeof window === 'undefined') return [...ACCOUNT_DEFAULT_SORTS]
    const raw = localStorage.getItem(ACCOUNT_SORT_STORAGE_KEY)
    if (!raw) return [...ACCOUNT_DEFAULT_SORTS]
    const parsed = JSON.parse(raw) as { sorts?: unknown }
    const sorts = normalizeAccountSorts(parsed.sorts)
    return sorts.length > 0 ? sorts : [...ACCOUNT_DEFAULT_SORTS]
  } catch {
    return [...ACCOUNT_DEFAULT_SORTS]
  }
}

const accountInitialSorts = readInitialAccountSorts()
const accountInitialSortParams = accountInitialSorts.length > 0
  ? {
      sort_by: accountInitialSorts.map(item => item.key).join(','),
      sort_order: accountInitialSorts.map(item => item.order).join(',')
    }
  : {}
const accountSorts = ref<SortDescriptor[]>(accountInitialSorts)

// Auto refresh settings
const showAutoRefreshDropdown = ref(false)
const autoRefreshDropdownRef = ref<HTMLElement | null>(null)
const AUTO_REFRESH_STORAGE_KEY = 'account-auto-refresh'
const autoRefreshIntervals = [5, 10, 15, 30] as const
const autoRefreshEnabled = ref(false)
const autoRefreshIntervalSeconds = ref<(typeof autoRefreshIntervals)[number]>(30)
const autoRefreshCountdown = ref(0)
const autoRefreshETag = ref<string | null>(null)
const autoRefreshFetching = ref(false)
const AUTO_REFRESH_SILENT_WINDOW_MS = 15000
const autoRefreshSilentUntil = ref(0)
const hasPendingListSync = ref(false)
const todayStatsByAccountId = ref<Record<string, WindowStats>>({})
const todayStatsLoading = ref(false)
const todayStatsError = ref<string | null>(null)
const todayStatsReqSeq = ref(0)
const pendingTodayStatsRefresh = ref(false)
const usageManualRefreshToken = ref(0)

const desktopViewportQuery = '(min-width: 768px)'
const isDesktopViewport = ref(
  typeof window === 'undefined' ? true : window.matchMedia(desktopViewportQuery).matches
)
let desktopViewportMediaQuery: MediaQueryList | null = null
let desktopViewportListener: ((event: MediaQueryListEvent) => void) | null = null

const sharedUsageRefreshByAccountId = ref<Record<string, number>>({})
const staleSIWCResetCounts = reactive(new Set<number>())
const usageBatchByAccountId = ref<Record<string, AccountUsageInfo | null>>({})
const usageBatchErrorByAccountId = ref<Record<string, string | null>>({})
const usageBatchLoadingByAccountId = ref<Record<string, boolean>>({})
const usageBatchRequestTokenByAccountId = ref<Record<string, number>>({})
const usageBatchVersions = new Map<number, string>()
const usageAccountVersion = (account: Account) => JSON.stringify([
  account.platform, account.type, account.updated_at, account.proxy_id, account.credentials,
  account.parent_account_id, account.siwc_usage_readable, account.siwc_usage_source?.id,
  account.siwc_usage_source?.type, account.siwc_usage_source?.can_read_stats,
  account.siwc_usage_source?.updated_at, account.siwc_usage_stats_readable, account.siwc_usage_quota_readable, buildAccountUsageRefreshKey(account)
])
const usageCacheTTL = (account: Account) => account.type === 'firefly' && account.credentials?.auth_mode === 'adobe' ? 3 * 60 * 1000 : 5 * 60 * 1000
const syncUsageAccountVersion = (account: Account) => {
  const version = usageAccountVersion(account)
  const previous = usageBatchVersions.get(account.id) ?? usageBatchCache.get(account.id)?.version
  usageBatchVersions.set(account.id, version)
  if (previous === undefined || previous === version) return
  usageBatchCache.delete(account.id)
  pendingUsageBatchIds.delete(account.id)
  usageBatchRequestTokenByAccountId.value[String(account.id)] = ++usageBatchRequestToken
  if (isOpenAISiwcAccount(account) || (account.type === 'firefly' && usageBatchLoadingByAccountId.value[String(account.id)] !== true)) {
    setUsageBatchState(account.id, null, null)
  }
  setUsageBatchLoading(account.id, false)
}
interface UsageBatchRequest { force: boolean; active: boolean; token: number; version: string; ttl: number }
const pendingUsageBatchIds = new Map<number, UsageBatchRequest>()
const inFlightUsageRequests = new Map<number, UsageBatchRequest>()
let usageBatchFlushTimer: ReturnType<typeof setTimeout> | null = null
let usageBatchRequestToken = 0
let usageBatchDisposed = false

watch(accountBatchUsageSession, () => {
  pendingUsageBatchIds.clear()
  inFlightUsageRequests.clear()
  usageBatchVersions.clear()
  usageBatchByAccountId.value = {}
  usageBatchErrorByAccountId.value = {}
  usageBatchLoadingByAccountId.value = {}
  sharedUsageRefreshByAccountId.value = {}
  staleSIWCResetCounts.clear()
  usageBatchRequestTokenByAccountId.value = {}
}, { flush: 'sync' })

const buildDefaultTodayStats = (): WindowStats => ({
  requests: 0,
  tokens: 0,
  cost: 0,
  standard_cost: 0,
  user_cost: 0
})

const getRequestErrorMessage = (error: unknown, fallback: string) => extractLocalizedApiErrorMessage(error, fallback)

const accountSupportsBatchUsage = (account: Account) => {
  if (isOpenAISiwcAccount(account) && account.siwc_usage_readable !== true) return false
  if (account.platform === 'anthropic') {
    return account.type === 'oauth' || account.type === 'setup-token'
  }
  if (account.platform === 'gemini') return true
  if (account.platform === 'antigravity') return account.type === 'oauth'
  if (account.platform === 'kiro') return account.type === 'oauth' || account.type === 'apikey'
  if (account.platform === 'openai') return account.type === 'oauth' || isOpenAIWebAccount(account) || (account.type === 'firefly' && account.credentials?.auth_mode === 'adobe')
  if (account.platform === 'grok') return account.type === 'oauth'
  return false
}

const setUsageBatchLoading = (accountID: number, loadingState: boolean) => {
  usageBatchLoadingByAccountId.value = {
    ...usageBatchLoadingByAccountId.value,
    [String(accountID)]: loadingState
  }
}

const setUsageBatchState = (accountID: number, usage: AccountUsageInfo | null, error: string | null) => {
  const key = String(accountID)
  usageBatchByAccountId.value = {
    ...usageBatchByAccountId.value,
    [key]: usage
  }
  usageBatchErrorByAccountId.value = {
    ...usageBatchErrorByAccountId.value,
    [key]: error
  }
}

const handleAccountUsageLoaded = (accountID: number, usage: AccountUsageInfo) => {
  if (usageBatchByAccountId.value[String(accountID)] === usage) return
  setUsageBatchState(accountID, usage, null)
}

const runUsageBatch = async (requests: [number, UsageBatchRequest][]) => {
  const requestSession = accountBatchUsageSession.value
  const accountIDs = requests.map(([id]) => id)
  const { force, active } = requests[0][1]
  const requestTokensByAccount = Object.fromEntries(requests.map(([id, request]) => [id, request.token]))
  for (const [id, request] of requests) inFlightUsageRequests.set(id, request)

  try {
    // Anthropic's explicit query must retain source=active; batch reads are passive.
    const result = active
      ? { usage: { [accountIDs[0]]: await adminAPI.accounts.getUsage(accountIDs[0], 'active', { force }) }, errors: {} as Record<string, string> }
      : await adminAPI.accounts.getBatchUsage(accountIDs, force)
    if (usageBatchDisposed || requestSession !== accountBatchUsageSession.value) return

    const usageMap: Record<string, AccountUsageInfo> = result.usage ?? {}
    const errorMap = result.errors ?? {}
    const now = Date.now()
    const nextUsage = { ...usageBatchByAccountId.value }
    const nextErrors = { ...usageBatchErrorByAccountId.value }
    const nextLoading = { ...usageBatchLoadingByAccountId.value }
    const refreshedIds = new Set<number>()

    for (const [accountID, request] of requests) {
      const key = String(accountID)
      if ((usageBatchRequestTokenByAccountId.value[key] ?? 0) !== requestTokensByAccount[key]) {
        continue
      }
      const usage = usageMap[key] ?? null
      const usageError = errorMap[key] || usage?.error
      nextErrors[key] = usageError ? extractUsageErrorMessage(usageError, t('common.error')) : null
      nextLoading[key] = false
      if (usage?.siwc_parent_unavailable) {
        usageBatchCache.delete(accountID)
        invalidateAccountUsageCellCache(accountID)
        nextUsage[key] = usage
        continue
      }
      if (usage?.firefly_adobe) nextUsage[key] = usage
      if (usageError && usage && !nextUsage[key] &&
          (usage.five_hour || usage.seven_day || usage.plus_priority)) {
        const account = accounts.value.find(account => account.id === accountID)
        if (account?.platform === 'openai' && account.type === 'oauth') {
          nextUsage[key] = usage
        }
      }
      if (!usageError && usage && Object.keys(usage).length > 0) {
        // Commit a successful snapshot atomically. Missing/empty responses are not
        // new data and must not erase the last successful estimate during refresh.
        nextUsage[key] = usage
        usageBatchCache.set(accountID, { data: usage, version: request.version, expiresAt: now + request.ttl })
        if (force) refreshedIds.add(accountID)
      }
    }

    usageBatchByAccountId.value = nextUsage
    usageBatchErrorByAccountId.value = nextErrors
    usageBatchLoadingByAccountId.value = nextLoading
    for (const id of refreshedIds) syncSIWCPairedUsage(id, refreshedIds)
  } catch (error) {
    if (usageBatchDisposed || requestSession !== accountBatchUsageSession.value) return
    const safeError = extractUsageErrorMessage(error, t('common.error'))
    const status = (error as { status?: number })?.status
    const nextErrors = { ...usageBatchErrorByAccountId.value }
    const nextLoading = { ...usageBatchLoadingByAccountId.value }
    for (const accountID of accountIDs) {
      const key = String(accountID)
      if ((usageBatchRequestTokenByAccountId.value[key] ?? 0) !== requestTokensByAccount[key]) {
        continue
      }
      if ((status === 403 || status === 404) && isOpenAISiwcAccount(accounts.value.find(row => row.id === accountID))) {
        usageBatchCache.delete(accountID)
        invalidateAccountUsageCellCache(accountID)
        setUsageBatchState(accountID, { siwc_parent_unavailable: true, updated_at: null, five_hour: null, seven_day: null, seven_day_sonnet: null }, null)
        nextErrors[key] = null
      } else {
        nextErrors[key] = safeError
      }
      nextLoading[key] = false
    }
    usageBatchErrorByAccountId.value = nextErrors
    usageBatchLoadingByAccountId.value = nextLoading
    console.error('Failed to load account usage batch:', error)
  } finally {
    for (const [id, request] of requests) {
      if (inFlightUsageRequests.get(id) === request) inFlightUsageRequests.delete(id)
    }
  }
}

const flushQueuedUsageBatch = async () => {
  usageBatchFlushTimer = null
  const requests = Array.from(pendingUsageBatchIds)
  pendingUsageBatchIds.clear()
  const passive = requests.filter(([, request]) => !request.active && !request.force)
  const forced = requests.filter(([, request]) => !request.active && request.force)
  const groups = [passive, forced, ...requests.filter(([, request]) => request.active).map(request => [request])]
  await Promise.all(groups.filter(group => group.length > 0).map(runUsageBatch))
}

const queueBatchedUsage = (account: Account, options?: { force?: boolean; bypassCache?: boolean }) => {
  if (!isDesktopViewport.value) return
  if (!accountSupportsBatchUsage(account)) return

  // 异常账号仍查询服务端缓存，但不强制刷新；关闭调度不影响用量查询。
  const force = options?.force === true && account.status === 'active' && account.siwc_usage_refreshable !== false

  syncUsageAccountVersion(account)
  const cacheKey = account.id
  const key = String(cacheKey)
  if (account.type === 'firefly' && usageBatchLoadingByAccountId.value[key]) return

  const pending = pendingUsageBatchIds.get(cacheKey)
  const inFlight = inFlightUsageRequests.get(cacheKey)
  const currentFlight = inFlight?.token === usageBatchRequestTokenByAccountId.value[key] ? inFlight : undefined
  // Coalesce ordinary refreshes with an existing request, including cache bypasses.
  // Explicit queries may upgrade ordinary reads without being downgraded by them.
  if (pending && (!force || pending.force)) return
  if (currentFlight && (!force || currentFlight.force)) return

  if (!force && !options?.bypassCache) {
    const cached = usageBatchCache.get(cacheKey)
    if (cached?.version === usageAccountVersion(account)) {
      setUsageBatchState(cacheKey, cached.data, null)
      setUsageBatchLoading(cacheKey, false)
      return
    }
  }

  usageBatchErrorByAccountId.value = {
    ...usageBatchErrorByAccountId.value,
    [key]: null
  }
  usageBatchRequestTokenByAccountId.value = {
    ...usageBatchRequestTokenByAccountId.value,
    [key]: ++usageBatchRequestToken
  }
  setUsageBatchLoading(cacheKey, true)
  pendingUsageBatchIds.set(cacheKey, {
    force,
    active: options?.force === true && account.platform === 'anthropic',
    token: usageBatchRequestToken,
    version: usageAccountVersion(account),
    ttl: usageCacheTTL(account)
  })

  if (usageBatchFlushTimer !== null) return
  usageBatchFlushTimer = setTimeout(() => {
    void flushQueuedUsageBatch()
  }, 0)
}

const refreshTodayStatsBatch = async () => {
  // Why this checks both columns:
  // - today_stats column shows dedicated today's metrics.
  // - usage_7d_remaining column also embeds today's stats for Key/Bedrock rows.
  // So we only skip fetching when BOTH columns are hidden.
  if (hiddenColumns.has('today_stats') && hiddenColumns.has('usage_7d_remaining')) {
    todayStatsLoading.value = false
    todayStatsError.value = null
    return
  }

  const statsRows = accounts.value.filter(account => !isOpenAISiwcAccount(account) ||
    (account.siwc_usage_stats_readable ?? account.siwc_usage_source?.can_read_stats))
  const accountIDs = statsRows.map(account => account.id)
  const reqSeq = ++todayStatsReqSeq.value
  if (accountIDs.length === 0) {
    todayStatsByAccountId.value = {}
    todayStatsError.value = null
    todayStatsLoading.value = false
    return
  }

  todayStatsLoading.value = true
  todayStatsError.value = null

  try {
    const result = await adminAPI.accounts.getBatchTodayStats(accountIDs)
    if (reqSeq !== todayStatsReqSeq.value) return
    const serverStats = result.stats ?? {}
    const nextStats: Record<string, WindowStats> = {}
    for (const account of statsRows) {
      const key = String(account.id)
      if (serverStats[key]) nextStats[key] = serverStats[key]
      else if (!isOpenAISiwcAccount(account)) nextStats[key] = buildDefaultTodayStats()
    }
    todayStatsByAccountId.value = nextStats
  } catch (error) {
    if (reqSeq !== todayStatsReqSeq.value) return
    todayStatsError.value = 'Failed'
    console.error('Failed to load account today stats:', error)
  } finally {
    if (reqSeq === todayStatsReqSeq.value) {
      todayStatsLoading.value = false
    }
  }
}

const autoRefreshIntervalLabel = (sec: number) => {
  if (sec === 5) return t('admin.accounts.refreshInterval5s')
  if (sec === 10) return t('admin.accounts.refreshInterval10s')
  if (sec === 15) return t('admin.accounts.refreshInterval15s')
  if (sec === 30) return t('admin.accounts.refreshInterval30s')
  return `${sec}s`
}

const formatSchedulerScore = (value: unknown): string => {
  const num = Number(value)
  if (!Number.isFinite(num)) return '-'
  return num.toFixed(6).replace(/\.?0+$/, '')
}

const formatStickySchedulerScore = (score: AccountSchedulerGroupScore): string => {
  if (!score) return '-'
  if (score.sticky_score_infinity) return '+∞'
  return formatSchedulerScore(score.sticky_score)
}

const getSchedulerScoreRows = (account: Account): AccountSchedulerGroupScore[] => {
  const groupRows = Array.isArray(account.scheduler_scores)
    ? account.scheduler_scores.filter(score => score.group_id != null)
    : []
  if (groupRows.length) return groupRows
  // 未分组账号没有分组维度分数，回退展示后端返回的基础分
  if (account.scheduler_score) {
    return [{ group_id: null, ...account.scheduler_score }]
  }
  return []
}

const formatSchedulerScoreGroup = (score: AccountSchedulerGroupScore): string => {
  if ('group_name' in score && score.group_name) return score.group_name
  if ('group_id' in score && score.group_id != null) return `#${score.group_id}`
  return t('admin.accounts.schedulerScore.ungrouped')
}

const loadSavedColumns = () => {
  try {
    const saved = localStorage.getItem(HIDDEN_COLUMNS_KEY)
    if (saved) {
      const parsed = JSON.parse(saved) as string[]
      parsed.forEach(key => {
        hiddenColumns.add(key === 'usage' ? 'usage_7d_remaining' : key)
      })
      // Older saved column layouts may have scheduler_score visible; migrate them to the new safe default once.
      if (localStorage.getItem(HIDDEN_COLUMNS_VERSION_KEY) !== HIDDEN_COLUMNS_CURRENT_VERSION) {
        hiddenColumns.add('scheduler_score')
        localStorage.setItem(HIDDEN_COLUMNS_KEY, JSON.stringify([...hiddenColumns]))
        localStorage.setItem(HIDDEN_COLUMNS_VERSION_KEY, HIDDEN_COLUMNS_CURRENT_VERSION)
      }
    } else {
      DEFAULT_HIDDEN_COLUMNS.forEach(key => {
        hiddenColumns.add(key)
      })
      localStorage.setItem(HIDDEN_COLUMNS_VERSION_KEY, HIDDEN_COLUMNS_CURRENT_VERSION)
    }
  } catch (e) {
    console.error('Failed to load saved columns:', e)
    DEFAULT_HIDDEN_COLUMNS.forEach(key => {
      hiddenColumns.add(key)
    })
  }
}

const saveColumnsToStorage = () => {
  try {
    localStorage.setItem(HIDDEN_COLUMNS_KEY, JSON.stringify([...hiddenColumns]))
    localStorage.setItem(HIDDEN_COLUMNS_VERSION_KEY, HIDDEN_COLUMNS_CURRENT_VERSION)
  } catch (e) {
    console.error('Failed to save columns:', e)
  }
}

const loadSavedAutoRefresh = () => {
  try {
    const saved = localStorage.getItem(AUTO_REFRESH_STORAGE_KEY)
    if (!saved) return
    const parsed = JSON.parse(saved) as { enabled?: boolean; interval_seconds?: number }
    autoRefreshEnabled.value = parsed.enabled === true
    const interval = Number(parsed.interval_seconds)
    if (autoRefreshIntervals.includes(interval as any)) {
      autoRefreshIntervalSeconds.value = interval as any
    }
  } catch (e) {
    console.error('Failed to load saved auto refresh settings:', e)
  }
}

const saveAutoRefreshToStorage = () => {
  try {
    localStorage.setItem(
      AUTO_REFRESH_STORAGE_KEY,
      JSON.stringify({
        enabled: autoRefreshEnabled.value,
        interval_seconds: autoRefreshIntervalSeconds.value
      })
    )
  } catch (e) {
    console.error('Failed to save auto refresh settings:', e)
  }
}

if (typeof window !== 'undefined') {
  loadSavedColumns()
  loadSavedAutoRefresh()
}

const setAutoRefreshEnabled = (enabled: boolean) => {
  autoRefreshEnabled.value = enabled
  saveAutoRefreshToStorage()
  if (enabled) {
    autoRefreshCountdown.value = autoRefreshIntervalSeconds.value
    resumeAutoRefresh()
  } else {
    pauseAutoRefresh()
    autoRefreshCountdown.value = 0
  }
}

const setAutoRefreshInterval = (seconds: (typeof autoRefreshIntervals)[number]) => {
  autoRefreshIntervalSeconds.value = seconds
  saveAutoRefreshToStorage()
  if (autoRefreshEnabled.value) {
    autoRefreshCountdown.value = seconds
  }
}

const toggleColumn = (key: string) => {
  const wasHidden = hiddenColumns.has(key)
  if (hiddenColumns.has(key)) {
    hiddenColumns.delete(key)
  } else {
    hiddenColumns.add(key)
  }
  saveColumnsToStorage()
  if ((key === 'today_stats' || key === 'usage_7d_remaining') && wasHidden) {
    refreshTodayStatsBatch().catch((error) => {
      console.error('Failed to load account today stats after showing column:', error)
    })
  }
  if (key === 'scheduler_score') {
    // The server only returns scheduler scores when this column is visible, so reload the current page immediately.
    syncAccountListDerivedParams()
    load().catch((error) => {
      console.error('Failed to reload accounts after toggling scheduler score column:', error)
    })
  }
}

const isColumnVisible = (key: string) => !hiddenColumns.has(key)
const shouldIncludeSchedulerScore = () => isColumnVisible('scheduler_score')
const syncAccountListDerivedParams = () => {
  // Keep every load path, including auto-refresh and sorting, aligned with the current column visibility.
  const requestParams = params as any
  requestParams.include_scheduler_score = shouldIncludeSchedulerScore() ? '1' : '0'
  requestParams.lite = '1'
}

const {
  items: accounts,
  loading,
  params,
  pagination,
  load: baseLoad,
  loadPreservingPage: baseLoadPreservingPage,
  reload: baseReload,
  debouncedReload: baseDebouncedReload,
  cancelDebouncedReload,
  handlePageChange: baseHandlePageChange,
  handlePageSizeChange: baseHandlePageSizeChange
} = useTableLoader<AccountListItem, any>({
  fetchFn: (page, pageSize, sourceParams, options): ReturnType<typeof adminAPI.accounts.list> => adminAPI.accounts.list(
    page,
    pageSize,
    buildAccountListFilters(sourceParams as Record<string, unknown>),
    options
  ).then(result => ({ ...result, items: result.items.map(row => ({ ...row, intelligence_status: preserveIntelligenceHistory(row.intelligence_status, accounts.value.find(current => current.id === row.id)?.intelligence_status) })) })),
  initialParams: {
    ...loadInitialAccountFilterValues(),
    type: '',
    openai_plan_type: '',
    shadow_type: '',
    privacy_mode: '',
    has_refresh_token: '',
    group: '',
    group_exclude: '',
    group_match: '',
    search: '',
    include_scheduler_score: shouldIncludeSchedulerScore() ? '1' : '0',
    last_used_filter: '',
    last_used_start_date: '',
    last_used_end_date: '',
    timezone: Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC',
    lite: '1',
    ...accountInitialSortParams
  }
})

watch(activeIntelligenceEngine, (version, previous) => {
  if (!previous || version === previous) return
  intelligenceTip.close()
  intelligenceAccount.value = null
  intelligenceSelectedRound.value = undefined
  intelligenceRefreshGenerations.clear()
  accounts.value = accounts.value.map(account => ({ ...account, intelligence_status: undefined }))
  void baseLoadPreservingPage()
})
watch(accounts, rows => {
  const engine = rows.map(account => account.intelligence_status?.engine).find(engine => !!findIntelligenceEngine(engine))
  if (engine && !activeIntelligenceEngine.value) setActiveIntelligenceEngine(engine)
})

const {
  selectedIds: selIds,
  allVisibleSelected,
  isSelected,
  setSelectedIds: setSelectedIdsRaw,
  select: selectRaw,
  deselect: deselectRaw,
  clear: clearSelectionRaw,
  removeMany: removeSelectedAccountsRaw,
  toggleVisible: toggleVisibleRaw,
  batchUpdate: batchUpdateRaw
} = useTableSelection<AccountListItem>({
  rows: accounts,
  getId: (account) => account.id
})

const selectedAccountMetadataValues = computed(() =>
  selIds.value
    .map((id) => selectedAccountMetadata.value.get(id))
    .filter((item): item is SelectedAccountMetadata => Boolean(item))
)
const selPlatforms = computed<AccountPlatform[]>(() => {
  const platforms = new Set(selectedAccountMetadataValues.value.map(item => item.platform))
  return [...platforms]
})
const selTypes = computed<AccountType[]>(() => {
  const types = new Set(selectedAccountMetadataValues.value.map(item => item.type))
  return [...types]
})

const getVisibleAccountById = (id: number) => accounts.value.find(account => account.id === id)

const rememberAccountMetadata = (account: SelectedAccountMetadata | undefined | null) => {
  if (!account || !Number.isFinite(account.id) || account.id <= 0) return
  const next = new Map(selectedAccountMetadata.value)
  next.set(account.id, { id: account.id, name: account.name, platform: account.platform, type: account.type, credentials: account.credentials, extra: account.extra, parent_account_id: account.parent_account_id, upstream_protocol: account.upstream_protocol, quota_dimension: account.quota_dimension })
  selectedAccountMetadata.value = next
}

const rememberAccountsMetadata = (rows: Array<SelectedAccountMetadata>) => {
  if (rows.length === 0) return
  const next = new Map(selectedAccountMetadata.value)
  rows.forEach((account) => {
    if (Number.isFinite(account.id) && account.id > 0) {
      next.set(account.id, { id: account.id, name: account.name, platform: account.platform, type: account.type, credentials: account.credentials, extra: account.extra, parent_account_id: account.parent_account_id, upstream_protocol: account.upstream_protocol, quota_dimension: account.quota_dimension })
    }
  })
  selectedAccountMetadata.value = next
}

const forgetAccountMetadata = (ids: number[]) => {
  if (ids.length === 0 || selectedAccountMetadata.value.size === 0) return
  const next = new Map(selectedAccountMetadata.value)
  let changed = false
  ids.forEach((id) => {
    if (next.delete(id)) changed = true
  })
  if (changed) selectedAccountMetadata.value = next
}

const syncVisibleSelectedAccountMetadata = () => {
  const selected = new Set(selIds.value)
  rememberAccountsMetadata(accounts.value.filter(account => selected.has(account.id)))
}

const setSelectedIds = (ids: number[]) => {
  setSelectedIdsRaw(ids)
  const selected = new Set(ids)
  const next = new Map<number, SelectedAccountMetadata>()
  selectedAccountMetadata.value.forEach((metadata, id) => {
    if (selected.has(id)) next.set(id, metadata)
  })
  accounts.value.forEach((account) => {
    if (selected.has(account.id)) next.set(account.id, { id: account.id, name: account.name, platform: account.platform, type: account.type, credentials: account.credentials, extra: account.extra, parent_account_id: account.parent_account_id, upstream_protocol: account.upstream_protocol, quota_dimension: account.quota_dimension })
  })
  selectedAccountMetadata.value = next
}

const select = (id: number) => {
  selectRaw(id)
  rememberAccountMetadata(getVisibleAccountById(id))
}

const deselect = (id: number) => {
  deselectRaw(id)
  forgetAccountMetadata([id])
}

const toggleSel = (account: Account) => {
  if (isSelected(account.id)) {
    deselect(account.id)
    return
  }
  selectRaw(account.id)
  rememberAccountMetadata(account)
}

const clearSelection = () => {
  clearSelectionRaw()
  selectedAccountMetadata.value = new Map()
}

const removeSelectedAccounts = (ids: number[]) => {
  removeSelectedAccountsRaw(ids)
  forgetAccountMetadata(ids)
}

const toggleVisible = (checked: boolean) => {
  const visibleIds = accounts.value.map(account => account.id)
  toggleVisibleRaw(checked)
  if (checked) {
    rememberAccountsMetadata(accounts.value)
  } else {
    forgetAccountMetadata(visibleIds)
  }
}

const selectPage = () => {
  toggleVisible(true)
}

const batchUpdate = (updater: (draft: Set<number>) => void) => {
  const before = new Set(selIds.value)
  batchUpdateRaw(updater)
  const after = new Set(selIds.value)
  const addedVisibleRows = accounts.value.filter(account => !before.has(account.id) && after.has(account.id))
  rememberAccountsMetadata(addedVisibleRows)
  forgetAccountMetadata([...before].filter(id => !after.has(id)))
}

// Only page membership changes trigger State snapshots; runtime usage patches do not.
watch(accounts, syncVisibleSelectedAccountMetadata)
watch(accounts, (rows) => rows.forEach(syncUsageAccountVersion), { flush: 'sync' })

const swipeVirtualContext: SwipeSelectVirtualContext = {
  getVirtualizer: () => dataTableRef.value?.virtualizer ?? null,
  getSortedData: () => dataTableRef.value?.sortedData ?? accounts.value,
  getRowId: (row: any) => row.id,
}

useSwipeSelect(accountTableRef, {
  isSelected,
  select,
  deselect,
  batchUpdate
}, swipeVirtualContext)

const resetAutoRefreshCache = () => {
  autoRefreshETag.value = null
  upstreamBillingRateETag.value = null
}

const isFirstLoad = ref(true)

const currentSortIncludesKey = (key: string) => accountSorts.value.some(item => item.key === key)
type AccountLoadOptions = {
  refreshTodayStats?: boolean
}

const runAccountListLoad = async (loader: () => Promise<void>, options: AccountLoadOptions = {}) => {
  const requestParams = params as any
  syncAccountListDerivedParams()
  hasPendingListSync.value = false
  resetAutoRefreshCache()
  pendingTodayStatsRefresh.value = false
  if (isFirstLoad.value) {
    requestParams.lite = '1'
  }
  await loader()
  if (isFirstLoad.value) {
    isFirstLoad.value = false
    delete requestParams.lite
  }
  await Promise.all([
    options.refreshTodayStats !== false ? refreshTodayStatsBatch() : Promise.resolve(),
  ])
}

const load = (options: AccountLoadOptions = {}) => runAccountListLoad(baseLoad, options)
const loadPreservingPage = (options: AccountLoadOptions = {}) => runAccountListLoad(baseLoadPreservingPage, options)

const reload = async () => {
  syncAccountListDerivedParams()
  hasPendingListSync.value = false
  resetAutoRefreshCache()
  pendingTodayStatsRefresh.value = false
  await baseReload()
  await refreshTodayStatsBatch()
}

const handleSIWCShadowCreated = (account: Account) => {
  if (account.parent_account_id !== siwcShadowTarget.value?.createShadow.parent_account_id) return
  closeSIWCShadowDialog()
  appStore.showSuccess(t('admin.accounts.siwc.authorizationComplete'))
  handleAccountsCreated()
}

const handleSIWCShadowCreationInterrupted = () => {
  appStore.showWarning(t('admin.accounts.siwc.createOutcomeUnknown'))
  handleAccountsCreated()
}

const buildUpstreamBillingRateFilters = () => {
  const rawParams = toRaw(params) as Record<string, unknown>
  const primarySort = accountSorts.value[0]
  return {
    platform: typeof rawParams.platform === 'string' ? rawParams.platform : '',
    type: typeof rawParams.type === 'string' ? rawParams.type : '',
    status: typeof rawParams.status === 'string' ? rawParams.status : '',
    group: typeof rawParams.group === 'string' ? rawParams.group : '',
    search: typeof rawParams.search === 'string' ? rawParams.search : '',
    privacy_mode: typeof rawParams.privacy_mode === 'string' ? rawParams.privacy_mode : '',
    sort_by: primarySort?.key,
    sort_order: primarySort?.order
  }
}

const sameAccountIDOrder = (left: number[], right: number[]) =>
  left.length === right.length && left.every((id, index) => id === right[index])

const upstreamBillingRateContextKey = () => JSON.stringify({
  page: pagination.page,
  pageSize: pagination.page_size,
  filters: buildUpstreamBillingRateFilters()
})

const applyUpstreamBillingRateSnapshots = async (
  result: NonNullable<Awaited<ReturnType<typeof adminAPI.accounts.getUpstreamBillingRatesWithEtag>>['data']>
) => {
  const nextIDs = result.items.map(item => item.account_id)
  const currentIDs = accounts.value.map(account => account.id)

  // The compact response cannot fill a row that crossed a page boundary.
  // Only that case needs the expensive, full account-list request.
  if (result.total !== pagination.total || !sameAccountIDOrder(nextIDs, currentIDs)) {
    try {
      await loadPreservingPage({ refreshTodayStats: false })
    } catch (error) {
      console.error('Failed to reconcile upstream billing sort:', error)
    }
    return
  }

  const itemsByID = new Map(result.items.map(item => [item.account_id, item]))
  let changed = false
  const nextAccounts = accounts.value.map(account => {
    const item = itemsByID.get(account.id)
    if (!item) return account
    const nextSnapshot = item.snapshot ?? null
    const previousSnapshot = account.extra?.upstream_billing_probe ?? null
    if (JSON.stringify(previousSnapshot) === JSON.stringify(nextSnapshot)) return account

    const nextExtra = { ...(account.extra ?? {}) }
    if (nextSnapshot) nextExtra.upstream_billing_probe = nextSnapshot
    else delete nextExtra.upstream_billing_probe
    const nextAccount = {
      ...account,
      ...(typeof nextSnapshot?.synced_rate_multiplier === 'number'
        ? { rate_multiplier: nextSnapshot.synced_rate_multiplier }
        : {}),
      extra: nextExtra
    }
    syncAccountRefs(nextAccount)
    changed = true
    return nextAccount
  })

  if (changed) {
    accounts.value = nextAccounts
    upstreamBillingNow.value = Date.now()
  }
}

const refreshUpstreamBillingRates = async (force = false) => {
  if (loading.value || accounts.value.length === 0) return
  if (!force && (
    probingUpstreamBilling.size > 0 ||
    isAnyModalOpen.value ||
    menu.show ||
    showAccountToolsDropdown.value ||
    showAutoRefreshDropdown.value ||
    (typeof document !== 'undefined' && document.hidden)
  )) return

  const requestedSnapshotVersion = upstreamBillingSnapshotVersion
  const inFlight = upstreamBillingRateRefreshInFlight
  if (inFlight) {
    await inFlight.promise
    if (force && requestedSnapshotVersion > inFlight.snapshotVersion) {
      await refreshUpstreamBillingRates(true)
    }
    return
  }

  const controller = new AbortController()
  upstreamBillingRateAbortController = controller
  const refreshPromise = (async () => {
    try {
      syncAccountListDerivedParams()
      const requestContextKey = upstreamBillingRateContextKey()
      const result = await adminAPI.accounts.getUpstreamBillingRatesWithEtag(
        pagination.page,
        pagination.page_size,
        buildUpstreamBillingRateFilters(),
        { etag: force ? null : upstreamBillingRateETag.value, signal: controller.signal }
      )
      if (loading.value || requestContextKey !== upstreamBillingRateContextKey()) return
      if (result.etag) upstreamBillingRateETag.value = result.etag
      if (!result.notModified && result.data) await applyUpstreamBillingRateSnapshots(result.data)
    } catch (error) {
      const refreshError = error as { name?: string; code?: string }
      if (refreshError.name !== 'AbortError' && refreshError.name !== 'CanceledError' && refreshError.code !== 'ERR_CANCELED') {
        console.error('Failed to refresh upstream billing rates:', error)
      }
    } finally {
      if (upstreamBillingRateAbortController === controller) upstreamBillingRateAbortController = null
    }
  })()
  const refreshState: UpstreamBillingRateRefreshState = {
    snapshotVersion: requestedSnapshotVersion,
    promise: refreshPromise
  }
  upstreamBillingRateRefreshInFlight = refreshState

  try {
    await refreshState.promise
  } finally {
    if (upstreamBillingRateRefreshInFlight === refreshState) {
      upstreamBillingRateRefreshInFlight = null
    }
  }
}

const refreshUpstreamBillingSortedList = async (force = false) => {
  if (!currentSortIncludesKey('upstream_billing_rate')) return
  if (accountSorts.value.length !== 1 || accountSorts.value[0]?.key !== 'upstream_billing_rate') {
    try {
      await loadPreservingPage({ refreshTodayStats: false })
    } catch (error) {
      console.error('Failed to refresh upstream billing sort:', error)
    }
    return
  }
  await refreshUpstreamBillingRates(force)
}

useIntervalFn(() => { void refreshUpstreamBillingRates() }, 5 * 60_000, { immediate: false })

const saveAccountFilterValues = () => {
  try {
    localStorage.setItem(ACCOUNT_FILTER_STORAGE_KEY, JSON.stringify({
      platform: params.platform,
      status: params.status
    }))
  } catch {
    // Filtering must remain available when browser storage is unavailable.
  }
}

const debouncedReload = () => {
  saveAccountFilterValues()
  clearAccountSnapshots()
  clearSelection()
  syncAccountListDerivedParams()
  hasPendingListSync.value = false
  resetAutoRefreshCache()
  pendingTodayStatsRefresh.value = true
  baseDebouncedReload()
}

const handlePageChange = (page: number) => {
  clearAccountSnapshots()
  syncAccountListDerivedParams()
  hasPendingListSync.value = false
  resetAutoRefreshCache()
  pendingTodayStatsRefresh.value = true
  baseHandlePageChange(page)
}

const handlePageSizeChange = (size: number) => {
  clearAccountSnapshots()
  syncAccountListDerivedParams()
  hasPendingListSync.value = false
  resetAutoRefreshCache()
  pendingTodayStatsRefresh.value = true
  baseHandlePageSizeChange(size)
}

const buildCurrentBulkAccountFilters = () => buildBulkAccountFilters(toRaw(params) as Record<string, unknown>)

const {
  shadowCreationTarget,
  creatingShadows,
  openShadowCreationSelected,
  cancelShadowCreation,
  confirmShadowCreation,
  showBulkEdit,
  bulkEditTarget,
  showBatchTest,
  batchTestAccountIds,
  batchTestScope,
  showOperationOptions,
  operationOptionsTarget,
  operationOptionsView,
  showBulkReauthOptions,
  bulkReauthOptionsView,
  bulkReauthAuthorizationState,
  refreshingTokens: bulkRefreshingTokens,
  refreshingUsageWindows: bulkRefreshingUsageWindows,
  isBulkOperationRunning,
  bulkOperationRetryState,
  retryBulkOperation,
  progressItems,
  visibleProgressItems,
  cancelableLoginProgressItem,
  dismissProgressItem,
  dismissAllProgressItems,
  openBulkEditSelected,
  openBulkEditFiltered,
  refreshBulkEditCapabilities,
  openBatchTestSelected,
  openBatchTestFiltered,
  closeBatchTest,
  handleBatchTestRunningChange,
  handleBatchTestCompleted,
  closeOperationOptions,
  confirmOperationOptions,
  refreshTokensSelected,
  refreshUsageSelected,
  refreshUsageFiltered,
  openBulkReauthSelected,
  openBulkReauthFiltered,
  startBulkCreate,
  closeBulkReauthOptions,
  confirmBulkReauthOptions,
  openBulkReauthAuthorization,
  closeBulkReauthAuthorization,
  cancelBulkReauthAccount,
  submitBulkReauthCredentials,
  submitBulkReauthOTP,
  submitBulkReauthWorkspace,
  toggleSchedulingFiltered,
  setPrivacySelected,
  handleBulkUpdated
} = useAccountBulkOperations({
  selectedIds: selIds,
  selectedPlatforms: selPlatforms,
  selectedTypes: selTypes,
  buildFilters: buildCurrentBulkAccountFilters,
  clearSelection,
  reload: () => reload(),
  onAccountUpdated: (updatedAccount) => {
    void applyUpdatedAccountWithSortAwareness(updatedAccount)
      .catch((error) => {
        console.error('Failed to apply account update:', error)
      })
      .finally(() => {
        enterAutoRefreshSilentWindow()
      })
  },
  onBulkAccountUpdated: (updatedAccount) => {
    invalidateSIWCUsageRows(getSIWCUsagePair(updatedAccount.id, updatedAccount.siwc_shadow_id))
    patchAccountInList(updatedAccount)
    enterAutoRefreshSilentWindow()
  },
  onUsageRefreshed: () => {
    enterAutoRefreshSilentWindow()
    usageManualRefreshToken.value += 1
  },
  getLoadedAccount: (id) => accounts.value.find(account => account.id === id),
  getSelectedAccountMetadata: (id) => selectedAccountMetadata.value.get(id),
  onIdentityResolved: (items) => {
    const next = new Map(selectedAccountMetadata.value)
    for (const item of items) {
      if (!selIds.value.includes(item.id)) continue
      next.set(item.id, { ...next.get(item.id), id: item.id, platform: item.platform as AccountPlatform,
        type: item.type as AccountType, parent_account_id: item.parent_account_id,
        upstream_protocol: item.upstream_protocol as Account['upstream_protocol'], quota_dimension: item.quota_dimension })
    }
    selectedAccountMetadata.value = next
  },
  isExternalOperationRunning: () => bulkDeletingAccounts.value || bulkDeleteFilteredPreviewing.value ||
    bulkDeleteFilteredConfirming.value || bulkResettingStatus.value || bulkTogglingSchedulable.value ||
    bulkProbingUpstreamBilling.value || creatingSparkShadow.value || creatingExcelShadowAccountIds.size > 0
})

watch([showCreate, showEdit, showBulkEdit], (open: boolean[], wasOpen: boolean[] | undefined) => {
  if (open.some((isOpen: boolean, i: number) => isOpen && !wasOpen?.[i])) void loadProxies()
})

const isAnyBulkOperationRunning = computed(
  () => isBulkOperationRunning.value || bulkRefreshingTokens.value || bulkRefreshingUsageWindows.value || bulkDeletingAccounts.value || bulkDeleteFilteredPreviewing.value || bulkDeleteFilteredConfirming.value || bulkResettingStatus.value || bulkTogglingSchedulable.value || bulkProbingUpstreamBilling.value
)

const handleBatchCreateLogin = (settings: OpenAILoginCreateSettings, rows: OpenAILoginBatchRow[], concurrency: number, loginMethod: OpenAILoginMethod) => {
  if (startBulkCreate(settings, rows, concurrency, loginMethod)) closeCreateModal()
}

const handleConfirmBulkReauthOptions = (options: AccountBulkReauthConfirmOptions) => {
  const creating = bulkReauthOptionsView.value?.mode === 'create'
  if (confirmBulkReauthOptions(options) && creating) closeCreateModal()
}

const bulkOperationDetailsRetryState = computed(() => {
  const retry = bulkOperationRetryState.value
  const matches = Boolean(bulkOperationDetailsItem.value && bulkOperationDetailsItem.value.id === retry.operationId)
  return {
    count: matches ? retry.count : 0,
    disabled: !matches || !retry.canRetry || retry.count <= 0 || retry.retrying || isAnyBulkOperationRunning.value,
    retrying: matches && retry.retrying,
    needsCredentials: matches && retry.needsCredentials
  }
})

const handleRetryBulkOperation = () => {
  const item = bulkOperationDetailsItem.value
  if (!item || bulkOperationDetailsRetryState.value.disabled) return
  retryBulkOperation(item.id)
}

const openBulkOperationDetails = (item: AccountBulkOperationProgressItem) => {
  bulkOperationDetailsItem.value = item
}

const closeBulkOperationDetails = () => {
  bulkOperationDetailsItem.value = null
}

const handleDismissBulkOperationProgress = (item: AccountBulkOperationProgressItem) => {
  if (dismissProgressItem(item) && bulkOperationDetailsItem.value?.id === item.id) {
    bulkOperationDetailsItem.value = null
  }
}

watch(progressItems, (items) => {
  const current = bulkOperationDetailsItem.value
  if (!current) return
  const next = items.find(item => item.id === current.id)
  if (next) {
    bulkOperationDetailsItem.value = next
  }
})

const handleBulkRefreshToken = async () => {
  if (refreshingAccountId.value !== null || refreshingUsageWindowAccountId.value !== null) return
  await refreshTokensSelected()
}

const writeAccountSortsToStorage = (sorts: SortDescriptor[]) => {
  try {
    if (typeof window === 'undefined') return
    localStorage.setItem(ACCOUNT_SORT_STORAGE_KEY, JSON.stringify({ sorts }))
  } catch (error) {
    console.error('Failed to save account sort state:', error)
  }
}

const applyAccountSortsToParams = (sorts: SortDescriptor[]) => {
  const requestParams = params as any
  if (sorts.length > 0) {
    requestParams.sort_by = sorts.map(item => item.key).join(',')
    requestParams.sort_order = sorts.map(item => item.order).join(',')
  } else {
    delete requestParams.sort_by
    delete requestParams.sort_order
  }
  syncAccountListDerivedParams()
}

const handleSortStateChange = (sorts: SortDescriptor[]) => {
  const nextSorts = normalizeAccountSorts(sorts)
  accountSorts.value = nextSorts
  applyAccountSortsToParams(nextSorts)
  pagination.page = 1
  hasPendingListSync.value = false
  resetAutoRefreshCache()
  pendingTodayStatsRefresh.value = true
  load()
}

const handleResetAccountListState = () => {
  cancelDebouncedReload()
  accountTableFiltersRef.value?.resetPendingSearch?.()
  dismissAllProgressItems()
  bulkOperationDetailsItem.value = null
  Object.assign(params, {
    platform: '',
    type: '',
    status: '',
    openai_plan_type: '',
    shadow_type: '',
    privacy_mode: '',
    has_refresh_token: '',
    group: '',
    group_exclude: '',
    group_match: '',
    search: '',
    last_used_filter: '',
    last_used_start_date: '',
    last_used_end_date: ''
  })
  accountSorts.value = [...ACCOUNT_DEFAULT_SORTS]
  applyAccountSortsToParams(accountSorts.value)
  writeAccountSortsToStorage(accountSorts.value)
  dataTableRef.value?.setSortState?.(accountSorts.value)
  pagination.page = 1
  hasPendingListSync.value = false
  resetAutoRefreshCache()
  pendingTodayStatsRefresh.value = true
  load()
}

watch(loading, (isLoading, wasLoading) => {
  if (wasLoading && !isLoading) {
    upstreamBillingNow.value = Date.now()
  }
  if (wasLoading && !isLoading && pendingTodayStatsRefresh.value) {
    pendingTodayStatsRefresh.value = false
    refreshTodayStatsBatch().catch((error) => {
      console.error('Failed to refresh account today stats after table load:', error)
    })
  }
})

watch(accounts, (rows) => {
  const visibleIDs = new Set(rows.map((row) => String(row.id)))
  usageBatchByAccountId.value = Object.fromEntries(
    Object.entries(usageBatchByAccountId.value).filter(([key]) => visibleIDs.has(key))
  )
  usageBatchErrorByAccountId.value = Object.fromEntries(
    Object.entries(usageBatchErrorByAccountId.value).filter(([key]) => visibleIDs.has(key))
  )
  usageBatchLoadingByAccountId.value = Object.fromEntries(
    Object.entries(usageBatchLoadingByAccountId.value).filter(([key]) => visibleIDs.has(key))
  )
  usageBatchRequestTokenByAccountId.value = Object.fromEntries(
    Object.entries(usageBatchRequestTokenByAccountId.value).filter(([key]) => visibleIDs.has(key))
  )
})

const isAnyModalOpen = computed(() => {
  return (
    showCreate.value ||
    !!siwcShadowTarget.value ||
    showEdit.value ||
    groupEditAccount.value !== null ||
    showSync.value ||
    showImportData.value ||
    showExportDataDialog.value ||
    showBulkEdit.value ||
    showBulkDeleteFilteredDialog.value ||
    showOperationOptions.value ||
    Boolean(bulkOperationDetailsItem.value) ||
    showTempUnsched.value ||
    showDeleteDialog.value ||
    showReAuth.value ||
    showTest.value ||
    Boolean(intelligenceAccount.value) ||
    showBatchTest.value ||
    showStats.value ||
    showSchedulePanel.value ||
    showErrorPassthrough.value ||
    showTLSFingerprintProfiles.value
  )
})

const enterAutoRefreshSilentWindow = () => {
  autoRefreshSilentUntil.value = Date.now() + AUTO_REFRESH_SILENT_WINDOW_MS
  autoRefreshCountdown.value = autoRefreshIntervalSeconds.value
}

const inAutoRefreshSilentWindow = () => {
  return Date.now() < autoRefreshSilentUntil.value
}

const buildProxyPoolAssignmentRefreshKey = (account: Account) => {
  const assignment = account.proxy_pool_assignment
  if (!assignment) return ''
  const slots = (assignment.proxy_concurrency_slots ?? [])
    .map(slot => ({
      member_id: slot.member_id,
      current_concurrency: slot.current_concurrency,
      max_concurrency: slot.max_concurrency,
      address: slot.address ?? null,
      protocol: slot.protocol ?? null,
      country: slot.country ?? null,
      region: slot.region ?? null,
      latency_ms: slot.latency_ms ?? null,
      health_status: slot.health_status ?? null,
    }))
    .sort((left, right) => left.member_id - right.member_id)
  return JSON.stringify({
    desired_count: assignment.desired_count,
    assigned_count: assignment.assigned_count,
    available_count: assignment.available_count,
    effective_concurrency: assignment.effective_concurrency,
    status: assignment.status,
    slots,
  })
}

const buildIntelligenceCooldownRefreshKey = (account: Account) => {
  const status = account.intelligence_status
  if (!status) return ''
  // Compare current cooldown identity and state without serializing probe history.
  return JSON.stringify(status.models.map(model => JSON.stringify([
    model.request_model || model.model, model.model, !!model.require_compact,
    model.blocked, model.cooldown_reason || '', model.cooldown_until || '',
  ])).sort())
}

const shouldReplaceAutoRefreshRow = (current: Account, next: Account) => {
  return (
    buildProxyPoolAssignmentRefreshKey(current) !== buildProxyPoolAssignmentRefreshKey(next) ||
    buildIntelligenceCooldownRefreshKey(current) !== buildIntelligenceCooldownRefreshKey(next) ||
    current.updated_at !== next.updated_at ||
    !sameAccountIDOrder(current.group_ids ?? [], next.group_ids ?? []) ||
    current.current_concurrency !== next.current_concurrency ||
    current.current_window_cost !== next.current_window_cost ||
    current.active_sessions !== next.active_sessions ||
    current.current_rpm !== next.current_rpm ||
    current.schedulable !== next.schedulable ||
    current.status !== next.status ||
    JSON.stringify(current.openai_siwc_eligibility) !== JSON.stringify(next.openai_siwc_eligibility) ||
    current.rate_limit_reset_at !== next.rate_limit_reset_at ||
    current.overload_until !== next.overload_until ||
    current.temp_unschedulable_until !== next.temp_unschedulable_until ||
    current.parent_credential_status?.source_account_id !== next.parent_credential_status?.source_account_id ||
    current.parent_credential_status?.resolved !== next.parent_credential_status?.resolved ||
    current.parent_credential_status?.usable !== next.parent_credential_status?.usable ||
    current.parent_credential_status?.needs_reauth !== next.parent_credential_status?.needs_reauth ||
    current.parent_credential_status?.expires_at !== next.parent_credential_status?.expires_at ||
    current.siwc_shadow_id !== next.siwc_shadow_id ||
    current.siwc_authorization_manageable !== next.siwc_authorization_manageable ||
    current.siwc_usage_readable !== next.siwc_usage_readable ||
    current.siwc_usage_stats_readable !== next.siwc_usage_stats_readable ||
    current.siwc_usage_quota_readable !== next.siwc_usage_quota_readable ||
    JSON.stringify(current.siwc_usage_source) !== JSON.stringify(next.siwc_usage_source) ||
    current.siwc_usage_refreshable !== next.siwc_usage_refreshable ||
    current.siwc_quota_queryable !== next.siwc_quota_queryable ||
    current.parent_email !== next.parent_email ||
    current.parent_plan_type !== next.parent_plan_type ||
    current.parent_chatgpt_account_id !== next.parent_chatgpt_account_id ||
    current.parent_privacy_mode !== next.parent_privacy_mode ||
    current.parent_subscription_expires_at !== next.parent_subscription_expires_at ||
    current.parent_openai_compact_supported !== next.parent_openai_compact_supported ||
    current.parent_openai_compact_checked_at !== next.parent_openai_compact_checked_at ||
    buildAccountUsageRefreshKey(current) !== buildAccountUsageRefreshKey(next) ||
    buildGrokUsageRefreshKey(current) !== buildGrokUsageRefreshKey(next)
  )
}

const syncAccountRefs = (nextAccount: Account) => {
  const mergeDetails = (current: Account) => isOpenAISiwcAccount(current)
    ? { ...current, ...nextAccount, openai_siwc_eligibility: nextAccount.openai_siwc_eligibility, credentials: { ...current.credentials, ...nextAccount.credentials }, extra: { ...current.extra, ...nextAccount.extra } }
    : nextAccount
  if (intelligenceAccount.value?.id === nextAccount.id) intelligenceAccount.value = nextAccount
  if (edAcc.value?.id === nextAccount.id) edAcc.value = mergeDetails(edAcc.value)
  if (reAuthAcc.value?.id === nextAccount.id) reAuthAcc.value = mergeDetails(reAuthAcc.value)
  if (siwcLogin.value.account?.id === nextAccount.id) siwcLogin.value.account = mergeDetails(siwcLogin.value.account)
  if (tempUnschedAcc.value?.id === nextAccount.id) tempUnschedAcc.value = nextAccount
  if (deletingAcc.value?.id === nextAccount.id) deletingAcc.value = nextAccount
  if (menu.show && menu.acc?.id === nextAccount.id) menu.acc = nextAccount
}

const normalizeAutoRefreshRuntimeSnapshot = (account: Account): Account => ({
  ...account,
  proxy_pool_assignment: account.proxy_pool_assignment ?? null,
  current_concurrency: account.current_concurrency ?? 0,
})

const mergeAccountsIncrementally = (nextRows: Account[], capacityPatches: Map<number, Partial<Account>>) => {
  const currentRows = accounts.value
  const currentByID = new Map(currentRows.map(row => [row.id, row]))
  let changed = nextRows.length !== currentRows.length
  const mergedRows = nextRows.map((rawNextRow) => {
    const nextRow = normalizeAutoRefreshRuntimeSnapshot({ ...rawNextRow, ...capacityPatches.get(rawNextRow.id) })
    const currentRow = currentByID.get(nextRow.id)
    if (!currentRow) {
      changed = true
      return nextRow
    }
    nextRow.intelligence_status = preserveIntelligenceHistory(nextRow.intelligence_status, currentRow.intelligence_status)
    if (shouldReplaceAutoRefreshRow(currentRow, nextRow)) {
      changed = true
      syncAccountRefs(nextRow)
      return nextRow
    }
    return currentRow
  })
  if (!changed) {
    for (let i = 0; i < mergedRows.length; i += 1) {
      if (mergedRows[i].id !== currentRows[i]?.id) {
        changed = true
        break
      }
    }
  }
  if (changed) {
    accounts.value = mergedRows
  }
}

let accountGroupsVersion = 0
const refreshAccountsIncrementally = async () => {
  if (autoRefreshFetching.value) return
  syncAccountListDerivedParams()
  autoRefreshFetching.value = true
  const scope = accountSnapshotScope.value
  const groupsVersion = accountGroupsVersion
  const capacityPatches = new Map<number, Partial<Account>>()
  pendingAutoRefreshCapacityPatches = capacityPatches
  try {
    const result = await adminAPI.accounts.listWithEtag(
      pagination.page,
      pagination.page_size,
      buildAccountListFilters(toRaw(params) as Record<string, unknown>),
      { etag: autoRefreshETag.value }
    )

    if (accountSnapshotsDisposed || scope !== accountSnapshotScope.value || groupsVersion !== accountGroupsVersion) return
    if (result.etag) {
      autoRefreshETag.value = result.etag
    }
    if (!result.notModified && result.data) {
      pagination.total = result.data.total || 0
      pagination.pages = result.data.pages || 0
      mergeAccountsIncrementally(result.data.items || [], capacityPatches)
      hasPendingListSync.value = false
    }
    upstreamBillingNow.value = Date.now()

    await refreshTodayStatsBatch()
  } catch (error) {
    console.error('Auto refresh failed:', error)
  } finally {
    if (pendingAutoRefreshCapacityPatches === capacityPatches) pendingAutoRefreshCapacityPatches = undefined
    autoRefreshFetching.value = false
  }
}

const handleManualRefresh = async () => {
  await Promise.all([load(), loadUpstreamBillingProbeEnabled()])
  // Force usage cells to refetch /usage on explicit user refresh.
  usageManualRefreshToken.value += 1
}

const loadUpstreamBillingProbeEnabled = async () => {
  try {
    const { enabled } = await adminAPI.accounts.getUpstreamBillingProbeSettings()
    upstreamBillingProbeGloballyEnabled.value = enabled
  } catch (error) {
    console.error('Failed to load upstream billing probe enabled state:', error)
  }
}

const closeAccountToolsDropdown = () => {
  showAccountToolsDropdown.value = false
}

const toggleAccountToolsDropdown = () => {
  const nextVisible = !showAccountToolsDropdown.value
  showAutoRefreshDropdown.value = false
  showColumnDropdown.value = false
  showAccountToolsDropdown.value = nextVisible
}

const openSyncFromCrs = () => {
  closeAccountToolsDropdown()
  showSync.value = true
}

const openImportData = () => {
  showAccountToolsDropdown.value = false
  showAutoRefreshDropdown.value = false
  showColumnDropdown.value = false
  showImportData.value = true
}

const openErrorPassthrough = () => {
  closeAccountToolsDropdown()
  showErrorPassthrough.value = true
}

const openTLSFingerprintProfiles = () => {
  closeAccountToolsDropdown()
  showTLSFingerprintProfiles.value = true
}

const syncPendingListChanges = async () => {
  hasPendingListSync.value = false
  await load()
  // Keep behavior consistent with manual refresh.
  usageManualRefreshToken.value += 1
}

const { pause: pauseAutoRefresh, resume: resumeAutoRefresh } = useIntervalFn(
  async () => {
    if (!autoRefreshEnabled.value) return
    if (document.hidden) return
    if (loading.value || autoRefreshFetching.value) return
    if (isAnyModalOpen.value) return
    if (menu.show || showAccountToolsDropdown.value || showAutoRefreshDropdown.value || showColumnDropdown.value) return
    if (inAutoRefreshSilentWindow()) {
      autoRefreshCountdown.value = Math.max(
        0,
        Math.ceil((autoRefreshSilentUntil.value - Date.now()) / 1000)
      )
      return
    }

    if (autoRefreshCountdown.value <= 0) {
      autoRefreshCountdown.value = autoRefreshIntervalSeconds.value
      await refreshAccountsIncrementally()
      return
    }

    autoRefreshCountdown.value -= 1
  },
  1000,
  { immediate: false }
)

const GROK_QUOTA_SIGNAL_MAX_AGE_MS = 24 * 60 * 60 * 1000
const GROK_QUOTA_SIGNAL_MAX_FUTURE_SKEW_MS = 5 * 60 * 1000

function firstNonBlankString(...values: unknown[]): string | undefined {
  return values.find((value): value is string => (
    typeof value === 'string' && value.trim().length > 0
  ))
}

function normalizeGrokPlanKey(value: unknown): string {
  if (typeof value !== 'string') return ''
  return value
    .trim()
    .toLowerCase()
    .replace(/[\s_-]+/g, '')
}

function grokPersistedQuotaSnapshot(extra: Record<string, any>): Record<string, any> | undefined {
  const usage = extra.grok_usage_snapshot
  if (usage && typeof usage === 'object' && !Array.isArray(usage)) {
    return usage as Record<string, any>
  }
  const legacy = extra.grok_quota_snapshot
  if (legacy && typeof legacy === 'object' && !Array.isArray(legacy)) {
    return legacy as Record<string, any>
  }
  return undefined
}

function isGrokQuotaTimestampFresh(raw: unknown): boolean {
  const value = String(raw || '').trim()
  if (!value) return false
  const observedAt = Date.parse(value)
  if (!Number.isFinite(observedAt)) return false
  const age = Date.now() - observedAt
  return age <= GROK_QUOTA_SIGNAL_MAX_AGE_MS && age >= -GROK_QUOTA_SIGNAL_MAX_FUTURE_SKEW_MS
}

function isGrok45ResponsesQuotaModel(model: unknown): boolean {
  const value = String(model || '')
    .trim()
    .toLowerCase()
    .replace(/^(x-ai|xai)\//, '')
  return value === 'grok-4.5' || value.startsWith('grok-4.5-')
}

function grokQuotaLooksHeavy(snapshot: Record<string, any> | undefined): boolean {
  const req = Number(snapshot?.requests?.limit ?? 0)
  const tok = Number(snapshot?.tokens?.limit ?? 0)
  return req >= 8300 || tok >= 53_000_000
}

function grok45ResponsesPlanIsHeavy(snapshot: Record<string, any> | undefined): boolean {
  if (!snapshot) return false
  const hint = normalizeGrokPlanKey(snapshot.plan_from_45_responses)
  if (hint === 'supergrokheavy' && isGrokQuotaTimestampFresh(snapshot.plan_from_45_responses_at)) {
    return true
  }
  const observedAt = snapshot.last_headers_seen_at || snapshot.updated_at
  return (
    isGrok45ResponsesQuotaModel(snapshot.model) &&
    isGrokQuotaTimestampFresh(observedAt) &&
    grokQuotaLooksHeavy(snapshot)
  )
}

// Fresh provider metadata is authoritative. Imported credential tiers remain
// fallbacks together with legacy plan_type fields. JWT / unambiguous credentials outrank snapshots.
function getAccountPlanType(row: Account): string | undefined {
  if (!row) return undefined
  const extra = (row.extra || {}) as Record<string, any>
  if (row.platform === 'openai') {
    return accountUsesParentAttributes(row) ? row.parent_plan_type : getAccountOpenAIPlanType(row) || undefined
  }
  if (row.platform === 'kiro') {
    const title = extra.kiro_subscription_title
    if (typeof title === 'string' && title.trim()) return title.trim()
  }
  if (row.platform === 'grok') {
    const billing = extra.grok_billing_snapshot as Record<string, any> | undefined
    const usage = extra.grok_usage_snapshot as Record<string, any> | undefined
    const legacyQuota = extra.grok_quota_snapshot as Record<string, any> | undefined
    const quota = grokPersistedQuotaSnapshot(extra)
    const cred = firstNonBlankString(row.credentials?.subscription_tier)
    const credKey = normalizeGrokPlanKey(cred)
    if (credKey && credKey !== 'supergrokpro') {
      return cred
    }
    if (
      grok45ResponsesPlanIsHeavy(quota) &&
      (credKey === 'supergrokpro' ||
        normalizeGrokPlanKey(billing?.plan) === 'supergrok' ||
        normalizeGrokPlanKey(billing?.plan) === 'supergrokpro')
    ) {
      return 'SuperGrok Heavy'
    }
    if (credKey === 'supergrokpro') {
      return firstNonBlankString(billing?.plan) || 'SuperGrok'
    }
    return firstNonBlankString(
      billing?.plan,
      usage?.subscription_tier,
      legacyQuota?.subscription_tier,
      extra.subscription_tier,
      row.credentials?.plan_type,
      row.parent_plan_type
    )
  }
  return firstNonBlankString(row.credentials?.plan_type, row.parent_plan_type)
}

function getKiroOverageStatus(row: Account): string | undefined {
  if (row.platform !== 'kiro') return undefined
  const value = row.extra?.kiro_overage_status
  return typeof value === 'string' && value.trim() ? value.trim().toUpperCase() : undefined
}

function getOpenAIAuthMode(row: any): string | undefined {
  if (!row || row.platform !== 'openai' || row.type !== 'oauth') return undefined
  const authMode = row.credentials?.auth_mode
  return typeof authMode === 'string' && authMode.trim() ? authMode : undefined
}

// Antigravity 订阅等级辅助函数
function getAntigravityTierFromRow(row: any): string | null {
  if (row.platform !== 'antigravity') return null
  const extra = row.extra as Record<string, unknown> | undefined
  if (!extra) return null
  const lca = extra.load_code_assist as Record<string, unknown> | undefined
  if (!lca) return null
  const paid = lca.paidTier as Record<string, unknown> | undefined
  if (paid && typeof paid.id === 'string') return paid.id
  const current = lca.currentTier as Record<string, unknown> | undefined
  if (current && typeof current.id === 'string') return current.id
  return null
}

function getAntigravityTierLabel(row: any): string | null {
  const tier = getAntigravityTierFromRow(row)
  switch (tier) {
    case 'free-tier': return t('admin.accounts.tier.free')
    case 'g1-pro-tier': return t('admin.accounts.tier.pro')
    case 'g1-ultra-tier': return t('admin.accounts.tier.ultra')
    default: return null
  }
}

// 账号显示邮箱:优先账号自身(extra/credentials),影子账号回退母账号 parent_email。
// 供名称单元格 v-if/标题/文本三处共用,避免同一回退链在模板里重复三次。
function accountDisplayEmail(row: Account): string {
  if (isOpenAISiwcAccount(row)) return row.parent_email || ''
  return firstNonBlankString(row.extra?.email_address, row.extra?.email, row.credentials?.email, row.parent_email) || ''
}

function accountHomepageUrl(row: Account): string {
  if (row.type !== 'apikey' || typeof row.credentials?.base_url !== 'string') return ''
  const baseUrl = sanitizeUrl(row.credentials.base_url)
  return baseUrl ? new URL(baseUrl).origin : ''
}

type OpenAICompactBadgeState = 'supported' | 'unsupported' | 'unknown'

function accountUsesParentAttributes(row: Account): boolean {
  return isOpenAISiwcAccount(row) || (isExcelAccount(row) && row.parent_credential_status?.resolved === true)
}

function usesParentCompact(row: Account): boolean {
  return isOpenAISiwcShadow(row) || (isExcelAccount(row) && (
    typeof row.parent_openai_compact_supported === 'boolean' || Boolean(row.parent_openai_compact_checked_at)
  ))
}

function getOpenAICompactState(row: Account): OpenAICompactBadgeState | null {
  if (usesParentCompact(row)) return getOpenAIParentCompactState(row)
  if (isOpenAISiwcAccount(row)) return null
  if (row.platform !== 'openai' || (row.type !== 'oauth' && row.type !== 'apikey')) return null
  const extra = row.extra as Record<string, unknown> | undefined
  const mode = typeof extra?.openai_compact_mode === 'string' ? extra.openai_compact_mode : 'auto'
  if (mode === 'force_on') return 'supported'
  if (mode === 'force_off') return 'unsupported'
  if (typeof extra?.openai_compact_supported === 'boolean') {
    return extra.openai_compact_supported ? 'supported' : 'unsupported'
  }
  return 'unknown'
}

function getOpenAICompactMeta(row: Account) {
  const state = getOpenAICompactState(row)
  return state ? OPENAI_COMPACT_BADGE_APPEARANCE[state] : null
}

function getOpenAICompactClass(row: Account): string {
  return getOpenAICompactMeta(row)?.className || ''
}

function getOpenAICompactTitle(row: Account): string {
  const extra = row.extra as Record<string, unknown> | undefined
  const checkedAt = usesParentCompact(row)
    ? row.parent_openai_compact_checked_at
    : typeof extra?.openai_compact_checked_at === 'string' ? extra.openai_compact_checked_at : undefined
  const meta = getOpenAICompactMeta(row)
  if (!meta) return ''
  const label = t(meta.labelKey)
  if (!checkedAt) return label
  return `${label} | ${t('admin.accounts.openai.compactLastChecked')}: ${formatDateTime(new Date(checkedAt))}`
}

function getAntigravityTierClass(row: any): string {
  const tier = getAntigravityTierFromRow(row)
  switch (tier) {
    case 'free-tier': return 'bg-gray-100 text-gray-600 dark:bg-dark-700 dark:text-gray-300'
    case 'g1-pro-tier': return 'bg-blue-100 text-blue-600 dark:bg-blue-900/40 dark:text-blue-300'
    case 'g1-ultra-tier': return 'bg-purple-100 text-purple-600 dark:bg-purple-900/40 dark:text-purple-300'
    default: return ''
  }
}

// All available columns
const allColumns = computed(() => {
  const c = [
    { key: 'select', label: '', sortable: false },
    { key: 'id', label: t('admin.accounts.columns.id'), sortable: true, class: 'w-20 min-w-20' },
    { key: 'name', label: t('admin.accounts.columns.name'), sortable: true },
    { key: 'platform_type', label: t('admin.accounts.columns.platformType'), sortable: false },
    { key: 'capacity', label: t('admin.accounts.columns.capacity'), sortable: false },
    { key: 'status', label: t('admin.accounts.columns.status'), sortable: true },
    { key: 'schedulable', label: t('admin.accounts.columns.schedulable'), sortable: true },
    { key: 'today_stats', label: t('admin.accounts.columns.todayStats'), sortable: false }
  ]
  if (!authStore.isSimpleMode) {
    c.push({ key: 'groups', label: t('admin.accounts.columns.groups'), sortable: false })
  }
  c.push(
    { key: 'usage_7d_remaining', label: t('admin.accounts.columns.usageWindows'), sortable: true },
    { key: 'proxy', label: t('admin.accounts.columns.proxy'), sortable: false },
    { key: 'priority', label: t('admin.accounts.columns.priority'), sortable: true },
    { key: 'scheduler_score', label: t('admin.accounts.columns.schedulerScore'), sortable: false },
    { key: 'rate_multiplier', label: t('admin.accounts.columns.billingRateMultiplier'), sortable: true },
    { key: 'upstream_billing_rate', label: t('admin.accounts.columns.upstreamBillingRate'), sortable: true },
    { key: 'last_used_at', label: t('admin.accounts.columns.lastUsed'), sortable: true },
    { key: 'created_at', label: t('admin.accounts.columns.createdAt'), sortable: true },
    { key: 'expires_at', label: t('admin.accounts.columns.expiresAt'), sortable: true },
    { key: 'notes', label: t('admin.accounts.columns.notes'), sortable: false },
    { key: 'actions', label: t('admin.accounts.columns.actions'), sortable: false }
  )
  return c
})

// Columns that can be toggled (exclude fixed/required columns)
const REQUIRED_ACCOUNT_COLUMN_KEYS = new Set(['select', 'id', 'name', 'actions'])
const toggleableColumns = computed(() =>
  allColumns.value.filter(col => !REQUIRED_ACCOUNT_COLUMN_KEYS.has(col.key))
)

// Filtered columns based on visibility
const cols = computed(() =>
  allColumns.value.filter(col =>
    REQUIRED_ACCOUNT_COLUMN_KEYS.has(col.key) || !hiddenColumns.has(col.key)
  )
)

const accountDetailLoading = new Set<number>()
const loadAccountDetails = async (account: Pick<AccountListItem, 'id'>): Promise<Account | null> => {
  if (accountDetailLoading.has(account.id)) return null
  accountDetailLoading.add(account.id)
  try {
    return await adminAPI.accounts.getById(account.id)
  } catch (error) {
    console.error('Failed to load account details:', error)
    appStore.showError(extractApiErrorMessage(error, t('common.error')))
    return null
  } finally {
    accountDetailLoading.delete(account.id)
  }
}

const handleEdit = async (a: AccountListItem) => {
  const account = await loadAccountDetails(a)
  if (!account) return
  edAcc.value = account
  showEdit.value = true
}
let groupEditRequestVersion = 0
const handleEditGroups = async (row: AccountListItem) => {
  if (groupEditAccount.value || accountDetailLoading.has(row.id)) return
  const version = ++groupEditRequestVersion
  const account = await loadAccountDetails(row)
  if (account && version === groupEditRequestVersion && !accountSnapshotsDisposed) groupEditAccount.value = account
}
const openMenu = (a: Account, e: MouseEvent) => {
  menu.acc = a
  const target = e.currentTarget as HTMLElement
  menu.anchorRect = target.getBoundingClientRect()
  menu.show = true
}
const toggleSelectAllVisible = (event: Event) => {
  const target = event.target as HTMLInputElement
  toggleVisible(target.checked)
}

const isBulkDeletePreviewConflict = (error: unknown) => {
  if (!error || typeof error !== 'object') return false
  const candidate = error as { status?: unknown; code?: unknown; reason?: unknown }
  if (Number(candidate.status) === 409) return true
  const code = String(candidate.reason ?? candidate.code ?? '').toUpperCase()
  return code === 'ACCOUNT_BATCH_DELETE_PREVIEW_EXPIRED' || code === 'ACCOUNT_BATCH_DELETE_PREVIEW_INVALID' || code === 'ACCOUNT_BATCH_DELETE_TARGET_CHANGED'
}

const closeBulkDeleteFiltered = () => {
  if (bulkDeleteFilteredPreviewing.value || bulkDeleteFilteredConfirming.value) return
  showBulkDeleteFilteredDialog.value = false
  bulkDeleteFilteredPreview.value = null
  bulkDeleteFilteredFilters.value = null
  bulkDeleteFilteredPreviewError.value = ''
}

const previewBulkDeleteFiltered = async () => {
  if (bulkDeleteFilteredPreviewing.value || bulkDeleteFilteredConfirming.value) return
  const filters = bulkDeleteFilteredFilters.value ?? buildCurrentBulkAccountFilters()
  bulkDeleteFilteredFilters.value = { ...filters }
  bulkDeleteFilteredPreview.value = null
  bulkDeleteFilteredPreviewing.value = true
  bulkDeleteFilteredPreviewError.value = ''
  try {
    bulkDeleteFilteredPreview.value = await adminAPI.accounts.previewBatchDelete(filters)
  } catch (error) {
    bulkDeleteFilteredPreviewError.value = getRequestErrorMessage(
      error,
      t('admin.accounts.bulkActions.deleteFilteredPreviewFailed')
    )
  } finally {
    bulkDeleteFilteredPreviewing.value = false
  }
}

const openBulkDeleteFiltered = async () => {
  if (isAnyBulkOperationRunning.value) return
  showBulkDeleteFilteredDialog.value = true
  bulkDeleteFilteredPreview.value = null
  bulkDeleteFilteredPreviewError.value = ''
  bulkDeleteFilteredFilters.value = { ...buildCurrentBulkAccountFilters() }
  await previewBulkDeleteFiltered()
}

const confirmBulkDeleteFiltered = async () => {
  if (bulkDeleteFilteredConfirming.value) return
  const preview = bulkDeleteFilteredPreview.value
  const filters = bulkDeleteFilteredFilters.value
  if (!preview || !filters) return
  const matchedCount = Number(preview.matched_count ?? 0)
  const confirmedCount = Number(preview.confirmed_count ?? 0)
  if (matchedCount <= 0 || confirmedCount <= 0) return

  bulkDeleteFilteredConfirming.value = true
  bulkDeleteFilteredPreviewError.value = ''
  try {
    const result = await adminAPI.accounts.confirmBatchDelete({
      filters,
      filters_hash: preview.filters_hash,
      preview_token: preview.preview_token,
      confirmed_hash: preview.confirmed_hash,
      confirmed_count: confirmedCount
    })
    const deletedCount = Number(result.deleted_count ?? confirmedCount)
    await checkHostedAccountDeleted()
    bulkDeleteFilteredConfirming.value = false
    closeBulkDeleteFiltered()
    clearSelection()
    appStore.showSuccess(t('admin.accounts.bulkActions.deleteFilteredSuccess', { count: deletedCount }))
    try {
      await reload()
    } catch (reloadError) {
      console.error('Failed to reload accounts after filtered deletion:', reloadError)
      appStore.showError(t('admin.accounts.bulkActions.reloadFailed'))
    }
  } catch (error) {
    if (isBulkDeletePreviewConflict(error)) {
      bulkDeleteFilteredPreviewError.value = t('admin.accounts.bulkActions.deleteFilteredPreviewConflict')
      appStore.showError(bulkDeleteFilteredPreviewError.value)
      bulkDeleteFilteredConfirming.value = false
      await previewBulkDeleteFiltered()
      return
    }
    bulkDeleteFilteredPreviewError.value = getRequestErrorMessage(error, t('common.error'))
    appStore.showError(bulkDeleteFilteredPreviewError.value)
  } finally {
    bulkDeleteFilteredConfirming.value = false
  }
}

const handleBulkDelete = async () => {
  if (isAnyBulkOperationRunning.value || selIds.value.length === 0) return
  const accountIds = [...selIds.value]
  if (!confirm(t('admin.accounts.bulkActions.confirmDelete', { count: accountIds.length }))) return

  bulkDeletingAccounts.value = true
  try {
    const result = await adminAPI.accounts.batchDelete(accountIds)
    const hostedId = siwcLogin.value.account?.id
    if (hostedId && accountIds.includes(hostedId) && result.success > 0 &&
      (result.failed === 0 || Array.isArray(result.failed_ids) && !result.failed_ids.includes(hostedId))) disposeSIWCLogin()
    if (result.failed > 0) {
      setSelectedIds(result.failed_ids ?? [])
      appStore.showError(t('admin.accounts.bulkActions.partialSuccess', {
        success: result.success,
        failed: result.failed
      }))
    } else {
      clearSelection()
      appStore.showSuccess(t('admin.accounts.bulkActions.deleteSuccess', { count: result.success }))
    }
    await reload()
  } catch (error) {
    console.error('Failed to bulk delete accounts:', error)
    appStore.showError(getRequestErrorMessage(error, t('common.error')))
  } finally {
    bulkDeletingAccounts.value = false
  }
}
const handleBulkResetStatus = async () => {
  if (isAnyBulkOperationRunning.value || selIds.value.length === 0) return
  if (!confirm(t('common.confirm'))) return
  const accountIds = [...selIds.value]
  bulkResettingStatus.value = true
  try {
    const result = await adminAPI.accounts.batchClearError(accountIds)
    if (result.failed > 0) {
      appStore.showError(t('admin.accounts.bulkActions.partialSuccess', { success: result.success, failed: result.failed }))
    } else {
      appStore.showSuccess(t('admin.accounts.bulkActions.resetStatusSuccess', { count: result.success }))
      clearSelection()
    }
    await reload()
  } catch (error) {
    console.error('Failed to bulk reset status:', error)
    appStore.showError(getRequestErrorMessage(error, t('common.error')))
  } finally {
    bulkResettingStatus.value = false
  }
}
watch(
  () => progressItems.value.find(item => item.id === 'refresh-token')?.status,
  (status) => {
    if (status !== 'error') return
    const item = progressItems.value.find(item => item.id === 'refresh-token')
    const failedIds = item?.logs
      ?.filter(log => log.status === 'error')
      .map(log => log.accountId)
      .filter((id): id is number => typeof id === 'number' && Number.isInteger(id) && id > 0) ?? []
    if (failedIds.length > 0) setSelectedIds(failedIds)
  }
)
const handleBulkProbeUpstreamBilling = async () => {
  if (isAnyBulkOperationRunning.value) return

  const accountIDs = [...selIds.value]
  if (accountIDs.length === 0) {
    appStore.showError(t('admin.accounts.upstreamBilling.noEligibleAccounts'))
    return
  }
  if (accountIDs.length > 20) {
    appStore.showError(t('admin.accounts.upstreamBilling.batchLimit'))
    return
  }

  const progressID = `probe-upstream-billing-${Date.now()}`
  const progressLabel = t('admin.accounts.bulkActions.probeUpstreamBilling')
  bulkProbingUpstreamBilling.value = true
  accountIDs.forEach(id => probingUpstreamBilling.add(id))
  progressItems.value = [{
    id: progressID,
    label: progressLabel,
    status: 'running',
    processed: 0,
    total: accountIDs.length,
    success: 0,
    failed: 0,
    logs: accountIDs.map(accountID => ({
      accountId: accountID,
      status: 'running',
      message: progressLabel
    }))
  }]

  try {
    const results = await adminAPI.accounts.probeUpstreamBillingBatch(accountIDs)
    const resultsByAccountID = new Map(results.map(result => [result.account_id, result]))
    let rateMultiplierSortAffected = false
    accountIDs.forEach(accountID => {
      const result = resultsByAccountID.get(accountID)
      if (result?.snapshot && !result.error) {
        rateMultiplierSortAffected = patchUpstreamBillingSnapshot(accountID, result.snapshot) || rateMultiplierSortAffected
      }
    })
    await refreshAccountsAfterUpstreamBillingProbe(rateMultiplierSortAffected)

    const failed = accountIDs.filter(accountID => {
      const result = resultsByAccountID.get(accountID)
      return !result || Boolean(result.error)
    }).length
    const success = accountIDs.length - failed
    const message = failed > 0
      ? t('admin.accounts.upstreamBilling.batchPartial', { success, failed })
      : t('admin.accounts.upstreamBilling.batchCompleted', { count: success })

    progressItems.value = [{
      id: progressID,
      label: progressLabel,
      status: failed > 0 ? 'error' : 'success',
      processed: accountIDs.length,
      total: accountIDs.length,
      success,
      failed,
      message,
      logs: accountIDs.map(accountID => {
        const result = resultsByAccountID.get(accountID)
        const errorMessage = result?.error || (!result ? t('admin.accounts.upstreamBilling.probeFailed') : '')
        return {
          accountId: accountID,
          status: errorMessage ? 'error' : 'success',
          message: errorMessage || t('admin.accounts.upstreamBilling.batchCompleted', { count: 1 })
        }
      })
    }]

    if (failed > 0) {
      appStore.showError(message)
    } else {
      appStore.showSuccess(message)
    }
  } catch (error) {
    console.error('Failed to probe upstream billing in batch:', error)
    const message = extractApiErrorMessage(error, t('admin.accounts.upstreamBilling.probeFailed'))
    progressItems.value = [{
      id: progressID,
      label: progressLabel,
      status: 'error',
      processed: accountIDs.length,
      total: accountIDs.length,
      success: 0,
      failed: accountIDs.length,
      message,
      logs: accountIDs.map(accountID => ({
        accountId: accountID,
        status: 'error',
        message
      }))
    }]
    appStore.showError(message)
  } finally {
    accountIDs.forEach(id => probingUpstreamBilling.delete(id))
    bulkProbingUpstreamBilling.value = false
  }
}
const updateSchedulableInList = async (accountIds: number[], schedulable: boolean) => {
  if (accountIds.length === 0) return
  if (currentSortIncludesKey('schedulable')) {
    await reload()
    return
  }
  const idSet = new Set(accountIds)
  accounts.value
    .filter((account) => idSet.has(account.id))
    .forEach((account) => {
      patchAccountInList({ ...account, schedulable })
    })
}
const normalizeBulkSchedulableResult = (
  result: {
    success?: number
    failed?: number
    success_ids?: number[]
    failed_ids?: number[]
    results?: Array<{ account_id: number; success: boolean }>
  },
  accountIds: number[]
) => {
  const responseSuccessIds = Array.isArray(result.success_ids) ? result.success_ids : []
  const responseFailedIds = Array.isArray(result.failed_ids) ? result.failed_ids : []
  if (responseSuccessIds.length > 0 || responseFailedIds.length > 0) {
    return {
      successIds: responseSuccessIds,
      failedIds: responseFailedIds,
      successCount: typeof result.success === 'number' ? result.success : responseSuccessIds.length,
      failedCount: typeof result.failed === 'number' ? result.failed : responseFailedIds.length,
      hasIds: true,
      hasCounts: true
    }
  }

  const results = Array.isArray(result.results) ? result.results : []
  if (results.length > 0) {
    const successIds = results.filter(item => item.success).map(item => item.account_id)
    const failedIds = results.filter(item => !item.success).map(item => item.account_id)
    return {
      successIds,
      failedIds,
      successCount: typeof result.success === 'number' ? result.success : successIds.length,
      failedCount: typeof result.failed === 'number' ? result.failed : failedIds.length,
      hasIds: true,
      hasCounts: true
    }
  }

  const hasExplicitCounts = typeof result.success === 'number' || typeof result.failed === 'number'
  const successCount = typeof result.success === 'number' ? result.success : 0
  const failedCount = typeof result.failed === 'number' ? result.failed : 0
  if (hasExplicitCounts && failedCount === 0 && successCount === accountIds.length && accountIds.length > 0) {
    return {
      successIds: accountIds,
      failedIds: [],
      successCount,
      failedCount,
      hasIds: true,
      hasCounts: true
    }
  }

  return {
    successIds: [],
    failedIds: [],
    successCount,
    failedCount,
    hasIds: false,
    hasCounts: hasExplicitCounts
  }
}
const handleBulkToggleSchedulable = async (schedulable: boolean) => {
  if (isAnyBulkOperationRunning.value || selIds.value.length === 0) return
  const accountIds = [...selIds.value]
  bulkTogglingSchedulable.value = true
  try {
    const result = await adminAPI.accounts.bulkUpdate(accountIds, { schedulable })
    const { successIds, failedIds, successCount, failedCount, hasIds, hasCounts } = normalizeBulkSchedulableResult(result, accountIds)
    if (!hasIds && !hasCounts) {
      appStore.showError(t('admin.accounts.bulkSchedulableResultUnknown'))
      setSelectedIds(accountIds)
      load().catch((error) => {
        console.error('Failed to refresh accounts:', error)
      })
      return
    }
    if (successIds.length > 0) {
      await updateSchedulableInList(successIds, schedulable)
    }
    if (successCount > 0 && failedCount === 0) {
      const message = schedulable
        ? t('admin.accounts.bulkSchedulableEnabled', { count: successCount })
        : t('admin.accounts.bulkSchedulableDisabled', { count: successCount })
      appStore.showSuccess(message)
    }
    if (failedCount > 0) {
      const message = hasCounts || hasIds
        ? t('admin.accounts.bulkSchedulablePartial', { success: successCount, failed: failedCount })
        : t('admin.accounts.bulkSchedulableResultUnknown')
      appStore.showError(message)
      setSelectedIds(failedIds.length > 0 ? failedIds : accountIds)
    } else {
      if (hasIds) clearSelection()
      else setSelectedIds(accountIds)
    }
  } catch (error) {
    console.error('Failed to bulk toggle schedulable:', error)
    appStore.showError(t('common.error'))
  } finally {
    bulkTogglingSchedulable.value = false
  }
}
const handleDataImported = () => { showImportData.value = false; reload() }
const buildAccountQueryFilters = () => buildAccountListFilters({
  ...(toRaw(params) as Record<string, unknown>),
  ...(accountSorts.value.length > 0
    ? {
        sort_by: accountSorts.value.map(item => item.key).join(','),
        sort_order: accountSorts.value.map(item => item.order).join(',')
      }
    : {})
})

const syncPaginationAfterLocalRemoval = () => {
  const nextTotal = Math.max(0, pagination.total - 1)
  pagination.total = nextTotal
  pagination.pages = nextTotal > 0 ? Math.ceil(nextTotal / pagination.page_size) : 0

  const maxPage = Math.max(1, pagination.pages || 1)

  if (pagination.page > maxPage) {
    pagination.page = maxPage
  }
  // 行被本地移除后不立刻全量补页，改为提示用户手动同步。
  hasPendingListSync.value = nextTotal > 0
}

const ACCOUNT_LOCAL_PATCH_SORT_KEYS = [
  'name',
  'status',
  'schedulable',
  'usage_7d_remaining',
  'priority',
  'rate_multiplier',
  'last_used_at',
  'expires_at'
] as const

const getAccountSortValue = (account: Account, key: string) => {
  switch (key) {
    case 'name': return account.name
    case 'status': return account.status
    case 'schedulable': return account.schedulable
    case 'usage_7d_remaining': return buildOpenAIUsageRefreshKey(account)
    case 'priority': return account.priority
    case 'rate_multiplier': return account.rate_multiplier
    case 'last_used_at': return account.last_used_at
    case 'expires_at': return account.expires_at
    default: return undefined
  }
}

const accountUpdateAffectsCurrentSort = (updatedAccount: Account) => {
  const currentAccount = accounts.value.find(account => account.id === updatedAccount.id)
  if (!currentAccount) return false
  const mergedAccount = mergeRuntimeAccountFields(currentAccount, updatedAccount)
  return ACCOUNT_LOCAL_PATCH_SORT_KEYS.some((key) => (
    currentSortIncludesKey(key) && getAccountSortValue(currentAccount, key) !== getAccountSortValue(mergedAccount, key)
  ))
}

const patchAccountInList = (updatedAccount: Account) => {
  const nextAccount = updatedAccount.intelligence_status?.history_available === false
    ? { ...updatedAccount, intelligence_status: preserveIntelligenceHistory(updatedAccount.intelligence_status, accounts.value.find(row => row.id === updatedAccount.id)?.intelligence_status) }
    : updatedAccount
  const result = applyAccountUpdateToList(accounts.value, nextAccount, buildAccountQueryFilters())
  if (!result.updated) return false

  accounts.value = result.accounts
  if (result.removed) {
    syncPaginationAfterLocalRemoval()
    removeSelectedAccounts([updatedAccount.id])
    if (menu.acc?.id === updatedAccount.id) {
      menu.show = false
      menu.acc = null
    }
    return true
  }

  const mergedAccount = result.accounts.find(account => account.id === updatedAccount.id)
  if (mergedAccount) {
    syncAccountRefs(mergedAccount)
  }
  return false
}

const handleAccountGroupsUpdated = async (updatedAccount: Account) => {
  ++accountGroupsVersion
  autoRefreshETag.value = null
  const current = getVisibleAccountById(updatedAccount.id)
  if (!current) return

  const previousPage = pagination.page
  const wasPendingSync = hasPendingListSync.value
  // The full update response omits the relationship fields for an ungrouped account.
  const removed = patchAccountInList({
    ...current,
    group_ids: updatedAccount.group_ids ?? [],
    groups: updatedAccount.groups ?? []
  })
  const remainingRows = pagination.total - (pagination.page - 1) * pagination.page_size
  const needsRefill = removed && (
    pagination.page !== previousPage || accounts.value.length < Math.min(pagination.page_size, remainingRows)
  )
  if (!loading.value && !needsRefill) {
    if (removed) hasPendingListSync.value = wasPendingSync
    return
  }

  // A list request already in flight can still contain the previous group bindings.
  const scope = accountSnapshotScope.value
  try {
    await loadPreservingPage()
  } catch (error) {
    if (!accountSnapshotsDisposed && scope === accountSnapshotScope.value) hasPendingListSync.value = true
    console.error('Failed to refill accounts after updating groups:', error)
  }
}

const patchUpstreamBillingSnapshot = (accountID: number, snapshot: UpstreamBillingProbeSnapshot) => {
  const account = accounts.value.find(item => item.id === accountID)
  const syncedRateMultiplier = snapshot.synced_rate_multiplier
  const rateMultiplierSortAffected = currentSortIncludesKey('rate_multiplier')
    && syncedRateMultiplier !== undefined
    && (!account || syncedRateMultiplier !== account.rate_multiplier)
  upstreamBillingSnapshotVersion++
  upstreamBillingNow.value = Date.now()
  if (!account) return rateMultiplierSortAffected
  patchAccountInList({
    ...account,
    ...(typeof syncedRateMultiplier === 'number' ? { rate_multiplier: syncedRateMultiplier } : {}),
    extra: { ...account.extra, upstream_billing_probe: snapshot }
  })
  return rateMultiplierSortAffected
}
const refreshAccountsAfterUpstreamBillingProbe = async (rateMultiplierSortAffected: boolean) => {
  if (currentSortIncludesKey('upstream_billing_rate')) {
    await refreshUpstreamBillingSortedList(true)
    return
  }
  if (rateMultiplierSortAffected) {
    try {
      await reload()
    } catch (error) {
      console.error('Failed to refresh accounts after upstream billing probe:', error)
    }
  }
}
const handleProbeUpstreamBilling = async (account: Account) => {
  if (probingUpstreamBilling.has(account.id)) return
  probingUpstreamBilling.add(account.id)
  try {
    const result = await adminAPI.accounts.probeUpstreamBilling(account.id)
    if (result.snapshot) {
      const rateMultiplierSortAffected = patchUpstreamBillingSnapshot(account.id, result.snapshot)
      await refreshAccountsAfterUpstreamBillingProbe(rateMultiplierSortAffected)
    }
  } catch (error) {
    console.error('Failed to probe upstream billing:', error)
    appStore.showError(extractApiErrorMessage(error, t('admin.accounts.upstreamBilling.probeFailed')))
  } finally {
    probingUpstreamBilling.delete(account.id)
  }
}

const getSIWCUsagePair = (parentId: number, shadowId?: number) => {
  const ids = new Set<number>()
  for (const account of accounts.value) {
    if (account.id === parentId && account.siwc_shadow_id) ids.add(account.siwc_shadow_id)
    if (isOpenAISiwcShadow(account) && account.parent_account_id === parentId) ids.add(account.id)
  }
  if (shadowId) ids.add(shadowId)
  if (ids.size) ids.add(parentId)
  return ids
}

const invalidateSIWCUsageRows = (ids: Set<number>) => {
  for (const id of ids) {
    usageBatchCache.delete(id)
    invalidateAccountUsageCellCache(id)
    pendingUsageBatchIds.delete(id)
    inFlightUsageRequests.delete(id)
    usageBatchRequestTokenByAccountId.value[String(id)] = ++usageBatchRequestToken
    setUsageBatchState(id, null, null)
    setUsageBatchLoading(id, false)
  }
}

const refreshSIWCUsageRows = (ids: Set<number>) => {
  if (isDesktopViewport.value) {
    for (const account of accounts.value) {
      if (ids.has(account.id)) queueBatchedUsage(account, { bypassCache: true })
    }
  } else {
    for (const id of ids) sharedUsageRefreshByAccountId.value[String(id)] = usageBatchRequestToken
  }
}

const syncSIWCPairedUsage = (rowId: number, refreshedIds = new Set([rowId])) => {
  const account = accounts.value.find(row => row.id === rowId)
  if (!account || (account.parent_account_id != null && !account.siwc_usage_source)) return
  const ids = getSIWCUsagePair(account.siwc_usage_source?.id ?? rowId, account.siwc_shadow_id)
  for (const id of refreshedIds) ids.delete(id)
  invalidateSIWCUsageRows(ids)
  refreshSIWCUsageRows(ids)
}

const handleSIWCResetCountStale = (parentId: number, stale: boolean) => {
  if (!stale) staleSIWCResetCounts.delete(parentId)
  else if (getSIWCUsagePair(parentId).size) staleSIWCResetCounts.add(parentId)
}

const handleSIWCUsageResourcesUpdated = async (parentId: number, refreshUsage: boolean) => {
  const ids = getSIWCUsagePair(parentId)
  if (!ids.size) return
  if (refreshUsage) invalidateSIWCUsageRows(ids)
  await loadPreservingPage()
  if (refreshUsage) refreshSIWCUsageRows(ids)
}

const reloadAfterSIWCParentUpdate = async (parent: Account) => {
  if (parent.platform !== 'openai' || parent.parent_account_id != null || isOpenAISiwcAccount(parent)) return false
  const ids = getSIWCUsagePair(parent.id, parent.siwc_shadow_id)
  if (!ids.size) return false
  invalidateSIWCUsageRows(ids)
  await loadPreservingPage()
  refreshSIWCUsageRows(ids)
  return true
}

const applyUpdatedAccountWithSortAwareness = async (updatedAccount: Account) => {
  if (await reloadAfterSIWCParentUpdate(updatedAccount)) return true
  if (accountUpdateAffectsCurrentSort(updatedAccount)) {
    await reload()
    return true
  }
  patchAccountInList(updatedAccount)
  return false
}

const handleAccountUpdated = async (updatedAccount: Account) => {
  if (updatedAccount.type === 'firefly' && updatedAccount.credentials?.auth_mode === 'adobe') {
    usageBatchCache.delete(updatedAccount.id)
    setUsageBatchState(updatedAccount.id, null, null)
    usageBatchRequestTokenByAccountId.value[String(updatedAccount.id)] = ++usageBatchRequestToken
    setUsageBatchLoading(updatedAccount.id, false)
  }
  await applyUpdatedAccountWithSortAwareness(updatedAccount)
  enterAutoRefreshSilentWindow()
}
const syncUpstreamGroup = async (account: AccountListItem) => {
  if (syncingUpstreamGroup.has(account.id)) return
  syncingUpstreamGroup.add(account.id)
  try {
    const fields = await adminAPI.accounts.previewUpstreamGroup({ account_id: account.id })
    if (!fields.name && !fields.notes) {
      appStore.showInfo(t('admin.accounts.upstreamBilling.groupUnavailable'))
      return
    }
    if (fields.name === account.name) delete fields.name
    if (fields.notes === account.notes) delete fields.notes
    if (fields.name || fields.notes) {
      handleAccountUpdated(await adminAPI.accounts.update(account.id, fields))
    }
    appStore.showSuccess(t('admin.accounts.upstreamBilling.groupSynced'))
  } catch (error) {
    appStore.showError(extractApiErrorMessage(error, t('admin.accounts.upstreamBilling.groupFailed')))
  } finally {
    syncingUpstreamGroup.delete(account.id)
  }
}
const handleAccountReauthorized = async (updatedAccount: Account) => {
  if (!isOpenAIWebAccount(updatedAccount) && !isExcelAccount(updatedAccount) && !reAuthFromExcel) {
    await handleAccountUpdated(updatedAccount)
    return
  }
  if (isOpenAIWebAccount(updatedAccount) && updatedAccount.parent_account_id == null) {
    patchAccountInList(updatedAccount)
  } else {
    const originalAccount = reAuthAcc.value ?? accounts.value.find(account => account.id === updatedAccount.id)
    if (!['disabled', 'inactive'].includes(updatedAccount.status) &&
        !['disabled', 'inactive'].includes(originalAccount?.status ?? '')) {
      try {
        await adminAPI.accounts.recoverState(updatedAccount.id)
      } catch (error) {
        appStore.showError(getRequestErrorMessage(error, t('admin.accounts.recoverStateFailed')))
      }
    }
  }
  // Reconcile the page with the server's filter membership and ordering.
  try {
    if (!await reloadAfterSIWCParentUpdate(updatedAccount)) await loadPreservingPage()
    enterAutoRefreshSilentWindow()
  } catch (error) {
    console.error('Failed to reload accounts after reauthorization:', error)
    appStore.showError(t('admin.accounts.bulkActions.reloadFailed'))
  }
}
const formatExportTimestamp = () => {
  const now = new Date()
  const pad2 = (value: number) => String(value).padStart(2, '0')
  return `${now.getFullYear()}${pad2(now.getMonth() + 1)}${pad2(now.getDate())}${pad2(now.getHours())}${pad2(now.getMinutes())}${pad2(now.getSeconds())}`
}
const openExportDataDialog = () => {
  showAccountToolsDropdown.value = false
  showAutoRefreshDropdown.value = false
  showColumnDropdown.value = false
  includeProxyOnExport.value = true
  showExportDataDialog.value = true
}
const handleExportData = async () => {
  if (exportingData.value) return
  exportingData.value = true
  try {
    const dataPayload = await accountExportStepUp.run(() => adminAPI.accounts.exportData(
      selIds.value.length > 0
        ? { ids: selIds.value, includeProxies: includeProxyOnExport.value }
        : {
            includeProxies: includeProxyOnExport.value,
            filters: buildAccountQueryFilters()
          }
    ))
    const timestamp = formatExportTimestamp()
    const filename = `sub2api-account-${timestamp}.json`
    const blob = new Blob([JSON.stringify(dataPayload, null, 2)], { type: 'application/json' })
    const url = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = filename
    link.click()
    URL.revokeObjectURL(url)
    // spark 影子账号被后端排除出备份(其凭据透传母账号、调度配置不可经凭据型导入重建);
    // 跳过非零时明确提示用户,避免「下载成功但少了账号」的静默丢失。
    if (dataPayload.skipped_shadows && dataPayload.skipped_shadows > 0) {
      appStore.showWarning(t('admin.accounts.dataExportedSkippedShadows', { count: dataPayload.skipped_shadows }))
    } else {
      appStore.showSuccess(t('admin.accounts.dataExported'))
    }
  } catch (error: any) {
    if (isStepUpCancelled(error)) {
      // 用户主动取消 step-up 验证，静默返回，不弹错误提示。
    } else if (isStepUpBlocked(error)) {
      appStore.showError(
        stepUpBlockReason(error) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN'
          ? t('stepUp.adminApiKeyForbidden')
          : t('stepUp.notEnabled')
      )
    } else {
      appStore.showError(getRequestErrorMessage(error, t('admin.accounts.dataExportFailed')))
    }
  } finally {
    exportingData.value = false
    showExportDataDialog.value = false
  }
}
const accountExportStepUp = useStepUp()
const closeTestModal = () => { showTest.value = false; testingAcc.value = null }
const closeStatsModal = () => { showStats.value = false; statsAcc.value = null }
const closeReAuthModal = () => { reAuthRequestVersion++; showReAuth.value = false; reAuthAcc.value = null; reAuthFromExcel = false }
const handleTest = async (a: AccountListItem) => {
  const account = await loadAccountDetails(a)
  if (!account) return
  if (!canUseAccountInference(account)) { appStore.showInfo(t(siwcInferenceHintKey(account))); return }
  testingAcc.value = account
  showTest.value = true
}
const handleViewStats = async (a: AccountListItem) => {
  const account = await loadAccountDetails(a)
  if (!account) return
  statsAcc.value = account
  showStats.value = true
}
let scheduleModelsGeneration = 0
const handleSchedule = async (a: Account) => {
  if (!canUseAccountInference(a)) { appStore.showInfo(t(siwcInferenceHintKey(a))); return }
  const generation = ++scheduleModelsGeneration
  const current = () => generation === scheduleModelsGeneration && showSchedulePanel.value && scheduleAcc.value?.id === a.id
  scheduleAcc.value = a
  scheduleModelOptions.value = []
  showSchedulePanel.value = true
  try {
    const models = await adminAPI.accounts.getAvailableModels(a.id)
    if (!current()) return
    scheduleModelOptions.value = models.map((m: ClaudeModel) => ({ value: m.id, label: m.display_name || m.id }))
  } catch (error) {
    if (!current()) return
    scheduleModelOptions.value = []
    appStore.showError(getRequestErrorMessage(error, t('admin.accounts.syncUpstreamModelsFailed')))
  }
}
const closeSchedulePanel = () => { scheduleModelsGeneration++; showSchedulePanel.value = false; scheduleAcc.value = null; scheduleModelOptions.value = [] }
const reAuthParentRequests = new Map<number, Promise<Account>>()
const handleReAuth = async (a: Account) => {
  if (isUnboundSIWCAccount(a) || (isOpenAISiwcAccount(a) && !canManageSIWCAuthorization(a))) return
  const version = ++reAuthRequestVersion
  if (siwcLogin.value.active && siwcLogin.value.account?.id === a.id) {
    siwcLogin.value.visible = true
    return
  }
  showReAuth.value = false
  reAuthAcc.value = null
  let account = a
  if (isExcelAccount(a)) {
    const parentId = a.parent_account_id!
    let request = reAuthParentRequests.get(parentId)
    if (!request) {
      request = adminAPI.accounts.getById(parentId).finally(() => reAuthParentRequests.delete(parentId))
      reAuthParentRequests.set(parentId, request)
    }
    try {
      account = await request
    } catch (error) {
      if (version === reAuthRequestVersion) {
        appStore.showError(extractApiErrorMessage(error, t('common.error')))
      }
      return
    }
  }
  if (version !== reAuthRequestVersion) return
  if (isExcelAccount(a) && (account.platform !== 'openai' || account.parent_account_id != null || !['web', 'oauth'].includes(account.type))) {
    appStore.showError(t('common.error'))
    return
  }
  reAuthAcc.value = account
  reAuthFromExcel = isExcelAccount(a)
  showReAuth.value = true
}
const handleCreateSIWCShadow = async (parent: Account) => {
  if (!canCreateSIWCShadow(parent)) return

  closeReAuthModal()
  closeSIWCShadowDialog()
  const version = reAuthRequestVersion
  try {
    const detail = await adminAPI.accounts.prepareOpenAISiwcParent(parent.id)
    if (version !== reAuthRequestVersion) return
    if (detail?.id !== parent.id) {
      appStore.showError(t('admin.accounts.siwc.eligibility.accountMismatch'))
      return
    }
    if (detail.siwc_shadow_id != null) {
      const current = accounts.value.find(account => account.id === parent.id)
      if (current) patchAccountInList({ ...current, siwc_shadow_id: detail.siwc_shadow_id })
      appStore.showInfo(t('admin.accounts.siwc.shadowAlreadyExists'))
      return
    }
    if (!canCreateSIWCShadow(detail)) {
      appStore.showError(t('admin.accounts.siwc.eligibility.accountMismatch'))
      return
    }
    const login = detail.siwc_parent_login
    if (!login?.email?.trim()) {
      appStore.showError(t('admin.accounts.siwc.parentAuthorizationRequired'))
      return
    }
    siwcShadowTarget.value = {
      createShadow: { parent_account_id: detail.id },
      parentLogin: {
        email: login.email.trim(),
        has_password: login.has_password === true,
        has_totp_secret: login.has_totp_secret === true
      },
      parentWorkspace: getSIWCParentWorkspace(detail, parent.id)
    }
    void loadProxies()
  } catch (error) {
    if (version !== reAuthRequestVersion) return
    const key = (error as { status?: number } | null)?.status === 0
      ? 'admin.accounts.siwc.parentVerificationUnavailable'
      : siwcParentErrorKey(extractApiErrorCode(error))
    appStore.showError(key ? t(key) : extractApiErrorMessage(error, t('common.error')))
  }
}
const duplicatingAccountIDs = new Set<number>()
const handleDuplicateAccount = async (a: Account) => {
  if (a.parent_account_id != null || isUnboundSIWCAccount(a) || duplicatingAccountIDs.has(a.id)) return
  duplicatingAccountIDs.add(a.id)
  try {
    const duplicate = await adminAPI.accounts.duplicate(a.id)
    appStore.showSuccess(t('admin.accounts.duplicateSuccess', { name: duplicate.name }))
    reload()
  } catch (error: any) {
    console.error('Failed to duplicate account:', error)
    appStore.showError(error?.message || t('admin.accounts.duplicateFailed'))
  } finally {
    duplicatingAccountIDs.delete(a.id)
  }
}
const handleSIWCRevoke = async (account: Account) => {
  if (!canManageSIWCAuthorization(account) || !window.confirm(t('admin.accounts.siwc.revokeConfirm'))) return
  try {
    const updated = await adminAPI.accounts.revokeOpenAISiwcAuthorization(account.id)
    await applyUpdatedAccountWithSortAwareness(updated)
    appStore.showSuccess(t('admin.accounts.siwc.status.revoked'))
  } catch (error) { appStore.showError(extractApiErrorMessage(error, t('common.error'))) }
}
const lastManualRefreshAt = new Map<number, number>()
const MANUAL_REFRESH_WARN_INTERVAL_MS = 60_000

const handleRefresh = async (a: Account) => {
  if (refreshingAccountId.value !== null || refreshingUsageWindowAccountId.value !== null || isAnyBulkOperationRunning.value) return

  // 只提醒不阻拦：短时间内反复手动刷新可能与后台自动刷新竞争同一份轮换令牌
  const lastAt = lastManualRefreshAt.get(a.id) ?? 0
  if (Date.now() - lastAt < MANUAL_REFRESH_WARN_INTERVAL_MS) {
    appStore.showWarning(t('admin.accounts.refreshTokenFrequentWarning'))
  }
  lastManualRefreshAt.set(a.id, Date.now())
  refreshingAccountId.value = a.id
  try {
    const result = await adminAPI.accounts.refreshCredentials(a.id)
    await applyUpdatedAccountWithSortAwareness(result.account)
    enterAutoRefreshSilentWindow()
    if (result.warning) appStore.showWarning(result.message)
    else appStore.showSuccess(t('admin.accounts.tokenRefreshed'))
  } catch (error: unknown) {
    console.error('Failed to refresh credentials:', error)
    appStore.showError(getRequestErrorMessage(error, t('admin.accounts.failedToRefresh')))
  } finally {
    refreshingAccountId.value = null
    if (menu.acc?.id === a.id) {
      menu.show = false
      menu.acc = null
    }
  }
}
const handleRefreshUsageWindow = async (a: Account) => {
  if (a.siwc_usage_refreshable === false || refreshingUsageWindowAccountId.value !== null || refreshingAccountId.value !== null || isAnyBulkOperationRunning.value) return

  refreshingUsageWindowAccountId.value = a.id
  try {
    const usage = await adminAPI.accounts.getUsage(a.id, 'active', { force: true })
    if (usage?.error) {
      throw new Error(usage.error)
    }
    const updated = await adminAPI.accounts.getById(a.id)
    await applyUpdatedAccountWithSortAwareness(updated)
    enterAutoRefreshSilentWindow()
    usageManualRefreshToken.value += 1
    appStore.showSuccess(t('admin.accounts.refreshUsageWindowSuccessSingle', { name: a.name }))
  } catch (error: unknown) {
    console.error('Failed to refresh usage window:', error)
    appStore.showError(getRequestErrorMessage(error, t('admin.accounts.refreshUsageWindowFailedSingle')))
  } finally {
    refreshingUsageWindowAccountId.value = null
    if (menu.acc?.id === a.id) {
      menu.show = false
      menu.acc = null
    }
  }
}
const handleRecoverState = async (a: Account) => {
  try {
    const updated = await adminAPI.accounts.recoverState(a.id)
    await applyUpdatedAccountWithSortAwareness(updated)
    enterAutoRefreshSilentWindow()
    appStore.showSuccess(t('admin.accounts.recoverStateSuccess'))
  } catch (error: any) {
    console.error('Failed to recover account state:', error)
    appStore.showError(getRequestErrorMessage(error, t('admin.accounts.recoverStateFailed')))
  }
}
const handleResetQuota = async (a: Account) => {
  try {
    const updated = await adminAPI.accounts.resetAccountQuota(a.id)
    await applyUpdatedAccountWithSortAwareness(updated)
    enterAutoRefreshSilentWindow()
    appStore.showSuccess(t('common.success'))
  } catch (error) {
    console.error('Failed to reset quota:', error)
  }
}

const privacyResultMessageKey = (account: Account): { type: 'success' | 'error'; key: string } => {
  const mode = typeof account.extra?.privacy_mode === 'string' ? account.extra.privacy_mode : ''
  if (account.platform === 'openai') {
    switch (mode) {
      case 'training_off':
        return { type: 'success', key: 'admin.accounts.privacyTrainingOff' }
      case 'training_set_cf_blocked':
        return { type: 'error', key: 'admin.accounts.privacyCfBlocked' }
      default:
        return { type: 'error', key: 'admin.accounts.privacyFailed' }
    }
  }
  if (account.platform === 'antigravity') {
    if (mode === 'privacy_set') {
      return { type: 'success', key: 'admin.accounts.privacyAntigravitySet' }
    }
    return { type: 'error', key: 'admin.accounts.privacyAntigravityFailed' }
  }
  return { type: 'error', key: 'admin.accounts.privacyFailed' }
}

const handleSetPrivacy = async (a: Account) => {
  try {
    const updated = await adminAPI.accounts.setPrivacy(a.id)
    await applyUpdatedAccountWithSortAwareness(updated)
    enterAutoRefreshSilentWindow()
    const result = privacyResultMessageKey(updated)
    if (result.type === 'success') {
      appStore.showSuccess(t(result.key))
    } else {
      appStore.showError(t(result.key))
    }
  } catch (error: unknown) {
    console.error('Failed to set privacy:', error)
    appStore.showError(getRequestErrorMessage(error, t('admin.accounts.privacyFailed')))
  }
}
const onRevertFallback = async (a: Account) => {
  try {
    await adminAPI.accounts.revertProxyFallback(a.id)
    appStore.showSuccess(t('admin.accounts.revertProxySuccess'))
    reload()
  } catch (error: any) {
    console.error('Failed to revert proxy fallback:', error)
    appStore.showError(error?.response?.data?.message || t('admin.accounts.revertProxyFailed'))
  }
}
const handleBulkCreateShadow = (kind: 'spark' | 'excel') => {
  if (isAnyBulkOperationRunning.value || showCreateShadowDialog.value || showCreateExcelShadowDialog.value || !openShadowCreationSelected(kind)) return
  if (kind === 'spark') showCreateShadowDialog.value = true
  else {
    excelShadowProxyId.value = null
    excelShadowProxyPoolCount.value = 1
    excelShadowProxyPoolConcurrency.value = 0
    showCreateExcelShadowDialog.value = true
  }
}
const cancelCreateSparkShadow = () => {
  if (creatingSparkShadow.value || creatingShadows.value) return
  cancelShadowCreation()
  showCreateShadowDialog.value = false
  creatingShadowAcc.value = null
}
const handleCreateSparkShadow = (a: Account) => {
  if (isAnyBulkOperationRunning.value || creatingSparkShadow.value) return
  creatingShadowAcc.value = a
  showCreateShadowDialog.value = true
}
const confirmCreateSparkShadow = async () => {
  if (shadowCreationTarget.value?.kind === 'spark') {
    if (creatingShadows.value) return
    await confirmShadowCreation()
    if (!shadowCreationTarget.value) showCreateShadowDialog.value = false
    return
  }
  const a = creatingShadowAcc.value
  if (!a || !showCreateShadowDialog.value || creatingSparkShadow.value || isAnyBulkOperationRunning.value) return
  creatingSparkShadow.value = true
  try {
    await adminAPI.accounts.createSparkShadow(a.id, { name: `${a.name} (Spark)` })
    showCreateShadowDialog.value = false
    creatingShadowAcc.value = null
    appStore.showSuccess(t('admin.accounts.createSparkShadowSuccess'))
    reload()
  } catch (error: any) {
    console.error('Failed to create spark shadow:', error)
    appStore.showError(error?.response?.data?.message || t('admin.accounts.createSparkShadowFailed'))
  } finally {
    creatingSparkShadow.value = false
  }
}
const handleCreateExcelShadow = (a: Account) => {
  if (isAnyBulkOperationRunning.value) return
  createExcelShadowDialogVersion += 1
  creatingExcelShadowAcc.value = a
  excelShadowProxyId.value = null
  excelShadowProxyPoolCount.value = 1
  excelShadowProxyPoolConcurrency.value = 0
  showCreateExcelShadowDialog.value = true
}
const cancelCreateExcelShadow = () => {
  if (creatingExcelShadow.value) return
  cancelShadowCreation()
  createExcelShadowDialogVersion += 1
  showCreateExcelShadowDialog.value = false
  creatingExcelShadowAcc.value = null
}
const buildExcelShadowProxyPayload = () => ({
  proxy_id: excelShadowProxyId.value ?? 0,
  ...(excelShadowSelectedProxy.value?.protocol === 'pool' ? {
    proxy_pool_config: {
      count: normalizeProxyPoolConfigValue(excelShadowProxyPoolCount.value),
      concurrency: normalizeProxyPoolConfigValue(excelShadowProxyPoolConcurrency.value)
    }
  } : {})
})
const confirmCreateExcelShadow = async () => {
  if (shadowCreationTarget.value?.kind === 'excel') {
    if (creatingShadows.value) return
    await confirmShadowCreation(buildExcelShadowProxyPayload())
    if (!shadowCreationTarget.value) showCreateExcelShadowDialog.value = false
    return
  }
  if (isAnyBulkOperationRunning.value) return
  const a = creatingExcelShadowAcc.value
  if (!a || !showCreateExcelShadowDialog.value || creatingExcelShadowAccountIds.has(a.id)) return
  const dialogVersion = createExcelShadowDialogVersion
  // Lock synchronously: ConfirmDialog receives loading on the next render.
  creatingExcelShadowAccountIds.add(a.id)
  try {
    await adminAPI.accounts.createExcelShadow(a.id, {
      name: `${a.name} (Excel)`,
      ...buildExcelShadowProxyPayload()
    })
    if (dialogVersion === createExcelShadowDialogVersion && creatingExcelShadowAcc.value?.id === a.id) {
      showCreateExcelShadowDialog.value = false
      creatingExcelShadowAcc.value = null
    }
    appStore.showSuccess(t('admin.accounts.createExcelShadowSuccess'))
    reload()
  } catch (error: any) {
    console.error('Failed to create excel shadow:', error)
    appStore.showError(error?.message || error?.reason || t('admin.accounts.createExcelShadowFailed'))
  } finally {
    creatingExcelShadowAccountIds.delete(a.id)
  }
}
const handleDelete = (a: Account) => { deletingAcc.value = a; showDeleteDialog.value = true }
const confirmDelete = async () => {
  if (!deletingAcc.value) return
  const accountId = deletingAcc.value.id
  try {
    await adminAPI.accounts.delete(accountId)
    if (siwcLogin.value.account?.id === accountId) disposeSIWCLogin()
    showDeleteDialog.value = false
    deletingAcc.value = null
    void reload()
  } catch (error) { console.error('Failed to delete account:', error) }
}
const handleToggleSchedulable = async (a: Account) => {
  const nextSchedulable = !a.schedulable
  if (nextSchedulable && !canUseAccountInference(a)) { appStore.showInfo(t(siwcInferenceHintKey(a))); return }
  togglingSchedulable.value = a.id
  try {
    const updated = await adminAPI.accounts.setSchedulable(a.id, nextSchedulable)
    await applyUpdatedAccountWithSortAwareness(updated ?? { ...a, schedulable: nextSchedulable })
    enterAutoRefreshSilentWindow()
  } catch (error) {
    console.error('Failed to toggle schedulable:', error)
    appStore.showError(getRequestErrorMessage(error, t('admin.accounts.failedToToggleSchedulable')))
  } finally {
    togglingSchedulable.value = null
  }
}
const handleShowTempUnsched = (a: Account) => { tempUnschedAcc.value = a; showTempUnsched.value = true }
const handleTempUnschedReset = async (updated: Account) => {
  showTempUnsched.value = false
  tempUnschedAcc.value = null
  await applyUpdatedAccountWithSortAwareness(updated)
  enterAutoRefreshSilentWindow()
}
const formatExpiresAt = (value: number | null) => {
  if (!value) return '-'
  return formatDateTime(
    new Date(value * 1000),
    {
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false
    },
    'sv-SE'
  )
}
const isExpired = (value: number | null) => {
  if (!value) return false
  return value * 1000 <= Date.now()
}
// 所绑定代理的有效期(逻辑同 /admin/proxies,见 utils/proxyExpiry)
const proxyExpiryBadge = (p: AccountProxy): string => proxyExpiryBadgeClass(p.expires_at, p.status)
const proxyExpiryText = (p: AccountProxy): string => {
  const { key, params } = proxyExpiryLabelKey(p.expires_at, p.status)
  return params ? t(key, params) : t(key)
}

// 表格滚动时关闭行操作菜单。
const handleScroll = (event: Event) => {
  if (event.target instanceof Element && event.target.closest('.action-menu-content')) return
  menu.show = false
}

// 点击外部关闭顶部下拉菜单
const handleClickOutside = (event: MouseEvent) => {
  const target = event.target as HTMLElement
  if (accountToolsDropdownRef.value && !accountToolsDropdownRef.value.contains(target)) {
    showAccountToolsDropdown.value = false
  }
  if (autoRefreshDropdownRef.value && !autoRefreshDropdownRef.value.contains(target)) {
    showAutoRefreshDropdown.value = false
  }
  if (columnDropdownRef.value && !columnDropdownRef.value.contains(target)) {
    showColumnDropdown.value = false
  }
}

onMounted(() => {
  void loadIntelligenceEngine()
  loadGoogleUsageDisplaySettings()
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

  load()
  loadUpstreamBillingProbeEnabled()
  void loadProxies()
  void loadGroups()
  window.addEventListener('scroll', handleScroll, true)
  document.addEventListener('click', handleClickOutside)

  if (autoRefreshEnabled.value) {
    autoRefreshCountdown.value = autoRefreshIntervalSeconds.value
    resumeAutoRefresh()
  } else {
    pauseAutoRefresh()
  }
})

onUnmounted(() => {
  accountSnapshotsDisposed = true
  usageBatchDisposed = true
  upstreamBillingRateAbortController?.abort()
  if (usageBatchFlushTimer !== null) {
    clearTimeout(usageBatchFlushTimer)
    usageBatchFlushTimer = null
  }
  pendingUsageBatchIds.clear()
  window.removeEventListener('scroll', handleScroll, true)
  document.removeEventListener('click', handleClickOutside)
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

<style scoped>
@media (max-width: 767px) {
  :deep([data-field='capacity']:has(.intelligence-status) > span) {
    flex-shrink: 0;
  }

  :deep([data-field='capacity']:has(.intelligence-status) > div) {
    flex: 1;
    min-width: 0;
  }

  :deep([data-field='capacity']:has(.intelligence-status) [data-testid='account-concurrency-row']) {
    justify-content: flex-end;
  }

  :deep([data-field='usage_7d_remaining']:has(.antigravity-usage-cell)) {
    column-gap: 0.75rem;
  }

  :deep([data-field='usage_7d_remaining']:has(.antigravity-usage-cell) > span) {
    flex-shrink: 0;
    white-space: nowrap;
  }
}

.account-tools-menu-item {
  @apply grid w-full grid-cols-[1rem_minmax(0,1fr)] items-center gap-2 px-4 py-2 text-left text-sm hover:bg-gray-100 dark:hover:bg-dark-700;
}
</style>
