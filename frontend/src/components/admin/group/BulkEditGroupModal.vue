<template>
  <BaseDialog
    :show="show"
    :title="t('admin.groups.bulkEdit.title')"
    width="wide"
    @close="handleClose"
  >
    <form id="bulk-edit-group-form" class="space-y-5" @submit.prevent="handleSubmit">
      <div class="rounded-lg bg-blue-50 p-4 dark:bg-blue-900/20">
        <p class="text-sm text-blue-700 dark:text-blue-300">
          {{ t('admin.groups.bulkEdit.selectionInfo', { count: groupIds.length }) }}
        </p>
      </div>

      <div v-if="isMixedPlatform" class="rounded-lg bg-amber-50 p-4 dark:bg-amber-900/20">
        <p class="text-sm text-amber-700 dark:text-amber-300">
          {{ t(allSubscriptionGroups ? 'admin.groups.usableGroups.scopeOnlyHint' : 'admin.groups.bulkEdit.mixedPlatformWarning') }}
        </p>
      </div>

      <section v-if="copyAccountsGroupOptions.length > 0" class="border-t border-gray-200 pt-4 dark:border-dark-600">
        <div class="mb-3 flex items-start justify-between gap-4">
          <div>
            <label class="input-label mb-0" for="bulk-edit-group-copy-accounts-enabled">
              {{ t('admin.groups.copyAccounts.title') }}
            </label>
            <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.groups.copyAccounts.tooltipEdit') }}
            </p>
          </div>
          <input
            id="bulk-edit-group-copy-accounts-enabled"
            v-model="enabled.copyAccounts"
            type="checkbox"
            class="rounded border-gray-300 text-primary-600 focus:ring-primary-500"
          />
        </div>
        <div :class="!enabled.copyAccounts && 'pointer-events-none opacity-50'" class="space-y-3">
          <div v-if="form.copy_accounts_from_group_ids.length > 0" class="flex flex-wrap gap-1.5">
            <span
              v-for="groupId in form.copy_accounts_from_group_ids"
              :key="groupId"
              class="inline-flex items-center gap-1 rounded-full bg-primary-100 px-2.5 py-1 text-xs font-medium text-primary-700 dark:bg-primary-900/30 dark:text-primary-300"
            >
              {{ copyAccountsGroupOptions.find((option) => option.value === groupId)?.label || `#${groupId}` }}
              <button
                type="button"
                class="ml-0.5 text-primary-500 hover:text-primary-700 dark:hover:text-primary-200"
                @click="removeCopyAccountsSource(groupId)"
              >
                ×
              </button>
            </span>
          </div>
          <select
            id="bulk-edit-group-copy-accounts-select"
            class="input"
            :disabled="!enabled.copyAccounts"
            @change="handleCopyAccountsSelect"
          >
            <option value="">{{ t('admin.groups.copyAccounts.selectPlaceholder') }}</option>
            <option
              v-for="option in copyAccountsGroupOptions"
              :key="option.value"
              :value="option.value"
              :disabled="form.copy_accounts_from_group_ids.includes(option.value)"
            >
              {{ option.label }}
            </option>
          </select>
          <p class="input-hint">{{ t('admin.groups.copyAccounts.hintEdit') }}</p>
        </div>
      </section>

      <section class="border-t border-gray-200 pt-4 dark:border-dark-600">
        <div class="mb-3 flex items-center justify-between">
          <label class="input-label mb-0" for="bulk-edit-group-rate-multiplier-enabled">
            {{ t('admin.groups.form.rateMultiplier') }}
          </label>
          <input
            id="bulk-edit-group-rate-multiplier-enabled"
            v-model="enabled.rateMultiplier"
            type="checkbox"
            class="rounded border-gray-300 text-primary-600 focus:ring-primary-500"
          />
        </div>
        <input
          id="bulk-edit-group-rate-multiplier"
          v-model.number="form.rate_multiplier"
          type="number"
          step="0.001"
          min="0.001"
          class="input"
          :disabled="!enabled.rateMultiplier"
          :class="!enabled.rateMultiplier && 'cursor-not-allowed opacity-50'"
        />
        <p class="input-hint">{{ t('admin.groups.rateMultiplierHint') }}</p>
      </section>

      <section class="border-t border-gray-200 pt-4 dark:border-dark-600">
        <div class="mb-3 flex items-center justify-between">
          <label class="input-label mb-0" for="bulk-edit-group-rpm-limit-enabled">
            {{ t('admin.groups.form.rpmLimit') }}
          </label>
          <input
            id="bulk-edit-group-rpm-limit-enabled"
            v-model="enabled.rpmLimit"
            type="checkbox"
            class="rounded border-gray-300 text-primary-600 focus:ring-primary-500"
          />
        </div>
        <input
          id="bulk-edit-group-rpm-limit"
          v-model.number="form.rpm_limit"
          type="number"
          min="0"
          step="1"
          class="input"
          :disabled="!enabled.rpmLimit"
          :class="!enabled.rpmLimit && 'cursor-not-allowed opacity-50'"
        />
        <p class="input-hint">{{ t('admin.groups.form.rpmLimitHint') }}</p>
      </section>

      <section v-if="allStandardGroups" class="border-t border-gray-200 pt-4 dark:border-dark-600">
        <div class="mb-3 flex items-center justify-between">
          <label class="input-label mb-0" for="bulk-edit-group-exclusive-enabled">
            {{ t('admin.groups.form.exclusive') }}
          </label>
          <input
            id="bulk-edit-group-exclusive-enabled"
            v-model="enabled.isExclusive"
            type="checkbox"
            class="rounded border-gray-300 text-primary-600 focus:ring-primary-500"
          />
        </div>
        <div class="flex items-center gap-3">
          <button
            id="bulk-edit-group-exclusive-toggle"
            type="button"
            :disabled="!enabled.isExclusive"
            :class="[
              'relative inline-flex h-6 w-11 items-center rounded-full transition-colors disabled:cursor-not-allowed disabled:opacity-50',
              form.is_exclusive ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
            ]"
            @click="form.is_exclusive = !form.is_exclusive"
          >
            <span
              :class="[
                'inline-block h-4 w-4 transform rounded-full bg-white shadow transition-transform',
                form.is_exclusive ? 'translate-x-6' : 'translate-x-1'
              ]"
            />
          </button>
          <span class="text-sm text-gray-500 dark:text-gray-400">
            {{ form.is_exclusive ? t('admin.groups.exclusive') : t('admin.groups.public') }}
          </span>
        </div>
        <p class="input-hint">{{ t('admin.groups.exclusiveHint') }}</p>
      </section>

      <section class="border-t border-gray-200 pt-4 dark:border-dark-600">
        <div class="mb-3 flex items-center justify-between">
          <label class="input-label mb-0" for="bulk-edit-group-status-enabled">
            {{ t('admin.groups.form.status') }}
          </label>
          <input
            id="bulk-edit-group-status-enabled"
            v-model="enabled.status"
            type="checkbox"
            class="rounded border-gray-300 text-primary-600 focus:ring-primary-500"
          />
        </div>
        <Select
          id="bulk-edit-group-status"
          v-model="form.status"
          :options="statusOptions"
          :disabled="!enabled.status"
          :class="!enabled.status && 'pointer-events-none opacity-50'"
        />
      </section>

      <section v-if="allSubscriptionGroups" data-testid="bulk-edit-usable-groups" class="space-y-4 border-t border-gray-200 pt-4 dark:border-dark-600">
        <div class="flex items-center justify-between">
          <label class="input-label mb-0" for="bulk-edit-group-usable-groups-enabled">{{ t('admin.groups.columns.usableGroups') }}</label>
          <input id="bulk-edit-group-usable-groups-enabled" v-model="enabled.usableGroups" type="checkbox" class="rounded border-gray-300 text-primary-600 focus:ring-primary-500" />
        </div>
        <p class="input-hint">{{ t(enabled.usableGroups ? 'admin.groups.usableGroups.replaceHint' : 'admin.groups.usableGroups.unchanged') }}</p>
        <fieldset :disabled="!enabled.usableGroups" :class="!enabled.usableGroups && 'opacity-50'" class="space-y-2">
          <label class="flex items-center gap-2 text-sm text-gray-700 dark:text-gray-300" for="bulk-edit-group-include-self">
            <input id="bulk-edit-group-include-self" v-model="form.include_self" type="checkbox" class="rounded border-gray-300 text-primary-600 focus:ring-primary-500" />
            {{ t('admin.groups.usableGroups.includeSelf') }}
          </label>
          <GroupSelector v-model="form.usable_group_ids" :groups="usableGroupOptions" :virtual-groups="[]" :label="t('admin.groups.columns.usableGroups')" />
          <p class="input-hint">{{ t('admin.groups.usableGroups.platformHint') }}</p>
          <p v-if="form.usable_group_ids.length === 0" class="input-hint">{{ t('admin.groups.usableGroups.bulkEmpty') }}</p>
          <p v-if="noCommonUsablePlatform" class="text-xs text-amber-600 dark:text-amber-400">{{ t('admin.groups.usableGroups.noCommonPlatform') }}</p>
        </fieldset>
      </section>

      <section v-if="allSubscriptionGroups" class="space-y-4 border-t border-gray-200 pt-4 dark:border-dark-600">
        <div class="mb-3 flex items-center justify-between">
          <label class="input-label mb-0" for="bulk-edit-group-limits-enabled">
            {{ t('admin.groups.bulkEdit.subscriptionLimits') }}
          </label>
          <input
            id="bulk-edit-group-limits-enabled"
            v-model="enabled.subscriptionLimits"
            type="checkbox"
            class="rounded border-gray-300 text-primary-600 focus:ring-primary-500"
          />
        </div>
        <div :class="!enabled.subscriptionLimits && 'pointer-events-none opacity-50'" class="space-y-4 border-l-2 border-primary-200 pl-4 dark:border-primary-800">
          <div>
            <label class="input-label">{{ t('admin.groups.subscription.dailyLimit') }}</label>
            <input v-model.number="form.daily_limit_usd" type="number" min="0" step="0.01" class="input" :placeholder="t('admin.groups.subscription.noLimit')" />
          </div>
          <div>
            <label class="input-label">{{ t('admin.groups.subscription.weeklyLimit') }}</label>
            <input v-model.number="form.weekly_limit_usd" type="number" min="0" step="0.01" class="input" :placeholder="t('admin.groups.subscription.noLimit')" />
          </div>
          <div>
            <label class="input-label">{{ t('admin.groups.subscription.monthlyLimit') }}</label>
            <input v-model.number="form.monthly_limit_usd" type="number" min="0" step="0.01" class="input" :placeholder="t('admin.groups.subscription.noLimit')" />
          </div>
        </div>
      </section>

      <section v-if="supportsImagePricing" class="space-y-4 border-t border-gray-200 pt-4 dark:border-dark-600">
        <div class="mb-3 flex items-start justify-between gap-4">
          <div>
            <label class="input-label mb-0" for="bulk-edit-group-image-pricing-enabled">
              {{ t('admin.groups.imagePricing.title') }}
            </label>
            <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.groups.imagePricing.description') }}
            </p>
          </div>
          <input
            id="bulk-edit-group-image-pricing-enabled"
            v-model="enabled.imagePricing"
            type="checkbox"
            class="rounded border-gray-300 text-primary-600 focus:ring-primary-500"
          />
        </div>
        <div :class="!enabled.imagePricing && 'pointer-events-none opacity-50'" class="space-y-4">
          <div class="grid grid-cols-1 gap-3 md:grid-cols-2">
            <label class="flex items-center gap-2 text-sm text-gray-700 dark:text-gray-300">
              <input
                id="bulk-edit-group-allow-image-generation"
                v-model="form.allow_image_generation"
                type="checkbox"
                class="rounded border-gray-300 text-primary-600 focus:ring-primary-500"
              />
              <span>{{ t('admin.groups.imagePricing.allowImageGeneration') }}</span>
            </label>
            <label class="flex items-center gap-2 text-sm text-gray-700 dark:text-gray-300">
              <input
                id="bulk-edit-group-image-rate-independent"
                v-model="form.image_rate_independent"
                type="checkbox"
                class="rounded border-gray-300 text-primary-600 focus:ring-primary-500"
              />
              <span>{{ t('admin.groups.imagePricing.independentMultiplier') }}</span>
            </label>
          </div>
          <div v-if="form.image_rate_independent">
            <label class="input-label" for="bulk-edit-group-image-rate-multiplier">
              {{ t('admin.groups.imagePricing.imageMultiplier') }}
            </label>
            <input
              id="bulk-edit-group-image-rate-multiplier"
              v-model.number="form.image_rate_multiplier"
              type="number"
              min="0"
              step="0.0001"
              class="input"
              placeholder="1"
            />
          </div>
          <div class="grid grid-cols-3 gap-3">
            <div>
              <label class="input-label" for="bulk-edit-group-image-price-1k">1K ($)</label>
              <input id="bulk-edit-group-image-price-1k" v-model.number="form.image_price_1k" type="number" min="0" step="0.001" class="input" placeholder="0.134" />
            </div>
            <div>
              <label class="input-label" for="bulk-edit-group-image-price-2k">2K ($)</label>
              <input id="bulk-edit-group-image-price-2k" v-model.number="form.image_price_2k" type="number" min="0" step="0.001" class="input" placeholder="0.201" />
            </div>
            <div>
              <label class="input-label" for="bulk-edit-group-image-price-4k">4K ($)</label>
              <input id="bulk-edit-group-image-price-4k" v-model.number="form.image_price_4k" type="number" min="0" step="0.001" class="input" placeholder="0.268" />
            </div>
          </div>
          <p class="text-xs text-gray-500 dark:text-gray-400">
            {{ t('admin.groups.imagePricing.modeHint') }}
          </p>
          <div class="rounded-lg bg-gray-50 p-3 text-xs text-gray-700 dark:bg-gray-800 dark:text-gray-300">
            <div class="mb-1 font-medium">
              {{ t('admin.groups.imagePricing.finalPricePreview') }}
            </div>
            <div class="grid grid-cols-3 gap-2">
              <div v-for="item in bulkImageFinalPricePreview" :key="item.label">
                {{ item.label }}: {{ item.value }}
              </div>
            </div>
          </div>
        </div>
      </section>

      <section v-if="singlePlatform === 'anthropic'" class="space-y-4 border-t border-gray-200 pt-4 dark:border-dark-600">
        <div class="mb-3 flex items-start justify-between gap-4">
          <div>
            <label class="input-label mb-0" for="bulk-edit-group-claude-code-enabled">
              {{ t('admin.groups.claudeCode.title') }}
            </label>
            <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.groups.claudeCode.tooltip') }}
            </p>
          </div>
          <input
            id="bulk-edit-group-claude-code-enabled"
            v-model="enabled.claudeCodeOnly"
            type="checkbox"
            class="rounded border-gray-300 text-primary-600 focus:ring-primary-500"
          />
        </div>
        <div :class="!enabled.claudeCodeOnly && 'pointer-events-none opacity-50'" class="flex items-center gap-3">
          <button
            type="button"
            :disabled="!enabled.claudeCodeOnly"
            :class="[
              'relative inline-flex h-6 w-11 items-center rounded-full transition-colors disabled:cursor-not-allowed disabled:opacity-50',
              form.claude_code_only ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
            ]"
            @click="form.claude_code_only = !form.claude_code_only"
          >
            <span
              :class="[
                'inline-block h-4 w-4 transform rounded-full bg-white shadow transition-transform',
                form.claude_code_only ? 'translate-x-6' : 'translate-x-1'
              ]"
            />
          </button>
          <span class="text-sm text-gray-500 dark:text-gray-400">
            {{ form.claude_code_only ? t('admin.groups.claudeCode.enabled') : t('admin.groups.claudeCode.disabled') }}
          </span>
        </div>

        <div class="border-t border-gray-100 pt-4 dark:border-dark-700">
          <div class="mb-3 flex items-start justify-between gap-4">
            <div>
              <label class="input-label mb-0" for="bulk-edit-group-fallback-enabled">
                {{ t('admin.groups.claudeCode.fallbackGroup') }}
              </label>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.groups.claudeCode.fallbackHint') }}
              </p>
            </div>
            <input
              id="bulk-edit-group-fallback-enabled"
              v-model="enabled.fallbackGroup"
              type="checkbox"
              class="rounded border-gray-300 text-primary-600 focus:ring-primary-500"
            />
          </div>
          <Select
            id="bulk-edit-group-fallback"
            v-model="form.fallback_group_id"
            :options="fallbackGroupOptions"
            :disabled="!enabled.fallbackGroup"
            :class="!enabled.fallbackGroup && 'pointer-events-none opacity-50'"
          />
          <p class="input-hint">{{ t('admin.groups.bulkEdit.nullClearsField') }}</p>
        </div>
      </section>

      <section v-if="singlePlatform === 'antigravity'" class="space-y-4 border-t border-gray-200 pt-4 dark:border-dark-600">
        <div class="mb-3 flex items-center justify-between">
          <label class="input-label mb-0" for="bulk-edit-group-antigravity-enabled">
            Antigravity
          </label>
          <input
            id="bulk-edit-group-antigravity-enabled"
            v-model="enabled.antigravity"
            type="checkbox"
            class="rounded border-gray-300 text-primary-600 focus:ring-primary-500"
          />
        </div>
        <div :class="!enabled.antigravity && 'pointer-events-none opacity-50'" class="space-y-5">
          <div>
            <label class="input-label">{{ t('admin.groups.supportedScopes.title') }}</label>
            <p class="mb-3 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.groups.supportedScopes.tooltip') }}
            </p>
            <div class="space-y-2">
              <label v-for="scope in supportedScopeOptions" :key="scope.value" class="flex cursor-pointer items-center gap-2 text-sm text-gray-700 dark:text-gray-300">
                <input
                  type="checkbox"
                  :checked="form.supported_model_scopes.includes(scope.value)"
                  class="h-4 w-4 rounded border-gray-300 text-primary-600 focus:ring-primary-500 dark:border-dark-600 dark:bg-dark-700"
                  @change="toggleScope(scope.value)"
                />
                <span>{{ scope.label }}</span>
              </label>
            </div>
            <p class="mt-2 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.groups.supportedScopes.hint') }}
            </p>
          </div>
          <div class="border-t border-gray-100 pt-4 dark:border-dark-700">
            <label class="input-label">{{ t('admin.groups.mcpXml.title') }}</label>
            <p class="mb-3 text-xs text-gray-500 dark:text-gray-400">
              {{ t('admin.groups.mcpXml.tooltip') }}
            </p>
            <div class="flex items-center gap-3">
              <button
                type="button"
                :disabled="!enabled.antigravity"
                :class="[
                  'relative inline-flex h-6 w-11 items-center rounded-full transition-colors disabled:cursor-not-allowed disabled:opacity-50',
                  form.mcp_xml_inject ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
                ]"
                @click="form.mcp_xml_inject = !form.mcp_xml_inject"
              >
                <span
                  :class="[
                    'inline-block h-4 w-4 transform rounded-full bg-white shadow transition-transform',
                    form.mcp_xml_inject ? 'translate-x-6' : 'translate-x-1'
                  ]"
                />
              </button>
              <span class="text-sm text-gray-500 dark:text-gray-400">
                {{ form.mcp_xml_inject ? t('admin.groups.mcpXml.enabled') : t('admin.groups.mcpXml.disabled') }}
              </span>
            </div>
          </div>
        </div>
      </section>

      <section v-if="singlePlatform === 'openai'" class="space-y-4 border-t border-gray-200 pt-4 dark:border-dark-600">
        <div class="mb-3 flex items-center justify-between">
          <label class="input-label mb-0" for="bulk-edit-group-openai-enabled">
            {{ t('admin.groups.openaiMessages.title') }}
          </label>
          <input
            id="bulk-edit-group-openai-enabled"
            v-model="enabled.openaiMessages"
            type="checkbox"
            class="rounded border-gray-300 text-primary-600 focus:ring-primary-500"
          />
        </div>
        <div v-if="enabled.openaiMessages" class="space-y-4">
          <div class="flex items-center justify-between gap-4">
            <div>
              <label class="text-sm text-gray-600 dark:text-gray-400">{{ t('admin.groups.openaiMessages.allowDispatch') }}</label>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.groups.openaiMessages.allowDispatchHint') }}
              </p>
            </div>
            <button
              id="bulk-edit-group-openai-allow-dispatch"
              type="button"
              :disabled="!enabled.openaiMessages"
              :class="[
                'relative inline-flex h-6 w-12 flex-shrink-0 rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out disabled:cursor-not-allowed disabled:opacity-50',
                form.allow_messages_dispatch ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
              ]"
              @click="form.allow_messages_dispatch = !form.allow_messages_dispatch"
            >
              <span
                :class="[
                  'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow ring-0 transition duration-200 ease-in-out',
                  form.allow_messages_dispatch ? 'translate-x-6' : 'translate-x-1'
                ]"
              />
            </button>
          </div>

          <div v-if="form.allow_messages_dispatch" class="space-y-5">
            <div class="relative overflow-hidden rounded-xl border border-gray-200 bg-white shadow-sm dark:border-dark-600 dark:bg-dark-800">
              <div class="border-b border-gray-100 bg-gray-50/80 px-4 py-3 dark:border-dark-700 dark:bg-dark-700/50">
              <div class="flex items-center gap-2">
                <div class="h-2 w-2 rounded-full bg-blue-500"></div>
                <label class="text-sm font-medium text-gray-900 dark:text-white">
                  {{ t('admin.groups.openaiMessages.familyMappingTitle') }}
                </label>
              </div>
              <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
                {{ t('admin.groups.openaiMessages.familyMappingHint') }}
              </p>
            </div>
            <div class="p-4">
              <div class="grid gap-4 md:grid-cols-3">
                <div>
                  <label class="input-label" for="bulk-edit-group-openai-opus-model">
                    {{ t('admin.groups.openaiMessages.opusModel') }}
                  </label>
                  <input
                    id="bulk-edit-group-openai-opus-model"
                    v-model="form.opus_mapped_model"
                    type="text"
                    class="input"
                    :placeholder="t('admin.groups.openaiMessages.opusModelPlaceholder')"
                  />
                </div>
                <div>
                  <label class="input-label" for="bulk-edit-group-openai-sonnet-model">
                    {{ t('admin.groups.openaiMessages.sonnetModel') }}
                  </label>
                  <input
                    id="bulk-edit-group-openai-sonnet-model"
                    v-model="form.sonnet_mapped_model"
                    type="text"
                    class="input"
                    :placeholder="t('admin.groups.openaiMessages.sonnetModelPlaceholder')"
                  />
                </div>
                <div>
                  <label class="input-label" for="bulk-edit-group-openai-haiku-model">
                    {{ t('admin.groups.openaiMessages.haikuModel') }}
                  </label>
                  <input
                    id="bulk-edit-group-openai-haiku-model"
                    v-model="form.haiku_mapped_model"
                    type="text"
                    class="input"
                    :placeholder="t('admin.groups.openaiMessages.haikuModelPlaceholder')"
                  />
                </div>
              </div>
            </div>
          </div>

          <div class="relative overflow-hidden rounded-xl border border-primary-200 bg-white shadow-sm dark:border-primary-900/50 dark:bg-dark-800">
            <div class="border-b border-primary-100 bg-primary-50/80 px-4 py-3 dark:border-primary-900/40 dark:bg-primary-900/20">
              <div class="flex items-start justify-between gap-3">
                <div>
                  <div class="flex items-center gap-2">
                    <div class="h-2 w-2 rounded-full bg-primary-500"></div>
                    <label class="text-sm font-medium text-primary-900 dark:text-primary-100">
                      {{ t('admin.groups.openaiMessages.exactMappingTitle') }}
                    </label>
                  </div>
                  <p class="mt-1 text-xs text-primary-600/90 dark:text-primary-400/90">
                    {{ t('admin.groups.openaiMessages.exactMappingHint') }}
                  </p>
                </div>
              </div>
            </div>
            <div class="bg-gray-50/30 p-4 dark:bg-dark-800/30">
              <div
                v-if="form.exact_model_mappings.length === 0"
                class="flex items-center justify-between gap-3 rounded-xl border-2 border-dashed border-primary-200 bg-white px-5 py-4 text-sm text-primary-700 transition-colors hover:border-primary-300 dark:border-primary-900/40 dark:bg-dark-800 dark:text-primary-300 dark:hover:border-primary-800"
              >
                <span>{{ t('admin.groups.openaiMessages.noExactMappings') }}</span>
                <button
                  type="button"
                  class="text-sm font-medium text-primary-600 transition-colors hover:text-primary-700 dark:text-primary-400 dark:hover:text-primary-300"
                  data-test="bulk-edit-openai-add-exact-mapping"
                  @click="addOpenAIExactMapping"
                >
                  {{ t('admin.groups.openaiMessages.addExactMapping') }}
                </button>
              </div>
              <div v-else class="space-y-3">
                <div
                  v-for="(mapping, index) in form.exact_model_mappings"
                  :key="getOpenAIExactMappingKey(mapping)"
                  class="group relative rounded-xl border border-gray-200 bg-white p-4 shadow-sm transition-all hover:border-primary-300 hover:shadow-md dark:border-dark-600 dark:bg-dark-700 dark:hover:border-primary-700"
                >
                  <div class="flex items-center gap-4">
                    <div class="grid flex-1 gap-4 md:grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)] md:items-start">
                      <div>
                        <label class="input-label">{{ t('admin.groups.openaiMessages.claudeModel') }}</label>
                        <input
                          v-model="mapping.claude_model"
                          type="text"
                          class="input bg-gray-50 focus:bg-white dark:bg-dark-800 dark:focus:bg-dark-900"
                          :data-test="`bulk-edit-openai-claude-model-${index}`"
                          :placeholder="t('admin.groups.openaiMessages.claudeModelPlaceholder')"
                        />
                      </div>
                      <div class="hidden text-primary-300 dark:text-primary-700 md:flex md:justify-center md:pt-7">
                        →
                      </div>
                      <div>
                        <label class="input-label">{{ t('admin.groups.openaiMessages.targetModel') }}</label>
                        <input
                          v-model="mapping.target_model"
                          type="text"
                          class="input bg-gray-50 focus:bg-white dark:bg-dark-800 dark:focus:bg-dark-900"
                          :data-test="`bulk-edit-openai-target-model-${index}`"
                          :placeholder="t('admin.groups.openaiMessages.targetModelPlaceholder')"
                        />
                      </div>
                    </div>
                    <button
                      type="button"
                      class="mt-6 flex h-9 w-9 items-center justify-center rounded-lg text-gray-400 transition-colors hover:bg-red-50 hover:text-red-500 dark:hover:bg-red-900/20 dark:hover:text-red-400"
                      :title="t('admin.groups.openaiMessages.removeExactMapping')"
                      @click="removeOpenAIExactMapping(index)"
                    >
                      ×
                    </button>
                  </div>
                </div>
                <button
                  type="button"
                  class="flex w-full items-center justify-center gap-2 rounded-xl border-2 border-dashed border-gray-300 bg-white py-3 text-sm font-medium text-gray-500 transition-all hover:border-primary-300 hover:bg-primary-50/50 hover:text-primary-600 dark:border-dark-600 dark:bg-dark-800 dark:text-gray-400 dark:hover:border-primary-800 dark:hover:bg-primary-900/20 dark:hover:text-primary-400"
                  data-test="bulk-edit-openai-add-exact-mapping"
                  @click="addOpenAIExactMapping"
                >
                  {{ t('admin.groups.openaiMessages.addExactMapping') }}
                </button>
              </div>
            </div>
          </div>
        </div>
        </div>
      </section>

      <section v-if="supportsAccountFilters" class="space-y-4 border-t border-gray-200 pt-4 dark:border-dark-600">
        <div class="mb-3 flex items-center justify-between">
          <label class="input-label mb-0" for="bulk-edit-group-account-filter-enabled">
            {{ t('admin.groups.bulkEdit.accountFilters') }}
          </label>
          <input
            id="bulk-edit-group-account-filter-enabled"
            v-model="enabled.accountFilters"
            type="checkbox"
            class="rounded border-gray-300 text-primary-600 focus:ring-primary-500"
          />
        </div>
        <div :class="!enabled.accountFilters && 'pointer-events-none opacity-50'" class="space-y-4">
          <div class="flex items-center justify-between gap-4">
            <div>
              <label class="text-sm text-gray-600 dark:text-gray-400">{{ t('admin.groups.bulkEdit.requireOauthOnly') }}</label>
              <p class="mt-0.5 text-xs text-gray-500 dark:text-gray-400">
                {{ form.require_oauth_only ? t('common.enabled') : t('common.disabled') }}
              </p>
            </div>
            <button
              type="button"
              :disabled="!enabled.accountFilters"
              :class="[
                'relative inline-flex h-6 w-12 flex-shrink-0 rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out disabled:cursor-not-allowed disabled:opacity-50',
                form.require_oauth_only ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
              ]"
              @click="form.require_oauth_only = !form.require_oauth_only"
            >
              <span
                :class="[
                  'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow ring-0 transition duration-200 ease-in-out',
                  form.require_oauth_only ? 'translate-x-6' : 'translate-x-1'
                ]"
              />
            </button>
          </div>
          <div class="flex items-center justify-between gap-4">
            <div>
              <label class="text-sm text-gray-600 dark:text-gray-400">{{ t('admin.groups.bulkEdit.requirePrivacySet') }}</label>
              <p class="mt-0.5 text-xs text-gray-500 dark:text-gray-400">
                {{ form.require_privacy_set ? t('common.enabled') : t('common.disabled') }}
              </p>
            </div>
            <button
              type="button"
              :disabled="!enabled.accountFilters"
              :class="[
                'relative inline-flex h-6 w-12 flex-shrink-0 rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out disabled:cursor-not-allowed disabled:opacity-50',
                form.require_privacy_set ? 'bg-primary-500' : 'bg-gray-300 dark:bg-dark-600'
              ]"
              @click="form.require_privacy_set = !form.require_privacy_set"
            >
              <span
                :class="[
                  'pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow ring-0 transition duration-200 ease-in-out',
                  form.require_privacy_set ? 'translate-x-6' : 'translate-x-1'
                ]"
              />
            </button>
          </div>
        </div>
      </section>

      <section v-if="supportsInvalidRequestFallback" class="border-t border-gray-200 pt-4 dark:border-dark-600">
        <div class="mb-3 flex items-center justify-between">
          <label class="input-label mb-0" for="bulk-edit-group-invalid-fallback-enabled">
            {{ t('admin.groups.invalidRequestFallback.title') }}
          </label>
          <input
            id="bulk-edit-group-invalid-fallback-enabled"
            v-model="enabled.invalidFallbackGroup"
            type="checkbox"
            class="rounded border-gray-300 text-primary-600 focus:ring-primary-500"
          />
        </div>
        <Select
          v-model="form.fallback_group_id_on_invalid_request"
          :options="invalidFallbackGroupOptions"
          :disabled="!enabled.invalidFallbackGroup"
          :class="!enabled.invalidFallbackGroup && 'pointer-events-none opacity-50'"
        />
        <p class="input-hint">{{ t('admin.groups.invalidRequestFallback.hint') }}</p>
      </section>
    </form>

    <template #footer>
      <div class="flex justify-end gap-3 pt-4">
        <button type="button" class="btn btn-secondary" @click="handleClose">
          {{ t('common.cancel') }}
        </button>
        <button
          type="submit"
          form="bulk-edit-group-form"
          class="btn btn-primary"
          :disabled="submitting || groupIds.length === 0 || (isMixedPlatform && !canSubmitMixedPlatformScope)"
        >
          {{ submitting ? t('admin.groups.bulkEdit.updating') : t('admin.groups.bulkEdit.submit') }}
        </button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { adminAPI } from '@/api/admin'
import { useAppStore } from '@/stores/app'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import GroupSelector from '@/components/common/GroupSelector.vue'
import type { BulkUpdateGroupPatch } from '@/api/admin/groups'
import type { AdminGroup } from '@/types'
import {
  createDefaultMessagesDispatchFormState,
  messagesDispatchConfigToFormState,
  messagesDispatchFormStateToConfig,
  resetMessagesDispatchFormState,
  type MessagesDispatchMappingRow,
} from '@/views/admin/groupsMessagesDispatch'

type GroupSummary = Pick<AdminGroup,
  'id' |
  'name' |
  'platform' |
  'subscription_type' |
  'status' |
  'claude_code_only' |
  'fallback_group_id_on_invalid_request' |
  'allow_messages_dispatch' |
  'messages_dispatch_model_config'
>

const props = withDefaults(defineProps<{
  show: boolean
  groupIds: number[]
  selectedGroups: GroupSummary[]
  allGroups?: AdminGroup[]
}>(), {
  allGroups: () => []
})

const emit = defineEmits<{
  (event: 'close'): void
  (event: 'updated'): void
}>()

const { t } = useI18n()
const appStore = useAppStore()
const submitting = ref(false)

const enabled = reactive({
  copyAccounts: false,
  rateMultiplier: false,
  rpmLimit: false,
  status: false,
  isExclusive: false,
  subscriptionLimits: false,
  usableGroups: false,
  imagePricing: false,
  accountFilters: false,
  claudeCodeOnly: false,
  fallbackGroup: false,
  invalidFallbackGroup: false,
  antigravity: false,
  openaiMessages: false,
})

const openaiMessagesDefaults = createDefaultMessagesDispatchFormState()

const form = reactive({
  copy_accounts_from_group_ids: [] as number[],
  usable_group_ids: [] as number[],
  include_self: false,
  rate_multiplier: 1,
  rpm_limit: 0,
  status: 'active' as 'active' | 'inactive',
  is_exclusive: false,
  daily_limit_usd: null as number | string | null,
  weekly_limit_usd: null as number | string | null,
  monthly_limit_usd: null as number | string | null,
  allow_image_generation: true,
  image_rate_independent: false,
  image_rate_multiplier: 1 as number | string,
  image_price_1k: null as number | string | null,
  image_price_2k: null as number | string | null,
  image_price_4k: null as number | string | null,
  require_oauth_only: false,
  require_privacy_set: false,
  claude_code_only: false,
  fallback_group_id: null as number | null,
  fallback_group_id_on_invalid_request: null as number | null,
  mcp_xml_inject: true,
  supported_model_scopes: ['claude', 'gemini_text', 'gemini_image'],
  allow_messages_dispatch: openaiMessagesDefaults.allow_messages_dispatch,
  opus_mapped_model: openaiMessagesDefaults.opus_mapped_model,
  sonnet_mapped_model: openaiMessagesDefaults.sonnet_mapped_model,
  haiku_mapped_model: openaiMessagesDefaults.haiku_mapped_model,
  exact_model_mappings: [] as MessagesDispatchMappingRow[],
})

const selectedPlatforms = computed(() => [...new Set(props.selectedGroups.map((group) => group.platform).filter(Boolean))])
const isMixedPlatform = computed(() => selectedPlatforms.value.length > 1)
const singlePlatform = computed(() => selectedPlatforms.value.length === 1 ? selectedPlatforms.value[0] : '')
const allSubscriptionGroups = computed(() => props.selectedGroups.length > 0 && props.selectedGroups.every((group) => group.subscription_type === 'subscription'))
const allStandardGroups = computed(() => props.selectedGroups.length > 0 && props.selectedGroups.every((group) => group.subscription_type !== 'subscription'))
const supportsImagePricing = computed(() => ['openai', 'gemini', 'antigravity'].includes(singlePlatform.value))
const supportsAccountFilters = computed(() => ['openai', 'antigravity', 'anthropic', 'gemini', 'kiro'].includes(singlePlatform.value))
const supportsInvalidRequestFallback = computed(() => ['anthropic', 'antigravity'].includes(singlePlatform.value) && allStandardGroups.value)

const statusOptions = computed(() => [
  { value: 'active', label: t('admin.accounts.status.active') },
  { value: 'inactive', label: t('admin.accounts.status.inactive') },
])

const selectedGroupIdSet = computed(() => new Set(props.groupIds))
const noCommonUsablePlatform = computed(() => selectedPlatforms.value.filter(platform => platform !== 'composite').length > 1)
const usableGroupOptions = computed(() => props.allGroups.filter(group =>
  group.status === 'active' && group.subscription_type === 'standard' &&
  !selectedGroupIdSet.value.has(group.id) &&
  props.selectedGroups.every(source => source.platform === 'composite' || source.platform === group.platform)
))
const canSubmitMixedPlatformScope = computed(() => allSubscriptionGroups.value && enabled.usableGroups &&
  Object.entries(enabled).every(([field, value]) => field === 'usableGroups' || !value)
)
const copyAccountsGroupOptions = computed(() => {
  if (!singlePlatform.value) return []
  return props.allGroups
    .filter((group) => group.platform === singlePlatform.value && (group.account_count || 0) > 0 && !selectedGroupIdSet.value.has(group.id))
    .map((group) => ({ value: group.id, label: `${group.name} (${group.account_count || 0} 个账号)` }))
})
const fallbackGroupOptions = computed(() => [
  { value: null, label: t('admin.groups.claudeCode.noFallback') },
  ...props.allGroups
    .filter((group) => group.platform === 'anthropic' && !group.claude_code_only && group.status === 'active' && !selectedGroupIdSet.value.has(group.id))
    .map((group) => ({ value: group.id, label: group.name }))
])

const invalidFallbackGroupOptions = computed(() => [
  { value: null, label: t('admin.groups.invalidRequestFallback.noFallback') },
  ...props.allGroups
    .filter((group) => group.platform === 'anthropic' && group.status === 'active' && group.subscription_type !== 'subscription' && group.fallback_group_id_on_invalid_request == null && !selectedGroupIdSet.value.has(group.id))
    .map((group) => ({ value: group.id, label: group.name }))
])

const supportedScopeOptions = computed(() => [
  { value: 'claude', label: t('admin.groups.supportedScopes.claude') },
  { value: 'gemini_text', label: t('admin.groups.supportedScopes.geminiText') },
  { value: 'gemini_image', label: t('admin.groups.supportedScopes.geminiImage') },
])

const resetForm = () => {
  Object.assign(enabled, {
    copyAccounts: false,
    rateMultiplier: false,
    rpmLimit: false,
    status: false,
    isExclusive: false,
    subscriptionLimits: false,
    usableGroups: false,
    imagePricing: false,
    accountFilters: false,
    claudeCodeOnly: false,
    fallbackGroup: false,
    invalidFallbackGroup: false,
    antigravity: false,
    openaiMessages: false,
  })
  Object.assign(form, {
    copy_accounts_from_group_ids: [],
    usable_group_ids: [],
    include_self: false,
    rate_multiplier: 1,
    rpm_limit: 0,
    status: 'active',
    is_exclusive: false,
    daily_limit_usd: null,
    weekly_limit_usd: null,
    monthly_limit_usd: null,
    allow_image_generation: true,
    image_rate_independent: false,
    image_rate_multiplier: 1,
    image_price_1k: null,
    image_price_2k: null,
    image_price_4k: null,
    require_oauth_only: false,
    require_privacy_set: false,
    claude_code_only: false,
    fallback_group_id: null,
    fallback_group_id_on_invalid_request: null,
    mcp_xml_inject: true,
    supported_model_scopes: ['claude', 'gemini_text', 'gemini_image'],
  })
  resetMessagesDispatchFormState(form)
}

const normalizeOptionalNumber = (value: number | string | null | undefined) => {
  if (value === null || value === undefined || value === '') return null
  const parsed = Number(value)
  return Number.isFinite(parsed) && parsed >= 0 ? parsed : null
}

const normalizeImageRateMultiplier = (value: number | string | null | undefined) => {
  if (value === null || value === undefined || value === '') return 1
  const parsed = Number(value)
  return Number.isFinite(parsed) && parsed >= 0 ? parsed : 1
}

const imagePricingTiers = [
  { key: 'image_price_1k', label: '1K' },
  { key: 'image_price_2k', label: '2K' },
  { key: 'image_price_4k', label: '4K' },
] as const

const normalizePreviewNumber = (value: number | string | null | undefined, fallback = 0) => {
  if (value === null || value === undefined || value === '') return fallback
  const parsed = Number(value)
  return Number.isFinite(parsed) && parsed >= 0 ? parsed : fallback
}

const formatImagePricePreview = (value: number | string | null | undefined) => {
  if (value === null || value === undefined || value === '') {
    return t('admin.groups.imagePricing.notConfigured')
  }
  const price = Number(value)
  if (!Number.isFinite(price) || price < 0) {
    return t('admin.groups.imagePricing.notConfigured')
  }
  return `$${price.toFixed(6).replace(/0+$/, '').replace(/\.$/, '')}`
}

const bulkImageFinalPricePreview = computed(() => {
  const multiplier = form.image_rate_independent
    ? normalizePreviewNumber(form.image_rate_multiplier, 1)
    : normalizePreviewNumber(form.rate_multiplier, 1)

  return imagePricingTiers.map((tier) => {
    const basePrice = normalizePreviewNumber(form[tier.key])
    return {
      label: tier.label,
      value: basePrice > 0
        ? formatImagePricePreview(basePrice * multiplier)
        : t('admin.groups.imagePricing.notConfigured'),
    }
  })
})

const removeCopyAccountsSource = (groupId: number) => {
  form.copy_accounts_from_group_ids = form.copy_accounts_from_group_ids.filter((id) => id !== groupId)
}

const handleCopyAccountsSelect = (event: Event) => {
  const select = event.target as HTMLSelectElement
  const groupId = Number(select.value)
  if (groupId && !form.copy_accounts_from_group_ids.includes(groupId)) {
    form.copy_accounts_from_group_ids.push(groupId)
  }
  select.value = ''
}

const openAIExactMappingKeys = new WeakMap<MessagesDispatchMappingRow, string>()
let openAIExactMappingKeySequence = 0

const getOpenAIExactMappingKey = (mapping: MessagesDispatchMappingRow) => {
  const existingKey = openAIExactMappingKeys.get(mapping)
  if (existingKey) return existingKey
  const key = `openai-exact-mapping-${openAIExactMappingKeySequence++}`
  openAIExactMappingKeys.set(mapping, key)
  return key
}

const addOpenAIExactMapping = () => {
  form.exact_model_mappings.push({ claude_model: '', target_model: '' })
}

const removeOpenAIExactMapping = (index: number) => {
  form.exact_model_mappings.splice(index, 1)
}

const prefillOpenAIMessagesForm = () => {
  if (singlePlatform.value !== 'openai') return

  const openaiGroups = props.selectedGroups.filter((group) => group.platform === 'openai')
  if (openaiGroups.length === 0) return

  const firstConfig = messagesDispatchConfigToFormState(openaiGroups[0].messages_dispatch_model_config)
  form.allow_messages_dispatch = openaiGroups[0].allow_messages_dispatch ?? firstConfig.allow_messages_dispatch
  form.opus_mapped_model = firstConfig.opus_mapped_model
  form.sonnet_mapped_model = firstConfig.sonnet_mapped_model
  form.haiku_mapped_model = firstConfig.haiku_mapped_model

  const exactMappings = new Map<string, string>()
  for (const group of openaiGroups) {
    for (const [claudeModel, targetModel] of Object.entries(group.messages_dispatch_model_config?.exact_model_mappings || {})) {
      const trimmedClaudeModel = claudeModel.trim()
      const trimmedTargetModel = targetModel.trim()
      if (trimmedClaudeModel && trimmedTargetModel) {
        exactMappings.set(trimmedClaudeModel, trimmedTargetModel)
      }
    }
  }

  form.exact_model_mappings = [...exactMappings.entries()]
    .sort(([left], [right]) => left.localeCompare(right))
    .map(([claude_model, target_model]) => ({ claude_model, target_model }))
}

const buildPayload = () => {
  const fieldMask: string[] = []
  const patch: BulkUpdateGroupPatch = {}

  if (enabled.copyAccounts) {
    fieldMask.push('copy_accounts_from_group_ids')
    patch.copy_accounts_from_group_ids = [...form.copy_accounts_from_group_ids]
  }
  if (enabled.rateMultiplier) {
    fieldMask.push('rate_multiplier')
    patch.rate_multiplier = Number(form.rate_multiplier)
  }
  if (enabled.rpmLimit) {
    fieldMask.push('rpm_limit')
    patch.rpm_limit = Number(form.rpm_limit) || 0
  }
  if (enabled.status) {
    fieldMask.push('status')
    patch.status = form.status
  }
  if (enabled.isExclusive && allStandardGroups.value) {
    fieldMask.push('is_exclusive')
    patch.is_exclusive = form.is_exclusive
  }
  if (enabled.usableGroups && allSubscriptionGroups.value) {
    fieldMask.push('usable_group_ids')
    patch.usable_group_ids = [...form.usable_group_ids]
  }
  if (enabled.subscriptionLimits && allSubscriptionGroups.value) {
    fieldMask.push('daily_limit_usd', 'weekly_limit_usd', 'monthly_limit_usd')
    patch.daily_limit_usd = normalizeOptionalNumber(form.daily_limit_usd)
    patch.weekly_limit_usd = normalizeOptionalNumber(form.weekly_limit_usd)
    patch.monthly_limit_usd = normalizeOptionalNumber(form.monthly_limit_usd)
  }
  if (enabled.imagePricing && supportsImagePricing.value) {
    fieldMask.push(
      'allow_image_generation',
      'image_rate_independent',
      'image_rate_multiplier',
      'image_price_1k',
      'image_price_2k',
      'image_price_4k'
    )
    patch.allow_image_generation = form.allow_image_generation
    patch.image_rate_independent = form.image_rate_independent
    patch.image_rate_multiplier = normalizeImageRateMultiplier(form.image_rate_multiplier)
    patch.image_price_1k = normalizeOptionalNumber(form.image_price_1k)
    patch.image_price_2k = normalizeOptionalNumber(form.image_price_2k)
    patch.image_price_4k = normalizeOptionalNumber(form.image_price_4k)
  }
  if (enabled.accountFilters && supportsAccountFilters.value) {
    fieldMask.push('require_oauth_only', 'require_privacy_set')
    patch.require_oauth_only = form.require_oauth_only
    patch.require_privacy_set = form.require_privacy_set
  }
  if (enabled.claudeCodeOnly && singlePlatform.value === 'anthropic') {
    fieldMask.push('claude_code_only')
    patch.claude_code_only = form.claude_code_only
  }
  if (enabled.fallbackGroup && singlePlatform.value === 'anthropic') {
    fieldMask.push('fallback_group_id')
    patch.fallback_group_id = form.fallback_group_id
  }
  if (enabled.invalidFallbackGroup && supportsInvalidRequestFallback.value) {
    fieldMask.push('fallback_group_id_on_invalid_request')
    patch.fallback_group_id_on_invalid_request = form.fallback_group_id_on_invalid_request
  }
  if (enabled.antigravity && singlePlatform.value === 'antigravity') {
    fieldMask.push('mcp_xml_inject', 'supported_model_scopes')
    patch.mcp_xml_inject = form.mcp_xml_inject
    patch.supported_model_scopes = [...form.supported_model_scopes]
  }
  if (enabled.openaiMessages && singlePlatform.value === 'openai') {
    fieldMask.push('allow_messages_dispatch', 'messages_dispatch_model_config')
    patch.allow_messages_dispatch = form.allow_messages_dispatch
    patch.messages_dispatch_model_config = messagesDispatchFormStateToConfig(form)
  }

  return { fieldMask, patch }
}

const handleSubmit = async () => {
  if (props.groupIds.length === 0) {
    appStore.showError(t('admin.groups.bulkEdit.noSelection'))
    return
  }
  if (isMixedPlatform.value && !canSubmitMixedPlatformScope.value) {
    appStore.showError(t(allSubscriptionGroups.value ? 'admin.groups.usableGroups.scopeOnlyHint' : 'admin.groups.bulkEdit.mixedPlatformWarning'))
    return
  }
  if (enabled.usableGroups && allSubscriptionGroups.value &&
    form.usable_group_ids.some(id => !usableGroupOptions.value.some(group => group.id === id))) {
    appStore.showError(t('admin.groups.usableGroups.removeUnavailable'))
    return
  }
  if (enabled.copyAccounts && form.copy_accounts_from_group_ids.length === 0) {
    appStore.showError(t('admin.groups.bulkEdit.copyAccountsRequired'))
    return
  }

  const { fieldMask, patch } = buildPayload()
  if (fieldMask.length === 0) {
    appStore.showError(t('admin.groups.bulkEdit.noFieldsSelected'))
    return
  }

  submitting.value = true
  try {
    let success = 0
    let failed = 0
    if (enabled.usableGroups && allSubscriptionGroups.value && form.include_self) {
      const results = await Promise.allSettled(props.groupIds.map(id =>
        adminAPI.groups.bulkUpdate([id], fieldMask, { ...patch, usable_group_ids: [id, ...form.usable_group_ids] })
      ))
      for (const result of results) {
        if (result.status === 'fulfilled') {
          success += result.value.success || 0
          failed += result.value.failed || 0
        } else {
          failed += 1
        }
      }
    } else {
      const result = await adminAPI.groups.bulkUpdate(props.groupIds, fieldMask, patch)
      success = result.success || 0
      failed = result.failed || 0
    }
    if (success > 0 && failed === 0) {
      appStore.showSuccess(t('admin.groups.bulkEdit.success', { count: success }))
    } else if (success > 0) {
      appStore.showError(t('admin.groups.bulkEdit.partialSuccess', { success, failed }))
    } else {
      appStore.showError(t('admin.groups.bulkEdit.failed'))
    }
    if (success > 0) {
      emit('updated')
      handleClose()
    }
  } catch (error: any) {
    appStore.showError(error?.response?.data?.detail || error?.message || t('admin.groups.bulkEdit.failed'))
  } finally {
    submitting.value = false
  }
}

const handleClose = () => {
  emit('close')
}

const toggleScope = (scope: string) => {
  const index = form.supported_model_scopes.indexOf(scope)
  if (index === -1) {
    form.supported_model_scopes.push(scope)
  } else {
    form.supported_model_scopes.splice(index, 1)
  }
}

watch(
  () => props.show,
  (show) => {
    if (show) {
      prefillOpenAIMessagesForm()
    } else {
      resetForm()
    }
  },
  { immediate: true }
)
</script>
