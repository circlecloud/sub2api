<template>
  <div class="space-y-6">
    <div
      class="overflow-x-auto rounded-2xl border border-gray-100 bg-white/80 p-1 shadow-sm backdrop-blur-sm dark:border-dark-700/50 dark:bg-dark-800/80"
      data-testid="openai-section-tabs"
    >
      <nav
        class="inline-flex min-w-full gap-1 sm:flex"
        :aria-label="t('admin.settings.openaiSectionTabs.tabListLabel')"
        role="tablist"
      >
        <button
          v-for="section in openAISectionTabs"
          :id="section.tabId"
          :key="section.key"
          :ref="(element) => setOpenAISectionTabRef(section.key, element)"
          type="button"
          role="tab"
          :aria-controls="section.panelId"
          :aria-selected="activeOpenAISection === section.key"
          :tabindex="activeOpenAISection === section.key ? 0 : -1"
          :data-testid="section.tabId"
          :class="[
            'flex flex-1 items-center justify-center whitespace-nowrap rounded-xl px-3 py-2 text-sm font-medium transition-all duration-200',
            activeOpenAISection === section.key
              ? 'bg-primary-500/10 text-primary-600 shadow-sm dark:bg-primary-400/15 dark:text-primary-400'
              : 'text-gray-500 hover:bg-black/[0.03] hover:text-gray-700 dark:text-dark-400 dark:hover:bg-white/[0.04] dark:hover:text-gray-300',
          ]"
          @click="activateOpenAISection(section.key)"
          @keydown="onOpenAISectionTabKeydown($event, section.key)"
        >
          {{ section.label }}
        </button>
      </nav>
    </div>

    <section
      v-show="activeOpenAISection === 'modelList'"
      id="openai-section-panel-model-list"
      data-testid="openai-section-model-list"
      role="tabpanel"
      aria-labelledby="openai-section-tab-model-list"
      class="space-y-6"
    >
      <div class="card">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
            {{ t('admin.settings.openaiModelList.title') }}
          </h2>
          <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
            {{ t('admin.settings.openaiModelList.description') }}
          </p>
        </div>

        <div class="min-w-0 space-y-6 p-6">
          <div
            class="grid min-w-0 grid-cols-1 gap-6 lg:grid-cols-2"
            data-testid="openai-model-list-grid"
          >
            <div
              class="min-w-0 max-w-full space-y-3 rounded-lg border border-gray-200 p-4 dark:border-dark-700"
              data-testid="openai-free-model-card"
            >
              <div class="min-w-0">
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.openaiModelList.freeModelList') }}
                </label>
                <textarea
                  v-model="freeModelListText"
                  rows="8"
                  class="input min-w-0 max-w-full font-mono text-sm"
                  data-testid="openai-free-model-list"
                  data-lpignore="true"
                  data-1p-ignore="true"
                  :placeholder="t('admin.settings.openaiModelList.modelListPlaceholder')"
                ></textarea>
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.openaiModelList.modelListTip') }}
                </p>
              </div>

              <div class="flex min-w-0 max-w-full flex-col gap-3 sm:flex-row">
                <Select
                  v-model="selectedFreeModelListAccountId"
                  :options="freeModelListAccountOptions"
                  :searchable="true"
                  :search-placeholder="t('admin.settings.openaiModelList.searchPlaceholder')"
                  :empty-text="freeModelListAccountEmptyText"
                  :placeholder="t('admin.settings.openaiModelList.selectFreeAccount')"
                  :dropdown-match-trigger="true"
                  class="w-full min-w-0 max-w-full flex-1 text-sm"
                  data-testid="openai-free-account-select"
                />
                <button
                  type="button"
                  class="btn btn-secondary min-w-0 w-full max-w-full whitespace-normal break-words sm:w-auto sm:flex-none sm:whitespace-nowrap"
                  data-testid="openai-free-sync-button"
                  :disabled="syncingFreeModelList || loadingFreeModelListAccounts || !selectedFreeModelListAccountId || freeModelListAccounts.length === 0"
                  @click="syncOpenAIModelList('free')"
                >
                  {{ syncingFreeModelList ? t('common.loading') : t('admin.settings.openaiModelList.fetchModelList') }}
                </button>
              </div>

              <p
                v-if="freeModelListAccounts.length === 0"
                class="text-xs text-gray-500 dark:text-gray-400"
                data-testid="openai-free-account-empty"
              >
                {{ freeModelListAccountEmptyText }}
              </p>
            </div>

            <div
              class="min-w-0 max-w-full space-y-3 rounded-lg border border-gray-200 p-4 dark:border-dark-700"
              data-testid="openai-paid-model-card"
            >
              <div class="min-w-0">
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.openaiModelList.paidModelList') }}
                </label>
                <textarea
                  v-model="paidModelListText"
                  rows="8"
                  class="input min-w-0 max-w-full font-mono text-sm"
                  data-testid="openai-paid-model-list"
                  data-lpignore="true"
                  data-1p-ignore="true"
                  :placeholder="t('admin.settings.openaiModelList.modelListPlaceholder')"
                ></textarea>
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.openaiModelList.modelListTip') }}
                </p>
              </div>

              <div class="flex min-w-0 max-w-full flex-col gap-3 sm:flex-row">
                <Select
                  v-model="selectedPaidModelListAccountId"
                  :options="paidModelListAccountOptions"
                  :searchable="true"
                  :search-placeholder="t('admin.settings.openaiModelList.searchPlaceholder')"
                  :empty-text="paidModelListAccountEmptyText"
                  :placeholder="t('admin.settings.openaiModelList.selectPaidAccount')"
                  :dropdown-match-trigger="true"
                  class="w-full min-w-0 max-w-full flex-1 text-sm"
                  data-testid="openai-paid-account-select"
                />
                <button
                  type="button"
                  class="btn btn-secondary min-w-0 w-full max-w-full whitespace-normal break-words sm:w-auto sm:flex-none sm:whitespace-nowrap"
                  data-testid="openai-paid-sync-button"
                  :disabled="syncingPaidModelList || loadingPaidModelListAccounts || !selectedPaidModelListAccountId || paidModelListAccounts.length === 0"
                  @click="syncOpenAIModelList('paid')"
                >
                  {{ syncingPaidModelList ? t('common.loading') : t('admin.settings.openaiModelList.fetchModelList') }}
                </button>
              </div>

              <p
                v-if="paidModelListAccounts.length === 0"
                class="text-xs text-gray-500 dark:text-gray-400"
                data-testid="openai-paid-account-empty"
              >
                {{ paidModelListAccountEmptyText }}
              </p>
            </div>
          </div>
        </div>
      </div>

      <section class="card" aria-labelledby="openai-siwc-model-list-title" data-testid="openai-siwc-model-list-card">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 id="openai-siwc-model-list-title" class="text-lg font-semibold text-gray-900 dark:text-white">
            {{ t('admin.settings.openaiModelList.siwcTitle') }}
          </h2>
        </div>
        <div class="min-w-0 space-y-3 p-6">
          <p v-if="!siwcModelLists" role="status" class="text-sm text-amber-700 dark:text-amber-400">
            {{ t('admin.settings.openaiModelList.siwcUnavailable') }}
          </p>
          <fieldset
            :disabled="!siwcModelLists || saving"
            class="grid min-w-0 grid-cols-1 gap-6 disabled:opacity-60 lg:grid-cols-2"
            data-testid="openai-siwc-model-list-grid"
          >
            <div
              v-for="{ tier, field, label, accountLabel } in siwcModelListTiers"
              :key="tier"
              :data-testid="`openai-siwc-${tier}-model-card`"
              class="min-w-0 max-w-full space-y-3 rounded-lg border border-gray-200 p-4 dark:border-dark-700"
            >
              <label :for="`openai-siwc-${tier}-model-list`" class="block text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t(label) }}
              </label>
              <textarea
                :id="`openai-siwc-${tier}-model-list`"
                :value="siwcModelListDrafts[field] ?? siwcModelLists?.[field].join('\n') ?? ''"
                rows="8"
                class="input min-w-0 max-w-full font-mono text-sm"
                :data-testid="`openai-siwc-${tier}-model-list`"
                data-lpignore="true"
                data-1p-ignore="true"
                :placeholder="t('admin.settings.openaiModelList.modelListPlaceholder')"
                @input="editSiwcModelList(tier, field, ($event.target as HTMLTextAreaElement).value)"
              ></textarea>
              <template v-if="siwcModelLists">
                <div class="flex min-w-0 max-w-full flex-col gap-3 sm:flex-row">
                  <Select
                    :model-value="siwcModelSync[tier].selected"
                    :options="siwcModelSync[tier].accounts.length ? openAIModelListAccountOptions(siwcModelSync[tier].accounts, t(accountLabel)) : []"
                    :remote="true"
                    :searchable="true"
                    :search-placeholder="t('admin.settings.openaiModelList.searchPlaceholder')"
                    :empty-text="t(siwcModelSync[tier].emptyLabel)"
                    :placeholder="t(accountLabel)"
                    :aria-label="t(accountLabel)"
                    :loading="siwcModelSync[tier].loading"
                    :disabled="saving || siwcModelSync[tier].syncing"
                    :dropdown-match-trigger="true"
                    class="w-full min-w-0 max-w-full flex-1 text-sm"
                    :data-testid="`openai-siwc-${tier}-account-select`"
                    @update:model-value="siwcModelSync[tier].selected = Number($event)"
                    @search="loadSiwcModelListAccounts(tier, $event)"
                  />
                  <button
                    type="button"
                    class="btn btn-secondary min-w-0 w-full max-w-full whitespace-normal break-words sm:w-auto sm:flex-none sm:whitespace-nowrap"
                    :data-testid="`openai-siwc-${tier}-sync-button`"
                    :disabled="siwcModelSync[tier].syncing || siwcModelSync[tier].loading || !siwcModelSync[tier].selected"
                    @click="syncSiwcModelList(tier, field)"
                  >
                    {{ siwcModelSync[tier].syncing ? t('common.loading') : t('admin.settings.openaiModelList.fetchModelList') }}
                  </button>
                </div>
                <p v-if="siwcModelSync[tier].loading" role="status" class="text-xs text-gray-500 dark:text-gray-400">
                  {{ t('common.loading') }}
                </p>
                <p v-else-if="siwcModelSync[tier].error" role="alert" class="text-xs text-red-600 dark:text-red-400">
                  {{ siwcModelSync[tier].error }}
                </p>
                <p v-else-if="siwcModelSync[tier].accounts.length === 0" role="status" class="text-xs text-gray-500 dark:text-gray-400">
                  {{ t(siwcModelSync[tier].emptyLabel) }}
                </p>
              </template>
            </div>
          </fieldset>
        </div>
      </section>
    </section>

    <section
      v-show="activeOpenAISection === 'requestProcessing'"
      id="openai-section-panel-request-processing"
      data-testid="openai-section-request-processing"
      role="tabpanel"
      aria-labelledby="openai-section-tab-request-processing"
      class="space-y-6"
    >
      <div class="card" data-testid="openai-section-usage-probe">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
            {{ t('admin.settings.openaiUsageProbe.title') }}
          </h2>
          <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
            {{ t('admin.settings.openaiUsageProbe.description') }}
          </p>
        </div>
        <div class="space-y-6 p-6">
          <div>
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiUsageProbe.method') }}
            </label>
            <Select
              v-model="form.openai_usage_probe_method"
              :options="openAIUsageProbeMethodOptions"
              data-testid="openai-usage-probe-method"
              class="w-full"
            />
            <p class="mt-2 text-xs leading-5 text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.openaiUsageProbe.methodHint') }}
            </p>
          </div>
        </div>
      </div>

      <div class="card" data-testid="openai-section-scheduling">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
            {{ t('admin.settings.openaiScheduling.title') }}
          </h2>
        </div>
        <div class="space-y-6 p-6">
          <div>
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiScheduling.mode') }}</label>
            <Select v-model="form.openai_scheduling_mode" :options="[{ value: 'default', label: t('admin.settings.openaiScheduling.default') }, { value: 'lru', label: t('admin.settings.openaiScheduling.lru') }, { value: 'single_first', label: t('admin.settings.openaiScheduling.singleFirst') }, { value: 'load_balance', label: t('admin.settings.openaiScheduling.loadBalance') }, { value: 'subscription_priority', label: t('admin.settings.openaiScheduling.subscriptionPriority') }]" data-testid="openai-scheduling-mode" class="w-full" />
            <p class="mt-2 text-xs text-gray-500 dark:text-gray-400" data-testid="openai-scheduling-hint">{{ openAISchedulingHint }}</p>
          </div>
          <div v-if="form.openai_scheduling_mode === 'subscription_priority'" class="space-y-4" data-testid="openai-subscription-priority-options">
            <label class="flex items-center justify-between text-sm text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiScheduling.resetPriority') }}
              <Toggle v-model="form.openai_subscription_priority_reset_enabled" data-testid="openai-subscription-priority-reset" />
            </label>
            <label class="flex items-center justify-between text-sm text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiScheduling.expiryPriority') }}
              <Toggle v-model="form.openai_subscription_priority_expiry_enabled" data-testid="openai-subscription-priority-expiry" />
            </label>
            <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiScheduling.subscriptionHint') }}</p>
          </div>
          <div class="space-y-6 border-t border-gray-100 pt-6 dark:border-dark-700" data-testid="openai-sticky-session-config">
            <h3 class="text-sm font-semibold text-gray-900 dark:text-white">
              {{ t('admin.settings.openaiScheduling.stickySessionTitle') }}
            </h3>
            <p class="text-xs text-gray-500 dark:text-gray-400" data-testid="openai-sticky-session-hint">{{ t('admin.settings.openaiScheduling.stickySessionHint') }}</p>
            <fieldset :disabled="form.openai_scheduling_mode === 'default'" class="grid grid-cols-1 gap-4 md:grid-cols-3 disabled:opacity-50">
              <label class="text-sm text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiScheduling.capacityRatio') }}
                <input v-model.number="form.openai_sticky_session_capacity_ratio" data-testid="openai-sticky-session-capacity-ratio" type="number" min="0.1" step="0.1" class="input" />
              </label>
              <label class="text-sm text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiScheduling.ttlSeconds') }}
                <input v-model.number="form.openai_sticky_session_ttl_seconds" data-testid="openai-sticky-session-ttl-seconds" type="number" min="1" max="604800" class="input" />
              </label>
              <label class="text-sm text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiScheduling.renewalSeconds') }}
                <input v-model.number="form.openai_sticky_session_renewal_seconds" data-testid="openai-sticky-session-renewal-seconds" type="number" min="0" max="604800" class="input" />
              </label>
            </fieldset>
            <div>
              <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.openaiStickySessionNoSlotAction.label') }}
              </label>
              <Select
                v-model="form.openai_sticky_session_no_slot_action"
                :options="openAIStickySessionNoSlotActionOptions"
                data-testid="openai-sticky-session-no-slot-action"
                class="w-full"
              />
              <p class="mt-2 text-xs leading-5 text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.openaiStickySessionNoSlotAction.hint') }}
              </p>
            </div>
          </div>
        </div>
      </div>

      <div class="card" data-testid="openai-section-responses-developer-prefix">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
            {{ t('admin.settings.openaiResponsesDeveloperPrefix.title') }}
          </h2>
        </div>
        <div class="p-6">
          <div class="mb-2 flex items-center gap-1">
            <label for="openai-responses-developer-prefix-models" class="text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiResponsesDeveloperPrefix.models') }}
            </label>
            <HelpTooltip :content="t('admin.settings.openaiResponsesDeveloperPrefix.hint')" trigger="both" :constrain-to-viewport="true" />
          </div>
          <ModelTagInput
            v-model:models="form.openai_responses_developer_prefix_models"
            input-id="openai-responses-developer-prefix-models"
            :suggested-models="responsesDeveloperPrefixModelOptions"
            :placeholder="t('admin.settings.openaiResponsesDeveloperPrefix.placeholder')"
            restrict-to-suggestions
            platform="openai"
            data-testid="openai-responses-developer-prefix-models"
          />
        </div>
      </div>

      <div class="card" data-testid="openai-section-model-router-block">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">{{ t('admin.settings.openaiModelRouterBlock.title') }}</h2>
          <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiModelRouterBlock.description') }}</p>
        </div>
        <div class="space-y-4 p-6">
          <div class="flex items-center justify-between gap-4">
            <div>
              <label class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiModelRouterBlock.enabled') }}</label>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiModelRouterBlock.enabledHint') }}</p>
            </div>
            <Toggle v-model="form.openai_model_router_block.enabled" data-testid="openai-model-router-block-enabled" />
          </div>
          <div v-if="form.openai_model_router_block.enabled" class="space-y-4" data-testid="openai-model-router-block-rules">
            <p class="rounded-lg border border-amber-200 bg-amber-50 p-4 text-sm text-amber-800 dark:border-amber-800 dark:bg-amber-900/20 dark:text-amber-200">{{ t('admin.settings.openaiModelRouterBlock.terminationHint') }}</p>
            <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiModelRouterBlock.limitsHint') }}</p>
            <div v-for="(rule, index) in form.openai_model_router_block.rules" :key="index" class="grid grid-cols-1 items-end gap-3 sm:grid-cols-2 xl:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_auto]">
              <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.openaiModelRouterBlock.requestModel') }}
                <input v-model="rule.request_model" :data-testid="`openai-model-router-block-request-${index}`" type="text" class="input mt-1" :spellcheck="false" />
              </label>
              <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.openaiModelRouterBlock.responseModel') }}
                <input v-model="rule.response_model" :data-testid="`openai-model-router-block-response-${index}`" type="text" class="input mt-1" :spellcheck="false" />
              </label>
              <label class="block text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.openaiModelRouterBlock.cooldownMinutes') }}
                <input v-model.number="rule.cooldown_minutes" type="number" min="0" max="1440" step="1" class="input mt-1" :data-testid="`openai-model-router-block-cooldown-minutes-${index}`" />
              </label>
              <div>
                <span class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiModelRouterBlock.actions') }}</span>
                <div class="mt-1 flex gap-2">
                  <button type="button" class="btn btn-secondary" :data-testid="`openai-model-router-block-remove-${index}`" :aria-label="t('admin.settings.openaiModelRouterBlock.removeRule')" :title="t('admin.settings.openaiModelRouterBlock.removeRule')" @click="form.openai_model_router_block.rules.splice(index, 1)">-</button>
                  <button type="button" class="btn btn-secondary" :data-testid="`openai-model-router-block-add-${index}`" :aria-label="t('admin.settings.openaiModelRouterBlock.addRule')" :title="t('admin.settings.openaiModelRouterBlock.addRule')" :disabled="form.openai_model_router_block.rules.length >= 100" @click="addModelRouterBlockRule">+</button>
                </div>
              </div>
            </div>
            <p v-if="modelRouterBlockError" role="alert" class="text-sm text-red-600 dark:text-red-400" data-testid="openai-model-router-block-error">{{ modelRouterBlockError }}</p>
            <button v-if="form.openai_model_router_block.rules.length === 0" type="button" class="btn btn-secondary" data-testid="openai-model-router-block-add" :aria-label="t('admin.settings.openaiModelRouterBlock.addRule')" :title="t('admin.settings.openaiModelRouterBlock.addRule')" :disabled="form.openai_model_router_block.rules.length >= 100" @click="addModelRouterBlockRule">+</button>
            <p class="text-xs text-gray-500 dark:text-gray-400" data-testid="openai-model-router-block-cooldown-hint">{{ t('admin.settings.openaiModelRouterBlock.cooldownHint') }}</p>
          </div>
        </div>
      </div>

      <div class="card" data-testid="openai-section-group-redaction">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
            {{ t('admin.settings.openaiGroupRedaction.title') }}
          </h2>
        </div>
        <div class="space-y-6 p-6">
          <div class="flex items-center justify-between">
            <div>
              <label class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiGroupRedaction.label') }}</label>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiGroupRedaction.hint') }}</p>
            </div>
            <Toggle v-model="form.openai_hide_group_name_in_errors" data-testid="openai-hide-group-name-in-errors" />
          </div>
        </div>
      </div>

    </section>

    <section
      v-show="activeOpenAISection === 'excel'"
      id="openai-section-panel-excel"
      data-testid="openai-section-excel"
      role="tabpanel"
      aria-labelledby="openai-section-tab-excel"
      class="space-y-6"
    >
      <router-link to="/admin/excel-dashboard" class="btn btn-secondary">
        {{ t('admin.excelDashboard.title') }}
      </router-link>

      <section class="card" aria-labelledby="openai-excel-capture-title" data-testid="openai-excel-capture-card">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 id="openai-excel-capture-title" class="text-lg font-semibold text-gray-900 dark:text-white">
            {{ t('admin.settings.openaiExcel.captureTitle') }}
          </h2>
        </div>
        <div class="space-y-3 px-6 py-4">
          <p v-if="!excelCaptureAvailable" role="status" class="text-sm text-amber-700 dark:text-amber-400">
            {{ t('admin.settings.openaiExcel.captureUnavailable') }}
          </p>
          <fieldset :disabled="!excelCaptureAvailable || saving" class="flex flex-wrap gap-x-8 gap-y-3 disabled:opacity-60">
            <div class="flex items-center gap-3">
              <label for="openai-excel-capture-text" class="text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.openaiExcel.captureText') }}
              </label>
              <Toggle id="openai-excel-capture-text" v-model="excelCaptureTextEnabled" data-testid="openai-excel-capture-text" />
            </div>
            <div class="flex items-center gap-3">
              <label for="openai-excel-capture-image" class="text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.openaiExcel.captureImage') }}
              </label>
              <Toggle id="openai-excel-capture-image" v-model="excelCaptureImageEnabled" data-testid="openai-excel-capture-image" />
            </div>
          </fieldset>
        </div>
      </section>

      <div class="card" data-testid="openai-excel-models-card">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
            {{ t('admin.settings.openaiExcel.modelsTitle') }}
          </h2>
        </div>
        <div class="space-y-6 p-6">
          <div class="grid min-w-0 grid-cols-1 gap-6 lg:grid-cols-2" data-testid="openai-excel-model-list-grid">
            <div v-for="tier in excelModelTiers" :key="tier" class="min-w-0 max-w-full space-y-3 rounded-lg border border-gray-200 p-4 dark:border-dark-700" :data-testid="`openai-excel-${tier}-model-card`">
              <div class="min-w-0">
                <label :for="`openai-excel-${tier}-models`" class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t(`admin.settings.openaiExcel.${tier}Models`) }}
                </label>
                <textarea :id="`openai-excel-${tier}-models`" :value="tier === 'free' ? excelFreeModelsText : excelPaidModelsText" rows="8" class="input min-w-0 max-w-full font-mono text-sm" :data-testid="`openai-excel-${tier}-models`" :placeholder="t('admin.settings.openaiModelList.modelListPlaceholder')" @input="setExcelModelText(tier, ($event.target as HTMLTextAreaElement).value)"></textarea>
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiExcel.modelsHint') }}</p>
              </div>
              <div class="flex min-w-0 max-w-full flex-col gap-3 sm:flex-row">
                <Select
                  v-model="excelModelSync[tier].selected"
                  :remote="true"
                  :options="openAIModelListAccountOptions(excelModelSync[tier].accounts, t(`admin.settings.openaiModelList.${tier === 'free' ? 'selectFreeAccount' : 'selectPaidAccount'}`))"
                  :searchable="true"
                  :search-placeholder="t('admin.settings.openaiModelList.searchPlaceholder')"
                  :empty-text="t('admin.settings.openaiExcel.noAccounts')"
                  :placeholder="t(`admin.settings.openaiModelList.${tier === 'free' ? 'selectFreeAccount' : 'selectPaidAccount'}`)"
                  :dropdown-match-trigger="true"
                  class="w-full min-w-0 max-w-full flex-1 text-sm"
                  :data-testid="`openai-excel-${tier}-account-select`"
                  @search="loadExcelModelListAccounts(tier, $event)"
                />
                <button type="button" class="btn btn-secondary min-w-0 w-full max-w-full whitespace-normal break-words sm:w-auto sm:flex-none sm:whitespace-nowrap" :data-testid="`openai-excel-${tier}-sync-button`" :disabled="excelModelSync[tier].syncing || excelModelSync[tier].loading || !excelModelSync[tier].selected || excelModelSync[tier].accounts.length === 0" @click="syncExcelModelList(tier)">
                  {{ excelModelSync[tier].syncing ? t('common.loading') : t('admin.settings.openaiModelList.fetchModelList') }}
                </button>
              </div>
              <p v-if="excelModelSync[tier].error" role="alert" class="text-xs text-red-600 dark:text-red-400">{{ excelModelSync[tier].error }}</p>
              <p v-else-if="!excelModelSync[tier].loading && excelModelSync[tier].accounts.length === 0" class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiExcel.noAccounts') }}</p>
            </div>
          </div>
        </div>
      </div>

      <div class="card" data-testid="openai-excel-tool-transport-card">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">{{ t('admin.settings.openaiExcel.toolTransportTitle') }}</h2>
        </div>
        <div class="space-y-4 p-6">
          <p v-if="!excelToolTransportLoaded" role="alert" class="text-sm text-amber-700 dark:text-amber-400" data-testid="openai-excel-tool-transport-unavailable">{{ t('admin.settings.openaiExcel.toolTransportUnavailable') }}</p>
          <fieldset :disabled="!excelToolTransportLoaded" class="min-w-0 space-y-4 disabled:opacity-50" data-testid="openai-excel-tool-transport-fields">
            <div class="max-w-sm">
              <label for="openai-excel-tool-transport-default" class="input-label">{{ t('admin.settings.openaiExcel.toolTransportDefault') }}</label>
              <Select id="openai-excel-tool-transport-default" v-model="form.openai_excel_tool_transport.default" :options="excelToolProtocolOptions" :searchable="false" data-testid="openai-excel-tool-transport-default" />
            </div>
            <div class="space-y-3">
              <h3 class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiExcel.toolTransportOverrides') }}</h3>
              <div v-for="(row, index) in excelToolTransportRowsModel" :key="row.id" class="grid min-w-0 grid-cols-1 items-start gap-3 sm:grid-cols-[minmax(0,1fr)_10rem_auto]" :data-testid="`openai-excel-tool-transport-row-${index}`">
                <div class="min-w-0">
                  <label :for="`openai-excel-tool-transport-model-${row.id}`" class="input-label">{{ t('admin.settings.openaiExcel.toolTransportModel') }}</label>
                  <ModelTagInput :ref="value => setExcelToolTransportInputRef(row.id, value)" v-model:models="row.models" :input-id="`openai-excel-tool-transport-model-${row.id}`" :suggested-models="excelToolTransportCandidates" preserve-whitespace raw-paste platform="openai" :data-testid="`openai-excel-tool-transport-model-${index}`" />
                </div>
                <div>
                  <label :for="`openai-excel-tool-transport-protocol-${index}`" class="input-label">{{ t('admin.settings.openaiExcel.toolTransportTitle') }}</label>
                  <Select :id="`openai-excel-tool-transport-protocol-${index}`" v-model="row.protocol" :options="excelToolProtocolOptions" :searchable="false" :data-testid="`openai-excel-tool-transport-protocol-${index}`" />
                </div>
                <div>
                  <span class="input-label">{{ t('common.actions') }}</span>
                  <div class="flex gap-2">
                    <button type="button" class="btn btn-secondary" :data-testid="`openai-excel-tool-transport-remove-${index}`" :aria-label="t('common.delete')" :title="t('common.delete')" @click="removeExcelToolTransportOverride(index)">-</button>
                    <button type="button" class="btn btn-secondary" :data-testid="`openai-excel-tool-transport-add-${index}`" :aria-label="t('admin.settings.openaiExcel.toolTransportAdd')" :title="t('admin.settings.openaiExcel.toolTransportAdd')" @click="addExcelToolTransportOverride">+</button>
                  </div>
                </div>
              </div>
              <p v-if="excelToolTransportError" role="alert" class="text-sm text-red-600 dark:text-red-400" data-testid="openai-excel-tool-transport-error">{{ excelToolTransportError }}</p>
              <button v-if="excelToolTransportRowsModel.length === 0" type="button" class="btn btn-secondary" data-testid="openai-excel-tool-transport-add" :aria-label="t('admin.settings.openaiExcel.toolTransportAdd')" :title="t('admin.settings.openaiExcel.toolTransportAdd')" @click="addExcelToolTransportOverride">+</button>
            </div>
            <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiExcel.toolTransportFallback') }}</p>
          </fieldset>
          <div class="min-w-0 space-y-3 border-t border-gray-100 pt-5 dark:border-dark-700" data-testid="openai-excel-json-raw-config">
            <h3 class="min-w-0 break-words text-sm font-semibold text-gray-900 dark:text-white">{{ t('admin.settings.openaiExcel.jsonRawFieldsTitle') }}</h3>
            <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiExcel.jsonRawFieldsHint') }}</p>
            <p v-if="!excelJSONRawFieldsLoaded" role="alert" class="text-sm text-amber-700 dark:text-amber-400" data-testid="openai-excel-json-raw-unavailable">{{ t('admin.settings.openaiExcel.jsonRawUnavailable') }}</p>
            <fieldset :disabled="!excelJSONRawFieldsLoaded" class="min-w-0 space-y-4 disabled:opacity-50" data-testid="openai-excel-json-raw-fields">
              <div class="min-w-0 divide-y divide-gray-100 dark:divide-dark-700">
                <div v-for="group in excelJSONRawGroups" :key="group.key" class="grid min-w-0 grid-cols-1 gap-2 py-3 first:pt-0 last:pb-0 sm:grid-cols-[11rem_minmax(0,1fr)] sm:gap-4" :data-testid="`openai-excel-json-raw-global-${group.key}`">
                  <label :for="`openai-excel-json-raw-global-${group.key}-input`" class="min-w-0 break-words text-sm font-medium text-gray-700 sm:pt-3 dark:text-gray-300">{{ t(group.label) }}</label>
                  <JSONRawFieldTagsInput :ref="value => setExcelJSONRawInputRef(`global-${group.key}`, value)" v-model="form.openai_excel_json_raw_fields[group.key]" :disabled="!excelJSONRawFieldsLoaded" :groups="form.openai_excel_json_raw_fields" :group="group.key" :input-id="`openai-excel-json-raw-global-${group.key}-input`" :input-aria-label="t(group.label)" />
                </div>
              </div>
              <div class="min-w-0 space-y-3">
                <div class="flex min-w-0 flex-wrap items-center justify-between gap-3">
                  <h4 class="min-w-0 break-words text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiExcel.jsonRawMethods') }}</h4>
                  <button type="button" class="btn btn-secondary min-w-0 max-w-full whitespace-normal break-words" :disabled="excelJSONRawMethodRowsModel.length >= 32" data-testid="openai-excel-json-raw-method-add" @click="addExcelJSONRawMethod">{{ t('admin.settings.openaiExcel.jsonRawAddMethod') }}</button>
                </div>
                <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiExcel.jsonRawMethodsHint') }}</p>
                <p v-if="excelJSONRawMethodRowsModel.length === 0" class="text-xs text-gray-500 dark:text-gray-400" data-testid="openai-excel-json-raw-methods-empty">{{ t('admin.settings.openaiExcel.jsonRawEmptyMethods') }}</p>
                <div v-for="(row, index) in excelJSONRawMethodRowsModel" :key="row.id" class="min-w-0 space-y-3 rounded-lg border border-gray-200 p-4 dark:border-dark-600" :data-testid="`openai-excel-json-raw-method-${index}`">
                  <div class="flex flex-wrap items-end gap-3">
                    <div class="min-w-0 flex-1">
                      <label :for="`openai-excel-json-raw-method-name-${row.id}`" class="input-label">{{ t('admin.settings.openaiExcel.jsonRawMethodName') }}</label>
                      <JSONRawMethodNameInput :ref="value => setExcelJSONRawInputRef(`method-name-${row.id}`, value)" v-model="row.name" class="min-w-0 max-w-full break-words" :input-id="`openai-excel-json-raw-method-name-${row.id}`" :test-id="`openai-excel-json-raw-method-name-${index}`" :error-message="excelJSONRawMethodError(row.name)" />
                    </div>
                    <button type="button" class="btn btn-secondary" :data-testid="`openai-excel-json-raw-method-remove-${index}`" @click="removeExcelJSONRawMethod(index)">{{ t('common.delete') }}</button>
                  </div>
                  <div class="min-w-0 divide-y divide-gray-100 dark:divide-dark-600">
                    <div v-for="group in excelJSONRawGroups" :key="group.key" class="grid min-w-0 grid-cols-1 gap-2 py-3 first:pt-0 last:pb-0 sm:grid-cols-[11rem_minmax(0,1fr)] sm:gap-4" :data-testid="`openai-excel-json-raw-method-${index}-${group.key}`">
                      <label :for="`openai-excel-json-raw-method-${row.id}-${group.key}-input`" class="min-w-0 break-words text-sm font-medium text-gray-700 sm:pt-3 dark:text-gray-300">{{ t(group.label) }}</label>
                      <JSONRawFieldTagsInput :ref="value => setExcelJSONRawInputRef(`method-${row.id}-${group.key}`, value)" v-model="row[group.key]" :disabled="!excelJSONRawFieldsLoaded" :groups="row" :group="group.key" :input-id="`openai-excel-json-raw-method-${row.id}-${group.key}-input`" :input-aria-label="`${row.name || t('admin.settings.openaiExcel.jsonRawMethodName')}: ${t(group.label)}`" />
                    </div>
                  </div>
                </div>
              </div>
              <p v-if="excelJSONRawFieldsError" role="alert" class="break-words text-sm text-red-600 dark:text-red-400" data-testid="openai-excel-json-raw-error">{{ excelJSONRawFieldsError }}</p>
            </fieldset>
          </div>
        </div>
      </div>

      <div class="card" data-testid="openai-excel-tool-filter-card">
        <div class="flex items-center gap-2 border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">{{ t('admin.settings.openaiExcel.toolFilterTitle') }}</h2>
          <HelpTooltip :content="t('admin.settings.openaiExcel.toolFilterHint')" />
        </div>
        <div class="space-y-4 p-6">
          <p v-if="!excelToolFilterLoaded" role="alert" class="text-sm text-amber-700 dark:text-amber-400" data-testid="openai-excel-tool-filter-unavailable">{{ t('admin.settings.openaiExcel.toolFilterUnavailable') }}</p>
          <fieldset :disabled="!excelToolFilterLoaded" class="min-w-0 space-y-4 disabled:opacity-50" data-testid="openai-excel-tool-filter-fields">
            <div class="max-w-sm">
              <label for="openai-excel-tool-filter-mode" class="input-label">{{ t('admin.settings.openaiExcel.toolFilterMode') }}</label>
              <Select id="openai-excel-tool-filter-mode" v-model="form.openai_excel_tool_filter.mode" :options="excelToolFilterOptions" :searchable="false" data-testid="openai-excel-tool-filter-mode" />
            </div>
            <div>
              <div class="mb-2 flex items-center gap-2">
                <label for="openai-excel-tool-filter-names" class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ excelToolFilterNamesLabel }}</label>
                <HelpTooltip :content="t('admin.settings.openaiExcel.toolFilterNamesHint')" />
              </div>
              <ExcelToolFilterTagsInput ref="excelToolFilterInput" v-model="excelToolFilterNamesModel" :mode="form.openai_excel_tool_filter.mode" :disabled="!excelToolFilterLoaded || form.openai_excel_tool_filter.mode === 'off'" input-id="openai-excel-tool-filter-names" :input-aria-label="excelToolFilterNamesLabel" />
            </div>
          </fieldset>
        </div>
      </div>

      <div class="card" data-testid="openai-excel-fast-billing-card">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">{{ t('admin.settings.openaiExcel.fastBillingTitle') }}</h2>
        </div>
        <div class="p-6">
          <ExcelFastBillingFields v-model="excelFastBillingConfig" :allow-inherit="false" :suggested-models="[...new Set([...(form.openai_excel_free_models ?? []), ...(form.openai_excel_paid_models ?? [])])]" />
        </div>
      </div>

      <div class="card" data-testid="openai-excel-context-card">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">{{ t('admin.settings.openaiExcel.contextCompactTitle') }}</h2>
        </div>
        <div class="p-6">
          <div>
            <label for="openai-excel-context-compact-threshold" class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiExcel.contextCompactThreshold') }}
            </label>
            <input id="openai-excel-context-compact-threshold" v-model.number="form.openai_excel_context_compact_threshold" data-testid="openai-excel-context-compact-threshold" type="number" min="1" step="1" class="input" />
            <p class="mt-2 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiExcel.contextCompactThresholdHint') }}</p>
          </div>
        </div>
      </div>

      <div class="card" data-testid="openai-excel-temp-unsched-card">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">{{ t('admin.settings.openaiExcel.tempUnschedTitle') }}</h2>
          <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiExcel.tempUnschedHint') }}</p>
        </div>
        <div class="space-y-4 p-6">
          <p v-if="!excelTempRulesLoaded" role="alert" class="text-sm text-amber-700 dark:text-amber-400" data-testid="openai-excel-temp-unsched-unavailable">{{ t('admin.settings.openaiExcel.tempUnschedUnavailable') }}</p>
          <fieldset :disabled="!excelTempRulesLoaded" class="min-w-0 disabled:opacity-50" data-testid="openai-excel-temp-unsched-fields">
            <TempUnschedRulesFields v-model="excelTempRulesModel" :enabled="true" hide-enabled-toggle />
          </fieldset>
        </div>
      </div>

      <div class="card" data-testid="openai-excel-protocol-repair-card">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">{{ t('admin.settings.openaiExcel.protocolRepairTitle') }}</h2>
        </div>
        <div class="space-y-3 p-6">
          <div class="flex items-center justify-between gap-4">
            <label for="openai-excel-protocol-repair-enabled" class="text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiExcel.protocolRepairEnabled') }}</label>
            <Toggle id="openai-excel-protocol-repair-enabled" v-model="form.openai_excel_protocol_repair_enabled" data-testid="openai-excel-protocol-repair-enabled" :aria-label="t('admin.settings.openaiExcel.protocolRepairEnabled')" />
          </div>
          <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiExcel.protocolRepairHint') }}</p>
        </div>
      </div>

      <div class="card" data-testid="openai-excel-retry-card">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">{{ t('admin.settings.openaiExcel.autoRetry') }}</h2>
        </div>
        <div class="space-y-6 p-6">
          <div class="grid min-w-0 grid-cols-1 gap-6 lg:grid-cols-2" data-testid="openai-excel-retry-basics">
            <div class="min-w-0">
              <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiExcel.retryIntervals') }}</label>
              <ExcelRetryTagsInput
                ref="excelRetryIntervalsRef"
                v-model="form.openai_excel_retry_intervals"
                kind="intervals"
                data-testid="openai-excel-retry-intervals"
                :error-message="t('admin.settings.openaiExcel.invalidRetryIntervals')"
                :placeholder="t('admin.settings.openaiExcel.retryIntervalsPlaceholder')"
                :input-aria-label="t('admin.settings.openaiExcel.retryIntervals')"
                :remove-aria-label="t('common.delete')"
              />
              <p class="mt-2 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiExcel.retryIntervalsHint') }}</p>
            </div>
            <div>
              <label for="openai-excel-retry-count" class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiExcel.retryCount') }}</label>
              <input id="openai-excel-retry-count" data-testid="openai-excel-retry-count" class="input" type="number" readonly :value="form.openai_excel_retry_intervals?.length ?? 0" />
              <p class="mt-2 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiExcel.retryCountHint') }}</p>
            </div>
          </div>
          <div class="grid min-w-0 grid-cols-1 gap-6 lg:grid-cols-2" data-testid="openai-excel-retry-triggers">
            <div class="min-w-0 rounded-lg border border-gray-200 p-4 dark:border-dark-600" data-testid="openai-excel-retry-http-region">
              <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiExcel.retryStatusCodes') }}</label>
              <ExcelRetryTagsInput
                ref="excelRetryStatusCodesRef"
                v-model="form.openai_excel_retry_status_codes"
                kind="status"
                data-testid="openai-excel-retry-status-codes"
                :error-message="t('admin.settings.openaiExcel.invalidRetryStatusCodes')"
                :placeholder="t('admin.settings.openaiExcel.retryStatusCodesPlaceholder')"
                :input-aria-label="t('admin.settings.openaiExcel.retryStatusCodes')"
                :remove-aria-label="t('common.delete')"
              />
              <p class="mt-2 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiExcel.retryStatusCodesHint') }}</p>
            </div>
            <div class="min-w-0 rounded-lg border border-gray-200 p-4 dark:border-dark-600" data-testid="openai-excel-retry-sse-region">
              <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiExcel.retrySseErrorCodes') }}</label>
              <ExcelRetryTagsInput
                ref="excelRetrySseErrorCodesRef"
                v-model="form.openai_excel_retry_sse_error_codes"
                kind="sse"
                data-testid="openai-excel-retry-sse-error-codes"
                :error-message="t('admin.settings.openaiExcel.invalidRetrySseErrorCodes')"
                :placeholder="t('admin.settings.openaiExcel.retrySseErrorCodesPlaceholder')"
                :input-aria-label="t('admin.settings.openaiExcel.retrySseErrorCodes')"
                :remove-aria-label="t('common.delete')"
              />
              <p class="mt-2 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiExcel.retrySseErrorCodesHint') }}</p>
            </div>
          </div>
          <p class="text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiExcel.retryWaitHint') }}</p>
          <p class="text-xs text-amber-700 dark:text-amber-400">{{ t('admin.settings.openaiExcel.retrySafetyHint') }}</p>
        </div>
      </div>

      <div class="card" data-testid="openai-excel-blank-output-card">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">{{ t('admin.settings.openaiExcel.blankOutputTitle') }}</h2>
        </div>
        <div class="grid grid-cols-1 gap-6 p-6 lg:grid-cols-2">
          <div>
            <label for="openai-excel-blank-delta-threshold" class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiExcel.blankDeltaThreshold') }}
            </label>
            <input
              id="openai-excel-blank-delta-threshold"
              v-model.number="form.openai_excel_blank_delta_threshold"
              data-testid="openai-excel-blank-delta-threshold"
              type="number"
              min="1"
              max="10000"
              step="1"
              class="input"
            />
            <p class="mt-2 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.openaiExcel.blankDeltaThresholdHint') }}
            </p>
          </div>
          <div>
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiExcel.blankDeltaAction') }}
            </label>
            <Select
              v-model="form.openai_excel_blank_delta_action"
              :options="[
                { value: 'complete_tools', label: t('admin.settings.openaiExcel.completeTools') },
                { value: 'error', label: t('admin.settings.openaiExcel.error') },
              ]"
              data-testid="openai-excel-blank-delta-action"
              class="w-full"
            />
            <p class="mt-2 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.openaiExcel.blankDeltaActionHint') }}
            </p>
          </div>
        </div>
      </div>
    </section>

    <section
      v-show="activeOpenAISection === 'rectifier'"
      id="openai-section-panel-rectifier"
      data-testid="openai-section-rectifier-panel"
      role="tabpanel"
      aria-labelledby="openai-section-tab-rectifier"
      class="space-y-6"
    >
      <div class="card" data-testid="openai-section-rectifier">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
            {{ t('admin.settings.openaiRectifier.title') }}
          </h2>
          <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
            {{ t('admin.settings.openaiRectifier.description') }}
          </p>
        </div>
        <div class="space-y-5 p-6">
          <div class="flex items-center justify-between">
            <div>
              <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.openaiRectifier.enabled') }}
              </label>
              <p class="mt-0.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.openaiRectifier.enabledHint') }}
              </p>
            </div>
            <Toggle v-model="form.enable_openai_stream_rectifier" />
          </div>

          <div class="rounded-lg border border-sky-200 bg-sky-50 p-4 text-sm text-sky-800 dark:border-sky-800 dark:bg-sky-900/20 dark:text-sky-200">
            {{ form.enable_openai_stream_rectifier
              ? t('admin.settings.openaiRectifier.staticActiveHint')
              : t('admin.settings.openaiRectifier.staticInactiveHint') }}
          </div>

          <div class="border-t border-gray-100 pt-4 dark:border-dark-700">
            <p class="mb-4 text-xs leading-5 text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.openaiRectifier.phaseSummary') }}
            </p>
            <div class="grid grid-cols-1 gap-4 lg:grid-cols-2">
              <div
                class="rounded-xl border border-gray-200 p-4 dark:border-dark-700"
                data-testid="openai-stream-response-header-rectifier-phase-card"
              >
                <div class="mb-4 flex items-start justify-between gap-3">
                  <div>
                    <h3
                      id="openai-stream-response-header-rectifier-phase-title"
                      class="text-sm font-semibold text-gray-900 dark:text-white"
                    >
                      {{ t('admin.settings.openaiRectifier.responseHeaderPhaseTitle') }}
                    </h3>
                  </div>
                  <Toggle
                    v-model="form.enable_openai_stream_response_header_rectifier"
                    aria-labelledby="openai-stream-response-header-rectifier-phase-title"
                    data-testid="openai-stream-response-header-rectifier-enabled"
                  />
                </div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.openaiRectifier.responseHeaderTimeouts') }}
                </label>
                <PositiveIntegerTagsInput
                  v-model="form.openai_stream_response_header_rectifier_timeouts"
                  :placeholder="t('admin.settings.openaiRectifier.responseHeaderPlaceholder')"
                  :input-aria-label="t('admin.settings.openaiRectifier.responseHeaderTimeouts')"
                  :remove-aria-label="t('common.delete')"
                />
              </div>

              <div
                class="rounded-xl border border-gray-200 p-4 dark:border-dark-700"
                data-testid="openai-stream-first-token-rectifier-phase-card"
              >
                <div class="mb-4 flex items-start justify-between gap-3">
                  <div>
                    <h3
                      id="openai-stream-first-token-rectifier-phase-title"
                      class="text-sm font-semibold text-gray-900 dark:text-white"
                    >
                      {{ t('admin.settings.openaiRectifier.firstTokenPhaseTitle') }}
                    </h3>
                  </div>
                  <Toggle
                    v-model="form.enable_openai_stream_first_token_rectifier"
                    aria-labelledby="openai-stream-first-token-rectifier-phase-title"
                    data-testid="openai-stream-first-token-rectifier-enabled"
                  />
                </div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.openaiRectifier.firstTokenTimeouts') }}
                </label>
                <PositiveIntegerTagsInput
                  v-model="form.openai_stream_first_token_rectifier_timeouts"
                  :placeholder="t('admin.settings.openaiRectifier.firstTokenPlaceholder')"
                  :input-aria-label="t('admin.settings.openaiRectifier.firstTokenTimeouts')"
                  :remove-aria-label="t('common.delete')"
                />
              </div>
            </div>
          </div>

          <div class="flex items-center justify-between border-t border-gray-100 pt-4 dark:border-dark-700">
            <div>
              <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.openaiRectifier.adaptiveEnabled') }}
              </label>
              <p class="mt-0.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.openaiRectifier.adaptiveEnabledHint') }}
              </p>
            </div>
            <Toggle
              v-model="form.enable_openai_stream_rectifier_adaptive"
              data-testid="openai-stream-rectifier-adaptive-enabled"
            />
          </div>

          <div
            data-testid="openai-stream-rectifier-adaptive-config"
            class="rounded-xl border border-gray-200 p-4 dark:border-dark-700"
          >
            <h3 class="text-sm font-semibold text-gray-900 dark:text-white">
              {{ t('admin.settings.openaiRectifier.adaptiveConfigTitle') }}
            </h3>
            <div class="mt-4 space-y-4">
              <div
                v-for="group in adaptiveConfigGroups"
                :key="group.key"
                :data-testid="`openai-stream-rectifier-adaptive-group-${group.key}`"
                class="rounded-lg border border-gray-100 bg-gray-50/70 p-4 dark:border-dark-700 dark:bg-dark-900/40"
              >
                <h4 class="text-sm font-semibold text-gray-900 dark:text-white">{{ group.title }}</h4>
                <p class="mt-1 text-xs leading-5 text-gray-500 dark:text-gray-400">{{ group.description }}</p>
                <div
                  :class="[
                    'mt-4 grid grid-cols-1 gap-4 md:grid-cols-2',
                    group.key === 'sampling' ? 'xl:grid-cols-4' : 'xl:grid-cols-3',
                  ]"
                >
                  <div v-for="field in group.fields" :key="field.key">
                    <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ field.label }}</label>
                    <div class="relative">
                      <input
                        :value="adaptiveConfigInputValue(field)"
                        :data-testid="`openai-stream-rectifier-adaptive-${field.key}`"
                        type="number"
                        :min="field.inputMin"
                        :max="field.inputMax"
                        :step="field.inputStep"
                        :class="['input', field.percent ? 'pr-8' : '']"
                        @input="onAdaptiveConfigInput(field, $event)"
                      />
                      <span
                        v-if="field.percent"
                        class="pointer-events-none absolute inset-y-0 right-0 flex items-center pr-3 text-sm text-gray-400"
                      >%</span>
                    </div>
                    <p class="mt-1.5 text-xs leading-5 text-gray-500 dark:text-gray-400">{{ field.description }}</p>
                  </div>
                </div>
              </div>
            </div>
          </div>
        </div>
      </div>
    </section>

    <section
      v-show="activeOpenAISection === 'warmPool'"
      id="openai-section-panel-warm-pool"
      data-testid="openai-section-warm-pool"
      role="tabpanel"
      aria-labelledby="openai-section-tab-warm-pool"
      class="space-y-6"
    >
      <div class="card">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
        <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
          {{ t('admin.settings.openaiWarmPool.title') }}
        </h2>
        <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
          {{ t('admin.settings.openaiWarmPool.description') }}
        </p>
      </div>
      <div class="space-y-5 p-6">
        <div class="rounded-lg border border-sky-200 bg-sky-50 p-4 text-sm text-sky-800 dark:border-sky-800 dark:bg-sky-900/20 dark:text-sky-200">
          {{ t('admin.settings.openaiWarmPool.sharedHint') }}
        </div>
        <div class="flex items-center justify-between">
          <div>
            <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiWarmPool.enabled') }}
            </label>
            <p class="mt-0.5 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.openaiWarmPool.enabledHint') }}
            </p>
          </div>
          <Toggle v-model="form.openai_warm_pool_enabled" />
        </div>
        <div
          v-if="form.openai_warm_pool_enabled"
          class="space-y-6 border-t border-gray-100 pt-4 dark:border-dark-700"
        >
          <div class="rounded-xl border border-gray-200 p-4 dark:border-dark-700">
            <h3 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('admin.settings.openaiWarmPool.startupGroups') }}</h3>
            <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.openaiWarmPool.startupGroupsHint') }}
            </p>
            <div class="mt-4">
              <GroupSelector
                v-model="form.openai_warm_pool_startup_group_ids"
                :groups="activeGroups"
                :label="t('admin.settings.openaiWarmPool.startupGroups')"
                platform="openai"
              />
            </div>
            <div class="mt-4 flex items-center justify-between rounded-lg border border-gray-100 px-4 py-3 dark:border-dark-700">
              <div>
                <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
                  {{ t('admin.settings.openaiWarmPool.releaseInactiveStartupGroups') }}
                </label>
                <p class="mt-0.5 text-xs text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.openaiWarmPool.releaseInactiveStartupGroupsHint') }}
                </p>
              </div>
              <Toggle v-model="form.openai_warm_pool_release_inactive_startup_groups" />
            </div>
          </div>
          <div class="rounded-xl border border-gray-200 p-4 dark:border-dark-700">
            <h3 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('admin.settings.openaiWarmPool.bucketTitle') }}</h3>
            <div class="mt-4 grid grid-cols-1 gap-6 md:grid-cols-2 xl:grid-cols-3">
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiWarmPool.bucketTargetSize') }}</label>
                <input v-model.number="form.openai_warm_pool_bucket_target_size" type="number" min="1" class="input max-w-xs" />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiWarmPool.bucketTargetSizeHint') }}</p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiWarmPool.bucketRefillBelow') }}</label>
                <input v-model.number="form.openai_warm_pool_bucket_refill_below" type="number" min="1" class="input max-w-xs" />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiWarmPool.bucketRefillBelowHint') }}</p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiWarmPool.bucketSyncFillMin') }}</label>
                <input v-model.number="form.openai_warm_pool_bucket_sync_fill_min" type="number" min="0" class="input max-w-xs" />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiWarmPool.bucketSyncFillMinHint') }}</p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiWarmPool.bucketEntryTtlSeconds') }}</label>
                <input v-model.number="form.openai_warm_pool_bucket_entry_ttl_seconds" type="number" min="1" class="input max-w-xs" />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiWarmPool.bucketEntryTtlSecondsHint') }}</p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiWarmPool.bucketRefillCooldownSeconds') }}</label>
                <input v-model.number="form.openai_warm_pool_bucket_refill_cooldown_seconds" type="number" min="0" class="input max-w-xs" />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiWarmPool.bucketRefillCooldownSecondsHint') }}</p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiWarmPool.bucketRefillIntervalSeconds') }}</label>
                <input v-model.number="form.openai_warm_pool_bucket_refill_interval_seconds" type="number" min="0" class="input max-w-xs" />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiWarmPool.bucketRefillIntervalSecondsHint') }}</p>
              </div>
            </div>
          </div>

          <div class="rounded-xl border border-gray-200 p-4 dark:border-dark-700">
            <h3 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('admin.settings.openaiWarmPool.globalTitle') }}</h3>
            <div class="mt-4 grid grid-cols-1 gap-6 md:grid-cols-2 xl:grid-cols-3">
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiWarmPool.globalTargetSize') }}</label>
                <input v-model.number="form.openai_warm_pool_global_target_size" type="number" min="1" class="input max-w-xs" />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiWarmPool.globalTargetSizeHint') }}</p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiWarmPool.globalRefillBelow') }}</label>
                <input v-model.number="form.openai_warm_pool_global_refill_below" type="number" min="1" class="input max-w-xs" />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiWarmPool.globalRefillBelowHint') }}</p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiWarmPool.globalEntryTtlSeconds') }}</label>
                <input v-model.number="form.openai_warm_pool_global_entry_ttl_seconds" type="number" min="1" class="input max-w-xs" />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiWarmPool.globalEntryTtlSecondsHint') }}</p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiWarmPool.globalRefillCooldownSeconds') }}</label>
                <input v-model.number="form.openai_warm_pool_global_refill_cooldown_seconds" type="number" min="0" class="input max-w-xs" />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiWarmPool.globalRefillCooldownSecondsHint') }}</p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiWarmPool.globalRefillIntervalSeconds') }}</label>
                <input v-model.number="form.openai_warm_pool_global_refill_interval_seconds" type="number" min="0" class="input max-w-xs" />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiWarmPool.globalRefillIntervalSecondsHint') }}</p>
              </div>
            </div>
          </div>

          <div class="rounded-xl border border-gray-200 p-4 dark:border-dark-700">
            <h3 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('admin.settings.openaiWarmPool.networkErrorTitle') }}</h3>
            <div class="mt-4 grid grid-cols-1 gap-6 md:grid-cols-2 xl:grid-cols-3">
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiWarmPool.networkErrorPoolSize') }}</label>
                <input v-model.number="form.openai_warm_pool_network_error_pool_size" type="number" min="0" class="input max-w-xs" />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiWarmPool.networkErrorPoolSizeHint') }}</p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiWarmPool.networkErrorEntryTtlSeconds') }}</label>
                <input v-model.number="form.openai_warm_pool_network_error_entry_ttl_seconds" type="number" min="0" class="input max-w-xs" />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiWarmPool.networkErrorEntryTtlSecondsHint') }}</p>
              </div>
            </div>
          </div>

          <div class="rounded-xl border border-gray-200 p-4 dark:border-dark-700">
            <h3 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('admin.settings.openaiWarmPool.probeTitle') }}</h3>
            <div class="mt-4 grid grid-cols-1 gap-6 md:grid-cols-2 xl:grid-cols-3">
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiWarmPool.probeMaxCandidates') }}</label>
                <input v-model.number="form.openai_warm_pool_probe_max_candidates" type="number" min="1" class="input max-w-xs" />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiWarmPool.probeMaxCandidatesHint') }}</p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiWarmPool.probeConcurrency') }}</label>
                <input v-model.number="form.openai_warm_pool_probe_concurrency" type="number" min="1" class="input max-w-xs" />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiWarmPool.probeConcurrencyHint') }}</p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiWarmPool.probeTimeoutSeconds') }}</label>
                <input v-model.number="form.openai_warm_pool_probe_timeout_seconds" type="number" min="1" class="input max-w-xs" />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiWarmPool.probeTimeoutSecondsHint') }}</p>
              </div>
              <div>
                <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">{{ t('admin.settings.openaiWarmPool.probeFailureCooldownSeconds') }}</label>
                <input v-model.number="form.openai_warm_pool_probe_failure_cooldown_seconds" type="number" min="0" class="input max-w-xs" />
                <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">{{ t('admin.settings.openaiWarmPool.probeFailureCooldownSecondsHint') }}</p>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
    </section>

    <section
      v-show="activeOpenAISection === 'webCapability'"
      id="openai-section-panel-web-capability"
      data-testid="openai-section-web-capability"
      role="tabpanel"
      aria-labelledby="openai-section-tab-web-capability"
      class="space-y-6"
    >
      <div
        class="overflow-x-auto rounded-2xl border border-gray-100 bg-white/80 p-1 shadow-sm backdrop-blur-sm dark:border-dark-700/50 dark:bg-dark-800/80"
        data-testid="openai-web-capability-tabs"
      >
        <nav
          class="inline-flex min-w-full gap-1 sm:flex"
          :aria-label="t('admin.settings.openaiWebCapabilityTabs.tabListLabel')"
          role="tablist"
        >
          <button
            v-for="tab in webCapabilityTabs"
            :id="tab.tabId"
            :key="tab.key"
            :ref="(element) => setWebCapabilityTabRef(tab.key, element)"
            type="button"
            role="tab"
            :aria-controls="tab.panelId"
            :aria-selected="activeWebCapabilityTab === tab.key"
            :tabindex="activeWebCapabilityTab === tab.key ? 0 : -1"
            :data-testid="tab.tabId"
            :class="[
              'flex flex-1 items-center justify-center whitespace-nowrap rounded-xl px-3 py-2 text-sm font-medium transition-all duration-200',
              activeWebCapabilityTab === tab.key
                ? 'bg-primary-500/10 text-primary-600 shadow-sm dark:bg-primary-400/15 dark:text-primary-400'
                : 'text-gray-500 hover:bg-black/[0.03] hover:text-gray-700 dark:text-dark-400 dark:hover:bg-white/[0.04] dark:hover:text-gray-300',
            ]"
            @click="activateWebCapabilityTab(tab.key)"
            @keydown="onWebCapabilityTabKeydown($event, tab.key)"
          >
            {{ tab.label }}
          </button>
        </nav>
      </div>

      <div
        v-show="activeWebCapabilityTab === 'webSettings'"
        id="openai-web-capability-panel-web-settings"
        data-testid="openai-web-capability-web-settings"
        role="tabpanel"
        aria-labelledby="openai-web-capability-tab-web-settings"
        class="space-y-6"
      >
      <div class="card" data-testid="openai-section-login-image-request-cooldown">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
            {{ t('admin.settings.openaiLoginImageRequestCooldown.title') }}
          </h2>
          <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
            {{ t('admin.settings.openaiLoginImageRequestCooldown.description') }}
          </p>
        </div>
        <div class="p-6">
          <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
            {{ t('admin.settings.openaiLoginImageRequestCooldown.seconds') }}
          </label>
          <input
            v-model.number="form.openai_login_image_request_cooldown_seconds"
            data-testid="openai-login-image-request-cooldown-seconds"
            type="number"
            min="0"
            max="3600"
            step="1"
            class="input w-40"
          />
          <p class="mt-1.5 text-xs leading-5 text-gray-500 dark:text-gray-400">
            {{ t('admin.settings.openaiLoginImageRequestCooldown.hint') }}
          </p>
        </div>
      </div>

      <div class="card" data-testid="openai-section-image-backend-config">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
            {{ t('admin.settings.openaiImageBackendConfig.title') }}
          </h2>
          <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
            {{ t('admin.settings.openaiImageBackendConfig.description') }}
          </p>
        </div>
        <div class="grid gap-6 p-6 md:grid-cols-2">
          <div class="md:col-span-2">
            <label for="openai-image-backend-timezone" class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiImageBackendConfig.timezone') }}
            </label>
            <input
              id="openai-image-backend-timezone"
              v-model="form.openai_image_backend_config.timezone"
              data-testid="openai-image-backend-timezone"
              type="text"
              placeholder="America/New_York"
              class="input w-full md:w-80"
            />
            <p class="mt-1.5 text-xs leading-5 text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.openaiImageBackendConfig.timezoneHint') }}
            </p>
          </div>
          <div>
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiImageBackendConfig.pollTimeoutSeconds') }}
            </label>
            <input
              v-model.number="form.openai_image_backend_config.poll_timeout_seconds"
              data-testid="openai-image-backend-poll-timeout-seconds"
              type="number"
              min="30"
              max="600"
              step="1"
              class="input w-40"
            />
            <p class="mt-1.5 text-xs leading-5 text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.openaiImageBackendConfig.pollTimeoutHint') }}
            </p>
          </div>
          <div>
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiImageBackendConfig.pollMinIntervalSeconds') }}
            </label>
            <input
              v-model.number="form.openai_image_backend_config.poll_min_interval_seconds"
              data-testid="openai-image-backend-poll-min-interval-seconds"
              type="number"
              min="1"
              :max="Math.min(60, Math.max(1, form.openai_image_backend_config.poll_timeout_seconds - 1))"
              step="1"
              class="input w-40"
            />
            <p class="mt-1.5 text-xs leading-5 text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.openaiImageBackendConfig.pollMinIntervalHint') }}
            </p>
          </div>
        </div>
      </div>

      <div class="card" data-testid="openai-section-image-stream-keepalive">
        <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
          <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
            {{ t('admin.settings.openaiImageStreamKeepalive.title') }}
          </h2>
          <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
            {{ t('admin.settings.openaiImageStreamKeepalive.description') }}
          </p>
        </div>
        <div class="space-y-5 p-6">
          <div class="flex items-center justify-between">
            <div>
              <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
                {{ t('admin.settings.openaiImageStreamKeepalive.enabled') }}
              </label>
              <p class="mt-0.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.openaiImageStreamKeepalive.enabledHint') }}
              </p>
            </div>
            <Toggle
              v-model="form.openai_image_stream_keepalive_enabled"
              data-testid="openai-image-stream-keepalive-enabled"
            />
          </div>
          <div class="border-t border-gray-100 pt-4 dark:border-dark-700">
            <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
              {{ t('admin.settings.openaiImageStreamKeepalive.intervalSeconds') }}
            </label>
            <input
              v-model.number="form.openai_image_stream_keepalive_interval_seconds"
              data-testid="openai-image-stream-keepalive-interval-seconds"
              type="number"
              min="5"
              max="60"
              step="1"
              class="input w-40"
              :disabled="!form.openai_image_stream_keepalive_enabled"
            />
            <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.settings.openaiImageStreamKeepalive.intervalHint') }}
            </p>
          </div>
        </div>
      </div>
      </div>

      <div
        v-show="activeWebCapabilityTab === 'imageModelMapping'"
        id="openai-web-capability-panel-image-model-mapping"
        data-testid="openai-web-capability-image-model-mapping"
        role="tabpanel"
        aria-labelledby="openai-web-capability-tab-image-model-mapping"
        class="space-y-6"
      >
        <div class="card" data-testid="openai-image-backend-model-mapping-card">
          <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
            <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
              {{ t('admin.settings.openaiImageModelMapping.tabBackend') }}
            </h2>
          </div>
          <div class="space-y-6 p-6">
        <div class="max-w-md">
          <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
            {{ t('admin.settings.openaiImageBackendModelMapping.defaultModel') }}
          </label>
          <input
            v-model="form.openai_image_backend_model_mapping.default_model"
            data-testid="openai-image-backend-default-model"
            type="text"
            class="input font-mono text-sm"
            :placeholder="t('admin.settings.openaiImageBackendModelMapping.defaultModelPlaceholder')"
          />
          <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
            {{ t('admin.settings.openaiImageBackendModelMapping.defaultModelHint') }}
          </p>
        </div>

        <div class="rounded-xl border border-gray-200 p-4 dark:border-dark-700">
          <div class="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
            <div>
              <h3 class="text-sm font-semibold text-gray-900 dark:text-white">
                {{ t('admin.settings.openaiImageBackendModelMapping.mappingTitle') }}
              </h3>
              <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.openaiImageBackendModelMapping.mappingHint') }}
              </p>
            </div>
            <button
              type="button"
              class="btn btn-secondary btn-sm"
              @click="addMappingRow"
            >
              {{ t('admin.settings.openaiImageBackendModelMapping.addMapping') }}
            </button>
          </div>

          <div
            v-if="mappingRows.length === 0"
            class="mt-4 rounded-lg border border-dashed border-gray-300 px-4 py-6 text-center text-sm text-gray-500 dark:border-dark-600 dark:text-gray-400"
          >
            {{ t('admin.settings.openaiImageBackendModelMapping.empty') }}
          </div>

          <div v-else class="mt-4 space-y-3">
            <div
              v-for="(row, index) in mappingRows"
              :key="row.id"
              class="grid grid-cols-1 gap-3 lg:grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)_auto] lg:items-start"
            >
              <div>
                <label class="mb-2 block text-xs font-medium uppercase tracking-wide text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.openaiImageBackendModelMapping.requestModel') }}
                </label>
                <input
                  v-model="row.source"
                  :data-testid="`openai-image-backend-request-model-${index}`"
                  type="text"
                  class="input font-mono text-sm"
                  :placeholder="t('admin.settings.openaiImageBackendModelMapping.requestModelPlaceholder')"
                />
              </div>
              <div class="hidden items-center justify-center pt-7 text-gray-400 lg:flex">
                →
              </div>
              <div>
                <label class="mb-2 block text-xs font-medium uppercase tracking-wide text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.openaiImageBackendModelMapping.backendModel') }}
                </label>
                <input
                  v-model="row.target"
                  :data-testid="`openai-image-backend-target-model-${index}`"
                  type="text"
                  class="input font-mono text-sm"
                  :placeholder="t('admin.settings.openaiImageBackendModelMapping.backendModelPlaceholder')"
                />
              </div>
              <div class="flex items-end lg:pt-7">
                <button
                  type="button"
                  class="btn btn-secondary btn-sm text-red-600 hover:text-red-700 dark:text-red-400"
                  @click="removeMappingRow(index)"
                >
                  {{ t('common.delete') }}
                </button>
              </div>
            </div>
          </div>
        </div>

        <div class="rounded-xl border border-amber-200 bg-amber-50/70 p-4 dark:border-amber-900/60 dark:bg-amber-950/20">
          <h3 class="text-sm font-semibold text-amber-900 dark:text-amber-200">
            {{ t('admin.settings.openaiImageBackendModelMapping.presetsTitle') }}
          </h3>
          <div class="mt-3 flex flex-wrap gap-2">
            <button
              type="button"
              class="rounded-lg border border-amber-200 bg-white px-3 py-1.5 text-xs font-medium text-amber-700 transition-colors hover:border-amber-300 hover:bg-amber-100 dark:border-amber-900/60 dark:bg-amber-950/10 dark:text-amber-200 dark:hover:bg-amber-900/30"
              @click="applyImageBackendPreset('gpt-image-1.5', 'auto')"
            >
              {{ t('admin.settings.openaiImageBackendModelMapping.presetImage15') }}
            </button>
            <button
              type="button"
              class="rounded-lg border border-amber-200 bg-white px-3 py-1.5 text-xs font-medium text-amber-700 transition-colors hover:border-amber-300 hover:bg-amber-100 dark:border-amber-900/60 dark:bg-amber-950/10 dark:text-amber-200 dark:hover:bg-amber-900/30"
              @click="applyImageBackendPreset('gpt-image-2', 'gpt-5.4')"
            >
              {{ t('admin.settings.openaiImageBackendModelMapping.presetImage2') }}
            </button>
            <button
              type="button"
              class="rounded-lg border border-amber-200 bg-white px-3 py-1.5 text-xs font-medium text-amber-700 transition-colors hover:border-amber-300 hover:bg-amber-100 dark:border-amber-900/60 dark:bg-amber-950/10 dark:text-amber-200 dark:hover:bg-amber-900/30"
              @click="applyImageBackendPreset('gpt-image-*', 'auto')"
            >
              {{ t('admin.settings.openaiImageBackendModelMapping.presetAllImages') }}
            </button>
          </div>
        </div>

        <p class="text-xs leading-5 text-gray-500 dark:text-gray-400">
          {{ t('admin.settings.openaiImageBackendModelMapping.note') }}
        </p>
          </div>
        </div>

        <div class="card" data-testid="openai-image-responses-model-mapping-card">
          <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
            <h2 class="text-lg font-semibold text-gray-900 dark:text-white">
              {{ t('admin.settings.openaiImageModelMapping.tabResponses') }}
            </h2>
          </div>
          <div class="space-y-6 p-6">
        <div class="max-w-md">
          <label class="mb-2 block text-sm font-medium text-gray-700 dark:text-gray-300">
            {{ t('admin.settings.openaiImageResponsesModelMapping.defaultModel') }}
          </label>
          <input
            v-model="form.openai_image_responses_model_mapping.default_model"
            data-testid="openai-image-responses-default-model"
            type="text"
            class="input font-mono text-sm"
            :placeholder="t('admin.settings.openaiImageResponsesModelMapping.defaultModelPlaceholder')"
          />
          <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
            {{ t('admin.settings.openaiImageResponsesModelMapping.defaultModelHint') }}
          </p>
        </div>

        <div class="rounded-xl border border-gray-200 p-4 dark:border-dark-700">
          <div class="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
            <div>
              <h3 class="text-sm font-semibold text-gray-900 dark:text-white">
                {{ t('admin.settings.openaiImageResponsesModelMapping.mappingTitle') }}
              </h3>
              <p class="mt-1.5 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.settings.openaiImageResponsesModelMapping.mappingHint') }}
              </p>
            </div>
            <button
              type="button"
              class="btn btn-secondary btn-sm"
              @click="addResponsesMappingRow"
            >
              {{ t('admin.settings.openaiImageResponsesModelMapping.addMapping') }}
            </button>
          </div>

          <div
            v-if="responsesMappingRows.length === 0"
            class="mt-4 rounded-lg border border-dashed border-gray-300 px-4 py-6 text-center text-sm text-gray-500 dark:border-dark-600 dark:text-gray-400"
          >
            {{ t('admin.settings.openaiImageResponsesModelMapping.empty') }}
          </div>

          <div v-else class="mt-4 space-y-3">
            <div
              v-for="(row, index) in responsesMappingRows"
              :key="row.id"
              class="grid grid-cols-1 gap-3 lg:grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)_auto] lg:items-start"
            >
              <div>
                <label class="mb-2 block text-xs font-medium uppercase tracking-wide text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.openaiImageResponsesModelMapping.requestModel') }}
                </label>
                <input
                  v-model="row.source"
                  :data-testid="`openai-image-responses-request-model-${index}`"
                  type="text"
                  class="input font-mono text-sm"
                  :placeholder="t('admin.settings.openaiImageResponsesModelMapping.requestModelPlaceholder')"
                />
              </div>
              <div class="hidden items-center justify-center pt-7 text-gray-400 lg:flex">
                →
              </div>
              <div>
                <label class="mb-2 block text-xs font-medium uppercase tracking-wide text-gray-500 dark:text-gray-400">
                  {{ t('admin.settings.openaiImageResponsesModelMapping.responsesModel') }}
                </label>
                <input
                  v-model="row.target"
                  :data-testid="`openai-image-responses-target-model-${index}`"
                  type="text"
                  class="input font-mono text-sm"
                  :placeholder="t('admin.settings.openaiImageResponsesModelMapping.responsesModelPlaceholder')"
                />
              </div>
              <div class="flex items-end lg:pt-7">
                <button
                  type="button"
                  class="btn btn-secondary btn-sm text-red-600 hover:text-red-700 dark:text-red-400"
                  @click="removeResponsesMappingRow(index)"
                >
                  {{ t('common.delete') }}
                </button>
              </div>
            </div>
          </div>
        </div>

        <div class="rounded-xl border border-amber-200 bg-amber-50/70 p-4 dark:border-amber-900/60 dark:bg-amber-950/20">
          <h3 class="text-sm font-semibold text-amber-900 dark:text-amber-200">
            {{ t('admin.settings.openaiImageResponsesModelMapping.presetsTitle') }}
          </h3>
          <div class="mt-3 flex flex-wrap gap-2">
            <button
              type="button"
              class="rounded-lg border border-amber-200 bg-white px-3 py-1.5 text-xs font-medium text-amber-700 transition-colors hover:border-amber-300 hover:bg-amber-100 dark:border-amber-900/60 dark:bg-amber-950/10 dark:text-amber-200 dark:hover:bg-amber-900/30"
              @click="applyImageResponsesPreset('gpt-image-2', 'gpt-5.5')"
            >
              {{ t('admin.settings.openaiImageResponsesModelMapping.presetImage2Gpt55') }}
            </button>
            <button
              type="button"
              class="rounded-lg border border-amber-200 bg-white px-3 py-1.5 text-xs font-medium text-amber-700 transition-colors hover:border-amber-300 hover:bg-amber-100 dark:border-amber-900/60 dark:bg-amber-950/10 dark:text-amber-200 dark:hover:bg-amber-900/30"
              @click="applyImageResponsesPreset('gpt-image-*', '')"
            >
              {{ t('admin.settings.openaiImageResponsesModelMapping.presetAllDefault') }}
            </button>
          </div>
        </div>

        <p class="text-xs leading-5 text-gray-500 dark:text-gray-400">
          {{ t('admin.settings.openaiImageResponsesModelMapping.note') }}
        </p>
          </div>
        </div>
      </div>

    </section>
  </div>
</template>

<script setup lang="ts">
import {
  computed,
  nextTick,
  onMounted,
  onBeforeUnmount,
  reactive,
  ref,
  toRef,
  watch,
  type ComponentPublicInstance,
} from 'vue'
import { useI18n } from 'vue-i18n'
import ModelTagInput from '@/components/admin/channel/ModelTagInput.vue'
import { createExcelToolTransportRow, excelToolTransportRowsError, type ExcelToolTransportRow } from '@/utils/openaiExcelToolTransport'
import { adminAPI } from '@/api'
import type {
  OpenAIImageBackendModelMappingSettings,
  OpenAIImageResponsesModelMappingSettings,
  OpenAIModelListAccountCandidate,
  OpenAIModelListTier,
  OpenAISiwcModelLists,
  SystemSettings,
} from '@/api/admin/settings'
import type { AdminGroup } from '@/types'
import ExcelFastBillingFields, { type ExcelFastBillingConfig } from '@/components/account/ExcelFastBillingFields.vue'
import TempUnschedRulesFields from '@/components/account/TempUnschedRulesFields.vue'
import type { TempUnschedRuleForm } from '@/utils/tempUnschedRules'
import Toggle from '@/components/common/Toggle.vue'
import Select from '@/components/common/Select.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import GroupSelector from '@/components/common/GroupSelector.vue'
import PositiveIntegerTagsInput from '@/components/common/PositiveIntegerTagsInput.vue'
import ExcelRetryTagsInput from '@/components/common/ExcelRetryTagsInput.vue'
import ExcelToolFilterTagsInput from '@/components/common/ExcelToolFilterTagsInput.vue'
import JSONRawFieldTagsInput from '@/components/common/JSONRawFieldTagsInput.vue'
import JSONRawMethodNameInput from '@/components/common/JSONRawMethodNameInput.vue'
import {
  createExcelJSONRawMethodRow,
  excelJSONRawFieldsFromDraft,
  excelJSONRawMethodNameError,
  type ExcelJSONRawFieldGroup,
  type ExcelJSONRawMethodRow,
} from '@/utils/openaiExcelJSONRawFields'
import { extractApiErrorMessage } from '@/utils/apiError'
import { openAIPlanTypeLabel } from '@/utils/planType'
import { useAppStore } from '@/stores'

const props = withDefaults(defineProps<{
  form: Omit<SystemSettings, 'openai_oauth_scheduling_rate_multiplier'>
  responsesDeveloperPrefixModelOptions: string[]
  activeGroups: AdminGroup[]
  panelVisible?: boolean
  siwcModelLists?: OpenAISiwcModelLists | null
  excelCaptureAvailable?: boolean
  saving?: boolean
  excelTempRules: TempUnschedRuleForm[]
  excelTempRulesLoaded: boolean
  excelToolTransportRows: ExcelToolTransportRow[]
  excelToolTransportLoaded: boolean
  excelJSONRawMethodRows: ExcelJSONRawMethodRow[]
  excelJSONRawFieldsLoaded: boolean
  excelToolFilterLoaded: boolean
  excelToolFilterNamesDraft: string
}>(), { panelVisible: true })
const excelCaptureTextEnabled = defineModel<boolean>('excelCaptureTextEnabled', { default: false })
const excelCaptureImageEnabled = defineModel<boolean>('excelCaptureImageEnabled', { default: false })
const emit = defineEmits<{
  'siwc-model-list-synced': [field: keyof OpenAISiwcModelLists, models: string[]]
  'update:excelTempRules': [TempUnschedRuleForm[]]
  'update:excelToolTransportRows': [ExcelToolTransportRow[]]
  'update:excelJSONRawMethodRows': [ExcelJSONRawMethodRow[]]
  'update:excelToolFilterNamesDraft': [string]
}>()
const excelToolTransportRowsModel = computed({
  get: () => props.excelToolTransportRows,
  set: value => emit('update:excelToolTransportRows', value),
})
const excelJSONRawMethodRowsModel = computed({
  get: () => props.excelJSONRawMethodRows,
  set: value => emit('update:excelJSONRawMethodRows', value),
})
const excelTempRulesModel = computed({
  get: () => props.excelTempRules,
  set: value => emit('update:excelTempRules', value),
})

const form = toRef(props, 'form')
const activeGroups = toRef(props, 'activeGroups')
const { t } = useI18n()
const appStore = useAppStore()

const excelToolFilterNamesModel = computed({
  get: () => props.excelToolFilterNamesDraft,
  set: value => emit('update:excelToolFilterNamesDraft', value),
})
const excelToolFilterOptions = computed(() => [
  { value: 'whitelist', label: t('admin.settings.openaiExcel.toolFilterWhitelist') },
  { value: 'blacklist', label: t('admin.settings.openaiExcel.toolFilterBlacklist') },
  { value: 'off', label: t('admin.settings.openaiExcel.toolFilterOff') },
])
const excelToolFilterNamesLabel = computed(() => {
  const labels = { whitelist: 'toolFilterWhitelist', blacklist: 'toolFilterBlacklist', off: 'toolFilterNames' }
  return t(`admin.settings.openaiExcel.${labels[form.value.openai_excel_tool_filter.mode]}`)
})
const excelToolFilterInput = ref<InstanceType<typeof ExcelToolFilterTagsInput> | null>(null)
function snapshotExcelToolFilterInputDraft() {
  return excelToolFilterInput.value?.getDraft() ?? ''
}
function validateExcelToolFilter() {
  if (props.excelToolFilterLoaded) excelToolFilterInput.value?.validate()
}

const modelRouterBlockError = computed(() => {
  const { rules } = form.value.openai_model_router_block
  if (rules.length > 100) return t('admin.settings.openaiModelRouterBlock.tooManyRules')
  const pairs = new Set<string>()
  const encoder = new TextEncoder()
  for (const [index, rule] of rules.entries()) {
    const minutes = rule.cooldown_minutes
    if (!Number.isInteger(minutes) || minutes < 0 || minutes > 1440) return t('admin.settings.openaiModelRouterBlock.invalidCooldown', { row: index + 1 })
    for (const model of [rule.request_model, rule.response_model]) {
      const bytes = encoder.encode(model).length
      if (bytes < 1 || bytes > 256 || /^\p{White_Space}|\p{White_Space}$/u.test(model) || /\p{Cc}/u.test(model)) {
        return t('admin.settings.openaiModelRouterBlock.invalidModel', { row: index + 1 })
      }
    }
    const pair = JSON.stringify([rule.request_model, rule.response_model])
    if (pairs.has(pair)) return t('admin.settings.openaiModelRouterBlock.duplicateRule', { row: index + 1 })
    pairs.add(pair)
  }
  return ''
})

function addModelRouterBlockRule() {
  if (form.value.openai_model_router_block.rules.length < 100) {
    form.value.openai_model_router_block.rules.push({ request_model: '', response_model: '', cooldown_minutes: 0 })
  }
}

function validateOpenAIModelRouterBlock() {
  if (modelRouterBlockError.value) throw new Error(modelRouterBlockError.value)
}

const openAISchedulingHint = computed(() => {
  switch (form.value.openai_scheduling_mode) {
    case 'lru':
      return t('admin.settings.openaiScheduling.lruHint')
    case 'single_first':
      return t('admin.settings.openaiScheduling.singleFirstHint')
    case 'load_balance':
      return t('admin.settings.openaiScheduling.loadBalanceHint')
    case 'subscription_priority':
      return t('admin.settings.openaiScheduling.subscriptionPriorityHint')
    default:
      return t('admin.settings.openaiScheduling.defaultHint')
  }
})

const excelToolProtocolOptions = [
  { value: 'raw', label: 'RAW' },
  { value: 'json', label: 'JSON' },
  { value: 'json_raw', label: 'JSON RAW' },
]
const excelToolTransportCandidates = computed(() => [...new Set([
  ...parseOpenAIModelList(excelFreeModelsText.value),
  ...parseOpenAIModelList(excelPaidModelsText.value),
])])
const excelToolTransportError = computed(() => {
  if (!props.excelToolTransportLoaded) return ''
  if (!['raw', 'json', 'json_raw'].includes(form.value.openai_excel_tool_transport.default)) {
    return t('admin.settings.openaiExcel.toolTransportInvalidProtocol')
  }
  const error = excelToolTransportRowsError(excelToolTransportRowsModel.value)
  return error ? t(`admin.settings.openaiExcel.${error.key}`, { row: error.row }) : ''
})
type ModelTagInputHandle = { commitPending: () => boolean; getDraft: () => string }
const excelToolTransportInputRefs = new Map<number, ModelTagInputHandle>()
function setExcelToolTransportInputRef(id: number, value: Element | ComponentPublicInstance | null) {
  if (value) excelToolTransportInputRefs.set(id, value as unknown as ModelTagInputHandle)
  else excelToolTransportInputRefs.delete(id)
}
function snapshotExcelToolTransportInputDrafts() {
  return excelToolTransportRowsModel.value.map(row => [row.id, excelToolTransportInputRefs.get(row.id)?.getDraft() ?? ''])
    .filter(([, draft]) => draft !== '')
}
function addExcelToolTransportOverride() {
  excelToolTransportRowsModel.value = [...excelToolTransportRowsModel.value, createExcelToolTransportRow(form.value.openai_excel_tool_transport.default)]
}
function removeExcelToolTransportOverride(index: number) {
  excelToolTransportRowsModel.value = excelToolTransportRowsModel.value.filter((_, rowIndex) => rowIndex !== index)
}
function validateExcelToolTransport() {
  if (!props.excelToolTransportLoaded) return
  for (const [index, row] of excelToolTransportRowsModel.value.entries()) {
    if (excelToolTransportInputRefs.get(row.id)?.commitPending() === false) {
      throw new Error(t('admin.settings.openaiExcel.toolTransportInvalidModel', { row: index + 1 }))
    }
  }
  if (excelToolTransportError.value) throw new Error(excelToolTransportError.value)
}

const excelJSONRawGroups: { key: ExcelJSONRawFieldGroup; label: string }[] = [
  { key: 'code', label: 'admin.settings.openaiExcel.jsonRawCodeFields' },
  { key: 'references', label: 'admin.settings.openaiExcel.jsonRawReferenceFields' },
  { key: 'extended_summary', label: 'admin.settings.openaiExcel.jsonRawMetadataFields' },
]
type JSONRawInputHandle = { validate: () => void; getDraft: () => string }
const excelJSONRawInputRefs = new Map<string, JSONRawInputHandle>()
function setExcelJSONRawInputRef(key: string, value: Element | ComponentPublicInstance | null) {
  if (value) excelJSONRawInputRefs.set(key, value as unknown as JSONRawInputHandle)
  else excelJSONRawInputRefs.delete(key)
}
const excelJSONRawFieldsError = computed(() => {
  if (!props.excelJSONRawFieldsLoaded) return ''
  try { excelJSONRawFieldsFromDraft(form.value.openai_excel_json_raw_fields, excelJSONRawMethodRowsModel.value); return '' }
  catch (error) { return t(`admin.settings.openaiExcel.${error instanceof Error ? error.message : 'jsonRawInvalidConfig'}`) }
})
function excelJSONRawMethodError(name: string) {
  const key = excelJSONRawMethodNameError(name, excelJSONRawMethodRowsModel.value.map(row => row.name))
  return key ? t(`admin.settings.openaiExcel.${key}`) : ''
}
function addExcelJSONRawMethod() {
  if (excelJSONRawMethodRowsModel.value.length < 32) {
    excelJSONRawMethodRowsModel.value = [...excelJSONRawMethodRowsModel.value, createExcelJSONRawMethodRow()]
  }
}
function removeExcelJSONRawMethod(index: number) {
  excelJSONRawMethodRowsModel.value = excelJSONRawMethodRowsModel.value.filter((_, rowIndex) => rowIndex !== index)
}
function validateExcelJSONRawFields() {
  if (!props.excelJSONRawFieldsLoaded) return
  excelJSONRawInputRefs.forEach(input => input.validate())
  if (excelJSONRawFieldsError.value) throw new Error(excelJSONRawFieldsError.value)
}
function snapshotExcelJSONRawInputDrafts() {
  return [...excelJSONRawInputRefs.entries()].map(([key, input]) => [key, input.getDraft()])
    .filter(([, draft]) => draft !== '').sort(([left], [right]) => left! < right! ? -1 : left! > right! ? 1 : 0)
}

const excelFastBillingConfig = computed<ExcelFastBillingConfig | null>({
  get: () => ({ enabled: form.value.openai_excel_fast_billing_enabled, models: form.value.openai_excel_fast_billing_models ?? [] }),
  set: value => {
    form.value.openai_excel_fast_billing_enabled = value?.enabled === true
    form.value.openai_excel_fast_billing_models = value?.models ?? []
  },
})
const excelRetryIntervalsRef = ref<{ validate: () => void } | null>(null)
const excelRetryStatusCodesRef = ref<{ validate: () => void } | null>(null)
const excelRetrySseErrorCodesRef = ref<{ validate: () => void } | null>(null)
function validateExcelRetrySettings() {
  excelRetryIntervalsRef.value?.validate()
  excelRetryStatusCodesRef.value?.validate()
  excelRetrySseErrorCodesRef.value?.validate()
}
const excelFreeModelsText = ref('')
const excelPaidModelsText = ref('')
const excelModelTiers = ['free', 'paid'] as const
const newModelListSyncState = () => ({
  accounts: [] as OpenAIModelListAccountCandidate[], selected: 0,
  loading: false, syncing: false, error: '', searchSeq: 0,
})
const newExcelModelSyncState = () => ({ ...newModelListSyncState(), syncSeq: 0 })
const excelModelSync = reactive({ free: newExcelModelSyncState(), paid: newExcelModelSyncState() })
let modelListSyncDisposed = false
function setExcelModelText(tier: OpenAIModelListTier, text: string) {
  if (tier === 'free') excelFreeModelsText.value = text
  else excelPaidModelsText.value = text
}
for (const tier of excelModelTiers) {
  watch(() => excelModelSync[tier].selected, () => {
    excelModelSync[tier].syncSeq++
    excelModelSync[tier].error = ''
  }, { flush: 'sync' })
}
async function loadExcelModelListAccounts(tier: OpenAIModelListTier, q = '') {
  const state = excelModelSync[tier]
  const seq = ++state.searchSeq
  state.syncSeq++
  state.loading = true
  state.error = ''
  try {
    const accounts = await adminAPI.settings.getOpenAIExcelModelListAccounts({ tier, q })
    if (modelListSyncDisposed || seq !== state.searchSeq) return
    state.accounts = accounts
    if (!accounts.some(account => account.id === state.selected)) state.selected = accounts[0]?.id ?? 0
  } catch (error) {
    if (modelListSyncDisposed || seq !== state.searchSeq) return
    state.accounts = []
    state.selected = 0
    state.error = extractApiErrorMessage(error, t('admin.settings.openaiExcel.loadAccountsFailed'))
  } finally {
    if (!modelListSyncDisposed && seq === state.searchSeq) state.loading = false
  }
}
async function syncExcelModelList(tier: OpenAIModelListTier) {
  const state = excelModelSync[tier]
  if (!state.selected || state.syncing || state.loading) return
  const accountID = state.selected
  const seq = ++state.syncSeq
  const originalText = tier === 'free' ? excelFreeModelsText.value : excelPaidModelsText.value
  state.syncing = true
  state.error = ''
  try {
    const result = await adminAPI.settings.syncOpenAIExcelModelList({ tier, account_id: accountID })
    if (modelListSyncDisposed || seq !== state.syncSeq || accountID !== state.selected) return
    if (result.tier !== tier || !result.models?.length) throw new Error(t('admin.settings.openaiExcel.emptyModels'))
    // Preserve edits made while discovery was in flight as well as other settings.
    if (originalText === (tier === 'free' ? excelFreeModelsText.value : excelPaidModelsText.value)) {
      if (tier === 'free') form.value.openai_excel_free_models = [...result.models]
      else form.value.openai_excel_paid_models = [...result.models]
      setExcelModelText(tier, result.models.join('\n'))
    }
    appStore.showSuccess(t('admin.settings.openaiExcel.syncSuccess'))
  } catch (error) {
    if (modelListSyncDisposed || seq !== state.syncSeq) return
    state.error = extractApiErrorMessage(error, t('admin.settings.openaiModelList.syncFailed'))
    appStore.showError(state.error)
  } finally {
    // Only one save per tier may be in flight, including across account changes.
    if (!modelListSyncDisposed) state.syncing = false
  }
}
onBeforeUnmount(() => { modelListSyncDisposed = true })
const freeModelListText = ref('')
const paidModelListText = ref('')
const siwcModelListTiers = [
  { tier: 'free', field: 'openai_siwc_free_model_ids', label: 'admin.settings.openaiModelList.freeModelList', accountLabel: 'admin.settings.openaiModelList.selectFreeAccount' },
  { tier: 'paid', field: 'openai_siwc_paid_model_ids', label: 'admin.settings.openaiModelList.paidModelList', accountLabel: 'admin.settings.openaiModelList.selectPaidAccount' },
] as const
const siwcModelListDrafts = reactive<Partial<Record<keyof OpenAISiwcModelLists, string>>>({})
const newSiwcModelSyncState = () => ({
  ...newModelListSyncState(), editSeq: 0, emptyLabel: 'admin.settings.openaiModelList.noAvailableAccount',
})
const siwcModelSync = reactive({ free: newSiwcModelSyncState(), paid: newSiwcModelSyncState() })
const siwcModelListSyncing = computed(() => siwcModelSync.free.syncing || siwcModelSync.paid.syncing)

function editSiwcModelList(tier: OpenAIModelListTier, field: keyof OpenAISiwcModelLists, text: string) {
  siwcModelSync[tier].editSeq++
  siwcModelListDrafts[field] = text
}

function clearOpenAISiwcModelListDrafts() {
  for (const { field } of siwcModelListTiers) delete siwcModelListDrafts[field]
}

async function loadSiwcModelListAccounts(tier: OpenAIModelListTier, q = '') {
  const state = siwcModelSync[tier]
  if (!props.siwcModelLists || state.syncing) return
  const seq = ++state.searchSeq
  state.loading = true
  state.error = ''
  state.emptyLabel = q ? 'admin.settings.openaiModelList.emptySearchResult' : 'admin.settings.openaiModelList.noAvailableAccount'
  try {
    const accounts = await adminAPI.settings.getOpenAISiwcModelListAccounts({ tier, q })
    if (modelListSyncDisposed || seq !== state.searchSeq) return
    state.accounts = accounts
    if (!accounts.some(account => account.id === state.selected)) state.selected = accounts[0]?.id ?? 0
  } catch (error) {
    if (modelListSyncDisposed || seq !== state.searchSeq) return
    state.accounts = []
    state.selected = 0
    state.error = extractApiErrorMessage(error, t('admin.settings.openaiModelList.siwcLoadAccountsFailed'))
  } finally {
    if (!modelListSyncDisposed && seq === state.searchSeq) state.loading = false
  }
}

async function syncSiwcModelList(tier: OpenAIModelListTier, field: keyof OpenAISiwcModelLists) {
  const state = siwcModelSync[tier]
  if (!props.siwcModelLists || props.saving || state.syncing || state.loading || !state.selected) return
  const editSeq = state.editSeq
  state.syncing = true
  state.error = ''
  try {
    const result = await adminAPI.settings.syncOpenAISiwcModelList({ tier, account_id: state.selected })
    if (modelListSyncDisposed) return
    if (result.tier !== tier || !Array.isArray(result.models) || !result.models.length ||
      result.models.some(model => typeof model !== 'string' || !model.trim())) {
      throw new Error(t('admin.settings.openaiModelList.syncFailed'))
    }
    emit('siwc-model-list-synced', field, result.models)
    if (editSeq === state.editSeq) delete siwcModelListDrafts[field]
    appStore.showSuccess(t('admin.settings.openaiModelList.syncSuccess'))
  } catch (error) {
    if (modelListSyncDisposed) return
    state.error = extractApiErrorMessage(error, t('admin.settings.openaiModelList.syncFailed'))
    appStore.showError(state.error)
  } finally {
    if (!modelListSyncDisposed) state.syncing = false
  }
}
const freeModelListAccounts = ref<OpenAIModelListAccountCandidate[]>([])
const paidModelListAccounts = ref<OpenAIModelListAccountCandidate[]>([])
const selectedFreeModelListAccountId = ref(0)
const selectedPaidModelListAccountId = ref(0)
const loadingFreeModelListAccounts = ref(false)
const loadingPaidModelListAccounts = ref(false)
const syncingFreeModelList = ref(false)
const syncingPaidModelList = ref(false)
const modelListAccountRequestSeq: Record<OpenAIModelListTier, number> = {
  free: 0,
  paid: 0,
}

const openAISectionDefinitions = [
  {
    key: 'requestProcessing',
    testId: 'request-processing',
    labelKey: 'admin.settings.openaiSectionTabs.requestProcessing',
  },
  {
    key: 'rectifier',
    testId: 'rectifier',
    labelKey: 'admin.settings.openaiSectionTabs.rectifier',
  },
  {
    key: 'modelList',
    testId: 'model-list',
    labelKey: 'admin.settings.openaiSectionTabs.modelList',
  },
  {
    key: 'warmPool',
    testId: 'warm-pool',
    labelKey: 'admin.settings.openaiSectionTabs.warmPool',
  },
  {
    key: 'webCapability',
    testId: 'web-capability',
    labelKey: 'admin.settings.openaiSectionTabs.webCapability',
  },
  {
    key: 'excel',
    testId: 'excel',
    labelKey: 'admin.settings.openaiSectionTabs.excel',
  },
] as const

type OpenAISectionKey = (typeof openAISectionDefinitions)[number]['key']

const activeOpenAISection = ref<OpenAISectionKey>('requestProcessing')

type WebCapabilityTabKey = 'webSettings' | 'imageModelMapping'

const activeWebCapabilityTab = ref<WebCapabilityTabKey>('webSettings')

const webCapabilityTabDefinitions = [
  {
    key: 'webSettings',
    testId: 'web-settings',
    labelKey: 'admin.settings.openaiWebCapabilityTabs.webSettings',
  },
  {
    key: 'imageModelMapping',
    testId: 'image-model-mapping',
    labelKey: 'admin.settings.openaiWebCapabilityTabs.imageModelMapping',
  },
] as const

const webCapabilityTabs = computed(() =>
  webCapabilityTabDefinitions.map((tab) => ({
    ...tab,
    label: t(tab.labelKey),
    tabId: `openai-web-capability-tab-${tab.testId}`,
    panelId: `openai-web-capability-panel-${tab.testId}`,
  })),
)

const openAISectionTabs = computed(() =>
  openAISectionDefinitions.map((section) => ({
    ...section,
    label: t(section.labelKey),
    tabId: `openai-section-tab-${section.testId}`,
    panelId: `openai-section-panel-${section.testId}`,
  })),
)
const webCapabilityTabRefs: Partial<
  Record<WebCapabilityTabKey, HTMLButtonElement | null>
> = {}
const openAISectionTabRefs: Partial<
  Record<OpenAISectionKey, HTMLButtonElement | null>
> = {}

function setWebCapabilityTabRef(
  tabKey: WebCapabilityTabKey,
  element: Element | ComponentPublicInstance | null,
) {
  webCapabilityTabRefs[tabKey] =
    element instanceof HTMLButtonElement ? element : null
}

function focusWebCapabilityTab(tabKey: WebCapabilityTabKey) {
  void nextTick(() => {
    webCapabilityTabRefs[tabKey]?.focus()
  })
}

function activateWebCapabilityTab(
  tabKey: WebCapabilityTabKey,
  options: { focus?: boolean } = {},
) {
  activeWebCapabilityTab.value = tabKey
  if (options.focus) {
    focusWebCapabilityTab(tabKey)
  }
}

function onWebCapabilityTabKeydown(
  event: KeyboardEvent,
  tabKey: WebCapabilityTabKey,
) {
  const currentIndex = webCapabilityTabDefinitions.findIndex(
    (tab) => tab.key === tabKey,
  )
  if (currentIndex === -1) {
    return
  }

  let targetIndex = currentIndex

  switch (event.key) {
    case 'ArrowRight':
    case 'ArrowDown':
      targetIndex = (currentIndex + 1) % webCapabilityTabDefinitions.length
      break
    case 'ArrowLeft':
    case 'ArrowUp':
      targetIndex =
        (currentIndex - 1 + webCapabilityTabDefinitions.length) %
        webCapabilityTabDefinitions.length
      break
    case 'Home':
      targetIndex = 0
      break
    case 'End':
      targetIndex = webCapabilityTabDefinitions.length - 1
      break
    default:
      return
  }

  event.preventDefault()
  activateWebCapabilityTab(webCapabilityTabDefinitions[targetIndex].key, {
    focus: true,
  })
}

function setOpenAISectionTabRef(
  sectionKey: OpenAISectionKey,
  element: Element | ComponentPublicInstance | null,
) {
  openAISectionTabRefs[sectionKey] =
    element instanceof HTMLButtonElement ? element : null
}

function focusOpenAISectionTab(sectionKey: OpenAISectionKey) {
  void nextTick(() => {
    openAISectionTabRefs[sectionKey]?.focus()
  })
}

function activateOpenAISection(
  sectionKey: OpenAISectionKey,
  options: { focus?: boolean } = {},
) {
  activeOpenAISection.value = sectionKey
  if (sectionKey === 'modelList') {
    void loadOpenAIModelListCandidates()
  }
  if (options.focus) {
    focusOpenAISectionTab(sectionKey)
  }
}

function onOpenAISectionTabKeydown(
  event: KeyboardEvent,
  sectionKey: OpenAISectionKey,
) {
  const currentIndex = openAISectionDefinitions.findIndex(
    (section) => section.key === sectionKey,
  )
  if (currentIndex === -1) {
    return
  }

  let targetIndex = currentIndex

  switch (event.key) {
    case 'ArrowRight':
      targetIndex = (currentIndex + 1) % openAISectionDefinitions.length
      break
    case 'ArrowLeft':
      targetIndex =
        (currentIndex - 1 + openAISectionDefinitions.length) %
        openAISectionDefinitions.length
      break
    case 'Home':
      targetIndex = 0
      break
    case 'End':
      targetIndex = openAISectionDefinitions.length - 1
      break
    default:
      return
  }

  event.preventDefault()
  activateOpenAISection(openAISectionDefinitions[targetIndex].key, {
    focus: true,
  })
}

const freeModelListAccountEmptyText = computed(() =>
  t('admin.settings.openaiModelList.noAvailableAccount'),
)
const paidModelListAccountEmptyText = computed(() =>
  t('admin.settings.openaiModelList.noAvailableAccount'),
)

function parseOpenAIModelList(source: string): string[] {
  const seen = new Set<string>()
  const result: string[] = []

  for (const item of source.split(/[\n,]+/)) {
    const model = item.trim()
    if (!model || seen.has(model)) continue
    seen.add(model)
    result.push(model)
  }

  return result
}

function updateOpenAIModelListText() {
  freeModelListText.value = (form.value.openai_free_model_ids ?? []).join('\n')
  paidModelListText.value = (form.value.openai_paid_model_ids ?? []).join('\n')
}

function validateOpenAISessionScheduling() {
  const ratio = form.value.openai_sticky_session_capacity_ratio
  const ttl = form.value.openai_sticky_session_ttl_seconds
  const renewal = form.value.openai_sticky_session_renewal_seconds
  if (!Number.isFinite(ratio) || ratio <= 0) {
    throw new Error(t('admin.settings.openaiScheduling.capacityRatioError'))
  }
  if (!Number.isInteger(ttl) || ttl < 1 || ttl > 604800) {
    throw new Error(t('admin.settings.openaiScheduling.ttlError'))
  }
  if (!Number.isInteger(renewal) || renewal < 0 || renewal > 604800) {
    throw new Error(t('admin.settings.openaiScheduling.renewalError'))
  }
}

function validateOpenAIModelLists() {
  const freeModelIds = parseOpenAIModelList(freeModelListText.value)
  const paidModelIds = parseOpenAIModelList(paidModelListText.value)

  if (freeModelIds.length === 0 || paidModelIds.length === 0) {
    throw new Error(t('admin.settings.openaiModelList.modelListEmpty'))
  }

  form.value.openai_excel_free_models = parseOpenAIModelList(excelFreeModelsText.value)
  form.value.openai_excel_paid_models = parseOpenAIModelList(excelPaidModelsText.value)
  form.value.openai_free_model_ids = freeModelIds
  form.value.openai_paid_model_ids = paidModelIds
  updateOpenAIModelListText()
}

function buildOpenAISiwcModelListPatch(): Partial<OpenAISiwcModelLists> {
  const saved = props.siwcModelLists
  const patch: Partial<OpenAISiwcModelLists> = {}
  if (!saved) return patch

  for (const { field } of siwcModelListTiers) {
    const draft = siwcModelListDrafts[field]
    if (draft === undefined) continue
    const models = parseOpenAIModelList(draft)
    if (models.length === 0) throw new Error(t('admin.settings.openaiModelList.siwcEmpty'))
    if (JSON.stringify(models) !== JSON.stringify(saved[field])) patch[field] = models
  }
  return patch
}

function getModelListAccountsRef(tier: OpenAIModelListTier) {
  return tier === 'free' ? freeModelListAccounts : paidModelListAccounts
}

function getSelectedModelListAccountRef(tier: OpenAIModelListTier) {
  return tier === 'free'
    ? selectedFreeModelListAccountId
    : selectedPaidModelListAccountId
}

function setModelListAccountLoading(tier: OpenAIModelListTier, value: boolean) {
  if (tier === 'free') {
    loadingFreeModelListAccounts.value = value
  } else {
    loadingPaidModelListAccounts.value = value
  }
}

function setModelListSyncing(tier: OpenAIModelListTier, value: boolean) {
  if (tier === 'free') {
    syncingFreeModelList.value = value
  } else {
    syncingPaidModelList.value = value
  }
}

function formatOpenAIModelListAccount(account: OpenAIModelListAccountCandidate): string {
  const email = account.email ? ` <${account.email}>` : ''
  const planType = account.plan_type
    ? ` (${openAIPlanTypeLabel(account.plan_type) || account.plan_type})`
    : ''
  return `${account.name}${email}${planType}`
}

function openAIModelListAccountOptions(
  accounts: OpenAIModelListAccountCandidate[],
  placeholder: string,
) {
  return [
    { value: 0, label: placeholder, disabled: true },
    ...accounts.map((account) => ({
      value: account.id,
      label: formatOpenAIModelListAccount(account),
      description: account.email,
    })),
  ]
}

const freeModelListAccountOptions = computed(() =>
  openAIModelListAccountOptions(
    freeModelListAccounts.value,
    t('admin.settings.openaiModelList.selectFreeAccount'),
  ),
)
const paidModelListAccountOptions = computed(() =>
  openAIModelListAccountOptions(
    paidModelListAccounts.value,
    t('admin.settings.openaiModelList.selectPaidAccount'),
  ),
)

async function loadOpenAIModelListAccounts(tier: OpenAIModelListTier, q = '') {
  const requestSeq = ++modelListAccountRequestSeq[tier]
  setModelListAccountLoading(tier, true)
  try {
    const accounts = await adminAPI.settings.getOpenAIModelListAccounts({ tier, q })
    if (requestSeq !== modelListAccountRequestSeq[tier]) {
      return
    }

    const accountsRef = getModelListAccountsRef(tier)
    const selectedRef = getSelectedModelListAccountRef(tier)
    accountsRef.value = accounts
    if (!accounts.some((account) => account.id === selectedRef.value)) {
      selectedRef.value = accounts[0]?.id ?? 0
    }
  } catch (_error: unknown) {
    if (requestSeq !== modelListAccountRequestSeq[tier]) {
      return
    }

    getModelListAccountsRef(tier).value = []
    getSelectedModelListAccountRef(tier).value = 0
  } finally {
    if (requestSeq === modelListAccountRequestSeq[tier]) {
      setModelListAccountLoading(tier, false)
    }
  }
}

async function loadOpenAIModelListCandidates() {
  await Promise.all([
    loadOpenAIModelListAccounts('free'),
    loadOpenAIModelListAccounts('paid'),
  ])
}

async function syncOpenAIModelList(tier: OpenAIModelListTier) {
  const selectedAccountId = getSelectedModelListAccountRef(tier).value
  if (!selectedAccountId) return

  setModelListSyncing(tier, true)
  try {
    const updated = await adminAPI.settings.syncOpenAIModelList({
      tier,
      account_id: selectedAccountId,
    })
    Object.assign(form.value, updated)
    updateOpenAIModelListText()
    appStore.showSuccess(t('admin.settings.openaiModelList.syncSuccess'))
  } catch (error: unknown) {
    appStore.showError(
      extractApiErrorMessage(error, t('admin.settings.openaiModelList.syncFailed')),
    )
  } finally {
    setModelListSyncing(tier, false)
  }
}


interface OpenAIImageBackendModelMappingRow {
  id: number
  source: string
  target: string
}

const mappingRows = ref<OpenAIImageBackendModelMappingRow[]>([])
let nextMappingRowID = 0

function createMappingRow(source = '', target = ''): OpenAIImageBackendModelMappingRow {
  return {
    id: nextMappingRowID++,
    source,
    target,
  }
}

function buildImageBackendModelMappingRecord(
  rows: OpenAIImageBackendModelMappingRow[],
): Record<string, string> {
  return Object.fromEntries(
    rows.flatMap(({ source, target }) => {
      const normalizedSource = source.trim()
      if (!normalizedSource) {
        return []
      }

      const normalizedTarget = target.trim() || 'auto'
      return [[normalizedSource, normalizedTarget] as const]
    }),
  )
}

function replaceMappingRows(
  settings: OpenAIImageBackendModelMappingSettings | null | undefined,
) {
  mappingRows.value = Object.entries(settings?.model_mapping ?? {}).map(
    ([source, target]) => createMappingRow(source, target),
  )
}

function syncMappingRowsToForm() {
  form.value.openai_image_backend_model_mapping.model_mapping =
    buildImageBackendModelMappingRecord(mappingRows.value)
}

function addMappingRow() {
  mappingRows.value.push(createMappingRow())
}

function removeMappingRow(index: number) {
  mappingRows.value.splice(index, 1)
}

function applyImageBackendPreset(source: string, target: string) {
  const normalizedSource = source.trim()
  const normalizedTarget = target.trim() || 'auto'
  const existingRow = mappingRows.value.find(
    (row) => row.source.trim() === normalizedSource,
  )

  if (existingRow) {
    existingRow.source = normalizedSource
    existingRow.target = normalizedTarget
    return
  }

  mappingRows.value.push(createMappingRow(normalizedSource, normalizedTarget))
}

function getDuplicateImageBackendModelSource(): string | null {
  const seenSources = new Set<string>()

  for (const row of mappingRows.value) {
    const normalizedSource = row.source.trim()
    if (!normalizedSource) {
      continue
    }

    if (seenSources.has(normalizedSource)) {
      return normalizedSource
    }

    seenSources.add(normalizedSource)
  }

  return null
}

function validateOpenAIImageBackendModelMapping() {
  const duplicateSource = getDuplicateImageBackendModelSource()
  if (duplicateSource) {
    throw new Error(
      t('admin.settings.openaiImageBackendModelMapping.duplicateSource', {
        model: duplicateSource,
      }),
    )
  }

  syncMappingRowsToForm()
}

interface OpenAIImageResponsesModelMappingRow {
  id: number
  source: string
  target: string
}

const responsesMappingRows = ref<OpenAIImageResponsesModelMappingRow[]>([])
let nextResponsesMappingRowID = 0

function createResponsesMappingRow(source = '', target = ''): OpenAIImageResponsesModelMappingRow {
  return {
    id: nextResponsesMappingRowID++,
    source,
    target,
  }
}

function buildImageResponsesModelMappingRecord(
  rows: OpenAIImageResponsesModelMappingRow[],
): Record<string, string> {
  return Object.fromEntries(
    rows.flatMap(({ source, target }) => {
      const normalizedSource = source.trim()
      if (!normalizedSource) {
        return []
      }
      const normalizedTarget = target.trim()
      return [[normalizedSource, normalizedTarget] as const]
    }),
  )
}

function replaceResponsesMappingRows(
  settings: OpenAIImageResponsesModelMappingSettings | null | undefined,
) {
  responsesMappingRows.value = Object.entries(settings?.model_mapping ?? {}).map(
    ([source, target]) => createResponsesMappingRow(source, target),
  )
}

function syncResponsesMappingRowsToForm() {
  form.value.openai_image_responses_model_mapping.model_mapping =
    buildImageResponsesModelMappingRecord(responsesMappingRows.value)
}

function addResponsesMappingRow() {
  responsesMappingRows.value.push(createResponsesMappingRow())
}

function removeResponsesMappingRow(index: number) {
  responsesMappingRows.value.splice(index, 1)
}

function applyImageResponsesPreset(source: string, target: string) {
  const normalizedSource = source.trim()
  const normalizedTarget = target.trim()
  const existingRow = responsesMappingRows.value.find(
    (row) => row.source.trim() === normalizedSource,
  )
  if (existingRow) {
    existingRow.source = normalizedSource
    existingRow.target = normalizedTarget
    return
  }
  responsesMappingRows.value.push(createResponsesMappingRow(normalizedSource, normalizedTarget))
}

function getDuplicateImageResponsesModelSource(): string | null {
  const seenSources = new Set<string>()
  for (const row of responsesMappingRows.value) {
    const normalizedSource = row.source.trim()
    if (!normalizedSource) continue
    if (seenSources.has(normalizedSource)) return normalizedSource
    seenSources.add(normalizedSource)
  }
  return null
}

function validateOpenAIImageResponsesModelMapping() {
  const duplicateSource = getDuplicateImageResponsesModelSource()
  if (duplicateSource) {
    throw new Error(
      t('admin.settings.openaiImageResponsesModelMapping.duplicateSource', {
        model: duplicateSource,
      }),
    )
  }
  syncResponsesMappingRowsToForm()
}

defineExpose({
  validateExcelRetrySettings,
  validateExcelToolTransport,
  snapshotExcelToolTransportInputDrafts,
  validateExcelJSONRawFields,
  validateExcelToolFilter,
  snapshotExcelToolFilterInputDraft,
  snapshotExcelJSONRawInputDrafts,
  validateOpenAIModelRouterBlock,
  validateOpenAISessionScheduling,
  validateOpenAIModelLists,
  buildOpenAISiwcModelListPatch,
  clearOpenAISiwcModelListDrafts,
  siwcModelListSyncing,
  validateOpenAIImageBackendModelMapping,
  validateOpenAIImageResponsesModelMapping,
})

watch(
  () => [form.value.openai_free_model_ids, form.value.openai_paid_model_ids],
  updateOpenAIModelListText,
  { immediate: true },
)

watch(
  () => props.panelVisible && activeOpenAISection.value === 'modelList' && Boolean(props.siwcModelLists),
  visible => {
    if (!visible) return
    for (const { tier } of siwcModelListTiers) {
      const state = siwcModelSync[tier]
      if (!state.loading && state.accounts.length === 0) void loadSiwcModelListAccounts(tier)
    }
  },
  { immediate: true },
)

watch(
  () => form.value.openai_excel_free_models,
  models => { excelFreeModelsText.value = (models ?? []).join('\n') },
  { immediate: true },
)
watch(
  () => form.value.openai_excel_paid_models,
  models => { excelPaidModelsText.value = (models ?? []).join('\n') },
  { immediate: true },
)

onMounted(() => {
  void loadOpenAIModelListCandidates()
  for (const tier of excelModelTiers) void loadExcelModelListAccounts(tier)
})

watch(
  () => form.value.openai_image_backend_model_mapping,
  (settings) => {
    replaceMappingRows(settings)
  },
  { immediate: true },
)

watch(mappingRows, syncMappingRowsToForm, { deep: true })

watch(
  () => form.value.openai_image_responses_model_mapping,
  (settings) => {
    replaceResponsesMappingRows(settings)
  },
  { immediate: true },
)

watch(responsesMappingRows, syncResponsesMappingRowsToForm, { deep: true })

type AdaptiveConfigKey = keyof SystemSettings['openai_stream_rectifier_adaptive']

type AdaptiveConfigGroupKey = 'sampling' | 'latency' | 'smoothing' | 'circuitBreaker'

interface AdaptiveConfigField {
  key: AdaptiveConfigKey
  label: string
  description: string
  min: number
  max?: number
  step: number
  percent?: boolean
  inputMin: number
  inputMax?: number
  inputStep: number
}

interface AdaptiveConfigGroup {
  key: AdaptiveConfigGroupKey
  title: string
  description: string
  fields: AdaptiveConfigField[]
}

function buildAdaptiveConfigField(
  key: AdaptiveConfigKey,
  options: { min: number; max?: number; step: number; percent?: boolean },
): AdaptiveConfigField {
  const percentMultiplier = options.percent ? 100 : 1
  return {
    key,
    label: t(`admin.settings.openaiRectifier.adaptiveConfig.${snakeToCamel(key)}`),
    description: t(`admin.settings.openaiRectifier.adaptiveConfigDescriptions.${snakeToCamel(key)}`),
    min: options.min,
    max: options.max,
    step: options.step,
    percent: options.percent,
    inputMin: options.min * percentMultiplier,
    inputMax: options.max == null ? undefined : options.max * percentMultiplier,
    inputStep: options.step * percentMultiplier,
  }
}

function snakeToCamel(value: string): string {
  return value.replace(/_([a-z])/g, (_, letter: string) => letter.toUpperCase())
}

const adaptiveConfigGroups = computed<AdaptiveConfigGroup[]>(() => [
  {
    key: 'sampling',
    title: t('admin.settings.openaiRectifier.adaptiveConfigGroups.sampling'),
    description: t('admin.settings.openaiRectifier.adaptiveConfigGroupDescriptions.sampling'),
    fields: [
      buildAdaptiveConfigField('window_seconds', { min: 1, step: 1 }),
      buildAdaptiveConfigField('window_max_samples', { min: 1, step: 1 }),
      buildAdaptiveConfigField('min_samples', { min: 1, step: 1 }),
      buildAdaptiveConfigField('min_success_samples', { min: 1, step: 1 }),
    ],
  },
  {
    key: 'latency',
    title: t('admin.settings.openaiRectifier.adaptiveConfigGroups.latency'),
    description: t('admin.settings.openaiRectifier.adaptiveConfigGroupDescriptions.latency'),
    fields: [
      buildAdaptiveConfigField('response_header_quantile', { min: 0, max: 1, step: 0.01, percent: true }),
      buildAdaptiveConfigField('first_token_quantile', { min: 0, max: 1, step: 0.01, percent: true }),
      buildAdaptiveConfigField('response_header_min_seconds', { min: 1, step: 1 }),
      buildAdaptiveConfigField('response_header_max_seconds', { min: 1, step: 1 }),
      buildAdaptiveConfigField('response_header_hard_max_seconds', { min: 1, step: 1 }),
      buildAdaptiveConfigField('first_token_min_seconds', { min: 1, step: 1 }),
      buildAdaptiveConfigField('first_token_max_seconds', { min: 1, step: 1 }),
      buildAdaptiveConfigField('first_token_hard_max_seconds', { min: 1, step: 1 }),
    ],
  },
  {
    key: 'smoothing',
    title: t('admin.settings.openaiRectifier.adaptiveConfigGroups.smoothing'),
    description: t('admin.settings.openaiRectifier.adaptiveConfigGroupDescriptions.smoothing'),
    fields: [
      buildAdaptiveConfigField('ewma_alpha', { min: 0, max: 1, step: 0.01, percent: true }),
      buildAdaptiveConfigField('max_increase_ratio', { min: 0, max: 1, step: 0.01, percent: true }),
      buildAdaptiveConfigField('max_decrease_ratio', { min: 0, max: 1, step: 0.01, percent: true }),
    ],
  },
  {
    key: 'circuitBreaker',
    title: t('admin.settings.openaiRectifier.adaptiveConfigGroups.circuitBreaker'),
    description: t('admin.settings.openaiRectifier.adaptiveConfigGroupDescriptions.circuitBreaker'),
    fields: [
      buildAdaptiveConfigField('retry_rate_high_watermark', { min: 0, max: 1, step: 0.01, percent: true }),
      buildAdaptiveConfigField('retry_success_increase_threshold', { min: 0, max: 1, step: 0.01, percent: true }),
      buildAdaptiveConfigField('retry_success_freeze_threshold', { min: 0, max: 1, step: 0.01, percent: true }),
      buildAdaptiveConfigField('upstream_error_rate_gate', { min: 0, max: 1, step: 0.01, percent: true }),
      buildAdaptiveConfigField('exhausted_rate_gate', { min: 0, max: 1, step: 0.01, percent: true }),
      buildAdaptiveConfigField('decision_ttl_seconds', { min: 1, step: 1 }),
      buildAdaptiveConfigField('freeze_min_seconds', { min: 1, step: 1 }),
      buildAdaptiveConfigField('freeze_bad_windows', { min: 1, step: 1 }),
      buildAdaptiveConfigField('recovery_good_windows', { min: 1, step: 1 }),
      buildAdaptiveConfigField('probation_seconds', { min: 1, step: 1 }),
      buildAdaptiveConfigField('min_retry_samples_for_gate', { min: 1, step: 1 }),
    ],
  },
])

function formatAdaptivePercentInput(value: number): string {
  const rounded = Math.round(value * 1000000) / 1000000
  return Number.isInteger(rounded) ? String(rounded) : String(rounded)
}

function adaptiveConfigInputValue(field: AdaptiveConfigField): string {
  const raw = Number(form.value.openai_stream_rectifier_adaptive[field.key])
  if (!Number.isFinite(raw)) return ''
  return formatAdaptivePercentInput(field.percent ? raw * 100 : raw)
}

function onAdaptiveConfigInput(field: AdaptiveConfigField, event: Event) {
  const input = event.target as HTMLInputElement | null
  const numericValue = Number(input?.value)
  if (!Number.isFinite(numericValue)) return
  const storedValue = field.percent ? numericValue / 100 : numericValue
  ;(form.value.openai_stream_rectifier_adaptive as Record<AdaptiveConfigKey, number>)[field.key] = storedValue
}

const openAIUsageProbeMethodOptions = computed(() => [
  { value: 'responses', label: t('admin.settings.openaiUsageProbe.optionResponses') },
  { value: 'wham', label: t('admin.settings.openaiUsageProbe.optionWham') },
])

const openAIStickySessionNoSlotActionOptions = computed(() => [
  { value: 'wait', label: t('admin.settings.openaiStickySessionNoSlotAction.optionWait') },
  {
    value: 'switch_account',
    label: t('admin.settings.openaiStickySessionNoSlotAction.optionSwitchAccount'),
  },
  {
    value: 'exceed_concurrency',
    label: t('admin.settings.openaiStickySessionNoSlotAction.optionExceedConcurrency'),
  },
])

</script>
