# Modbus AI Studio 3.1.1

本版本为基于 3.1.0 的安全加固、缺陷修复与文档整理修订版，无需迁移项目文件。

### 安全与可靠性修复

- **自动更新与 CI 加固**：更新源改为 GitHub 优先并校验 HTTPS 域名白名单及重定向；下载失败缓存改用用户缓存目录并收紧 `.part` 权限，支持 HTTP 416 自动重试；安装前校验 SHA-256；macOS 安装增加锁、符号链接/可执行文件检查与回滚保护；Windows 兼容版 Mesa 文件按构建标签精确校验；移除 `[publish-github-only]` 提交触发，仅保留 `workflow_dispatch`（`publish=true`）手动发布。
- **P0/P1 修复**：完善控制区写保护校验、`modbus-cli` 站号与读取边界检查、清除密钥时同步清理存储、诊断上下文控制锚点对齐、点表合并校验、EVR1 编解码修复、帧接收缓存上限、XLSX 解析边界防护、时间线分片与零时间戳处理、CSV 公式转义、Web 扫描停止与并发隔离，以及导出 `scaledInteger` 精确计算。
- **M1–M20 修复与清理**：增强 AI 脱敏并预检输入长度，加固 Web CSP / `Content-Type` 解析 / 搜索长度限制，点表拒绝 `NaN`/`±Inf`，补齐 FIFO 溢出与分片检查并将 `Recorder.Prune` 事务化；移除未接入的 `internal/recorder/v16` 死代码及旧版过期文档，修正存储路径与 FAQ 说明。

### 兼容性与升级提示

- Windows 标准版和兼容版的 `README.txt` 末尾继续附有完整 MIT 许可证（兼容版保留 Mesa 许可），兼容 3.1.0 及后续更新器。
- **Windows 3.0.x 用户仍建议先升级至 3.1.0**；如跳过 3.1.0 直接跨版本升级被旧版更新器拒绝，请从 GitHub Releases 手动下载对应安装包，退出程序后覆盖升级并保留原有数据目录。
- macOS 应用许可证位于 `Contents/Resources/LICENSE`；Linux Web 版及各平台命令行工具许可证附在 `README.txt` 末尾。

### 验证说明

- 自动化测试与全平台打包冒烟验证由 GitHub Actions 对本提交执行；真实设备的持续采集、断电恢复和持久性验证需另行安排。
