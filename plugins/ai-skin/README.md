# AI 皮肤工坊（测试版） (`wishingskin.ai-skin`)

> [!NOTE]
> 本插件当前处于 `0.1.0-beta.4` 测试版阶段，视觉生成算法与前端交互仍在持续打磨中。

通过自然语言描述生成标准 64×64 Minecraft 皮肤以及 64×32 / 128×64 / 256×128 披风与匹配鞘翅，支持多协议模型列表拉取、多草案并行生成与择一投影结算、纯文本 D2-Strict 分面像素精绘、云端图像 B2-v2 正交投影与外部专用算力节点，并可一键流转至 `wishingskin.skin-editor` 精修或 `wishingskin.render-card` 导出透明背景海报。

- **插件标识**：`wishingskin.ai-skin`
- **当前版本**：`0.1.0-beta.4`（Pre-release）
- **协议版本**：`protocol: 2`
- **前端入口**：
  - 管理端 `admin.html`（查看引擎可用状态、发起管理测试与清理日志）
  - 用户工作区 `studio.html`（`slot: user.tools`）

## 生成引擎模式

- **纯文本 AI 像素精绘 (`structured_llm`)**：支持 OpenAI Chat Completions、OpenAI Responses、Anthropic Messages 与 Google Gemini 协议，以及非流式 JSON / SSE 流式 / NDJSON 响应自动适配；皮肤模式默认使用 `pixel_grid`（D2-Strict 分面像素网格直绘）并兼容 `recipe` 模板，披风模式支持 AI 输出 `10×16` 纹章阵列并自动生成匹配鞘翅与侧面边缘。
- **云端图像正交投影 (`image_api`)**：支持 OpenAI Images、OpenAI Responses、OpenAI Chat 多模态出图以及 Google Gemini / Imagen 协议；支持一次并行生成 **2–3 版草案**（任务进入 `awaiting_selection` 状态且**选定前不扣费**），由用户对比后调用 `POST /jobs/select` 完成投影/清洗与单次积分结算；同时支持将艺术插画自动裁切量化至 `64×32`~`256×128` 披风与鞘翅双 UV。
- **外部专用算力节点 (`async_worker`)**：对接自定义 HTTP 推理节点（支持透传 `assetKind`、`width`、`height` 及异步轮询）。
- **内置免密钥本地演示引擎 (`local_demo`)**：管理员开启 `allow_local_fallback` 后，可在无外部 API 时演示合成皮肤及多分辨率披风/鞘翅。
- **跨工具联动**：工作台探测到宿主的 `wishingskin.skin-editor` 或 `wishingskin.render-card` 时，支持分别传送皮肤/披风草稿进行像素精修，或通过 `draftPoster` 上下文一键生成透明背景角色海报。

## 用户自带 API Key (BYOK) 与多协议适配

管理员开启 `allow_byok` 后，登录用户可在工作台「自带 API Key (BYOK)」面板中临时填写自己的文本模型（`structured_llm`）或图像模型（`image_api`）接口地址、模型名称与 API Key，可通过 `POST /models` 一键拉取可用模型列表，并通过 `POST /byok/test` 验证连通性及协议兼容性（后台管理页同样支持通过 `POST /admin/models` 探测当前配置的可选模型）：

- **免密存储边界**：BYOK 密钥仅存在于工作台 `sandbox="allow-scripts"` 页面的 JS 内存与单次请求载荷中，不写入 `localStorage`、宿主数据库或运行日志；上游错误提示中的密钥会自动替换为 `[REDACTED]`。
- **SSRF 安全限制**：BYOK 强制使用 `strictPublicHTTPS` 模式，**仅允许公网 `https://` 地址**，始终拦截 `http://`、本机回环（`localhost` / `127.0.0.1` / `::1`）、局域网私网段、链路本地/元数据保留 IP 及 HTTP 重定向（不受 `allow_private_worker` 影响）。
- **计费与限额策略**：可通过 `byok_skip_points`（默认 `true`，免扣站点积分）和 `byok_skip_daily_limit`（默认 `false`，不计入每日次数上限）单独控制 BYOK 配额；连续提交冷却时间（`cooldown_seconds`）仍对普通用户生效。任务记录会在引擎标识中标注 `(byok)`。

## 权限声明

- `routes.user` / `routes.admin`：开放用户任务生成/BYOK 连通性测试/保存与管理端状态测试接口
- `frontend` / `user.frontend`：加载管理后台与用户端「AI 皮肤工坊」工作台
- `database`：持久化生成历史与任务运行记录
- `host.public.read` / `host.users.read`：校验用户信息与默认配额状态
- `host.textures.write` / `host.characters.write`：支持一键保存至衣柜及穿戴至角色
- `host.points.spend`：在生成并校验通过后扣除积分

## 接口路由

| 方法 | 路径 | 访问级别 | 说明 |
| --- | --- | --- | --- |
| `GET` | `/config` | `user` | 获取当前用户可用引擎、限额、冷却及 BYOK 开关策略 |
| `POST` | `/generate` | `user` | 提交 AI 皮肤或披风生成请求（支持 `assetKind`、`capeResolution`、`candidateCount` 与当次 `byok`） |
| `POST` | `/jobs/select` | `user` | 从多草案挑选一版完成 UV 投影校验并执行单次积分结算 |
| `POST` | `/models` | `user` | 在 BYOK 模式下向上游请求可用模型列表 |
| `POST` | `/byok/test` | `user` | 测试用户 BYOK 接口连通性与 JSON/图像解析兼容性 |
| `GET` | `/jobs` | `user` | 轮询进行中的异步生成任务状态 |
| `GET` | `/history` | `user` | 读取用户最近生成记录 |
| `POST` | `/history/delete` | `user` | 删除指定历史生成记录 |
| `POST` | `/save` | `user` | 将生成皮肤或披风保存至站点材质库（可选公开）并穿戴 |
| `GET` | `/admin/status` | `admin` | 查看各引擎连通配置与插件运行状态 |
| `POST` | `/admin/models` | `admin` | 管理员拉取已配置或测试地址的上游模型列表 |
| `POST` | `/admin/test` | `admin` | 在管理端验证当前配置引擎连通性 |
| `POST` | `/admin/clear-logs` | `admin` | 清空插件运行日志 |

## 配置项

| 键名 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `default_engine` | `text` | `""` | 优先使用的引擎（`structured_llm` / `image_api` / `async_worker` / `local_demo`） |
| `llm_api_url` | `text` | `""` | 文本模型 API 地址（支持 Chat Completions / Responses / Messages / Gemini） |
| `llm_api_key` | `secret` | — | 文本模型 API Key |
| `llm_model` | `text` | `gpt-4o-mini` | 文本引擎所使用的模型标识 |
| `llm_render_mode` | `text` | `pixel_grid` | 文本策略：`pixel_grid`（D2-Strict，推荐）或 `recipe`（旧版） |
| `llm_api_format` | `text` | `auto` | 文本接口协议：`auto` / `openai_chat` / `openai_responses` / `anthropic` / `gemini` |
| `llm_response_mode` | `text` | `auto` | 文本响应方式：`auto`（必要时自动回退流式）/ `sync` / `stream` |
| `llm_reasoning_effort` | `text` | `auto` | 可选推理强度：`auto`（自动不传，推荐）/ `none` / `minimal` / `low` / `medium` / `high`，遇上游 400 拒绝自动剥离重试 |
| `image_api_url` | `text` | `""` | 图像模型 API 地址（支持 Images / Responses / Chat / Gemini / Imagen） |
| `image_api_key` | `secret` | — | 图像模型 API Key |
| `image_model` | `text` | `gpt-image-1` | 图像引擎所使用的模型标识 |
| `image_api_mode` | `text` | `ortho_b2` | 投影模式：`ortho_b2`（B2-v2 正交投影，推荐）或 `direct_uv` |
| `image_api_format` | `text` | `auto` | 图像接口协议：`auto` / `openai_images` / `openai_responses` / `openai_chat_image` / `gemini` |
| `image_response_mode` | `text` | `auto` | 图像响应方式：`auto` / `sync` / `b64_json` / `url` / `stream` |
| `worker_url` | `text` | `""` | 外部自定义推理节点 URL |
| `worker_secret` | `secret` | — | 外部推理节点 Bearer Token 鉴权密钥 |
| `allow_private_worker` | `boolean` | `false` | 是否允许站内配置的引擎连接内网或局域网 IP（不影响 BYOK） |
| `allow_local_fallback` | `boolean` | `false` | 是否启用内置免密钥本地演示引擎 |
| `points_cost` | `number` | `0` | 每次生成消耗积分，生成成功且 UV 校验通过后扣费 |
| `daily_limit` | `number` | `5` | 每名用户每日成功生成上限（0 表示仅管理员可用） |
| `cooldown_seconds` | `number` | `15` | 同一用户连续两次提交的最小冷却秒数 |
| `allow_public_save` | `boolean` | `false` | 是否允许用户将 AI 生成的皮肤直接设为公开 |
| `timeout_seconds` | `number` | `180` | 单次 AI 任务超时秒数，有效范围 15 至 300 秒（推理模型建议 120–240 秒） |
| `allow_byok` | `boolean` | `false` | 是否允许用户自带文本/图像 API Key (BYOK) |
| `byok_skip_points` | `boolean` | `true` | 用户使用 BYOK 时是否免扣站点积分 |
| `byok_skip_daily_limit` | `boolean` | `false` | 用户使用 BYOK 时是否不计入站内每日生成次数限制 |
| `model_preset_profile` | `text` | `custom` | 模型快捷预设档位：`custom` / `fast_low` / `balanced_medium` / `quality_high`（`llm_reasoning_effort` 为 `auto` 时生效） |
| `monthly_site_budget` | `number` | `0` | 每月站点累计成功生成上限（`0` 表示不限） |
| `monthly_user_limit` | `number` | `0` | 每名用户每月成功生成上限（`0` 表示不限） |

## 独立开发与构建

> [!NOTE]
> 中转站兼容性：当上游对 `HTTP 400 / 422` 报错进行脱敏（未返回具体参数名）且非鉴权/额度/模型缺失等错误时，文本引擎会自动按阶梯尝试：① 剥离 `reasoning` / `response_format` / `temperature` 等可选参数；② 在 `auto` 模式下切换为 `stream: true` 流式读取；③ 折叠 `system` / `instructions` 到首条用户消息（Anthropic 另尝试将 `max_tokens` 降至 `4096`）。

```bash
go test -count=1 ./plugins/ai-skin/...
go run ./tools/pack pack -dir plugins/ai-skin -out dist
```
