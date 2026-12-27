# Modbus AI Studio 3.2.3

本版本完成自动更新器（`internal/update` 与桌面端更新界面）的全部 10 项安全与可靠性深度审核修复，并全面同步桌面版、Linux Web 版与 `modbus-cli` 使用说明。

### 自动更新器安全与可靠性加固

- **权威源防镜像越权**：将 GitHub Releases 设为权威源（`Authoritative: true`）；当权威源成功返回时，禁止非权威镜像以更高版本号覆盖，非权威镜像仅在权威源不可达时回退或在同版本时提供下载加速镜像。
- **非 5xx 镜像轮换与 429 重试**：下载主源返回 `403` / `404` / 域名异常时自动继续尝试未失效的备用镜像，不再提前中断；版本查询与下载均对 HTTP `429 Too Many Requests` 执行退避重试。
- **校验和与域名端口收紧**：`Checksum()` 优先限定解析 `## SHA-256` 段落并扫描全部匹配行，同名文件出现多个不同哈希时直接拒绝；生产域名白名单强制限制仅允许默认端口或 `443` 端口。
- **断点续传与缓存安全**：下载前用 `os.Lstat` 拦截非普通 `.part` 文件并先核对是否已完整匹配目标 SHA-256（匹配时直接原子改名复用，避免发 Range 触发 416 删包重下）；HTTP `206` 续传从 `Content-Range` 或 `have + Content-Length` 恢复总字节数以修复进度条与截断重连；安装成功后改为仅清理本次安装包与空缓存目录，不再误删无关文件。
- **跨平台安装与交互修复**：macOS `installDMG` 替换前用 `os.Lstat` 校验 `app`、`staged`、`old` 非符号链接并校验主二进制可执行权限位；Windows 锁目录/回滚失败与旧 `.old` 备份报错补充明确锁路径与多实例排查指引，`CanInstall()` 对齐 `filepath.EvalSymlinks`；桌面端续传网速与 ETA 改按本次增量字节计算，并避免向已关闭窗口刷新进度控件。

### 使用说明全面同步

- 更新 [docs/guide.md](../../docs/guide.md)、[README.md](../../README.md)、Windows 安装包 `README.txt` 与 `modbus-cli manual`，补齐寄存器搜索独立大窗、阶段 1“仅搜站号”与勾选扫描、弱链路自适应参数（`-chunk` / `-delay`）、断点续扫、一键“立刻找变化点”、零发包多类型解码预览、批量建窗/导入点表及 Markdown 巡检报告导出说明。

### 兼容性与升级提示

- Windows 标准版和兼容版的 `README.txt` 末尾继续附有完整 MIT 许可证（兼容版保留 Mesa 许可），兼容 3.1.0 及后续更新器。
- **Windows 3.0.x 用户仍建议先升级至 3.1.0**；如跨版本自动更新被旧版更新器拒绝，请从 GitHub Releases 手动下载对应安装包，退出程序后覆盖升级并保留原有数据目录。

### 验证说明

- 新增 `internal/update/audit_hardening_test.go` 与 `internal/ui/update_test.go` 缓存保留回归用例，覆盖权威源防越权、403 镜像回退、429 重试、SHA-256 冲突拒绝、206 总长解析、完整 `.part` 复用、非 443 端口拒绝与安全缓存清理。
- 全平台自动化测试与打包冒烟验证由 GitHub Actions 对本提交执行。
