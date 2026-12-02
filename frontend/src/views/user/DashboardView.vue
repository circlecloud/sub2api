<template>
  <AppLayout>
    <div class="space-y-6">
      <div v-if="initialLoading" class="flex items-center justify-center py-12">
        <LoadingSpinner />
      </div>
      <template v-else>
        <div v-if="loading && !stats" class="flex items-center justify-center py-12">
          <LoadingSpinner />
        </div>
        <UserDashboardStats
          v-if="stats"
          :stats="stats"
          :balance="user?.balance || 0"
          :is-simple="authStore.isSimpleMode"
          :platform-quotas="platformQuotas"
        />
        <UserDashboardActivityHeatmap
          :data="activityData"
          :loading="loadingActivity"
          :error="activityError"
        />
        <template v-if="stats">
          <UserDashboardCharts
            v-model:startDate="startDate"
            v-model:endDate="endDate"
            v-model:granularity="granularity"
            :loading="loadingCharts"
            :trend="trendData"
            :models="modelStats"
            @dateRangeChange="loadCharts"
            @granularityChange="loadCharts"
            @refresh="refreshAll"
          />
          <div class="grid grid-cols-1 gap-6 lg:grid-cols-3">
            <div class="lg:col-span-2">
              <UserDashboardRecentUsage :data="recentUsage" :loading="loadingUsage" />
            </div>
            <div class="lg:col-span-1"><UserDashboardQuickActions /></div>
          </div>
        </template>
      </template>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'

import {
  usageAPI,
  type DashboardActivityResponse,
  type UserDashboardStats as UserStatsType,
} from '@/api/usage'
import { getMyPlatformQuotas } from '@/api/user'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import AppLayout from '@/components/layout/AppLayout.vue'
import UserDashboardActivityHeatmap from '@/components/user/dashboard/UserDashboardActivityHeatmap.vue'
import UserDashboardCharts from '@/components/user/dashboard/UserDashboardCharts.vue'
import UserDashboardQuickActions from '@/components/user/dashboard/UserDashboardQuickActions.vue'
import UserDashboardRecentUsage from '@/components/user/dashboard/UserDashboardRecentUsage.vue'
import UserDashboardStats from '@/components/user/dashboard/UserDashboardStats.vue'
import { useAuthStore } from '@/stores/auth'
import type { ModelStat, PlatformQuotaItem, TrendDataPoint, UsageLog } from '@/types'
import { formatDateLocalInput } from '@/utils/format'

const { t } = useI18n()
const authStore = useAuthStore()
const user = computed(() => authStore.user)
const stats = ref<UserStatsType | null>(null)
const activityData = ref<DashboardActivityResponse | null>(null)
const initialLoading = ref(true)
const loading = ref(false)
const loadingActivity = ref(false)
const activityError = ref('')
const loadingUsage = ref(false)
const loadingCharts = ref(false)
const trendData = ref<TrendDataPoint[]>([])
const modelStats = ref<ModelStat[]>([])
const recentUsage = ref<UsageLog[]>([])
const platformQuotas = ref<PlatformQuotaItem[] | null>(null)

const startDate = ref(formatDateLocalInput(new Date(Date.now() - 6 * 86_400_000)))
const endDate = ref(formatDateLocalInput(new Date()))
const granularity = ref('day')

const loadStats = async () => {
  loading.value = true
  try {
    await authStore.refreshUser()
    stats.value = await usageAPI.getDashboardStats()
  } catch (error) {
    console.error('Failed to load dashboard stats:', error)
  } finally {
    loading.value = false
  }
}

const loadActivity = async () => {
  loadingActivity.value = true
  activityError.value = ''
  try {
    activityData.value = await usageAPI.getDashboardActivity()
  } catch (error) {
    activityError.value = t('dashboard.activity.loadFailed')
    console.error('Failed to load dashboard activity:', error)
  } finally {
    loadingActivity.value = false
  }
}

const loadCharts = async () => {
  loadingCharts.value = true
  try {
    const response = await Promise.allSettled([
      usageAPI.getDashboardTrend({
        start_date: startDate.value,
        end_date: endDate.value,
        granularity: granularity.value as 'day' | 'hour',
      }),
      usageAPI.getDashboardModels({
        start_date: startDate.value,
        end_date: endDate.value,
      }),
    ])
    if (response[0].status === 'rejected') throw response[0].reason
    if (response[1].status === 'rejected') throw response[1].reason
    trendData.value = response[0].value.trend || []
    modelStats.value = response[1].value.models || []
  } catch (error) {
    console.error('Failed to load charts:', error)
  } finally {
    loadingCharts.value = false
  }
}

const loadRecent = async () => {
  loadingUsage.value = true
  try {
    const response = await usageAPI.getByDateRange(startDate.value, endDate.value)
    recentUsage.value = response.items.slice(0, 5)
  } catch (error) {
    console.error('Failed to load recent usage:', error)
  } finally {
    loadingUsage.value = false
  }
}

const loadPlatformQuotas = async () => {
  try {
    const data = await getMyPlatformQuotas()
    platformQuotas.value = data.platform_quotas ?? []
  } catch (error) {
    console.warn('Failed to load platform quotas:', error)
    platformQuotas.value = []
  }
}

const refreshAll = async () => {
  await Promise.allSettled([loadStats(), loadCharts(), loadRecent(), loadPlatformQuotas()])
}

onMounted(async () => {
  try {
    await Promise.allSettled([refreshAll(), loadActivity()])
  } finally {
    initialLoading.value = false
  }
})
</script>
