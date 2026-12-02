import { describe, expect, it } from 'vitest'
import { parseFinalResponse } from './finalResponse'

const sse = (...events: object[]): string => events.map((event) => `data: ${JSON.stringify(event)}\n\n`).join('')

function inspect(source: string, contentType = 'text/event-stream') {
  const response = parseFinalResponse(source, contentType, { includeJSON: true })
  return { ...response, tools: response.items.filter((item) => item.kind === 'tool') }
}

describe('parseFinalResponse', () => {
  it('keeps Responses JSON output order, public summaries, and exact tool arguments', () => {
    const args = '{ "id": 9007199254740993, "id": 0e+03, "label": "\\u4e2d" }'
    const input = 'first line\n  second line '
    const source = JSON.stringify({ object: 'response', status: 'completed', output: [
      { type: 'message', content: [{ type: 'output_text', text: '  first\n' }] },
      { type: 'reasoning', content: [{ type: 'reasoning_text', text: 'private' }],
        encrypted_content: 'sealed', summary: [{ type: 'summary_text', text: 'Public summary' }] },
      { type: 'function_call', id: 'item-1', call_id: 'call-1', name: 'lookup', arguments: args },
      { type: 'custom_tool_call', id: 'item-2', call_id: 'call-2', name: 'search', input },
      { type: 'reasoning', encrypted_content: 'sealed only' },
      { type: 'function_call_output', output: 'internal result' },
      { type: 'message', content: [{ type: 'refusal', refusal: 'Cannot continue' }] }
    ] })
    expect(parseFinalResponse(source, 'application/json; charset=utf-8')).toEqual({
      status: 'completed',
      items: [
        { kind: 'text', text: '  first\n' },
        { kind: 'reasoning', text: 'Public summary' },
        { kind: 'tool', name: 'lookup', callId: 'call-1', arguments: args },
        { kind: 'tool', name: 'search', callId: 'call-2', arguments: input },
        { kind: 'text', text: 'Cannot continue' }
      ]
    })
  })

  it('recognizes the Excel Responses JSON envelope without an object field', () => {
    const response = {
      id: 'resp_excel', model: 'test-model', status: 'completed', usage: { input_tokens: 100, output_tokens: 20 },
      output: [{ type: 'message', content: [{ type: 'output_text', text: 'Excel response' }] }]
    }
    expect(parseFinalResponse(JSON.stringify(response), 'application/json')).toEqual({
      status: 'completed', items: [{ kind: 'text', text: 'Excel response' }]
    })
    expect(parseFinalResponse(JSON.stringify({ ...response, id: 'task_excel' }))).toEqual({ status: 'unknown', items: [] })
  })

  it('prefers the ordered terminal Responses snapshot over duplicated streaming content', () => {
    const source = '\uFEFF: keepalive\r\n\r\n' +
      'id: 104\r\nevent: response.output_text.delta\r\ndata: {"output_index":1,\r\ndata: "delta":"draft"}\r\n\r\n' +
      'event: response.completed\r\ndata: {"response":{"status":"completed","output":[\r\n' +
      'data: {"type":"reasoning","summary":[{"type":"summary_text","text":"Summary"}]},\r\n' +
      'data: {"type":"message","content":[{"type":"output_text","text":"Final text"}]}]}}\r\n\r\n'
    expect(parseFinalResponse(source, 'TEXT/EVENT-STREAM; charset=utf-8')).toEqual({
      status: 'completed',
      items: [{ kind: 'reasoning', text: 'Summary' }, { kind: 'text', text: 'Final text' }]
    })
  })

  it('shows native web search once in JSON and SSE, alongside direct Responses text items', () => {
    const action = { type: 'search', query: 'weather', sources: [{ type: 'url', url: 'https://example.com/source' }] }
    const search = { type: 'web_search_call', id: 'search_native', action }
    const output = [
      search,
      { type: 'output_text', text: 'Answer' },
      { type: 'text', text: 'Details' },
      { type: 'refusal', refusal: 'Unavailable' }
    ]
    const response = { object: 'response', status: 'completed', output }
    const stream = sse(
      { type: 'response.web_search_call.in_progress', output_index: 0, item_id: search.id },
      { type: 'response.output_item.added', output_index: 0, item: { type: search.type, id: search.id } },
      { type: 'response.web_search_call.completed', output_index: 0, item_id: search.id },
      ...output.map((item, output_index) => ({ type: 'response.output_item.done', output_index, item }))
    )
    const expected = {
      status: 'completed', items: [
        { kind: 'tool', name: 'web_search', callId: 'search_native', arguments: JSON.stringify(action) },
        { kind: 'text', text: 'Answer' },
        { kind: 'text', text: 'Details' },
        { kind: 'text', text: 'Unavailable' }
      ]
    }
    expect(parseFinalResponse(JSON.stringify(response))).toEqual(expected)
    expect(parseFinalResponse(stream + sse({ type: 'response.completed', response }))).toEqual(expected)
    expect(parseFinalResponse(stream + sse({ type: 'response.completed', response: { ...response, output: [] } }))).toEqual(expected)
  })

  it('folds Responses deltas and done records by item and content identity when terminal output is empty', () => {
    const source = sse(
      { type: 'response.reasoning_summary_part.added', output_index: 0, part: { type: 'summary_text', text: '' } },
      { type: 'response.reasoning_summary_text.delta', output_index: 0, delta: 'Public' },
      { type: 'response.reasoning_summary_text.done', output_index: 0, text: 'Public summary' },
      { type: 'response.reasoning_text.delta', output_index: 0, delta: 'private' },
      { type: 'response.function_call_arguments.delta', call_id: 'call-1', delta: '{ "id": ' },
      { type: 'response.custom_tool_call_input.delta', item_id: 'item-2', delta: 'first ' },
      { type: 'response.function_call_arguments.delta', output_index: 1, delta: '9007199254740993 }' },
      { type: 'response.custom_tool_call_input.delta', output_index: 2, item_id: 'item-2', delta: 'part' },
      { type: 'response.output_item.done', output_index: 1, item: { type: 'function_call', id: 'item-1', call_id: 'call-1', name: 'lookup' } },
      { type: 'response.output_item.done', output_index: 2, item: { type: 'custom_tool_call', id: 'item-2', call_id: 'call-2', name: 'search', input: 'first part' } },
      { type: 'response.output_text.delta', output_index: 3, delta: 'A' },
      { type: 'response.output_text.done', output_index: 3, text: 'AB' },
      { type: 'response.content_part.done', output_index: 3, part: { type: 'output_text', text: 'AB' } },
      { type: 'response.output_text.delta', output_index: 3, content_index: 1, delta: 'C' },
      { type: 'response.completed', response: { status: 'completed', output: [] } }
    )
    expect(parseFinalResponse(source)).toEqual({
      status: 'completed',
      items: [
        { kind: 'reasoning', text: 'Public summary' },
        { kind: 'tool', name: 'lookup', callId: 'call-1', arguments: '{ "id": 9007199254740993 }' },
        { kind: 'tool', name: 'search', callId: 'call-2', arguments: 'first part' },
        { kind: 'text', text: 'AB' },
        { kind: 'text', text: 'C' }
      ]
    })
  })

  it('shows only dispatched content for a stream cut before its terminal frame delimiter', () => {
    const source = sse(
      { type: 'response.output_item.added', item: { type: 'function_call', id: 'item-1', call_id: 'call-1', name: 'lookup', arguments: '' } },
      { type: 'response.function_call_arguments.delta', item_id: 'item-1', delta: '{ "id": ' },
      { type: 'response.output_text.delta', output_index: 1, delta: 'Partial text' }
    ) + 'data: {"type":"response.completed","response":{"status":"completed","output":[]}}\n'
    expect(parseFinalResponse(source, 'text/event-stream')).toEqual({
      status: 'incomplete',
      items: [
        { kind: 'tool', name: 'lookup', callId: 'call-1', arguments: '{ "id": ' },
        { kind: 'text', text: 'Partial text' }
      ]
    })
    expect(parseFinalResponse(sse({ type: 'response.done', response: { output: [] } })).status).toBe('incomplete')
  })

  it('shows client failure details and preserves visible content before a failed or incomplete terminal', () => {
    const visible = { type: 'response.output_text.delta', delta: 'Partial result' }
    expect(parseFinalResponse(sse(visible, { type: 'response.failed', response: { error: { message: 'Request failed' }, output: [] } }))).toEqual({
      status: 'failed', items: [{ kind: 'text', text: 'Partial result' }, { kind: 'error', text: 'Request failed' }]
    })
    expect(parseFinalResponse(sse(visible, { type: 'response.incomplete', response: { incomplete_details: { reason: 'max_output_tokens' } } }))).toEqual({
      status: 'incomplete', items: [{ kind: 'text', text: 'Partial result' }, { kind: 'error', text: 'max_output_tokens' }]
    })
    expect(parseFinalResponse('{"error":{"message":"Invalid request","internal":"ignore"}}')).toEqual({
      status: 'failed', items: [{ kind: 'error', text: 'Invalid request' }]
    })
  })

  it('uses the definitive Responses event after an early error and retains a standalone error', () => {
    const early = { type: 'error', error: { message: 'Early error' } }
    const completed = { type: 'response.completed', response: { output: [
      { type: 'message', content: [{ type: 'output_text', text: 'Recovered response' }] }
    ] } }
    expect(parseFinalResponse(sse(early, completed))).toEqual({
      status: 'completed', items: [{ kind: 'text', text: 'Recovered response' }]
    })
    expect(parseFinalResponse(sse(early, {
      type: 'response.failed', response: { error: { message: 'Definitive failure' } }
    }))).toEqual({ status: 'failed', items: [{ kind: 'error', text: 'Definitive failure' }] })
    expect(parseFinalResponse(sse(early))).toEqual({
      status: 'failed', items: [{ kind: 'error', text: 'Early error' }]
    })
    expect(parseFinalResponse(sse({ type: 'response.error', error: { message: 'Responses error' } }))).toEqual({
      status: 'failed', items: [{ kind: 'error', text: 'Responses error' }]
    })
  })

  it('reads Chat Completions client JSON containing visible reasoning, content, and calls', () => {
    const source = '{"object":"chat.completion","choices":[{"index":0,"finish_reason":"tool_calls","message":{' +
      '"reasoning_content":"summary","reasoning":"duplicate alias","content":"intro","tool_calls":[' +
      '{"id":"c1","function":{"name":"call","arguments":{ "id": 9007199254740993 }}}]}}]}'
    expect(parseFinalResponse(source)).toEqual({
      status: 'completed',
      items: [
        { kind: 'reasoning', text: 'summary' }, { kind: 'text', text: 'intro' },
        { kind: 'tool', name: 'call', callId: 'c1', arguments: '{ "id": 9007199254740993 }' }
      ]
    })
  })

  it('joins text and reasoning in a single Chat Completions choice without an index', () => {
    const source = sse(
      { object: 'chat.completion.chunk', choices: [{ delta: { content: 'Hel', reasoning_content: 'Summ' } }] },
      { object: 'chat.completion.chunk', choices: [{ delta: { content: 'lo', reasoning_content: 'ary' } }] },
      { object: 'chat.completion.chunk', choices: [{ delta: {}, finish_reason: 'stop' }] }
    ) + 'data: [DONE]\n\n'
    const expected = { status: 'completed', items: [
      { kind: 'reasoning', text: 'Summary' }, { kind: 'text', text: 'Hello' }
    ] }
    expect(parseFinalResponse(source, 'text/event-stream')).toEqual(expected)
    expect(parseFinalResponse(source, 'text/event-stream', { includeJSON: true })).toEqual(expected)
  })

  it('keeps interleaved Chat Completions choices and tools distinct', () => {
    const chunk = (index: number, delta: object, finish_reason: string | null = null) => ({
      object: 'chat.completion.chunk', choices: [{ index, delta, finish_reason }]
    })
    const source = sse(
      chunk(0, { reasoning: 'Summary' }),
      chunk(0, { tool_calls: [
        { index: 0, id: 'c1', function: { name: 'first', arguments: '{"a":' } },
        { index: 1, id: 'c2', function: { name: 'second', arguments: '{"b":' } }
      ] }),
      chunk(1, { content: 'Choice two' }),
      chunk(0, { tool_calls: [{ index: 1, function: { arguments: '2}' } }] }),
      chunk(0, { tool_calls: [{ id: 'c1', function: { arguments: '9007199254740993}' } }] })
    )
    const items = [
      { kind: 'reasoning', text: 'Summary' },
      { kind: 'tool', name: 'first', callId: 'c1', arguments: '{"a":9007199254740993}' },
      { kind: 'tool', name: 'second', callId: 'c2', arguments: '{"b":2}' },
      { kind: 'text', text: 'Choice two' }
    ]
    expect(parseFinalResponse(source + 'data: [DONE]\n\n')).toEqual({ status: 'incomplete', items })
    expect(parseFinalResponse(source + sse(chunk(0, {}, 'tool_calls'), chunk(1, {}, 'stop')) + 'data: [DONE]\n\n')).toEqual({
      status: 'completed', items
    })
    expect(parseFinalResponse(source + sse(chunk(0, {}, 'tool_calls'), chunk(1, {}, 'length'))).status).toBe('incomplete')
  })

  it('keeps Anthropic JSON tool input slices with whitespace, repeated keys and nested original numbers', () => {
    const input = '{ "x" : 1e+50, "x": [-0, {"large":9007199254740993, "escaped":"\\u0041"}] }'
    const source = '{"type":"message","role":"assistant","stop_reason":"tool_use","content":[' +
      '{"type":"redacted_thinking","data":"hidden"},' +
      '{"type":"thinking","thinking":"Public","signature":"hidden"},' +
      '{"type":"tool_use","id":"t1","name":"lookup","input":' + input + '},' +
      '{"type":"tool_use","id":"t2","name":"other","input":{"chosen": "last"}},' +
      '{"type":"text","text":"Done"}]}'
    expect(parseFinalResponse(source)).toEqual({
      status: 'completed', items: [
        { kind: 'reasoning', text: 'Public' },
        { kind: 'tool', name: 'lookup', callId: 't1', arguments: input },
        { kind: 'tool', name: 'other', callId: 't2', arguments: '{"chosen": "last"}' },
        { kind: 'text', text: 'Done' }
      ]
    })
  })

  it('reads Anthropic SSE named events, accumulates public deltas, and observes message_stop', () => {
    const source = 'event: message_start\ndata: {"message":{"type":"message","content":[]}}\n\n' + sse(
      { type: 'content_block_start', index: 0, content_block: { type: 'thinking', thinking: '' } },
      { type: 'content_block_delta', index: 0, delta: { type: 'thinking_delta', thinking: 'Summary' } },
      { type: 'content_block_delta', index: 0, delta: { type: 'signature_delta', signature: 'hidden' } },
      { type: 'content_block_start', index: 1, content_block: { type: 'text', text: 'First ' } },
      { type: 'content_block_delta', index: 1, delta: { type: 'text_delta', text: 'part' } },
      { type: 'content_block_start', index: 2, content_block: { type: 'tool_use', id: 't1', name: 'lookup', input: {} } },
      { type: 'content_block_delta', index: 2, delta: { type: 'input_json_delta', partial_json: '{ "id":' } },
      { type: 'content_block_delta', index: 2, delta: { type: 'input_json_delta', partial_json: ' 9007199254740993 }' } },
      { type: 'content_block_stop', index: 2 },
      { type: 'message_delta', delta: { stop_reason: 'tool_use' } }
    )
    const items = [
      { kind: 'reasoning', text: 'Summary' }, { kind: 'text', text: 'First part' },
      { kind: 'tool', name: 'lookup', callId: 't1', arguments: '{ "id": 9007199254740993 }' }
    ]
    expect(parseFinalResponse(source)).toEqual({ status: 'incomplete', items })
    expect(parseFinalResponse(source + 'event: message_stop\ndata: {}\n\n')).toEqual({ status: 'completed', items })
    expect(parseFinalResponse(source + sse({ type: 'error', error: { type: 'overloaded_error', message: 'Overloaded' } }))).toEqual({
      status: 'failed', items: [...items, { kind: 'error', text: 'Overloaded' }]
    })
  })

  it.each([
    ['{"status":"completed","output":[{"type":"message","text":"metadata"}]}', 'application/json'],
    ['{"data":[{"url":"https://image.example/img"}]}', 'application/json'],
    ['{"input_tokens":12}', 'application/json'],
    ['["unknown JSON"]', 'text/plain'],
    ['arbitrary response', undefined],
    ['data: [DONE]\n\n', 'text/event-stream'],
    ['data: {"status":"completed","data":"unknown"}\n\n', 'text/event-stream']
  ])('leaves unsupported content to the raw viewer (%s)', (source, contentType) => {
    expect(parseFinalResponse(source, contentType)).toEqual({ status: 'unknown', items: [] })
  })

  it('keeps the terminal text preview for responses without tools even when JSON inspection is enabled', () => {
    const source = sse(
      { type: 'response.output_text.delta', output_index: 0, delta: 'Draft' },
      { type: 'response.completed', response: { output: [
        { type: 'output_text', text: '' }, { type: 'output_text', text: 'Final reply' }
      ] } }
    )
    const response = parseFinalResponse(source, 'text/event-stream', { includeJSON: true })
    expect(response).toEqual({ status: 'completed', items: [{ kind: 'text', text: 'Final reply' }] })
  })

  it('keeps the original response and exact call slices when an envelope member is repeated', () => {
    const call = '{ "type":"tool_use","id":"selected","name":"inspect","input":{"4":9007199254740993,"1":0e+03,"4":2},"provider":{"tag":"\\u0041"} }'
    const irrelevant = '{"type":"tool_use","id":"discarded","name":"other","input":{"value":0}}'
    const source = `\uFEFF {"type":"message","stop_reason":"tool_use","content":[${irrelevant}],"content":[${call}]}\r\n`
    const response = inspect(source, 'application/json')
    expect(response.json?.kind).toBe('responseJson')
    expect(response.json?.read()).toBe(source)
    expect(response.tools.map(({ callId, json }) => [callId, json?.kind, json?.read()])).toEqual([
      ['selected', 'toolJson', call]
    ])
  })

  it('uses the whole Responses terminal object and preserves earlier tools absent from its output', () => {
    const done = '{ "id":"a","call_id":"call-a","type":"function_call","name":"lookup","arguments":"{}","done_extra":-0 }'
    const native = '{"type":"web_search_call","id":"b","status":"completed","action":{"query":"weather"}}'
    const terminal = `{ "status":"completed","model":"fixture","output":[${native}],"usage":{"total_tokens":9007199254740993},"extra":1e+03,"extra":2 }`
    const finishedA = `data: {"type":"response.output_item.done","output_index":0,"item":${done}}\n\n`
    const source = finishedA + sse({ type: 'response.web_search_call.in_progress', output_index: 1, item_id: 'b' }) +
      `event: response.completed\ndata: {"response":${terminal},"sequence_number":13}\n\ndata: [DONE]\n\n`
    const response = inspect(source)
    expect(response.status).toBe('completed')
    expect(response.json?.kind).toBe('terminalResponseJson')
    expect(response.json?.read()).toBe(terminal)
    expect(response.rawStream?.read()).toBe(source)
    expect(response.tools.map(({ callId, json }) => [callId, json?.kind, json?.read()])).toEqual([
      ['b', 'toolJson', native], ['call-a', 'toolJson', done]
    ])
  })

  it('labels an actual terminal event separately when it contains no response object', () => {
    const added = { type: 'response.output_item.added', item: { type: 'function_call', call_id: 'c0', name: 'lookup', arguments: '' } }
    const reported = '{ "type":"response.incomplete","sequence_number":9007199254740993,"code":"early" }'
    const response = inspect(sse(added) + `data: ${reported}\n\n`)
    expect(response.json?.kind).toBe('terminalEventJson')
    expect(response.json?.read()).toBe(reported)
    expect(response.tools[0].json?.kind).toBe('toolEventsJson')
    expect(JSON.parse(response.tools[0].json!.read())).toEqual([added])
  })

  it('keeps the actual per-call Responses events in order and excludes unidentifiable fragments', () => {
    const startA = { type: 'response.output_item.added', output_index: 0, item: { type: 'function_call', call_id: 'c1', id: 'a', name: 'one' } }
    const startB = { type: 'response.output_item.added', output_index: 1, item: { type: 'function_call', call_id: 'c2', id: 'b', name: 'two' } }
    const fragmentA = { type: 'response.function_call_arguments.delta', item_id: 'a', delta: '{' }
    const fragmentB = { type: 'response.function_call_arguments.delta', output_index: 1, delta: '[' }
    const missingID = { type: 'response.function_call_arguments.delta', delta: 'must remain unassigned' }
    const doneA = { type: 'response.output_item.done', output_index: 0, item: { type: 'function_call', call_id: 'c1', id: 'a', name: 'one' } }
    const events = [startA, startB, fragmentA, missingID, fragmentB, fragmentA, doneA]
    const source = sse(...events) + 'data: {"unfinished":'
    const response = inspect(source)
    expect(response.json?.kind).toBe('eventsJson')
    expect(JSON.parse(response.json!.read())).toEqual(events)
    expect(response.rawStream?.read()).toBe(source)
    expect(response.tools.map(({ callId, json }) => [callId, json?.kind, JSON.parse(json!.read())])).toEqual([
      ['c1', 'toolEventsJson', [startA, fragmentA, fragmentA, doneA]],
      ['c2', 'toolEventsJson', [startB, fragmentB]]
    ])
  })

  it('separates Chat Completions choice and tool indexes without making chunks into a final object', () => {
    const frame = (choice: number | undefined, tool: object) => ({
      object: 'chat.completion.chunk', choices: [{ index: choice, delta: { tool_calls: [tool] } }]
    })
    const startA = frame(0, { index: 0, id: 'call-a', function: { name: 'one' } })
    const startB = frame(1, { index: 0, id: 'call-b', function: { name: 'two' } })
    const deliveredA = frame(0, { index: 0, function: { arguments: '{"a":1}' } })
    const deliveredB = frame(1, { index: 0, function: { arguments: '{"b":2}' } })
    const missingPosition = frame(0, { function: { arguments: 'unknown position' } })
    const missingChoice = frame(undefined, { index: 0, function: { arguments: 'unknown choice' } })
    const response = inspect(sse(startA, startB, missingPosition, deliveredB, missingChoice, deliveredA) + 'data: [DONE]\n\n')
    expect(response.json?.kind).toBe('eventsJson')
    expect(response.tools.map(({ callId, json }) => [callId, json?.kind, JSON.parse(json!.read())])).toEqual([
      ['call-a', 'toolEventsJson', [startA, deliveredA]], ['call-b', 'toolEventsJson', [startB, deliveredB]]
    ])
  })

  it('shows the original Messages start, input and stop frames associated with each block', () => {
    const start = { type: 'content_block_start', index: 3, content_block: { type: 'tool_use', name: 'lookup', id: 'tool-3', input: {} } }
    const input = { type: 'content_block_delta', index: 3, delta: { type: 'input_json_delta', partial_json: '{"n":9007199254740993}' } }
    const other = { type: 'content_block_delta', index: 2, delta: { type: 'text_delta', text: 'Another block' } }
    const stop = { type: 'content_block_stop', index: 3 }
    const finish = { type: 'message_stop' }
    const response = inspect(sse(start, other, input, stop, finish))
    expect(response.json?.kind).toBe('eventsJson')
    expect(JSON.parse(response.json!.read())).toEqual([start, other, input, stop, finish])
    expect(response.tools[0].json?.kind).toBe('toolEventsJson')
    expect(JSON.parse(response.tools[0].json!.read())).toEqual([start, input, stop])
  })

  it('renders declared plain text without inferring completion', () => {
    const text = '  client text\n  exactly as sent  '
    expect(parseFinalResponse(text, 'text/plain; charset=utf-8')).toEqual({
      status: 'unknown', items: [{ kind: 'text', text }]
    })
  })
})
