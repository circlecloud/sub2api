/** OpenAI subscription SKU identity and Codex display names. Other providers use their own labels. */
export function normalizePlanType(value?: string | null): string {
  return (value || '').trim().toLowerCase().replace(/[\s_-]+/g, '')
}

/** Canonical comparison key; labels may be shared by distinct SKUs. */
export function openAIPlanTypeKey(value?: string | null): string {
  const key = normalizePlanType(value)
  switch (key) {
    case 'chatgptpro': return 'pro'
    case 'chatgptprolite': return 'prolite'
    case 'basic': return 'free'
    default: return key
  }
}

// Wire names from openai/codex b1e72963, protocol/src/account.rs, plus local compatible plans.
export const openAIPlanTypes = [
  'free', 'go', 'plus', 'prolite', 'pro', 'promax', 'team',
  'self_serve_business_usage_based', 'self_serve_business_prolite', 'business',
  'enterprise', 'ent26', 'enterprise_cbp_usage_based', 'enterprise_cbp_automation',
  'edu', 'edu_plus', 'edu_pro', 'unknown', 'k12', 'self_serve_business_pro'
] as const

/** 本地套餐标签用于状态展示；统计视图保留账户族分组，凭据 SKU 原值保持不变。 */
export function openAIPlanTypeLabel(value?: string | null, display: 'status' | 'analytics' = 'status'): string {
  switch (openAIPlanTypeKey(value)) {
    case 'free': return 'Free'
    case 'go': return 'Go'
    case 'plus': return 'Plus'
    case 'prolite': return 'ProLite'
    case 'pro': return 'Pro'
    case 'promax': return 'ProMax'
    case 'team': return display === 'status' ? 'Team' : 'Business'
    case 'selfservebusinessusagebased': return display === 'status' ? 'Team Credit' : 'Business'
    case 'business': return display === 'status' ? 'Enterprise' : 'Business'
    case 'selfservebusinessprolite': return display === 'status' ? 'Team ProLite' : 'Business'
    case 'selfservebusinesspro': return 'Team Pro'
    case 'k12': return 'K12'
    case 'enterprisecbpautomation': return display === 'status' ? 'Enterprise (Automation)' : 'Enterprise'
    case 'enterprise':
    case 'ent26':
    case 'enterprisecbpusagebased': return 'Enterprise'
    case 'edu': return display === 'status' ? 'Edu' : 'Education'
    case 'eduplus': return display === 'status' ? 'Edu Plus' : 'Education'
    case 'edupro': return display === 'status' ? 'Edu Pro' : 'Education'
    case 'unknown': return display === 'status' ? 'Unknown' : 'Account'
    default: return ''
  }
}
