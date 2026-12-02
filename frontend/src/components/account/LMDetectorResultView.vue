<script setup lang="ts">
import IntelligenceResultView from './IntelligenceResultView.vue'
import type { LMDetectorResult } from '@/types'
defineProps<{ result: LMDetectorResult; compact?: boolean }>()
</script>
<template><IntelligenceResultView :result="result" :compact="compact" /></template>
