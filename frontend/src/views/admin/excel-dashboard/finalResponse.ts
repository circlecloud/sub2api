export interface FinalResponse {
  status: 'completed' | 'incomplete' | 'failed' | 'unknown'
  items: FinalResponseItem[]
  json?: FinalResponseJSON
  rawStream?: FinalResponseJSON
}

export interface FinalResponseJSON {
  kind: 'toolJson' | 'toolEventsJson' | 'responseJson' | 'terminalResponseJson' | 'terminalEventJson' | 'eventsJson' | 'rawStream'
  read: () => string
}

export type FinalResponseItem =
  | { kind: 'reasoning' | 'text'; text: string }
  | { kind: 'error'; text: string }
  | { kind: 'tool'; name: string; callId: string; arguments: string; json?: FinalResponseJSON }

type ParseOptions = { truncated?: boolean; includeJSON?: boolean }

type Fields = Record<string, unknown>
type Status = FinalResponse['status']
type OutputItem = Exclude<FinalResponseItem, { kind: 'error' }>

function fields(value: unknown): Fields | undefined {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Fields : undefined
}

function list(value: unknown): unknown[] {
  return Array.isArray(value) ? value : []
}

function string(value: unknown): string | undefined {
  return typeof value === 'string' ? value : undefined
}

function index(value: unknown): number | undefined {
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0 ? value : undefined
}

// Index object and array spans on demand. The original tokens preserve duplicate keys,
// numeric precision and member order independently of JSON.parse.
function jsonSpans(source: string, root: Fields): WeakMap<object, [number, number]> {
  const spans = new WeakMap<object, [number, number]>()
  const stack: { start: number; value: unknown; object: boolean; key: string; offset: number; readingKey: boolean }[] = []
  const tokens = /"(?:[^"\\]|\\.)*"|[{}[\],:]|[^ \t\r\n{}[\],:]+/g
  for (const { 0: token, index: position = 0 } of source.matchAll(tokens)) {
    const parent = stack[stack.length - 1]
    if (token === '}' || token === ']') {
      const frame = stack.pop()
      if (frame?.value && typeof frame.value === 'object') {
        spans.set(frame.value, [frame.start, position + 1])
      }
    } else if (token === ',') {
      parent.readingKey = parent.object
    } else if (token !== ':') {
      if (parent?.readingKey) {
        parent.key = JSON.parse(token) as string
        parent.readingKey = false
        continue
      }
      if (token === '{' || token === '[') {
        const value = !parent ? root : parent.object
          ? fields(parent.value)?.[parent.key]
          : list(parent.value)[parent.offset]
        stack.push({ start: position, value, object: token === '{', key: '', offset: 0, readingKey: token === '{' })
      }
      if (parent) parent.offset++
    }
  }
  return spans
}

class Payload {
  private spans?: WeakMap<object, [number, number]>

  constructor(readonly value: Fields, readonly source: string, readonly frame?: SSEFrame) {}

  private span(value: object): [number, number] | undefined {
    this.spans ??= jsonSpans(this.source, this.value)
    return this.spans.get(value)
  }

  argument(value: unknown): string {
    if (!value || typeof value !== 'object') return string(value) ?? ''
    const span = this.span(value)
    return span ? this.source.slice(...span) : ''
  }

  json(kind: FinalResponseJSON['kind'], value: Fields): FinalResponseJSON | undefined {
    const span = this.span(value)
    const { source } = this
    return span ? { kind, read: () => source.slice(...span) } : undefined
  }
}

function parseJSON(source: string): unknown {
  try {
    return JSON.parse(source)
  } catch {
    return undefined
  }
}

type SSEFrame = { event: string; data: string; offset: number }

function* sseFrames(source: string): Generator<SSEFrame> {
  let event = ''
  let data: string[] = []
  // A blank line dispatches an SSE frame. Skip the trailing, unterminated line.
  const lines = source.split(/\r\n|\r|\n/)
  for (let i = 0; i < lines.length - 1; i++) {
    const line = lines[i]
    if (!line) {
      if (data.length) yield { event, data: data.join('\n'), offset: i }
      data = []
      event = ''
      continue
    }
    const separator = line.indexOf(':')
    const field = separator < 0 ? line : line.slice(0, separator)
    const value = separator < 0 ? '' : line.slice(separator + 1).replace(/^ /, '')
    if (field === 'data') data.push(value)
    if (field === 'event') event = value
  }
}

type Identity = { call?: string; item?: string; position?: string }
type ToolSource = { snapshot?: FinalResponseJSON; frame?: SSEFrame }
type OutputBuffer = {
  kind: OutputItem['kind']; chunks: string[]; name: string; callId: string; snapshot?: FinalResponseJSON
}

function eventJSON(kind: 'toolEventsJson' | 'eventsJson', events: string[]): FinalResponseJSON {
  return { kind, read: () => `[${events.join(',\n')}]` }
}

class Output {
  private aliases = new Map<string, string>()
  private identities = new Map<string, Identity>()
  private conflictingPositions = new Set<string>()
  private frameGroups: { group: string; frame: SSEFrame }[] = []
  private patches: { group: string; part: string; item: OutputItem; append: boolean; startsTool?: boolean; terminal?: boolean }[] = []

  constructor(readonly requireToolStart = false, readonly includeJSON = false) {}

  group(identity: Identity): string | undefined {
    const { call, item, position } = identity
    const keys = [call, item, position && !this.conflictingPositions.has(position) ? position : undefined]
      .filter((key): key is string => key !== undefined)
    if (!keys.length) return undefined

    const group = this.root(keys[0])
    const previous = this.identities.get(group)
    const known = { call: call ?? previous?.call, item: item ?? previous?.item, position: position ?? previous?.position }
    for (const key of keys.slice(1)) {
      const root = this.root(key)
      if (root === group) continue
      const other = this.identities.get(root)
      if ((known.call && other?.call && known.call !== other.call) ||
        (known.item && other?.item && known.item !== other.item) ||
        (known.position && other?.position && known.position !== other.position)) {
        if (position) this.conflictingPositions.add(position)
        continue
      }
      known.call ??= other?.call
      known.item ??= other?.item
      known.position ??= other?.position
      this.identities.delete(root)
      this.aliases.set(root, group)
    }
    this.identities.set(group, known)
    return group
  }

  private root(key: string): string {
    let parent = this.aliases.get(key)
    while (parent !== undefined) {
      const grandparent = this.aliases.get(parent)
      if (grandparent !== undefined) this.aliases.set(key, grandparent)
      key = parent
      parent = grandparent
    }
    return key
  }

  text(group: string, part: string, kind: 'reasoning' | 'text', value: unknown, append = false, terminal = false) {
    if (typeof value !== 'string') return
    this.patches.push({ group, part, item: { kind, text: value }, append, terminal })
  }

  toolEvent(group: string, frame?: SSEFrame) {
    if (this.includeJSON && frame) this.frameGroups.push({ group, frame })
  }

  tool(group: string, name: unknown, callId: unknown, args: string, append = false, continuation = false,
    source?: ToolSource, terminal = false) {
    const item: Extract<OutputItem, { kind: 'tool' }> = {
      kind: 'tool', name: string(name) ?? '', callId: string(callId) ?? '', arguments: args
    }
    if (source?.snapshot) item.json = source.snapshot
    const startsTool = !continuation && Boolean(item.name || item.callId || item.json)
    this.patches.push({ group, part: 'tool', item, append, startsTool, terminal })
    this.toolEvent(group, source?.frame)
  }

  items(): FinalResponseItem[] {
    const buffers = new Map<string, OutputBuffer>()
    const terminalItems = new Set<string>()
    // A later frame can link an item ID, call ID and index. Resolve those aliases
    // before applying patches and associating the original frames.
    for (const { group, part, item, append, startsTool, terminal } of this.patches) {
      const key = JSON.stringify([this.root(group), part])
      let buffer = buffers.get(key)
      if (!buffer) {
        if (this.requireToolStart && item.kind === 'tool' && !startsTool) continue
        buffer = { kind: item.kind, chunks: [], name: '', callId: '' }
        buffers.set(key, buffer)
      }
      if (terminal) terminalItems.add(key)
      if (item.kind === 'tool') {
        buffer.name = item.name || buffer.name
        buffer.callId = item.callId || buffer.callId
        buffer.snapshot = item.json ?? buffer.snapshot
      }
      const value = item.kind === 'tool' ? item.arguments : item.text
      if (!append && (value || item.kind === 'tool' && item.json)) buffer.chunks.length = 0
      if (value) buffer.chunks.push(value)
    }

    const toolEvents = new Map<string, Set<SSEFrame>>()
    for (const { group, frame } of this.frameGroups) {
      const key = JSON.stringify([this.root(group), 'tool'])
      if (!buffers.has(key) || buffers.get(key)?.snapshot) continue
      const frames = toolEvents.get(key) ?? new Set<SSEFrame>()
      frames.add(frame)
      toolEvents.set(key, frames)
    }
    const snapshot: FinalResponseItem[] = []
    const items: FinalResponseItem[] = []
    const keys = terminalItems.size
      ? [...terminalItems, ...Array.from(buffers.keys()).filter((key) => !terminalItems.has(key))]
      : buffers.keys()
    for (const key of keys) {
      const { kind, chunks, name, callId, snapshot: toolSnapshot } = buffers.get(key)!
      const value = chunks.join('')
      const target = terminalItems.has(key) ? snapshot : items
      if (kind === 'tool') {
        const frames = toolEvents.get(key)
        const json = toolSnapshot ?? (frames && eventJSON('toolEventsJson', [...frames].map(({ data }) => data)))
        if (name || callId || value || json) target.push({ kind, name, callId, arguments: value, ...(json && { json }) })
      } else if (value) {
        target.push({ kind, text: value })
      }
    }
    return snapshot.length ? [...snapshot, ...items.filter(({ kind }) => kind === 'tool')] : items
  }
}

function responsePart(output: Output, group: string, part: Fields | undefined, offset: number, summary = false, terminal = false) {
  if (summary && part?.type === 'summary_text') {
    output.text(group, `summary:${offset}`, 'reasoning', part.text, false, terminal)
  } else if (!summary && (part?.type === 'output_text' || part?.type === 'text')) {
    output.text(group, `text:${offset}`, 'text', part.text, false, terminal)
  } else if (!summary && part?.type === 'refusal') {
    output.text(group, `refusal:${offset}`, 'text', part.refusal ?? part.text, false, terminal)
  }
}

function toolSource(output: Output, payload: Payload, item: Fields, complete: boolean): ToolSource | undefined {
  if (!output.includeJSON) return undefined
  return { snapshot: complete ? payload.json('toolJson', item) : undefined, frame: payload.frame }
}

function responseTool(item?: Fields): boolean {
  return item?.type === 'function_call' || item?.type === 'custom_tool_call' || item?.type === 'web_search_call'
}

function responseItem(output: Output, group: string, item: Fields, payload: Payload, done = false, terminal = false) {
  switch (item.type) {
    case 'message':
      list(item.content).forEach((part, i) => responsePart(output, group, fields(part), i, false, terminal))
      break
    case 'reasoning':
      list(item.summary).forEach((part, i) => responsePart(output, group, fields(part), i, true, terminal))
      break
    case 'function_call':
    case 'custom_tool_call':
    case 'web_search_call': {
      const search = item.type === 'web_search_call'
      const args = search ? item.action : item.type === 'function_call' ? item.arguments : item.input
      const finished = item.status !== 'in_progress' && item.status !== 'incomplete' && item.status !== 'queued'
      const complete = !payload.frame || done && finished && (search || args !== undefined)
      output.tool(group, search ? 'web_search' : item.name, search ? item.id : item.call_id, payload.argument(args),
        false, false, toolSource(output, payload, item, complete), terminal)
      break
    }
    case 'output_text':
    case 'text':
    case 'refusal':
      responsePart(output, group, item, 0, false, terminal)
      break
  }
}

function responseIdentity(position?: number, item?: string, call?: string): Identity {
  return {
    position: position === undefined ? undefined : `responses:index:${position}`,
    item: item ? `responses:item:${item}` : undefined,
    call: call ? `responses:call:${call}` : undefined
  }
}

function responseOutput(response: Fields | undefined, payload: Payload, output = new Output(), terminal = false): FinalResponseItem[] {
  list(response?.output).forEach((value, i) => {
    const item = fields(value)
    if (!item) return
    const fallback = `response-output:${i}`
    const group = terminal && responseTool(item)
      ? output.group(responseIdentity(i, string(item.id), string(item.call_id))) ?? fallback
      : fallback
    responseItem(output, group, item, payload, true, terminal)
  })
  return output.items()
}

function responseStatus(value: unknown): Status {
  switch (value) {
    case 'completed': return 'completed'
    case 'failed': return 'failed'
    case 'incomplete':
    case 'in_progress':
    case 'queued':
    case 'cancelled':
    case 'canceled': return 'incomplete'
    default: return 'unknown'
  }
}

function errorText(value: unknown): string | undefined {
  const error = fields(value)
  return string(value) || string(error?.message) || string(error?.code) || string(error?.type)
}

function responseError(response: Fields | undefined, event?: Fields): string | undefined {
  return errorText(response?.error) || errorText(event?.error) || string(event?.message) ||
    string(fields(response?.incomplete_details)?.reason) || string(fields(response?.status_details)?.reason)
}

function withError(status: Status, items: FinalResponseItem[], error?: string): FinalResponse {
  if (error) items.push({ kind: 'error', text: error })
  return { status, items }
}

function terminalResponseStatus(type: string, event: Fields, response?: Fields): Status {
  const reported = responseStatus(response?.status)
  const explicit = responseStatus(type)
  if (event.error != null || response?.error != null || reported === 'failed' || explicit === 'failed') return 'failed'
  if (reported === 'incomplete' || explicit === 'incomplete') return 'incomplete'
  return reported === 'completed' || explicit === 'completed' ? 'completed' : 'incomplete'
}

function responseEvent(output: Output, type: string, payload: Payload) {
  const event = payload.value
  const item = fields(event.item)
  const outputIndex = index(event.output_index)
  const itemId = string(event.item_id) || string(item?.id)
  const callId = string(event.call_id) || string(item?.call_id)
  const identified = output.group(responseIdentity(outputIndex, itemId, callId))
  const group = identified ?? output.group(responseIdentity(0)) ?? 'responses:text:unknown'
  const toolEvent = output.includeJSON ? { frame: payload.frame } : undefined
  const contentIndex = index(event.content_index) ?? 0
  const summaryIndex = index(event.summary_index) ?? 0
  const append = type.endsWith('.delta')

  switch (type) {
    case 'response.output_item.added':
    case 'response.output_item.done':
      if (item) {
        if (!responseTool(item)) responseItem(output, group, item, payload)
        else if (identified || output.includeJSON || !output.requireToolStart) {
          responseItem(output, identified ?? `responses:frame:${payload.frame?.offset}`, item, payload, type.endsWith('.done'))
        }
      }
      break
    case 'response.content_part.added':
    case 'response.content_part.done':
      responsePart(output, group, fields(event.part), contentIndex)
      break
    case 'response.reasoning_summary_part.added':
    case 'response.reasoning_summary_part.done':
      responsePart(output, group, fields(event.part), summaryIndex, true)
      break
    case 'response.reasoning_summary_text.delta':
    case 'response.reasoning_summary_text.done':
      output.text(group, `summary:${summaryIndex}`, 'reasoning', append ? event.delta : event.text, append)
      break
    case 'response.output_text.delta':
    case 'response.output_text.done':
      output.text(group, `text:${contentIndex}`, 'text', append ? event.delta : event.text, append)
      break
    case 'response.refusal.delta':
    case 'response.refusal.done':
      output.text(group, `refusal:${contentIndex}`, 'text', append ? event.delta : event.refusal, append)
      break
    case 'response.function_call_arguments.delta':
    case 'response.function_call_arguments.done':
      if (identified) output.tool(identified, event.name, callId, payload.argument(append ? event.delta : event.arguments), append, append, toolEvent)
      break
    case 'response.custom_tool_call_input.delta':
    case 'response.custom_tool_call_input.done':
      if (identified) output.tool(identified, event.name, callId, payload.argument(append ? event.delta : event.input), append, append, toolEvent)
      break
    case 'response.web_search_call.in_progress':
    case 'response.web_search_call.searching':
    case 'response.web_search_call.completed':
      if (identified && itemId) output.tool(identified, 'web_search', itemId, payload.argument(fields(event.action)), false, false, toolEvent)
      else if (identified) output.toolEvent(identified, payload.frame)
      break
  }
}

function chatResponse(value: Fields): boolean {
  return value.object === 'chat.completion' || value.object === 'chat.completion.chunk' ||
    (value.object === undefined && list(value.choices).some((item) => {
      const choice = fields(item)
      return !!(fields(choice?.message) || fields(choice?.delta))
    }))
}

function chatStatus(reason: unknown): Status {
  switch (reason) {
    case 'stop':
    case 'tool_calls':
    case 'function_call': return 'completed'
    case 'length':
    case 'content_filter': return 'incomplete'
    case 'error': return 'failed'
    default: return 'unknown'
  }
}

function chatOutput(output: Output, choices: Map<number, Status>, payload: Payload) {
  const frameChoices = list(payload.value.choices)
  frameChoices.forEach((value, offset) => {
    const choice = fields(value)
    if (!choice) return
    const explicitChoiceIndex = index(choice.index)
    const choiceIndex = explicitChoiceIndex ?? offset
    const group = payload.frame ? `choice:${choiceIndex}` : `choice:${offset}`
    const unindexedFrame = payload.frame && explicitChoiceIndex === undefined ? payload.frame : undefined
    const toolGroup = unindexedFrame ? `choice-frame:${unindexedFrame.offset}:${offset}` : group
    const textGroup = unindexedFrame && frameChoices.length === 1 ? 'choice:unindexed' : toolGroup
    const delta = fields(choice.delta)
    const message = fields(choice.message) ?? delta
    if (!choices.has(choiceIndex) || string(choice.finish_reason)) {
      choices.set(choiceIndex, chatStatus(choice.finish_reason))
    }
    if (!message) return
    output.text(textGroup, 'reasoning', 'reasoning', string(message.reasoning_content) || message.reasoning, !!delta)
    if (typeof message.content === 'string') output.text(textGroup, 'text:0', 'text', message.content, !!delta)
    list(message.content).forEach((value, i) => {
      const part = fields(value)
      if (part?.type === 'text' || part?.type === 'output_text') output.text(textGroup, `text:${i}`, 'text', part.text, !!delta)
      if (part?.type === 'refusal') output.text(textGroup, `refusal:${i}`, 'text', part.refusal, !!delta)
    })
    output.text(textGroup, 'refusal:0', 'text', message.refusal, !!delta)
    const calls = list(message.tool_calls)
    calls.forEach((value, i) => {
      const call = fields(value)
      if (!call) return
      const definition = fields(call.function) ?? fields(call.custom)
      const callIndex = index(call.index)
      const callId = string(call.id)
      const args = definition?.arguments ?? definition?.input
      const fallback = `${toolGroup}:frame:${payload.frame?.offset}:tool:${i}`
      const identity: Identity = {
        position: callIndex === undefined ? undefined : `${toolGroup}:tool:${callIndex}`,
        call: callId ? `${toolGroup}:id:${callId}` : undefined
      }
      const identified = payload.frame ? output.group(identity) : fallback
      if (delta && explicitChoiceIndex === undefined && !callId && !definition?.name) return
      if (!identified && delta && (!definition?.name || output.requireToolStart)) return
      output.tool(identified ?? fallback, definition?.name, callId, payload.argument(args), !!delta, false,
        toolSource(output, payload, call, !payload.frame || !delta && args !== undefined))
    })
    const legacyCall = fields(message.function_call)
    if (!calls.length && legacyCall) {
      output.tool(`${toolGroup}:legacy`, legacyCall.name, '', payload.argument(legacyCall.arguments), !!delta, false,
        toolSource(output, payload, legacyCall, !payload.frame || !delta && legacyCall.arguments !== undefined))
    }
  })
}

function chatResult(choices: Map<number, Status>, streaming: boolean): Status {
  const statuses = [...choices.values()]
  if (statuses.includes('failed')) return 'failed'
  if (statuses.includes('incomplete')) return 'incomplete'
  if (statuses.length && statuses.every((status) => status === 'completed')) return 'completed'
  return streaming ? 'incomplete' : 'unknown'
}

function messageStatus(reason: unknown): Status {
  switch (reason) {
    case 'end_turn':
    case 'stop_sequence':
    case 'tool_use':
    case 'pause_turn':
    case 'refusal': return 'completed'
    case 'max_tokens':
    case 'model_context_window_exceeded': return 'incomplete'
    default: return 'unknown'
  }
}

function messageBlock(output: Output, blockIndex: number, value: unknown, payload: Payload, done = false) {
  const block = fields(value)
  const group = `block:${blockIndex}`
  switch (block?.type) {
    case 'thinking': output.text(group, 'thinking', 'reasoning', block.thinking); break
    case 'text': output.text(group, 'text', 'text', block.text); break
    case 'tool_use':
      output.tool(group, block.name, block.id, payload.argument(block.input), false, false,
        toolSource(output, payload, block, !payload.frame || done && block.input !== undefined))
      break
  }
}

function messageOutput(output: Output, message: Fields | undefined, payload: Payload) {
  list(message?.content).forEach((value, i) => messageBlock(output, i, value, payload))
}

function messageDelta(output: Output, blockIndex: number, value: unknown, inputDeltas: Set<number>, frame: SSEFrame) {
  const delta = fields(value)
  const group = `block:${blockIndex}`
  switch (delta?.type) {
    case 'thinking_delta': output.text(group, 'thinking', 'reasoning', delta.thinking, true); break
    case 'text_delta': output.text(group, 'text', 'text', delta.text, true); break
    case 'input_json_delta': {
      const input = string(delta.partial_json)
      if (!input) {
        output.toolEvent(group, frame)
        break
      }
      // The first real input fragment replaces the tool_use start block's empty object.
      output.tool(group, '', '', input, inputDeltas.has(blockIndex), false, { frame })
      inputDeltas.add(blockIndex)
      break
    }
  }
}

function parseStream(source: string, raw: string, options?: ParseOptions): FinalResponse {
  const output = new Output(options?.truncated, options?.includeJSON)
  const finish = (result: FinalResponse, terminal?: FinalResponseJSON): FinalResponse => {
    if (!output.includeJSON || !result.items.some(({ kind }) => kind === 'tool')) return result
    return {
      ...result,
      json: terminal ?? {
        kind: 'eventsJson',
        read: () => {
          const events: string[] = []
          for (const { data } of sseFrames(source)) {
            if (parseJSON(data) !== undefined) events.push(data)
          }
          return eventJSON('eventsJson', events).read()
        }
      },
      rawStream: { kind: 'rawStream', read: () => raw }
    }
  }
  const choices = new Map<number, Status>()
  const messageInputDeltas = new Set<number>()
  let protocol: 'responses' | 'chat' | 'messages' | undefined
  let stopReason: Status = 'unknown'
  let pendingError: { text?: string } | undefined
  let terminal: FinalResponseJSON | undefined

  for (const frame of sseFrames(source)) {
    if (frame.data.trim() === '[DONE]') {
      if (protocol === 'chat') break
      continue
    }
    const data = parseJSON(frame.data)
    const event = fields(data)
    const type = string(event?.type) || frame.event
    const error = errorText(event?.error)
    if (type === 'error' || type === 'response.error' || (error && !type.startsWith('response.'))) {
      const plain = data === undefined && !/^[\s]*[\[{]/.test(frame.data) ? frame.data : undefined
      const text = responseError(fields(event?.response), event) || string(event?.code) || string(data) || plain
      if (protocol === 'chat' || protocol === 'messages') return finish(withError('failed', output.items(), text))
      // A Responses stream can emit an error before a definitive failed or completed event.
      pendingError = { text: text || pendingError?.text }
      if (type === 'response.error') protocol = 'responses'
      continue
    }
    if (!event) continue
    const payload = new Payload(event, frame.data, frame)

    if ((!protocol || protocol === 'responses') && type.startsWith('response.')) {
      protocol = 'responses'
      const terminalType = type.slice('response.'.length)
      if (terminalType === 'done' || ['completed', 'failed', 'incomplete', 'cancelled', 'canceled'].includes(terminalType)) {
        const response = fields(event.response)
        const status = terminalResponseStatus(terminalType, event, response)
        const snapshot = output.includeJSON ? responseOutput(response, payload, output, true) : responseOutput(response, payload)
        const detail = status === 'completed' ? undefined : responseError(response, event) || pendingError?.text
        const terminalResponse = output.includeJSON && response ? payload.json('terminalResponseJson', response) : undefined
        const terminalEvent: FinalResponseJSON = { kind: 'terminalEventJson', read: () => frame.data }
        return finish(withError(status, snapshot.length ? snapshot : output.items(), detail), terminalResponse ?? terminalEvent)
      }
      responseEvent(output, type, payload)
    } else if ((!protocol || protocol === 'chat') && chatResponse(event)) {
      protocol = 'chat'
      chatOutput(output, choices, payload)
      const responses = list(event.choices)
      if (output.includeJSON && event.object === 'chat.completion' && responses.length &&
        responses.every((choice) => fields(fields(choice)?.message))) {
        terminal = { kind: 'terminalResponseJson', read: () => frame.data }
      }
    } else if (!protocol || protocol === 'messages') {
      const blockIndex = index(event.index)
      switch (type) {
        case 'message_start': {
          protocol = 'messages'
          const message = fields(event.message)
          messageOutput(output, message, payload)
          stopReason = messageStatus(message?.stop_reason)
          break
        }
        case 'content_block_start':
        case 'content_block_delta':
        case 'content_block_stop':
          protocol = 'messages'
          if (blockIndex === undefined) break
          if (type === 'content_block_start') messageBlock(output, blockIndex, event.content_block, payload)
          if (type === 'content_block_delta') messageDelta(output, blockIndex, event.delta, messageInputDeltas, frame)
          if (type === 'content_block_stop') {
            if (fields(event.content_block)?.type === 'tool_use') messageBlock(output, blockIndex, event.content_block, payload, true)
            else output.toolEvent(`block:${blockIndex}`, frame)
          }
          break
        case 'message_delta':
          protocol = 'messages'
          stopReason = messageStatus(fields(event.delta)?.stop_reason)
          break
        case 'message_stop':
          if (pendingError) return finish(withError('failed', output.items(), pendingError.text))
          return finish({ status: stopReason === 'incomplete' ? 'incomplete' : 'completed', items: output.items() })
      }
    }
  }

  if (pendingError) return finish(withError('failed', output.items(), pendingError.text))
  const status = protocol === 'chat' ? chatResult(choices, true) : protocol ? 'incomplete' : 'unknown'
  return finish({ status, items: output.items() }, terminal)
}

export function parseFinalResponse(text: string, contentType?: string, options?: ParseOptions): FinalResponse {
  const source = text.replace(/^\uFEFF/, '')
  const mediaType = contentType?.split(';', 1)[0].trim().toLowerCase()
  if (mediaType === 'text/event-stream') return parseStream(source, text, options)
  const finish = (result: FinalResponse): FinalResponse => {
    return options?.includeJSON && result.items.some(({ kind }) => kind === 'tool')
      ? { ...result, json: { kind: 'responseJson', read: () => text } }
      : result
  }

  const data = parseJSON(source)
  const value = fields(data)
  if (value) {
    const payload = new Payload(value, source)
    const excelResponse = value.object === undefined && Array.isArray(value.output) && string(value.id)?.startsWith('resp_')
    if (value.object === 'response' || excelResponse) {
      const status = value.error != null ? 'failed' : responseStatus(value.status)
      return finish(withError(status, responseOutput(value, payload, new Output(false, options?.includeJSON)), responseError(value)))
    }
    if (chatResponse(value)) {
      const output = new Output(false, options?.includeJSON)
      const choices = new Map<number, Status>()
      chatOutput(output, choices, payload)
      const status = value.error != null ? 'failed' : chatResult(choices, false)
      return finish(withError(status, output.items(), errorText(value.error)))
    }
    if (value.type === 'message' && Array.isArray(value.content)) {
      const output = new Output(false, options?.includeJSON)
      messageOutput(output, value, payload)
      return finish({ status: messageStatus(value.stop_reason), items: output.items() })
    }
    if (value.type === 'error' || errorText(value.error)) {
      return withError('failed', [], errorText(value.error) || string(value.message) || string(value.code))
    }
  }
  if (data === undefined) {
    if (/^(?:data|event):/m.test(source)) return parseStream(source, text, options)
    if (mediaType === 'text/plain' && source.trim() && !source.includes('\0')) {
      return { status: 'unknown', items: [{ kind: 'text', text: source }] }
    }
  }
  return { status: 'unknown', items: [] }
}
