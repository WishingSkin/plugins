# 在线皮肤编辑器 (`wishingskin.skin-editor`)

提供带 UV 分区标注网格、对称绘制与实时预览的 64×64 Minecraft 皮肤及 64×32 披风/鞘翅像素工作台，集成框选 AI 局部重绘、画布聚类提色与 3D 动作实时预览，无需安装第三方软件即可在浏览器内完成精细创作。

- **插件标识**：`wishingskin.skin-editor`
- **当前版本**：`0.2.1`
- **协议版本**：`protocol: 2`
- **前端入口**：
  - 用户工作区 `editor.html`（`slot: user.tools`）
  - 材质快捷动作 `editor.html`（`slot: texture.action`，`kinds: ["skin", "cape"]`，支持载入皮肤或披风直接编辑）

## 功能特性

- **双画布模式**：支持 64×64（含 64×32 旧版升级）皮肤双层 UV 分区拆绘与 64×32 披风/鞘翅 UV 编辑。
- **双引擎框选 AI 局部重绘 (`POST /ai/redraw`)**：使用框选工具 `M` 圈出矩形选区后提交重绘指令，画布上持续高亮展示当前选区框；支持 `structured_llm`（纯文本 JSON 像素网格，≤1024 px 锐利无模糊）与 `image_api`（云端图像编辑）双引擎，服务端仅替换选区 `(x, y, w, h)` 内部像素，选区外像素逐字节严格保持不变。统一复用 `shared/airelay` 的模型拉取、池化 SSRF 防护传输层、推理强度预设与 HTTP 400/422 降级重试，并支持仅内存级公网 HTTPS BYOK 密钥。
- **辅助配色与对称工具**：提供画布主色自动聚类提取（最多 10 种区分度色彩）、对称中轴辅助线开关以及一键左右/肢体对侧镜像复制。
- **实时 3D 预览联动**：支持切换静止 / 待机 / 行走 / 奔跑动作、外层服装显隐以及披风/鞘翅背部形态，并可直接保存或穿戴到站点角色。

## 权限与配置

- **声明权限**：`routes.user`、`user.frontend`
- **路由**：
  - `GET /templates`（`user`，返回含标准人模与 64×32 披风底稿在内的编辑模板）
  - `GET /ai/config`（`user`，返回双引擎可用状态、推理预设与 BYOK 开关，不返回密钥）
  - `POST /ai/models`（`user`，按 BYOK 或管理员默认配置拉取上游可用模型列表）
  - `POST /ai/test`（`user`，测试文本 JSON 协议或图像接口连通性）
  - `POST /ai/redraw`（`user`，执行矩形选区 AI 局部重绘）
- **配置项**：`default_engine`（`auto` / `structured_llm` / `image_api`）、`llm_api_url`、`llm_api_key`（`secret`）、`llm_model`、`llm_api_format`、`llm_response_mode`、`llm_reasoning_effort`、`image_api_url`、`image_api_key`（`secret`）、`image_model`、`image_api_format`（`auto` / `openai_images` / `openai_chat_image` / `gemini`）、`image_response_mode`、`timeout_seconds`（15–85，默认 85，同步路由受宿主 90 秒上限约束）、`allow_byok`（默认 `true`）、`allow_private_api`（默认 `false`）

## 独立开发与构建

```bash
go test -count=1 ./plugins/skin-editor/...
go run ./tools/pack pack -dir plugins/skin-editor -out dist
```
