import type { BodyMetadata } from './api'

export function hasBinaryMediaType(body: BodyMetadata): boolean {
  if (body.content_encoding && body.content_encoding.toLowerCase().trim() !== 'identity') return true
  const type = body.content_type?.split(';', 1)[0].trim().toLowerCase()
  if (!type || type.startsWith('text/') || type.endsWith('+json') || type.endsWith('+xml')) return false

  return ![
    'application/json', 'application/xml', 'application/xhtml+xml', 'application/javascript',
    'application/x-www-form-urlencoded', 'application/graphql', 'application/x-ndjson', 'application/jsonl'
  ].includes(type)
}

export function decodeBody(bytes: ArrayBuffer, type?: string): string | null {
  const charset = /(?:^|;\s*)charset="?([^";\s]+)/i.exec(type ?? '')?.[1] ?? 'utf-8'
  try {
    const text = new TextDecoder(charset, { ignoreBOM: true, fatal: true }).decode(bytes)
    return text.includes('\0') ? null : text
  } catch {
    return null
  }
}

export function isJSONBody(text: string, contentType?: string): boolean {
  if (contentType?.split(';', 1)[0].trim().toLowerCase() === 'text/event-stream') return false
  try {
    JSON.parse(text.replace(/^\uFEFF/, ''))
    return true
  } catch {
    return false
  }
}

export function formatJSONBody(text: string): string {
  // Use the original tokens so formatting preserves large numbers and repeated object keys.
  const tokens = text.replace(/^\uFEFF/, '').match(/"(?:[^"\\]|\\.)*"|[{}[\],:]|[^ \t\r\n{}[\],:]+/g) ?? []
  let depth = 0
  const newline = () => `\n${'  '.repeat(Math.min(depth, 40))}`

  return tokens.map((token, index) => {
    const previous = tokens[index - 1]
    const next = tokens[index + 1]
    switch (token) {
      case '{':
      case '[':
        depth++
        return token + (next === '}' || next === ']' ? '' : newline())
      case '}':
      case ']':
        depth--
        return (previous === '{' || previous === '[' ? '' : newline()) + token
      case ',':
        return token + newline()
      case ':':
        return ': '
      default:
        return token
    }
  }).join('')
}
