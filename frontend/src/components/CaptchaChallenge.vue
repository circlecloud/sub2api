<template>
  <TurnstileWidget
    v-if="provider === 'turnstile'"
    ref="turnstileRef"
    :site-key="turnstileSiteKey"
    @verify="handleVerify"
    @expire="handleExpire"
    @error="handleError"
  />
  <TencentCaptchaGate
    v-else-if="provider === 'tencent'"
    ref="tencentRef"
    :app-id="tencentAppId"
    :region="tencentRegion"
  />
  <AliyunCaptchaWidget
    v-else-if="provider === 'aliyun'"
    ref="aliyunRef"
    :scene-id="aliyunSceneId"
    :prefix="aliyunPrefix"
    :region="aliyunRegion === 'sgp' ? 'sgp' : 'cn'"
    @verify="handleVerify"
    @expire="handleExpire"
    @error="handleError"
  />
  <GeetestWidget
    v-else-if="provider === 'geetest'"
    ref="geetestRef"
    :captcha-id="geetestCaptchaId"
    :mode="geetestPopupOnSubmit ? 'bind' : 'float'"
    :bind-element="geetestBindElement"
    @verify="handleVerify"
    @expire="handleExpire"
    @error="handleError"
  />
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import TurnstileWidget from '@/components/TurnstileWidget.vue'
import TencentCaptchaGate from '@/components/TencentCaptchaGate.vue'
import AliyunCaptchaWidget from '@/components/AliyunCaptchaWidget.vue'
import GeetestWidget from '@/components/GeetestWidget.vue'

export type CaptchaProvider = 'turnstile' | 'tencent' | 'aliyun' | 'geetest'

export interface ActionCaptchaResult {
  provider: CaptchaProvider
  token: string
  randstr: string
}

const props = withDefaults(
  defineProps<{
    turnstileEnabled: boolean
    turnstileSiteKey: string
    tencentEnabled?: boolean
    tencentAppId?: string
    tencentRegion?: string
    aliyunEnabled?: boolean
    aliyunSceneId?: string
    aliyunPrefix?: string
    aliyunRegion?: string
    geetestEnabled?: boolean
    geetestCaptchaId?: string
    geetestPopupOnSubmit?: boolean
    geetestBindElement?: string
  }>(),
  {
    tencentEnabled: false,
    tencentAppId: '',
    tencentRegion: 'cn',
    aliyunEnabled: false,
    aliyunSceneId: '',
    aliyunPrefix: '',
    aliyunRegion: 'cn',
    geetestEnabled: false,
    geetestCaptchaId: '',
    geetestPopupOnSubmit: false,
    geetestBindElement: ''
  }
)

const emit = defineEmits<{
  verify: [tokenOrTicket: string, randstr: string]
  expire: []
  error: []
}>()

const provider = computed<CaptchaProvider | null>(() => {
  if (props.geetestEnabled && props.geetestCaptchaId) return 'geetest'
  if (props.tencentEnabled && props.tencentAppId) return 'tencent'
  if (props.aliyunEnabled && props.aliyunSceneId && props.aliyunPrefix) return 'aliyun'
  if (props.turnstileEnabled && props.turnstileSiteKey) return 'turnstile'
  return null
})

const turnstileRef = ref<InstanceType<typeof TurnstileWidget> | null>(null)
const tencentRef = ref<InstanceType<typeof TencentCaptchaGate> | null>(null)
const aliyunRef = ref<InstanceType<typeof AliyunCaptchaWidget> | null>(null)
const geetestRef = ref<InstanceType<typeof GeetestWidget> | null>(null)
const currentToken = ref('')
const currentRandstr = ref('')
let geetestResolver: ((result: ActionCaptchaResult | null) => void) | null = null

function handleVerify(token: string, randstr = ''): void {
  currentToken.value = token
  currentRandstr.value = randstr
  emit('verify', token, randstr)
  if (provider.value === 'geetest' && geetestResolver) {
    geetestResolver({ provider: 'geetest', token, randstr: '' })
    geetestResolver = null
  }
}

function handleExpire(): void {
  currentToken.value = ''
  currentRandstr.value = ''
  geetestResolver?.(null)
  geetestResolver = null
  emit('expire')
}

function handleError(): void {
  currentToken.value = ''
  currentRandstr.value = ''
  geetestResolver?.(null)
  geetestResolver = null
  emit('error')
}

function reset(): void {
  currentToken.value = ''
  currentRandstr.value = ''
  geetestResolver?.(null)
  geetestResolver = null
  turnstileRef.value?.reset()
  tencentRef.value?.reset()
  aliyunRef.value?.reset()
  geetestRef.value?.reset()
}

function showCaptcha(): boolean {
  return provider.value === 'geetest' && geetestRef.value?.showCaptcha() === true
}

async function verifyAction(): Promise<ActionCaptchaResult | null> {
  const activeProvider = provider.value
  if (!activeProvider) return null

  if (activeProvider === 'tencent') {
    try {
      const proof = (await tencentRef.value?.verify()) ?? null
      return proof
        ? { provider: activeProvider, token: proof.ticket, randstr: proof.randstr }
        : null
    } catch {
      emit('error')
      return null
    }
  }

  if (activeProvider === 'aliyun') {
    try {
      const token = (await aliyunRef.value?.verify()) ?? null
      return token ? { provider: activeProvider, token, randstr: '' } : null
    } catch {
      emit('error')
      return null
    }
  }

  if (currentToken.value) {
    return {
      provider: activeProvider,
      token: currentToken.value,
      randstr: currentRandstr.value
    }
  }

  if (activeProvider === 'geetest' && props.geetestPopupOnSubmit) {
    return new Promise((resolve) => {
      geetestResolver?.(null)
      geetestResolver = resolve
      if (!showCaptcha()) {
        geetestResolver = null
        resolve(null)
      }
    })
  }

  return null
}

defineExpose({ provider, reset, showCaptcha, verifyAction })
</script>
