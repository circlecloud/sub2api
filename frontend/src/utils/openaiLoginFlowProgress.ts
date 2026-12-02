import type { OpenAILoginFlowLogEvent } from '@/composables/useOpenAILoginFlowStream'

const codexOAuthPhases = new Set([
  'exchange_code',
  'verify_identity',
  'check_account',
  'check_subscription',
  'set_privacy',
  'delete_cache',
  'persist_account',
  'sync_cache',
  'success'
])

export function codexOAuthProgressKey(event: OpenAILoginFlowLogEvent): string | undefined {
  const metadata = event.metadata as { oauth_flow?: string } | undefined
  if (event.type === 'phase' && metadata?.oauth_flow === 'codex' && event.phase && codexOAuthPhases.has(event.phase)) {
    return `admin.accounts.openaiLogin.flowLog.codexProgress.${event.phase}`
  }
}
