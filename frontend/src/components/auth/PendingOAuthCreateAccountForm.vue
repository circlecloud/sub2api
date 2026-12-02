<template>
  <form class="space-y-3" @submit.prevent="handleSubmit">
    <input
      v-model="email"
      :data-testid="`${testIdPrefix}-create-account-email`"
      type="email"
      class="input w-full"
      :placeholder="t('auth.emailPlaceholder')"
      :disabled="isSubmitting || isSendingCode"
    />
    <input
      v-model="password"
      :data-testid="`${testIdPrefix}-create-account-password`"
      type="password"
      class="input w-full"
      :placeholder="t('auth.passwordPlaceholder')"
      :disabled="isSubmitting"
    />
    <div v-if="captchaEnabled" class="space-y-2">
      <CaptchaChallenge
        ref="captchaRef"
        :turnstile-enabled="turnstileEnabled"
        :turnstile-site-key="turnstileSiteKey"
        :tencent-enabled="tencentCaptchaEnabled"
        :tencent-app-id="tencentCaptchaAppId"
        :tencent-region="tencentCaptchaRegion"
        :aliyun-enabled="aliyunCaptchaEnabled"
        :aliyun-scene-id="aliyunCaptchaSceneId"
        :aliyun-prefix="aliyunCaptchaPrefix"
        :aliyun-region="aliyunCaptchaRegion"
        :geetest-enabled="geetestEnabled"
        :geetest-captcha-id="geetestCaptchaId"
        :geetest-popup-on-submit="geetestPopupOnSubmit"
        :geetest-bind-element="`#${createAccountSubmitButtonId}`"
        @verify="onCaptchaVerify"
        @expire="onCaptchaExpire"
        @error="onCaptchaError"
      />
    </div>
    <!--
      第三方首登建号时后端无条件校验本地邮箱验证码（VerifyOAuthEmailCode 有意独立于
      全局 email_verify_enabled 开关，防止把他人邮箱绑进新账号），发码端点同样不看该开关。
      因此这里不能按全局开关隐藏发码入口，否则关闭邮箱验证后用户无法完成建号。
    -->
    <div class="flex gap-3">
      <input
        v-model="verifyCode"
        :data-testid="`${testIdPrefix}-create-account-verify-code`"
        type="text"
        inputmode="numeric"
        maxlength="6"
        class="input min-w-0 flex-1"
        placeholder="123456"
        :disabled="isSubmitting"
      />
      <button
        :id="sendCodeButtonId"
        :data-testid="`${testIdPrefix}-create-account-send-code`"
        type="button"
        class="btn btn-secondary shrink-0"
        :disabled="sendCodeButtonDisabled"
        @click="handleSendCode"
      >
        {{
          isSendingCode
            ? t('auth.sendingCode')
            : countdown > 0
              ? t('auth.resendCountdown', { countdown })
              : t('auth.sendCode')
        }}
      </button>
    </div>
    <p v-if="sendCodeSuccess" class="text-sm text-green-600 dark:text-green-400">
      {{ t('auth.codeSentSuccess') }}
    </p>
    <p v-else class="text-xs text-gray-500 dark:text-dark-400">
      {{ t('auth.verificationCodeHint') }}
    </p>
    <input
      v-if="invitationCodeEnabled"
      v-model="invitationCode"
      :data-testid="`${testIdPrefix}-create-account-invitation-code`"
      type="text"
      class="input w-full"
      :placeholder="t('auth.invitationCodePlaceholder')"
      :disabled="isSubmitting"
    />
    <button
      :id="createAccountSubmitButtonId"
      :data-testid="`${testIdPrefix}-create-account-submit`"
      type="button"
      class="btn btn-primary w-full"
      :disabled="isSubmitting || !email.trim() || password.length < 6 || (invitationCodeEnabled && !invitationCode.trim()) || captchaTokenRequiredBeforeAction"
      @click="handleSubmit"
    >
      {{ isSubmitting ? t('common.processing') : t('auth.createAccount') }}
    </button>
    <button
      type="button"
      class="btn btn-secondary w-full"
      :disabled="isSubmitting"
      @click="emitSwitchToBind"
    >
      {{ t('auth.alreadyHaveAccount') }}
    </button>
  </form>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import CaptchaChallenge from '@/components/CaptchaChallenge.vue'
import { getPublicSettings, sendPendingOAuthVerifyCode } from '@/api/auth'
import { useAppStore } from '@/stores'

export type PendingOAuthCreateAccountPayload = {
  email: string
  password: string
  verifyCode: string
  captchaToken?: string
  turnstileToken?: string
  tencentCaptchaTicket?: string
  tencentCaptchaRandstr?: string
  invitationCode?: string
}

const props = defineProps<{
  initialEmail: string
  testIdPrefix: string
  isSubmitting: boolean
  errorMessage?: string
}>()

const emit = defineEmits<{
  submit: [payload: PendingOAuthCreateAccountPayload]
  switchToBind: [email: string]
}>()

const { t } = useI18n()
const appStore = useAppStore()

const email = ref('')
const password = ref('')
const verifyCode = ref('')
const invitationCode = ref('')
const isSendingCode = ref(false)
const sendCodeError = ref('')
const sendCodeSuccess = ref(false)
const countdown = ref(0)
const invitationCodeEnabled = ref(false)
const turnstileEnabled = ref(false)
const turnstileSiteKey = ref('')
const tencentCaptchaEnabled = ref(false)
const tencentCaptchaAppId = ref('')
const tencentCaptchaRegion = ref('cn')
const aliyunCaptchaEnabled = ref(false)
const aliyunCaptchaSceneId = ref('')
const aliyunCaptchaPrefix = ref('')
const aliyunCaptchaRegion = ref('cn')
const geetestEnabled = ref(false)
const geetestCaptchaId = ref('')
const geetestPopupOnSubmit = ref(false)

type CaptchaProvider = 'turnstile' | 'tencent' | 'aliyun' | 'geetest'
const captchaProvider = computed<CaptchaProvider | null>(() => {
  if (geetestEnabled.value && geetestCaptchaId.value) return 'geetest'
  if (tencentCaptchaEnabled.value && tencentCaptchaAppId.value) return 'tencent'
  if (aliyunCaptchaEnabled.value && aliyunCaptchaSceneId.value && aliyunCaptchaPrefix.value) {
    return 'aliyun'
  }
  if (turnstileEnabled.value && turnstileSiteKey.value) return 'turnstile'
  return null
})
const captchaEnabled = computed(() => captchaProvider.value !== null)
const actionCaptchaEnabled = computed(
  () =>
    captchaProvider.value === 'tencent' ||
    captchaProvider.value === 'aliyun' ||
    (captchaProvider.value === 'geetest' && geetestPopupOnSubmit.value)
)
const captchaToken = ref('')
const captchaRandstr = ref('')
const captchaRef = ref<InstanceType<typeof CaptchaChallenge> | null>(null)
const sendCodeButtonId = computed(() => `${props.testIdPrefix}-create-account-send-code-button`)
const createAccountSubmitButtonId = computed(
  () => `${props.testIdPrefix}-create-account-submit-button`
)
const captchaTokenRequiredBeforeAction = computed(
  () => captchaEnabled.value && !actionCaptchaEnabled.value && !captchaToken.value
)
const sendCodeButtonDisabled = computed(
  () =>
    props.isSubmitting ||
    isSendingCode.value ||
    countdown.value > 0 ||
    !email.value.trim() ||
    captchaTokenRequiredBeforeAction.value
)

let countdownTimer: ReturnType<typeof setInterval> | null = null
let disposed = false

watch(
  () => props.initialEmail,
  value => {
    email.value = value || ''
  },
  { immediate: true }
)

watch(sendCodeError, value => {
  if (value) {
    appStore.showError(value)
  }
})

watch(
  () => props.errorMessage,
  value => {
    if (value) {
      appStore.showError(value)
      if (captchaEnabled.value) {
        resetCaptcha()
      }
    }
  }
)

function clearCountdown() {
  if (countdownTimer) {
    clearInterval(countdownTimer)
    countdownTimer = null
  }
}

function startCountdown(seconds: number) {
  clearCountdown()
  countdown.value = Math.max(0, seconds)

  if (countdown.value <= 0) {
    return
  }

  countdownTimer = setInterval(() => {
    if (countdown.value <= 1) {
      countdown.value = 0
      clearCountdown()
      return
    }

    countdown.value -= 1
  }, 1000)
}

function getRequestErrorMessage(error: unknown, fallback: string): string {
  const err = error as { message?: string; response?: { data?: { detail?: string; message?: string } } }
  return err.response?.data?.detail || err.response?.data?.message || err.message || fallback
}

function resetCaptcha() {
  captchaToken.value = ''
  captchaRandstr.value = ''
  captchaRef.value?.reset()
}

function onCaptchaVerify(token: string, randstr = '') {
  captchaToken.value = token
  captchaRandstr.value = randstr
  sendCodeError.value = ''
}

function onCaptchaExpire() {
  captchaToken.value = ''
  captchaRandstr.value = ''
  sendCodeError.value = t('auth.turnstileExpired')
}

function onCaptchaError() {
  captchaToken.value = ''
  captchaRandstr.value = ''
  sendCodeError.value = t('auth.turnstileFailed')
}

async function acquireCaptchaProof(): Promise<boolean> {
  if (!captchaEnabled.value || captchaToken.value) return true

  const proof = await captchaRef.value?.verifyAction()
  if (!proof) {
    sendCodeError.value = actionCaptchaEnabled.value
      ? t('auth.captchaNotReady')
      : t('auth.completeVerification')
    return false
  }

  captchaToken.value = proof.token
  captchaRandstr.value = proof.randstr
  return true
}

function buildCaptchaRequestProof() {
  if (!captchaToken.value) return {}
  if (captchaProvider.value === 'geetest') {
    return { captcha_token: captchaToken.value }
  }
  if (captchaProvider.value === 'tencent') {
    return {
      tencent_captcha_ticket: captchaToken.value,
      tencent_captcha_randstr: captchaRandstr.value
    }
  }
  return { turnstile_token: captchaToken.value }
}

async function submitSendCode() {
  const trimmedEmail = email.value.trim()
  if (!trimmedEmail) {
    return
  }

  if (!(await acquireCaptchaProof())) {
    return
  }

  isSendingCode.value = true
  sendCodeError.value = ''
  sendCodeSuccess.value = false

  try {
    const response = await sendPendingOAuthVerifyCode({
      email: trimmedEmail,
      ...buildCaptchaRequestProof()
    })
    if (disposed) return
    sendCodeSuccess.value = true
    startCountdown(response.countdown)
  } catch (error: unknown) {
    sendCodeError.value = getRequestErrorMessage(error, t('auth.sendCodeFailed'))
  } finally {
    if (captchaEnabled.value) {
      resetCaptcha()
    }
    isSendingCode.value = false
  }
}

async function handleSendCode() {
  const trimmedEmail = email.value.trim()
  if (!trimmedEmail) return
  await submitSendCode()
}

async function handleSubmit() {
  const trimmedEmail = email.value.trim()
  if (!trimmedEmail || password.value.length < 6) {
    return
  }

  if (!(await acquireCaptchaProof())) {
    return
  }

  emit('submit', {
    email: trimmedEmail,
    password: password.value,
    verifyCode: verifyCode.value.trim(),
    ...(captchaProvider.value === 'geetest' && captchaToken.value
      ? { captchaToken: captchaToken.value }
      : {}),
    ...((captchaProvider.value === 'turnstile' || captchaProvider.value === 'aliyun') && captchaToken.value
      ? { turnstileToken: captchaToken.value }
      : {}),
    ...(captchaProvider.value === 'tencent' && captchaToken.value
      ? {
          tencentCaptchaTicket: captchaToken.value,
          tencentCaptchaRandstr: captchaRandstr.value
        }
      : {}),
    invitationCode: invitationCode.value.trim() || undefined
  })

  if (captchaEnabled.value) {
    resetCaptcha()
  }
}

function emitSwitchToBind() {
  emit('switchToBind', email.value.trim())
}

onMounted(async () => {
  try {
    const settings = await getPublicSettings()
    invitationCodeEnabled.value = settings.invitation_code_enabled === true
    turnstileEnabled.value = settings.turnstile_enabled === true
    turnstileSiteKey.value = settings.turnstile_site_key || ''
    tencentCaptchaEnabled.value = settings.tencent_captcha_enabled === true
    tencentCaptchaAppId.value = settings.tencent_captcha_app_id || ''
    tencentCaptchaRegion.value = settings.tencent_captcha_region || 'cn'
    aliyunCaptchaEnabled.value = settings.aliyun_captcha_enabled === true
    aliyunCaptchaSceneId.value = settings.aliyun_captcha_scene_id || ''
    aliyunCaptchaPrefix.value = settings.aliyun_captcha_prefix || ''
    aliyunCaptchaRegion.value = settings.aliyun_captcha_region || 'cn'
    geetestEnabled.value = settings.geetest_enabled === true
    geetestCaptchaId.value = settings.geetest_captcha_id || ''
    geetestPopupOnSubmit.value = settings.geetest_popup_on_submit === true
  } catch {
    invitationCodeEnabled.value = false
    turnstileEnabled.value = false
    turnstileSiteKey.value = ''
    tencentCaptchaEnabled.value = false
    tencentCaptchaAppId.value = ''
    tencentCaptchaRegion.value = 'cn'
    aliyunCaptchaEnabled.value = false
    aliyunCaptchaSceneId.value = ''
    aliyunCaptchaPrefix.value = ''
    aliyunCaptchaRegion.value = 'cn'
    geetestEnabled.value = false
    geetestCaptchaId.value = ''
    geetestPopupOnSubmit.value = false
  }
})

onUnmounted(() => {
  disposed = true
  clearCountdown()
})
</script>

<style scoped>
.fade-enter-active,
.fade-leave-active {
  transition: all 0.3s ease;
}

.fade-enter-from,
.fade-leave-to {
  opacity: 0;
  transform: translateY(-8px);
}
</style>
