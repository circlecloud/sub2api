<script setup lang="ts">
import AccountIntelligenceTestModal from './AccountIntelligenceTestModal.vue'
import type { Account, LMDetectorResult } from '@/types'
defineProps<{ show: boolean; account: Account | null; requestModel: string; upstreamModel?: string; selectedRound?: LMDetectorResult }>()
const emit = defineEmits<{ close: []; refresh: [id: number]; terminal: [account?: Account] }>()
</script>
<template><AccountIntelligenceTestModal :show="show" :account="account" :request-model="requestModel" :upstream-model="upstreamModel" :selected-round="selectedRound" @close="emit('close')" @refresh="emit('refresh', $event)" @terminal="(_id, updated) => emit('terminal', updated)" /></template>
