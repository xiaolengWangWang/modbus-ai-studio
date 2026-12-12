# Modbus AI Studio 2.8.4

## 本次更新

- Linux Web 版适配银河麒麟及小尺寸屏幕：连接栏在窄窗口/矮窗口下可折叠，连接入口可恢复；连接栏、报文区和对话框按实际视口收缩，避免横向溢出或采集区被挤压。
- 增加 Linux 浏览器布局自动化回归，覆盖 1366×768、1024×650、800×600、800×480、640×400、480×360、360×320 等窗口尺寸。
- Go 工具链更新至 1.26.12。
- Windows 兼容版专用 go-legacy-win7 工具链同步更新至 1.26.12-1，避免项目 go.mod 要求 1.26.12 时仍使用 1.26.11 工具链。
- SQLite v1.6.0 记录、EVR1 证据索引与 NETWORK 记录持续压力验收结果纳入本版验证记录。

## 自动化验证

- 跨平台源码与 UI 测试：11/11 Job 通过，覆盖 Windows x64、macOS Intel、macOS Apple Silicon、Linux x64、Linux ARM64，以及 Linux/macOS UI 分片。运行记录：https://github.com/xiaolengWangWang/modbus-ai-studio/actions/runs/48948340832
- 依赖安全扫描：govulncheck 未发现已知漏洞（0 vulnerabilities）。运行记录：https://github.com/xiaolengWangWang/modbus-ai-studio/actions/runs/48948340840
- SQLite v1.6.0 普通记录路径：120 秒持续负载，投递、接收、提交均为 1,260,000 条，实测 10,499.4 条/秒；拒收、未知结果、未提交均为 0。运行记录：https://github.com/xiaolengWangWang/modbus-ai-studio/actions/runs/48948340847
- EVR1 证据索引：120 秒持续负载，投递、接收、提交、索引均为 1,260,000 条，实测 10,466.4 条/秒，拒收为 0。与普通记录路径同属持续验收工作流，见上方运行记录。
- NETWORK 记录：三轮独立测试分别达到 10,383.9、10,415.8、10,397.7 条/秒；每轮 105,000 条均接收、提交和索引，拒收为 0，完整性问题为 0。运行记录：https://github.com/xiaolengWangWang/modbus-ai-studio/actions/runs/48948340847
- 补充说明：一次 10 秒 EVR 短测为 9,864.6 条/秒，未达到 10,000 条/秒门槛；随后 120 秒持续 EVR 验收达到 10,466.4 条/秒并零拒收。短测记录：https://github.com/xiaolengWangWang/modbus-ai-studio/actions/runs/48948340757

## 生产验收边界

以上为 GitHub Actions 受控环境中的自动化与模拟负载结果，不等于真实设备生产链路验收。SQLite v1.6.0 的现场持续采集、真实断电/故障恢复、跨平台持久性及生产链路验收尚未完成。**本版本不得标记为 SQLite v1.6.0 生产验收通过。** 如确需先行发布，维护者可在 GitHub Actions 的 cloud-release 手动发布时显式设置 `sqlite_production_waiver=true`，按风险豁免继续发布；工作流会在发布记录中标注 WAIVED。该豁免只跳过现场生产验收发布门禁，不跳过 CI、持续吞吐/零拒收测试、全平台安装包构建、Smoke Test、安装包完整性检查或 SHA-256 清单生成，也不会将 `SQLITE_V160_PRODUCTION_ACCEPTED` 伪设为 true。现场验收仍须后续完成。

## 发布范围

本版完整平台安装包、Linux Web 多架构包及 modbus-cli 包，以本版本 package 工作流构建和对应平台 Smoke Test 通过的实际产物为准。SHA-256 清单由云端 release prepare 流程生成；本说明不预先声明尚未完成的构建或现场验收。
