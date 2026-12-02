# OpenAI 图片预上传前端接入指南

> 面向前端 Agent / 自动化编码 Agent。目标是让前端在生成图片前可先把参考图预上传到后端，拿到 `imgref_...` 后再在 `/v1/images/edits` 或 `/v1/responses` 生图请求中复用该引用。

## 1. 功能概览

预上传解决的问题：

- 大图、多图编辑时，先把参考图上传到上游 ChatGPT backend file service。
- 后续生图请求只传本地引用 `sub2api-image-ref://imgref_...`。
- 后端根据 Redis 中的 `imgref` 元数据找到上游 `file_id`，前端不会看到真实上游 `file_id`。

后端实现特点：

- 预上传图片**直接传到上游**，本地不落地文件。
- 本地只在 Redis 保存 `ipu_...` / `imgref_...` 元数据和 TTL。
- 当前 TTL：**24 小时**。
- Redis 过期后 `imgref` 失效，需要重新预上传。
- 如果生图请求包含未完成、失败、过期或无权限的 `imgref`，后端会拒绝请求。
- 如果生图请求没有 `imgref`，仍保持原有普通图片上传流程，后端会并发上传参考图。

---

## 2. 前置条件

### 2.1 API Key / Group

预上传接口只适用于 OpenAI group。

非 OpenAI group 调用会返回：

```http
404 Not Found
```

### 2.2 后端账号开关

管理员需要在 OpenAI OAuth 账号上开启：

```json
{
  "extra": {
    "openai_oauth_images_backend_enabled": true
  }
}
```

前端管理端中对应开关是：

```text
允许调度生图 backend
```

如果没有任何可用且开启该开关的 OpenAI OAuth backend 账号，预上传会失败，通常返回：

```http
503 Service Unavailable
```

---

## 3. 接口一览

### 3.1 预上传

```http
POST /v1/images/preuploads
POST /images/preuploads
```

认证方式与现有 OpenAI 网关接口一致：

```http
Authorization: Bearer <sub2api_api_key>
```

支持两种请求体：

1. `multipart/form-data`：推荐用于浏览器本地文件。
2. JSON：适用于远程 URL 或已有 data URL。

### 3.2 使用预上传引用生图

已支持：

```http
POST /v1/images/edits
POST /images/edits
POST /v1/responses
POST /responses
```

暂不覆盖 `/v1/chat/completions` 的预上传引用接入。

---

## 4. 预上传请求

## 4.1 multipart：本地文件上传

适用场景：用户从文件选择器选择图片文件。

```ts
async function preuploadImageFiles(apiKey: string, files: File[], model = 'gpt-image-2') {
  const form = new FormData()
  form.append('model', model)

  for (const file of files) {
    form.append('image', file, file.name)
  }

  const res = await fetch('/v1/images/preuploads', {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${apiKey}`,
      // 不要手动设置 Content-Type；浏览器会自动带 boundary。
    },
    body: form,
  })

  if (!res.ok) {
    throw await toOpenAIAPIError(res)
  }

  return (await res.json()) as ImagePreuploadResponse
}
```

curl 示例：

```bash
curl -X POST 'https://your-sub2api.example.com/v1/images/preuploads' \
  -H 'Authorization: Bearer sk-...' \
  -F 'model=gpt-image-2' \
  -F 'image=@/path/to/a.png' \
  -F 'image=@/path/to/b.png'
```

## 4.2 JSON：远程 URL / data URL

适用场景：前端已经拿到图片 URL，或临时内存中已有 data URL。

```ts
async function preuploadImageURLs(apiKey: string, imageURLs: string[], model = 'gpt-image-2') {
  const res = await fetch('/v1/images/preuploads', {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${apiKey}`,
      'Content-Type': 'application/json',
    },
    body: JSON.stringify({
      model,
      images: imageURLs.map((image_url) => ({ image_url })),
    }),
  })

  if (!res.ok) {
    throw await toOpenAIAPIError(res)
  }

  return (await res.json()) as ImagePreuploadResponse
}
```

JSON 请求示例：

```json
{
  "model": "gpt-image-2",
  "images": [
    { "image_url": "https://example.com/reference.png" },
    { "image_url": "data:image/png;base64,iVBORw0KGgo..." }
  ]
}
```

注意：

- 浏览器本地文件优先用 multipart，不要为了预上传把大文件转成 data URL。
- 如果必须用 data URL，不要把请求体写入本地日志、analytics、错误上报。

---

## 5. 预上传响应

响应示例：

```json
{
  "id": "ipu_2f0f8b6d2d3f4f18a9f2a2b1c0d9e8f7",
  "object": "image.preupload",
  "model": "gpt-image-2",
  "status": "ready",
  "expires_at": 1777472400,
  "images": [
    {
      "id": "imgref_8f3c0e9d1c2b4a5f9988776655443322",
      "object": "image.preupload.image",
      "url": "sub2api-image-ref://imgref_8f3c0e9d1c2b4a5f9988776655443322",
      "filename": "reference.png",
      "mime_type": "image/png",
      "size_bytes": 123456,
      "width": 0,
      "height": 0,
      "expires_at": 1777472400
    }
  ]
}
```

TypeScript 类型建议：

```ts
export interface ImagePreuploadResponse {
  id: string
  object: 'image.preupload'
  model: string
  status: 'ready'
  expires_at: number
  images: ImagePreuploadItem[]
}

export interface ImagePreuploadItem {
  id: string // imgref_...
  object: 'image.preupload.image'
  url: `sub2api-image-ref://${string}`
  filename: string
  mime_type: string
  size_bytes: number
  width: number
  height: number
  expires_at: number
}
```

前端应保存：

- `images[].id`
- `images[].url`
- `images[].expires_at`
- 展示用 metadata：`filename` / `mime_type` / `size_bytes`

前端不应该依赖：

- 真实上游 `file_id`：响应不会提供。
- 真实 backend account id：响应不会提供。

---

## 6. 在 `/v1/images/edits` 中使用

### 6.1 字符串形式（推荐）

```ts
async function editImageWithPreupload(apiKey: string, prompt: string, preupload: ImagePreuploadItem) {
  const res = await fetch('/v1/images/edits', {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${apiKey}`,
      'Content-Type': 'application/json',
    },
    body: JSON.stringify({
      model: 'gpt-image-2',
      prompt,
      image: preupload.url,
    }),
  })

  if (!res.ok) {
    throw await toOpenAIAPIError(res)
  }

  return res
}
```

请求体：

```json
{
  "model": "gpt-image-2",
  "prompt": "把背景换成海边",
  "image": "sub2api-image-ref://imgref_8f3c0e9d1c2b4a5f9988776655443322"
}
```

### 6.2 `file_id` 对象形式

```json
{
  "model": "gpt-image-2",
  "prompt": "把背景换成海边",
  "image": {
    "file_id": "imgref_8f3c0e9d1c2b4a5f9988776655443322"
  }
}
```

限制：

- 只允许 `imgref_...`。
- 不允许直接传上游 `file-...`。

---

## 7. 在 `/v1/responses` 中使用

### 7.1 字符串形式（推荐）

```ts
async function responsesImageWithPreupload(apiKey: string, prompt: string, preupload: ImagePreuploadItem) {
  const res = await fetch('/v1/responses', {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${apiKey}`,
      'Content-Type': 'application/json',
    },
    body: JSON.stringify({
      model: 'gpt-image-2',
      input: [
        {
          role: 'user',
          content: [
            { type: 'input_text', text: prompt },
            { type: 'input_image', image_url: preupload.url },
          ],
        },
      ],
    }),
  })

  if (!res.ok) {
    throw await toOpenAIAPIError(res)
  }

  return res
}
```

请求体：

```json
{
  "model": "gpt-image-2",
  "input": [
    {
      "role": "user",
      "content": [
        { "type": "input_text", "text": "把背景换成海边" },
        {
          "type": "input_image",
          "image_url": "sub2api-image-ref://imgref_8f3c0e9d1c2b4a5f9988776655443322"
        }
      ]
    }
  ]
}
```

### 7.2 `file_id` 对象形式

```json
{
  "model": "gpt-image-2",
  "input": [
    {
      "role": "user",
      "content": [
        { "type": "input_text", "text": "把背景换成海边" },
        {
          "type": "input_image",
          "image_url": {
            "file_id": "imgref_8f3c0e9d1c2b4a5f9988776655443322"
          }
        }
      ]
    }
  ]
}
```

---

## 8. 混合预上传与普通图片

后端支持混合：

- 已预上传图片：传 `sub2api-image-ref://imgref_...`
- 新图片：继续传普通 URL / data URL / multipart

后端会：

- 对 `imgref` 直接恢复上游文件引用。
- 对普通图片继续并发上传。
- 保持参考图顺序。

前端建议：

- 如果用户已经点了“预上传”，生图时优先使用 `imgref`。
- 如果用户没有预上传，维持旧流程，把图片随生图请求传给后端即可。
- 不要为了强制预上传而阻断旧流程；预上传是优化路径，不是所有场景的硬依赖。

---

## 9. 推荐前端状态机

预上传 endpoint 当前是同步接口：请求成功返回时 `status` 为 `ready`。

前端仍建议按状态机建模，方便未来兼容异步实现：

```ts
type PreuploadState =
  | { status: 'idle' }
  | { status: 'uploading'; files: File[] }
  | { status: 'ready'; response: ImagePreuploadResponse }
  | { status: 'failed'; error: OpenAIAPIError }
  | { status: 'expired'; previous: ImagePreuploadResponse }
```

使用规则：

- `uploading`：禁用生图按钮，或提示“图片仍在预上传”。
- `ready`：生图请求使用 `images[].url`。
- `failed`：允许重试预上传；不要带旧 `imgref` 生图。
- `expired`：重新预上传。

过期判断：

```ts
function isPreuploadExpired(item: ImagePreuploadItem, skewSeconds = 30) {
  return Date.now() / 1000 >= item.expires_at - skewSeconds
}
```

建议在 `expires_at` 前 30 秒视为即将过期，主动重新预上传。

---

## 10. 错误处理

统一错误解析：

```ts
export interface OpenAIAPIError {
  status: number
  type?: string
  code?: string
  message: string
}

async function toOpenAIAPIError(res: Response): Promise<OpenAIAPIError> {
  let data: any = null
  try {
    data = await res.json()
  } catch {
    // ignore
  }

  const error = data?.error ?? data
  return {
    status: res.status,
    type: error?.type,
    code: error?.code,
    message: error?.message || res.statusText || 'Request failed',
  }
}
```

常见错误：

| 场景 | HTTP | 前端建议 |
|---|---:|---|
| API Key 无效 | 401 | 进入登录/API Key 配置流程 |
| 非 OpenAI group | 404 | 不显示预上传入口或提示当前渠道不支持 |
| 请求体过大 | 413 | 提示压缩图片或减少数量 |
| 没有 backend-enabled OpenAI OAuth 账号 | 503 | 提示管理员开启账号“允许调度生图 backend” |
| Redis / 预上传存储不可用 | 503 | 稍后重试 |
| `imgref` 不存在或过期 | 410 | 清理本地 `imgref`，重新预上传 |
| `imgref` 仍在上传 | 409 | 等待预上传完成，不要立即生图 |
| `imgref` 上传失败 | 409 | 重新预上传 |
| `imgref` 不属于当前用户/API Key/group | 403 | 清理本地 `imgref`，不要重试同引用 |

---

## 11. 安全与日志要求

前端 Agent 必须遵守：

1. 不要把 data URL/base64 写入 console、analytics、error reporting。
2. 不要把 `File` 内容、base64、data URL 放入持久化 store。
3. 可以短期保存 `imgref` 和 metadata，但必须尊重 `expires_at`。
4. 不要把 `imgref` 跨用户、跨 API Key、跨 group 复用。
5. 不要假设 `imgref` 是永久资源。
6. 不要尝试构造或使用真实上游 `file_id`。
7. 不要在客户端暴露“后端账号 id”概念。

推荐本地存储：

```ts
interface CachedPreuploadRef {
  id: string
  url: string
  filename: string
  mime_type: string
  size_bytes: number
  expires_at: number
  ownerScopeKey: string // 例如 `${userId}:${apiKeyId}:${groupId}`；不要跨 scope 复用
}
```

如果前端拿不到 `userId/apiKeyId/groupId`，则不要持久化到 localStorage；只保存在当前页面内存状态。

---

## 12. Agent 自助接入步骤

前端 Agent 接入时按这个 checklist 做：

### Step 1：增加类型

新增或复用：

```ts
interface ImagePreuploadResponse { /* 见第 5 节 */ }
interface ImagePreuploadItem { /* 见第 5 节 */ }
```

### Step 2：增加 API client

实现：

```ts
preuploadImageFiles(files: File[], model?: string): Promise<ImagePreuploadResponse>
preuploadImageURLs(urls: string[], model?: string): Promise<ImagePreuploadResponse>
```

### Step 3：UI 增加预上传入口

推荐交互：

```text
选择参考图 -> 点击/自动触发预上传 -> 展示 ready refs -> 点击生图
```

状态展示：

- uploading：显示进度/禁用生图。
- ready：显示文件名、大小、过期时间。
- failed：显示错误和重试按钮。

### Step 4：生图请求优先用 `imgref`

如果预上传状态是 ready：

```ts
const image = preupload.images[0].url
```

如果没有预上传：

```ts
// 维持旧流程，继续传普通图片 URL/data URL/multipart。
```

### Step 5：处理 410/409

- 410：清理本地引用并重新预上传。
- 409 uploading：等待预上传完成或重新请求预上传。
- 409 failed：重新预上传。

### Step 6：加测试

至少覆盖：

- multipart preupload API client 能返回 `imgref`。
- data URL preupload 不进入日志/错误上报 mock。
- 生图 payload 使用 `sub2api-image-ref://imgref_...`。
- 410 后会清理旧引用并重新预上传。
- 未 ready 时不会发起生图请求。

---

## 13. 最小完整示例

```ts
async function generateWithOptionalPreupload(params: {
  apiKey: string
  prompt: string
  files: File[]
  shouldPreupload: boolean
}) {
  let image: string | undefined

  if (params.shouldPreupload && params.files.length > 0) {
    const preupload = await preuploadImageFiles(params.apiKey, params.files, 'gpt-image-2')
    const first = preupload.images[0]

    if (!first || isPreuploadExpired(first)) {
      throw new Error('Preupload expired before generation')
    }

    image = first.url
  }

  if (image) {
    return fetch('/v1/images/edits', {
      method: 'POST',
      headers: {
        Authorization: `Bearer ${params.apiKey}`,
        'Content-Type': 'application/json',
      },
      body: JSON.stringify({
        model: 'gpt-image-2',
        prompt: params.prompt,
        image,
      }),
    })
  }

  // 没有预上传时：走旧逻辑。
  // 这里示例略；可以继续把图片作为普通 edits 请求的 image/multipart 传给后端。
  return generateWithLegacyImageUpload(params)
}
```

---

## 14. 不要做的事

- 不要把预上传响应中的 `imgref` 当成永久文件 id。
- 不要直接传 `file-...` 到 `image.file_id` 或 `input_image.image_url.file_id`。
- 不要在没有 ready 的情况下发起生图。
- 不要跨用户/API Key/group 复用 `imgref`。
- 不要把 data URL/base64 存到 localStorage、日志或错误上报。
- 不要在前端展示或依赖 backend account id / upstream file id。

---

## 15. 快速排障

### 预上传返回 503：No available backend-enabled OpenAI OAuth accounts

处理：

1. 确认当前 API Key 属于 OpenAI group。
2. 确认至少一个 OpenAI OAuth 账号可用。
3. 确认该账号开启了“允许调度生图 backend”。
4. 确认账号是 backend-routed 的 OAuth 图片账号。

### 生图返回 410

`imgref` 过期或 Redis 中不存在。

处理：

- 删除本地缓存的 `imgref`。
- 重新调用 `/v1/images/preuploads`。

### 生图返回 409：not ready / failed

处理：

- `not ready`：前端不要在预上传请求未完成时生图。
- `failed`：重新预上传。

### 生图返回 403

`imgref` 不属于当前 user/API Key/group。

处理：

- 清理本地引用。
- 不要跨登录态或跨 API Key 复用预上传结果。
