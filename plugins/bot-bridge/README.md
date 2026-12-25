# 群聊机器人桥接（`wishingskin.bot-bridge`）

面向 QQ（OneBot v11）、Discord 与 KOOK 群聊机器人的账号绑定与联动桥接插件。

## 核心能力

- **一次性绑定码（10 分钟过期）**：玩家在「工具箱 → 群聊机器人绑定」生成 8 位一次性绑定码，在群聊发送 `/bind <绑定码>` 完成单次关联，支持随时自助解绑。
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

- **OneBot v11**：`push_endpoint` 填基址（如 `http://192.168.1.10:3000`，会自动补全 `/send_group_msg`），`push_target_id` 填群号，`push_token` 填 `access_token`；内网地址须显式开启 `allow_private_push`。
- **Discord**：`push_endpoint` 填 Webhook HTTPS 地址，`push_target_id` 与 `push_token` 留空。
- **KOOK**：`push_endpoint` 填 `https://www.kookapp.cn/api/v3/message/create`，`push_target_id` 填频道 `channel_id`，`push_token` 填 Bot Token。
- 无论是否启用 `allow_private_push`，插件始终拦截链路本地（如 `169.254.169.254`）、组播、未指定 IP 与 HTTP 重定向，并在日志中自动脱敏 `push_token` 与 `bot_api_secret`。
