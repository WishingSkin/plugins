<p align="center">
  <img src="https://raw.githubusercontent.com/WishingSkin/WishingSkin/master/docs/assets/logo.svg" alt="WishingSkin Logo" width="96" height="96" />
</p>

<h1 align="center">WishingSkin 官方插件仓库</h1>

<p align="center">
  [WishingSkin](https://github.com/WishingSkin/WishingSkin) 官方 Plugin Runtime v2 动态插件与静态市场源
</p>

<p align="center">
  <a href="https://github.com/WishingSkin/plugins/actions/workflows/ci.yml"><img src="https://github.com/WishingSkin/plugins/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://github.com/WishingSkin/plugins/actions/workflows/pages.yml"><img src="https://github.com/WishingSkin/plugins/actions/workflows/pages.yml/badge.svg" alt="Deploy Catalog Pages" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-KSAL--SA--1.0-blue" alt="License: KSAL-SA-1.0" /></a>
  <img src="https://img.shields.io/badge/Go-1.26-00ADD8" alt="Go 1.26" />
  <a href="https://wishingskin.github.io/plugins/catalog.json"><img src="https://img.shields.io/badge/Catalog-Online-2E8540" alt="Official Catalog" /></a>
</p>

---

本仓库维护 [WishingSkin](https://github.com/WishingSkin/WishingSkin) 的官方外置扩展插件、打包签名工具与静态市场索引。所有插件基于 Plugin Runtime v2（protocol 2）构建，由 GitHub Actions 自动交叉编译并使用官方 Ed25519 私钥签名发布。

## 一键订阅与安装

自 `WishingSkin v0.3.0` 起，宿主已内置官方 Ed25519 验签公钥，无需手动配置环境变量。管理员进入「管理后台 → 插件管理 → 插件市场」，点击「填入官方市场源」（或手动填入下方地址）即可在线校验 SHA-256 摘要与官方签名后安装：

```text
https://wishingskin.github.io/plugins/catalog.json
```

> 若 GitHub Pages 访问受限，可使用仓库默认分支的 Raw 备用地址：
> `https://raw.githubusercontent.com/WishingSkin/plugins/main/catalog/catalog.json`

安装具体流程及动态插件沙箱边界见 [社区插件 SDK 手册](https://github.com/WishingSkin/WishingSkin/blob/master/docs/community-plugin-sdk.md)。

## 官方插件目录

| 目录 | 插件标识 | 当前版本 | 定位与说明 |
| --- | --- | --- | --- |
| [moderation](plugins/moderation/README.md) | `wishingskin.moderation` | `0.1.1` | 合规校验与内容审核（敏感词、RE2 正则、空白/纯色图拦截与外部审核 Webhook） |
| [skin-overlays](plugins/skin-overlays/README.md) | `wishingskin.skin-overlays` | `0.1.0` | 皮肤装扮叠层（冬日围巾等透明装饰层叠加、实时预览与一键穿戴） |
| [skin-editor](plugins/skin-editor/README.md) | `wishingskin.skin-editor` | `0.2.1` | 在线皮肤编辑器（64×64 皮肤与 64×32 披风画布、双引擎框选 AI 局部重绘与常驻选区高亮、400/422 降级重试、聚类提色与 3D 动作预览） |
| [skin-tools](plugins/skin-tools/README.md) | `wishingskin.skin-tools` | `0.1.0` | 皮肤格式与调色工具（64×32 升级、Steve/Alex 手臂转换、HSL 调色与杂点清理） |
| [render-card](plugins/render-card/README.md) | `wishingskin.render-card` | `0.2.0` | 角色渲染与玩家名片（公开头像、全身渲染图、SVG 名片与透明背景角色海报导出） |
| [server-sync](plugins/server-sync/README.md) | `wishingskin.server-sync` | `0.1.1` | 社群与游戏服务器联动（Discord / KOOK / 通用事件推送与服务端鉴权查询） |
| [cape-studio](plugins/cape-studio/README.md) | `wishingskin.cape-studio` | `0.2.0` | 披风与鞘翅工坊（MC 1.21+ Wiki 精确 42 种旗帜图案、32/10 分类、织布机可视纹样/染料选择、双向 `/give` 与分享链接导出/导入、原版 Mojang 鞘翅 UV 与双翼 2D 预览） |
| [ai-skin](plugins/ai-skin/README.md) | `wishingskin.ai-skin` | `0.1.0-beta.4` | AI 皮肤工坊测试版（共享 `airelay`、模型快捷预设与月度预算、多协议 LLM/图像与 BYOK 模型列表拉取、多草案择一投影） |
| [bot-bridge](plugins/bot-bridge/README.md) | `wishingskin.bot-bridge` | `0.1.0` | 群聊机器人桥接（QQ OneBot v11 / Discord / KOOK 一次性绑定码、群聊每日签到、角色立绘查询与事件推送） |

## 架构与性能约定

- 所有涉及外呼 HTTPS 请求的官方插件均复用全局池化 `*http.Transport` 单例（`MaxIdleConns` / `IdleConnTimeout` / `TLSHandshakeTimeout`），并在 `DialContext` 内动态执行严格 DNS/IP SSRF 校验与重定向拦截，避免单次请求重建连接池导致的性能与端口耗尽隐患。AI 相关与群聊推送插件统一复用 `shared/airelay`（池化安全传输层、密钥脱敏、推理强度预设及 HTTP 400/422 降级重试工具）。
- `tools/pack` 已支持 Plugin Runtime v2 的 `themes` 声明式 `.wstheme.zip` 主题贡献点校验打包与 `host.points.checkin` 权限校验。

## 仓库结构

```text
.
├── catalog/
│   └── catalog.json       # 静态市场源索引（packages[]）
├── plugins/               # 各官方插件源码、前端页面与 manifest.json
├── shared/                # 跨插件共享工具库（如 UV 贴图处理、公共校验）
├── tools/pack/            # 官方插件打包、签名与市场索引更新工具
└── .github/workflows/     # CI、按 Tag 交叉打包发布与 Pages 部署流水线
```

## 本地打包与检查

需要 Go `1.26.11`（见 `go.mod`）：

```bash
# 运行仓库静态检查与单元测试
go vet ./...
go test -count=1 ./...

# 生成 Ed25519 官方签名密钥对
go run ./tools/pack keygen

# 交叉编译并生成可导入 WishingSkin 后台的签名 ZIP 插件包
go run ./tools/pack pack -dir plugins/<plugin> -out dist -sign-key <seed> -require-sign

# 校验插件包官方签名
go run ./tools/pack verify -file dist/<plugin>-<version>.zip -pubkey <pub>
```

## 发布规范与贡献

- **版本发布**：每个插件独立使用 `<plugin-dir>-v<semver>` 格式 Git Tag（例如 `moderation-v0.1.0`、`ai-skin-v0.1.0-beta.1`）触发 `.github/workflows/release-plugin.yml`，由仓库 Secret `WS_PLUGIN_SIGNING_KEY` 完成多平台编译、Ed25519 签名、Release 发布与 `catalog/catalog.json` 更新。版本号含 `-` 时自动标记为 Pre-release。
- **参与贡献**：提 Issue 或 PR 前请阅读 [贡献指南](CONTRIBUTING.md)；宿主相关 Bug 请前往 [WishingSkin/WishingSkin](https://github.com/WishingSkin/WishingSkin) 提交。
- **安全反馈**：发现插件权限越界、SSRF 或签名验证漏洞，请通过 [SECURITY.md](SECURITY.md) 中的私密渠道上报。
- **授权协议**：本仓库插件源码采用 **[KSAL-SA-1.0](./LICENSE)**（`LicenseRef-Kyanetwork-SAL-SA-1.0`，非 OSI 开源的强回馈源码可用协议；法律效力以英文版 `LICENSE` 为准）。个人、学习、非盈利及组织内部自用免费；修改后再分发或对外部署网络服务须按 `KSAL-SA-1.0` 公开源码；直接商用、闭源豁免与品牌资产授权见 [`COMMERCIAL.md`](./COMMERCIAL.md)、[`ASSET-POLICY.md`](./ASSET-POLICY.md) 与 [`NOTICE`](./NOTICE)（联系 **service@kyanet.work**）。此前已发布的插件历史版本维持原 MIT 授权不可撤销。
