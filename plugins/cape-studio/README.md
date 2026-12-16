# 披风与鞘翅工坊 (`wishingskin.cape-studio`)

将 Minecraft 原版 16 色染料与 40 种旗帜图案、`/give` 旗帜指令或渐变 Bayer 4×4 抖动像素徽章一键合成为标准 2:1 披风与匹配鞘翅贴图，支持实时 3D 预览、衣柜穿戴及送入像素编辑器精修。

- **插件标识**：`wishingskin.cape-studio`
- **当前版本**：`0.1.0`
- **协议版本**：`protocol: 2`
- **前端入口**：用户工作区 `studio.html`（`slot: user.tools`）

## 功能特性

- **原版旗帜转披风**：内置 Minecraft 16 种原版染料与 40 种旗帜图腾（边框、斜分、梯度、砖墙、苦力怕、骷髅、花朵、Mojang 徽章、地球与猪灵鼻纹等），支持 `POST /parse-banner` 解析 1.20.5+ Data Components、旧版 NBT (`BlockEntityTag.Patterns`) 及简写字符串。
- **渐变与像素徽章模式**：支持垂直 / 水平 / 对角双色渐变、4×4 Bayer 有序像素抖动开关、多种镶边风格（实心 / 双线 / 四角）及 8 种中心像素徽章。
- **多分辨率双 UV 输出**：支持 `64×32`、`128×64` 与 `256×128` 导出，同时自动派生左侧披风与右侧匹配的鞘翅双翼纹理。
- **3D 预览与工作流联动**：支持实时切换披风 / 鞘翅 3D 展示、一键保存并穿戴至角色，或在存在 `wishingskin.skin-editor` 时带草稿直接跳转至编辑器逐像素微调。

## 权限与路由

- **声明权限**：`routes.user`、`user.frontend`
- **后台配置项**：无（`settings: []`）

| 方法 | 路径 | 访问级别 | 说明 |
| --- | --- | --- | --- |
| `GET` | `/presets` | `user` | 返回 16 种染料、40 种旗帜图腾、像素徽章与支持分辨率清单 |
| `POST` | `/parse-banner` | `user` | 解析 1.20.5+ / 旧版 NBT `/give` 旗帜指令或简写式 |
| `POST` | `/render` | `user` | 按旗帜层栈或渐变 Bayer 模式渲染 2:1 披风与鞘翅 PNG 及缩略图 |

## 独立开发与构建

```bash
go test -count=1 ./plugins/cape-studio/...
go run ./tools/pack pack -dir plugins/cape-studio -out dist
```
