# Modbus AI Studio 3.1.1

本版本为基于 3.1.0 的安全加固、缺陷修复与文档整理修订版，无需迁移项目文件。

### 安全与可靠性修复

- **自动更新与 CI 加固**：更新源改为 GitHub 优先并校验 HTTPS 域名白名单（含实测 Gitee 回退跳转域名 `foruda.gitee.com`）、重定向及 userinfo；下载失败缓存改用用户缓存目录并收紧 `.part` 权限，支持 HTTP 416 自动重试；安装前校验 SHA-256；macOS 安装与启动清理共用安装锁，补充符号链接/可执行文件检查、旧备份删除报错与锁路径提示；Windows 兼容版 Mesa 文件按构建标签精确校验；移除 `[publish-github-only]` 提交触发，全部 GitHub Actions 固定为 40 位 commit SHA，构建脚本版本号正则收紧为严格 semver。
- **P0/P1 修复**：完善控制区写保护校验、`modbus-cli` 站号与读取边界检查及快照/点表文件大小上限、清除密钥时同步清理存储并拒绝换行、诊断上下文控制锚点对齐、点表归一化与合并校验、EVR1 编解码修复、帧接收缓存上限、XLSX 解析边界防护、时间线分片与零时间戳处理、CSV 公式转义、Web 扫描连接级取消与并发隔离，以及导出 `scaledInteger` 精确计算。
- **M1–M20 与低危审查修复**：增强 AI 脱敏（减少 `Basic`/`Digest` 误脱敏）并预检输入长度；加固 Web `Host`/`Origin`（含 scheme 与 `null`）/可信代理 `X-Forwarded-For`/失败表上限/下载并发与 `Content-Disposition`/读取表测点上限与防重叠/`lastSeq` 重置；完善 `control.classify` 部分回读失败判定与 `Restore` 裁决记录；修复 `modbus` `DoRaw` 广播读、`OnControlResult` 链式回调、`StrictUnitID` 失配计数及 `lateError` Unit ID 校验；修复 `diag` 溢出/坏质量跳过规则/Markdown 与单行转义/基线防泄漏、`recorder` 双轨 `is_control` 排序与早停、`appstore.ImportLegacyLog` 上限、`export` 科学计数与 Node-RED 节点 ID 防冲突、`points` 跨度溢出与类型/区域别名、`workbench.Encode` 预检及 `smartPoll` 禁用一致性；移除未接入的 `internal/recorder/v16` 死代码及旧版过期文档。

### 兼容性与升级提示

- Windows 标准版和兼容版的 `README.txt` 末尾继续附有完整 MIT 许可证（兼容版保留 Mesa 许可），兼容 3.1.0 及后续更新器。
- **Windows 3.0.x 用户仍建议先升级至 3.1.0**；如跳过 3.1.0 直接跨版本升级被旧版更新器拒绝，请从 GitHub Releases 手动下载对应安装包，退出程序后覆盖升级并保留原有数据目录。
- macOS 应用许可证位于 `Contents/Resources/LICENSE`；Linux Web 版及各平台命令行工具许可证附在 `README.txt` 末尾。

### 验证说明

- 自动化测试与全平台打包冒烟验证由 GitHub Actions 对本提交执行；真实设备的持续采集、断电恢复和持久性验证需另行安排。
- 离线发布清单独立签名、Windows Authenticode 与 macOS Developer ID 公证（C1 剩余项）需在外部凭据/证书就绪后配置。
