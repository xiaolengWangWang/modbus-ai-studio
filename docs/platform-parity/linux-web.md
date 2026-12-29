# 与 Windows 桌面版的功能差异

目标版本：{{VERSION}}
Windows 基准版本：{{VERSION}}
对应安装包：{{PACKAGE}}
检查日期：2026-12-29

Windows 基准包括标准版和兼容版。Linux Web 是在网关或服务器运行、由浏览器访问的产品形态。

| 功能 | Windows 标准版 | Windows 兼容版 | 本版状态 | 原因 | 处理决定 | 验证依据 |
| --- | --- | --- | --- | --- | --- | --- |
| 链路体检 | 支持 | 支持 | 支持 | 体检与导出 → 链路体检，按当前主连接统计 | 不适用 | `internal/diag/field.go`、`internal/web/field_test.go` |
| 只读现场点检 | 支持 | 支持 | 支持 | 按轮询缓存点检，死值比较最近两次连续成功采样，可下载三种报告 | 不适用 | `internal/web/field_test.go`、`internal/web/field_linux_test.go` |
| 生态配置导出 | 支持 | 支持 | 支持 | 使用已有读取窗口，同一站号一次最多 10000 点，支持 Telegraf、viSCADA、Node-RED | 不适用 | `internal/export/ecosystem.go`、`internal/web/field_linux_test.go` |
| 采集和控制分组、分层抓包 | 支持 | 支持 | 支持 | TCP 网络层依赖本机抓包工具与权限，缺失时保留应用层收发 | 不适用 | 桌面模拟器及 Web 浏览器已验证两类报文分开；网卡捕获需现场验证 |
| Modbus 连接、读取、写入回读、协议识别与寄存器检测 | 支持 | 支持 | 支持 | Web 接口调用共用协议与检测逻辑 | 不适用 | `internal/web/server.go`、`internal/web/probe.go` |
| 搜索站号与寄存器（无点表快搜、全量点位、等待反馈、按位寻点及撤销上轮） | 支持 | 支持 | 支持 | 桌面与 Web 共用 `internal/regsearch`，支持两阶段发现、可用/非 0 筛选、二次筛选与导出 | 不适用 | `internal/regsearch/`、`internal/web/regsearch_test.go` |
| DeepSeek AI 桌面诊断助手 | 支持 | 支持 | 未提供 | Web 服务没有桌面 AI 助手页面或对应接口 | 暂缓 | `internal/ui/ai.go`、`internal/web/server.go` |
| 多个桌面主窗口、系统托盘与工作区文件 | 支持 | 支持 | 未提供 | 浏览器服务没有桌面窗口、托盘和工作区文件 | 不适用 | `internal/ui/app.go`、`internal/web/server.go` |
| 应用内自动更新 | 支持 | 支持 | 未提供；更换服务程序后重启 | Web 包不参加桌面安装包的更新选择 | 暂缓 | `internal/update/update.go`、`build/linux-web.sh` |
| Windows API Key 的 DPAPI 持久加密 | 支持 | 支持 | 未提供 | 当前 Web 版没有 AI 凭据功能 | 暂缓 | `internal/ai/credentials_windows.go`、`internal/web/server.go` |
| Windows 7/8/8.1 兼容和 Mesa 软件渲染 | 不提供 | 支持 | 不适用 | Linux Web 不运行 Windows 桌面图形界面 | 不适用 | `build/windows.sh`、`build/linux-web.sh` |

| 紧凑桌面 GUI、报文折叠、逐请求耗时及分列日志 | 支持 | 支持 | 本次未改造 Web 界面 | 浏览器与桌面布局独立 | 暂缓 | `internal/ui/traffic.go`、`internal/ui/faultlog.go`、`internal/web/static/app.js` |

## 本版独有或平台特有

- 支持最多 100 个独立读取窗口，可按名称、站号和地址检索，每页展示 12 个。窗口切换不影响后台读取。同一设备连接上的请求依次处理。依据：`internal/web/api.go`、`internal/web/static/app.js`、`internal/modbus/client.go`。
- 多个浏览器可查看同一个服务状态，变化通过 Server-Sent Events 推送。依据：`internal/web/server.go`。
- 首次启动生成访问口令，可配置 HTTPS；收发报文按天保存并可从页面下载。依据：`internal/web/server.go`、`build/linux-web.sh`。
- 提供 Linux x64、ARM64 和 LoongArch64 的单程序包，方便网关与服务器部署。依据：`build/linux-web.sh`。

## 后续优化依据

- 评估在 Web 界面补齐 AI 诊断的需求、凭据存储与权限边界。
- 评估安全的服务更新和回滚流程；目前由管理员更换程序并重启。
