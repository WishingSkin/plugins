# 贡献指南 / Contributing to WishingSkin Plugins

欢迎为 [WishingSkin/plugins](https://github.com/WishingSkin/plugins) 提交 Bug 修复、新功能、文档改进或插件体验优化！

## 目录与契约约束

- 每个插件位于 `plugins/<plugin-dir>/`，至少包含 `manifest.json`、Go 运行时入口与可选前端页面（`admin.html` / 各类 `userFrontends` 页面）。
- 所有官方插件遵循 WishingSkin Plugin Runtime v2（`protocol: 2`），宿主桥与接口规范见 [社区插件 SDK](https://github.com/WishingSkin/WishingSkin/blob/master/docs/community-plugin-sdk.md)。
- 跨插件可复用的贴图、校验与基础辅助函数统一沉淀在 `shared/`，避免重复实现。

## 本地验证命令

提交 PR 前请在仓库根目录执行以下检查：

```bash
# 1. Go 静态检查与全仓单元测试
go vet ./...
go test -count=1 ./...

# 2. 验证打包工具（如需测试无签名打包流程）
go run ./tools/pack pack -dir plugins/<plugin> -out dist
```

## 提交与 Pull Request 检查项

1. 修改或新增配置项（`manifest.json` 的 `settings`）、路由（`routes`）、钩子（`hooks`）或事件（`events`）时，必须同步更新对应插件目录下的 `README.md`。
2. 插件前端页面通过 iframe 接入宿主，注意遵守当前主题 CSS 变量，不使用未声明的外部脚本资源，也不在请求参数中与宿主契约字段错配。
3. 出站 HTTP 请求必须走安全客户端规则（默认拦截私网、链路本地与回环重绑定，除非明确提供管理员开关且默认关闭）。
4. **多插件标签发布注意**：由于 `release-plugin.yml` 配置了 `cancel-in-progress: false` 的目录串行并发组，维护者在集中发布多个插件 Tag 时需待前一批进入队列/完成后再推送下一个 Tag，避免同一队列超过并发等待上限而被丢弃。

## 反馈分流

- **插件内部 Bug 或建议**：在本仓库 [Issues](https://github.com/WishingSkin/plugins/issues/new/choose) 选择对应模板提交。
- **宿主功能、登录认证或皮肤站本体问题**：提交至 [WishingSkin/WishingSkin](https://github.com/WishingSkin/WishingSkin/issues)。
- **安全问题**：严格通过 [SECURITY.md](SECURITY.md) 私密上报，不在公开 Issue 中披露细节。

## 贡献者授权声明（轻量“提交即同意”）

> 以下中文说明便于快速阅读；如存在歧义，以下方英文条款为准。

### English — Contributor License Grant

By submitting a pull request, patch, documentation update, or other contribution ("Contribution") to this repository, You represent and agree that:

1. **Right to Submit**: You have the legal right and authority to submit the Contribution (either as the original author or with explicit permission from the rights holder / your employer). Your Contribution does not knowingly infringe third-party intellectual property rights or introduce incompatible third-party licenses.
2. **Project License Grant**: Your Contribution is submitted under the terms of this repository's current license (`KSAL-SA-1.0`).
3. **Maintainer Dual-Licensing & Relicensing Grant**: You grant the project maintainer, **Kyan (Kyanetwork)**, a perpetual, worldwide, non-exclusive, no-charge, royalty-free, irrevocable, sublicensable copyright and patent license to reproduce, prepare derivative works of, publicly display, publicly perform, sublicense, and distribute Your Contribution (and derivative works) under:
   - the repository's current license (`KSAL-SA-1.0`),
   - any future license version adopted by the maintainer for future releases of the project (including OSI-approved open-source licenses or Kyanetwork License Suite updates), and
   - separate commercial license agreements offered by the maintainer.
4. **Retention of Your Rights**: You retain full ownership and copyright of Your own Contribution and remain free to use it elsewhere as you wish.
5. **No Obligation to Merge**: Submitting a Contribution does not obligate the maintainer to accept or merge it.
6. **AI-Generated or Third-Party Snippets**: If a substantial portion of Your Contribution comes from third-party code or generated snippets with unclear provenance, please disclose that clearly in the PR description.

If you are submitting on behalf of an employer or have questions about these terms, please contact **service@kyanet.work** before opening the PR.

### 中文说明

向本仓库提交 Pull Request、补丁、文档更新或其他贡献时，即表示你承诺拥有提交权限、同意按当前根目录 `LICENSE`（`KSAL-SA-1.0`）发布，并授予维护者 **清安（`Kyan / Kyanetwork`）** 永久、全球、非独占、免费、不可撤销且可转授权的许可，用于当前版本、未来新版本协议调整及独立商业双授权。你仍完整保留自身贡献的著作权。如有雇主授权或条款疑问，请在提 PR 前联系 **service@kyanet.work**。
