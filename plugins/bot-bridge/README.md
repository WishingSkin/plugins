# 群聊机器人桥接（`wishingskin.bot-bridge`）

面向 QQ（标准 OneBot v11）、Discord 与 KOOK 群聊机器人的账号绑定与联动桥接插件。

## 核心能力

- **一次性绑定码（10 分钟过期）**：玩家在「工具箱 → 群聊机器人绑定」生成 8 位一次性绑定码，在群聊发送 `/ws bind <绑定码>`（或 `/bind <绑定码>`）完成单次关联，支持带二次确认弹窗的自助解绑。
- **群聊每日签到（`/checkin`）**：通过宿主 Host API（`host.points.checkin`）直接调用与网页端共享的原子事务，保证北京时间同一自然日内不会重复领取。
- **资料与积分查询（`/profile`、`/points`）**：仅返回昵称、积分、角色数与正版绑定状态，不暴露邮箱等敏感隐私字段。
- **角色立绘查询（`/render <角色名>`）**：返回角色皮肤/披风贴图直链与 `wishingskin.render-card` 全身/头像渲染地址。
- **站内事件推送**：支持将 `texture.upload`、`character.create`、`character.rename`、`minecraft.link` 推送到 OneBot v11 HTTP API、Discord Webhook 或 KOOK 机器人频道，内置全局池化 SSRF 防护连接池。

## 鉴权与调用方式

机器人服务端将群聊指令转发至：

```text
POST /api/plugins/wishingskin.bot-bridge/bot/command
Content-Type: application/json
```

请求示例（须在 JSON 中携带 `secret` 字段，服务端使用常量时间比对 `bot_api_secret`）：

```json
{
  "secret": "<bot_api_secret>",
  "platform": "qq",
  "externalId": "10001",
  "externalName": "Steve",
  "text": "/checkin"
}
```

支持的 `platform` 值为 `qq`、`discord`、`kook`。也可以直接传入 `"command": "bind"` 与 `"args": ["ABCD2345"]`。

## 推送配置说明

- **OneBot v11**：`push_endpoint` 填基址（如 `http://127.0.0.1:3000` 或局域网地址，会自动补全 `/send_group_msg`），`push_target_id` 填群号，`push_token` 填 `access_token`；内网地址须显式开启 `allow_private_push`。
- **Discord**：`push_endpoint` 填 Webhook HTTPS 地址，`push_target_id` 与 `push_token` 留空。
- **KOOK**：`push_endpoint` 填 `https://www.kookapp.cn/api/v3/message/create`，`push_target_id` 填频道 `channel_id`，`push_token` 填 Bot Token。
- 无论是否启用 `allow_private_push`，插件始终拦截链路本地（如 `169.254.169.254`）、组播、未指定 IP 与 HTTP 重定向，并在日志中自动脱敏 `push_token` 与 `bot_api_secret`。

## 多平台验证与 OneBot v11 + AstrBot 对接指南

本插件出站推送严格遵循标准 OneBot v11 HTTP API（`POST /send_group_msg`、`Authorization: Bearer <access_token>`、JSON 载荷 `{"group_id": <int64>, "message": "..."}`），入站指令为平台无关的 JSON 接口，适用于任意符合 OneBot v11 规范的实现。

### 1. 出站推送测试（OneBot v11 HTTP API）
1. 在你的 OneBot v11 实现中确认已开启 HTTP API 服务（常见端口如 `3000` 或 `5700`，若启用了 `access_token` 请一并记录）。
2. 在 WishingSkin 后台「插件管理 → 群聊机器人桥接」设置：
   - `push_platform`：`onebot_v11`
   - `push_endpoint`：`http://<OneBot主机>:<端口>`（插件会自动补全 `/send_group_msg`）
   - `push_token`：填入 OneBot v11 的 `access_token`（无则留空）
   - `push_target_id`：填入测试 QQ 群号
   - 若 OneBot v11 服务位于局域网/容器内网 HTTP，勾选 `allow_private_push`
3. 保存后点击插件管理页右上角「**发送测试推送**」，确认 QQ 群收到 `[WishingSkin] bot_bridge.test`。

### 2. 入站指令本地冒烟

先在用户端「工具箱 → 群聊机器人绑定」生成一个 8 位一次性绑定码（例如 `ABCD2345`）：

**Linux / macOS（curl）**：

```bash
curl -sS -X POST "http://127.0.0.1:8080/api/plugins/wishingskin.bot-bridge/bot/command" \
  -H "Content-Type: application/json" \
  -d '{"secret":"<bot_api_secret>","platform":"qq","externalId":"10001","externalName":"测试昵称","text":"/bind ABCD2345"}'
```

**Windows（PowerShell）**：

```powershell
$body = @{
  secret       = "<bot_api_secret>"
  platform     = "qq"
  externalId   = "10001"
  externalName = "测试昵称"
  text         = "/bind ABCD2345"
} | ConvertTo-Json
Invoke-RestMethod -Method Post -Uri "http://127.0.0.1:8080/api/plugins/wishingskin.bot-bridge/bot/command" -ContentType "application/json" -Body $body
```

随后把 `text` 依次换成 `/checkin`（可与网页端验证同日互斥）、`/points`、`/render <角色名>`、`/unbind` 即可完成全流程验收。

### 3. 对接 AstrBot（推荐使用官方规范独立插件 `astrbot_plugin_wishing_skin`）

推荐直接安装独立插件 **`astrbot_plugin_wishing_skin`**（遵循 AstrBot v4 官方规范，无需废弃的 `@register`，自带 WebUI 配置面板与 3D 立绘渲染图发送）：
- 开源仓库（Apache-2.0）：[WishingSkin/astrbot_plugin_wishing_skin](https://github.com/WishingSkin/astrbot_plugin_wishing_skin)（可在 AstrBot WebUI 中直接粘贴仓库地址安装）
- 支持平台：`aiocqhttp`（标准 OneBot v11）、`qq_official`、`qq_official_webhook`、`discord`、`kook`
- 支持指令：`/ws bind <码>`、`/ws checkin`、`/ws points`、`/ws profile`、`/ws render <角色名> [full|head]`、`/ws unbind`（别名 `/皮肤站`）
- 也可直接从 [GitHub Releases](https://github.com/WishingSkin/astrbot_plugin_wishing_skin/releases) 下载 `astrbot_plugin_wishing_skin.zip`，在 AstrBot WebUI 中上传压缩包安装。
