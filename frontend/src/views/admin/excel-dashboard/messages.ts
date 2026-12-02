export const excelDashboardZh = {
  title: 'Excel 请求观测',
  historyTitle: '历史请求',
  detail: {
    title: '请求详情', navigation: '请求详情视图', final: '最终响应', raw: '原始数据', diagnostics: '诊断数据',
    requestInfo: '请求信息', totalDuration: '总耗时',
    statuses: { completed: '响应已完成', incomplete: '响应未完成', failed: '响应失败', unknown: '状态未知' },
    noDiagnostics: '没有诊断记录', noParseErrors: '本次请求无解析错误', toolParsing: '工具调用解析'
  },
  views: { all: '全部 · 最近 1000 条', errors: '错误 · 最近 300 条', live: '实时请求' },
  live: {
    connected: '已连接', count: '{total} 条进行中', range: '显示 {shown} / {total} 条进行中请求', connecting: '正在连接…',
    reconnecting: '连接已中断，正在重连…', forbidden: '没有查看实时请求的权限。', unavailable: '此请求的实时输出已不可用。',
    failed: '实时连接已中断。', empty: '当前没有进行中的请求', retry: '重新连接', output: '实时响应',
    waiting: '等待客户端响应…', truncated: '实时预览仅保留最近一段客户端响应。', ended: '请求已结束，未生成历史记录。'
  },
  requestId: '请求 ID',
  recordId: '记录 ID',
  noRequests: '没有符合条件的请求',
  listFailed: '加载请求列表失败',
  detailFailed: '加载请求详情失败',
  bodyFailed: '读取正文失败',
  finalResponse: {
    reasoning: '思考摘要', text: '回复文本', tool: '工具调用', error: '响应错误', raw: '查看原始数据',
    viewJson: '查看 JSON', toolJson: '调用 JSON', toolEventsJson: '调用事件 JSON', responseJson: '完整响应 JSON',
    terminalResponseJson: '终态响应 JSON', terminalEventJson: '终态事件 JSON', eventsJson: '已捕获的事件 JSON',
    copyJson: '复制 JSON', backToTool: '返回工具调用', rawStream: '原始事件流', copyRaw: '复制原文',
    toolEventsNotice: '仅收到此调用的事件分片，完整调用对象尚未记录。', eventsNotice: '按接收顺序展示已记录的响应分片。',
    partial: '仅记录了部分客户端响应。', unstructured: '此响应格式暂不支持预览。',
    noItems: '没有可预览的响应内容。', large: '正文较大，可手动加载预览。', forbidden: '没有读取客户端响应的权限。'
  },
  columns: {
    request: '时间 / 请求 ID', time: '开始时间', model: '模型', stream: 'Stream', captureState: '记录状态',
    status: '客户端 HTTP', upstreamStatus: '上游 HTTP', duration: '耗时',
    clientRequestSize: '下游请求大小', upstreamRequestSize: '上游请求大小',
    upstreamResponseSize: '上游响应大小', clientResponseSize: '标准响应大小', diagnosticStages: '诊断阶段',
    route: '请求路径', account: '账号', attempts: '上游请求数', errors: '错误数量', errorSummary: '错误'
  },
  errorSources: { local: '本地', upstream: '上游' },
  captureStates: { normal: '正常', diagnostic: '含诊断', incomplete: '记录不全', error: '错误记录' },
  streamValues: { yes: '是', no: '否' },
  copyRequestId: '复制请求 ID',
  finishedAt: '结束时间',
  preRoutingFailure: '选账号前解析失败 · Excel 归属待定',
  attemptName: '上游请求 {number}',
  beforeUpstream: '发送上游前',
  attemptKinds: { initial: '首次发送', retry: '重试', repair: '协议修复', upload: '附件上传' },
  upstreamError: '上游错误',
  bodies: { client_request: '客户端请求', upstream_request: '上游请求', upstream_response: '上游响应', client_response: '客户端响应' },
  bodyStates: { complete: '已完整记录', ended_after_terminal: '按完成事件结束', not_sent: '未发送', interrupted: '记录中断', short_write: '写入不完整', unavailable: '正文不可用' },
  bodySize: '{size} 字节',
  byteCounts: '已观测 {observed} 字节 · 可读取 {stored} 字节',
  bodyLabel: '请求与响应正文',
  attemptLabel: '上游请求',
  emptyBody: '正文为空',
  noBodyBytes: '没有可读取的字节',
  binaryBody: '二进制正文',
  openBody: '加载正文预览',
  downloadBody: '下载原始字节',
  rawView: '原文',
  formattedView: '格式化 JSON',
  bodyDisplay: {
    plain: '展示文本', copy: '复制展示文本',
    unavailable: '无法生成正文预览，可下载原始字节。',
    tooLarge: '正文超过预览大小限制，可下载原始字节。',
    failed: '读取正文预览失败。'
  },
  attachments: {
    title: '图片与附件', unknownType: '未知类型',
    download: '下载附件', preview: '预览图片', hide: '关闭预览',
    invalid: '附件数据无效', failed: '读取附件失败，请重试。',
    previewFailed: '无法显示图片，可下载附件查看。'
  },
  diagnostics: '工具与解析诊断',
  configuration: '工具提示词与配置',
  calls: '工具调用',
  errors: '逐项诊断',
  unnamedTool: '工具调用',
  errorNumber: '错误 {number}',
  diagnosticNumber: '诊断 {number}',
  yes: '开启',
  no: '关闭',
  fields: {
    stage: '步骤', message: '原始错误', chain: '错误链', tool_name: '工具名', call_id: '调用 ID', path: '字段路径',
    offset: '偏移', input: '出错时的输入', expected: '期望值', actual: '实际值', protocol: '协议',
    tool_choice: '工具选择（tool_choice）', parallel: '并行工具调用', catalog: '实际工具目录', bindings: 'JSON RAW 字段绑定',
    prompt: '实际发送的提示词', raw: '原生载荷', arguments: '还原后的参数', schema: '校验用 Schema'
  }
}

export function formatUpstreamRequestLabel(
  number: number,
  kind: string | undefined,
  translate: (key: string, values: { number: number }) => string
): string {
  if (!kind) return translate('admin.excelDashboard.attemptName', { number })
  const label = Object.prototype.hasOwnProperty.call(excelDashboardZh.attemptKinds, kind)
    ? translate(`admin.excelDashboard.attemptKinds.${kind}`, { number })
    : kind
  return `${number} · ${label}`
}

type LocaleShape<T> = { [K in keyof T]: T[K] extends string ? string : LocaleShape<T[K]> }

export const excelDashboardEn: LocaleShape<typeof excelDashboardZh> = {
  title: 'Excel Request Observability',
  historyTitle: 'Request history',
  detail: {
    title: 'Request details', navigation: 'Request detail views', final: 'Final response', raw: 'Raw data', diagnostics: 'Diagnostics',
    requestInfo: 'Request information', totalDuration: 'Total duration',
    statuses: { completed: 'Response completed', incomplete: 'Response incomplete', failed: 'Response failed', unknown: 'Unknown status' },
    noDiagnostics: 'No diagnostics recorded', noParseErrors: 'No parsing errors recorded', toolParsing: 'Tool call parsing'
  },
  views: { all: 'All · Latest 1,000', errors: 'Errors · Latest 300', live: 'Live requests' },
  live: {
    connected: 'Connected', count: '{total} in progress', range: 'Showing {shown} of {total} in-progress requests', connecting: 'Connecting…',
    reconnecting: 'Connection interrupted. Reconnecting…', forbidden: 'You do not have permission to view live requests.',
    unavailable: 'Live output for this request is unavailable.', failed: 'The live connection was interrupted.',
    empty: 'No requests in progress', retry: 'Reconnect', output: 'Live response', waiting: 'Waiting for the client response…',
    truncated: 'The live preview keeps only the most recent captured output.', ended: 'The request ended without a saved record.'
  },
  requestId: 'Request ID',
  recordId: 'Record ID',
  noRequests: 'No matching requests',
  listFailed: 'Could not load requests',
  detailFailed: 'Could not load request details',
  bodyFailed: 'Could not read the body',
  finalResponse: {
    reasoning: 'Reasoning summary', text: 'Reply', tool: 'Tool call', error: 'Response error', raw: 'View raw data',
    viewJson: 'View JSON', toolJson: 'Tool call JSON', toolEventsJson: 'Tool call events JSON', responseJson: 'Full response JSON',
    terminalResponseJson: 'Terminal response JSON', terminalEventJson: 'Terminal event JSON', eventsJson: 'Captured events JSON',
    copyJson: 'Copy JSON', backToTool: 'Back to tool call', rawStream: 'Raw event stream', copyRaw: 'Copy raw',
    toolEventsNotice: 'Only event fragments were captured for this call. The complete call object is unavailable.',
    eventsNotice: 'Captured response fragments are shown in arrival order.',
    partial: 'Only part of the client response was captured.', unstructured: 'Preview is unavailable for this response format.',
    noItems: 'No response content to preview.', large: 'This body is large. Load the preview on demand.',
    forbidden: 'You do not have permission to read the client response.'
  },
  columns: {
    request: 'Time / Request ID', time: 'Started', model: 'Model', stream: 'Stream', captureState: 'Capture status',
    status: 'Client HTTP', upstreamStatus: 'Upstream HTTP', duration: 'Duration',
    clientRequestSize: 'Client request size', upstreamRequestSize: 'Upstream request size',
    upstreamResponseSize: 'Upstream response size', clientResponseSize: 'Client response size', diagnosticStages: 'Diagnostic stages',
    route: 'Route', account: 'Account', attempts: 'Upstream requests', errors: 'Error count', errorSummary: 'Error'
  },
  errorSources: { local: 'Local', upstream: 'Upstream' },
  captureStates: { normal: 'Normal', diagnostic: 'With diagnostics', incomplete: 'Incomplete', error: 'Error record' },
  streamValues: { yes: 'Yes', no: 'No' },
  copyRequestId: 'Copy request ID',
  finishedAt: 'Finished',
  preRoutingFailure: 'Parsing failed before account selection · Excel attribution pending',
  attemptName: 'Upstream request {number}',
  beforeUpstream: 'Before upstream send',
  attemptKinds: { initial: 'Initial send', retry: 'Retry', repair: 'Protocol repair', upload: 'Attachment upload' },
  upstreamError: 'Upstream error',
  bodies: { client_request: 'Client request', upstream_request: 'Upstream request', upstream_response: 'Upstream response', client_response: 'Client response' },
  bodyStates: { complete: 'Complete', ended_after_terminal: 'Ended at completion event', not_sent: 'Not sent', interrupted: 'Interrupted', short_write: 'Partial write', unavailable: 'Body unavailable' },
  bodySize: '{size} bytes',
  byteCounts: '{observed} bytes observed · {stored} bytes readable',
  bodyLabel: 'Request and response bodies',
  attemptLabel: 'Upstream request',
  emptyBody: 'Empty body',
  noBodyBytes: 'No readable bytes',
  binaryBody: 'Binary body',
  openBody: 'Load body preview',
  downloadBody: 'Download raw bytes',
  rawView: 'Raw',
  formattedView: 'Format JSON',
  bodyDisplay: {
    plain: 'Plain display text', copy: 'Copy displayed text',
    unavailable: 'Body preview is unavailable. You can download the raw bytes.',
    tooLarge: 'The body exceeds the preview size limit. You can download the raw bytes.',
    failed: 'Could not load the body preview.'
  },
  attachments: {
    title: 'Images and attachments', unknownType: 'Unknown type',
    download: 'Download attachment', preview: 'Preview image', hide: 'Close preview',
    invalid: 'Invalid attachment data', failed: 'Could not load the attachment. Try again.',
    previewFailed: 'Could not display the image. You can download the attachment.'
  },
  diagnostics: 'Tool and parsing diagnostics',
  configuration: 'Tool prompts and configuration',
  calls: 'Tool calls',
  errors: 'Individual diagnostics',
  unnamedTool: 'Tool call',
  errorNumber: 'Error {number}',
  diagnosticNumber: 'Diagnostic {number}',
  yes: 'On',
  no: 'Off',
  fields: {
    stage: 'Stage', message: 'Original error', chain: 'Error chain', tool_name: 'Tool name', call_id: 'Call ID', path: 'Field path',
    offset: 'Offset', input: 'Input at failure', expected: 'Expected value', actual: 'Actual value', protocol: 'Protocol',
    tool_choice: 'Tool choice (tool_choice)', parallel: 'Parallel tool calls', catalog: 'Effective tool catalog', bindings: 'JSON RAW field bindings',
    prompt: 'Prompt sent upstream', raw: 'Native payload', arguments: 'Restored arguments', schema: 'Validation schema'
  }
}
