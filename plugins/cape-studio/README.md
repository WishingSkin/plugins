# 披风与鞘翅工坊 (`wishingskin.cape-studio`)

将 Minecraft 原版 16 色染料与 1.21+ Wiki 精确的 42 种 `20×40` 旗帜图案、双向 `/give` 旗帜指令与分享链接，或渐变 Bayer 4×4 抖动像素徽章一键合成为标准 2:1 披风与官方 Mojang UV 鞘翅贴图，支持实时 2D/3D 预览、衣柜穿戴及送入像素编辑器精修。

- **插件标识**：`wishingskin.cape-studio`
- **当前版本**：`0.2.0`
- **协议版本**：`protocol: 2`
- **前端入口**：用户工作区 `studio.html`（`slot: user.tools`）

## 功能特性

- **原版旗帜转披风（Wiki 精确对齐）**：内置 Minecraft 16 种原版染料（默认黑色，下拉带真实色块）与 1.21+ 42 种精确 `20×40` 旗帜图案，按 **32 种织布机基础纹样 + 10 种特殊图案** 分类可视化选择；支持 `POST /parse-banner` 解析 1.20.5+ Data Components、旧版 NBT (`BlockEntityTag.Patterns`)、NeedCoolShoes 等分享链接及简写字符串，并支持双向生成新版与旧版 `/give` 指令。
- **渐变与像素徽章模式**：支持垂直 / 水平 / 对角双色渐变（默认深色系）、4×4 Bayer 有序像素抖动开关、多种镶边风格（实心 / 双线 / 四角）及 8 种中心像素徽章。
- **多分辨率与原版鞘翅双 UV 输出**：支持 `64×32`、`128×64` 与 `256×128` 导出，同时按官方 Mojang `64×32` 鞘翅 UV 轮廓派生双翼纹理并提供双翼 2D 预览。
- **3D 预览与工作流联动**：支持实时切换披风 / 鞘翅 3D 展示、一键保存并穿戴至角色，或在存在 `wishingskin.skin-editor` 时带草稿直接跳转至编辑器逐像素微调。

## 权限与路由

- **声明权限**：`routes.user`、`user.frontend`
- **后台配置项**：无（`settings: []`）

| 方法 | 路径 | 访问级别 | 说明 |
| --- | --- | --- | --- |
| `GET` | `/presets` | `user` | 返回 16 种染料、42 种旗帜图腾（含分类与预览信息）、像素徽章与支持分辨率清单 |
| `POST` | `/parse-banner` | `user` | 解析 1.20.5+ / 旧版 NBT `/give` 旗帜指令或简写式 |
| `POST` | `/render` | `user` | 按旗帜层栈或渐变 Bayer 模式渲染 2:1 披风与鞘翅 PNG 及缩略图 |

## 独立开发与构建

```bash
go test -count=1 ./plugins/cape-studio/...
go run ./tools/pack pack -dir plugins/cape-studio -out dist
```
