# 开发与发布

## 从源码编译

需要 Go 1.26.12 或更高版本（见 [go.mod](../go.mod)）和 C 编译器（Fyne 桌面图形界面需要 cgo；SQLite 数据库驱动已统一为纯 Go，无需 cgo）：

| 系统 | 准备 |
| --- | --- |
| macOS | `xcode-select --install` |
| Windows | 装 [MSYS2](https://www.msys2.org/) 的 mingw-w64 gcc，并加到 PATH |
| Linux（Debian / Ubuntu） | `sudo apt install gcc libgl1-mesa-dev xorg-dev libwayland-dev libxkbcommon-dev` |

```sh
git clone https://github.com/xiaolengWangWang/modbus-ai-studio.git
cd modbus-ai-studio
go build -o bin/ ./cmd/...    # 得到 modbus-ai（桌面应用）、modbus-cli、modbus-sim
```

国内下载依赖慢时先设 `go env -w GOPROXY=https://goproxy.cn,direct`。

## 目录结构

按文件用途分五类：

| 类别 | 目录 | 内容 |
| --- | --- | --- |
| 资源 | `assets/icon/` | macOS 图标 `AppIcon.png`；Windows 用 `windows/icon16.png` 至 `icon256.png` 分别绘制，并以 `GLFW_ICON` 资源名嵌入 exe；`resources.go` 嵌入应用、窗口和托盘图标，直接运行源码也有图标 |
|  | `assets/examples/` | CSV 点表模板（换热站示例，测试保证与内置点表一致） |
|  | `assets/screenshots/` | 文档里的截图，由界面测试生成（见 [测试](#测试)） |
| 核心代码 | `cmd/modbus-ai/` | 桌面应用入口 |
|  | `cmd/modbus-cli/`、`cmd/modbus-sim/` | 命令行主站、命令行模拟从站 |
|  | `cmd/modbus-web/`、`internal/web/` | Linux Web 版：入口和服务端（页面在 `internal/web/static/`，编进程序），见 [Linux Web 版](#linux-web-版) |
|  | `internal/modbus/` | 协议核心：PDU、MBAP / RTU / ASCII 分帧、客户端、数据类型与字节序、地址解析 |
|  | `internal/transport/` | TCP 与串口 |
|  | `internal/detect/` | 协议自动识别 |
|  | `internal/ai/` | DeepSeek JSON 诊断客户端、证据 / 结果校验、Windows DPAPI 密钥存储；不依赖设备和界面 |
|  | `internal/control/` | 写入与控制验证：多次回读，判定 PASS / 未生效 / 被覆盖 / 值不符 |
|  | `internal/simulator/` | 模拟从站与故障注入 |
|  | `internal/recorder/` | 报文记录：会话、收发、断开重连事件存进本机 SQLite |
|  | `internal/update/` | 软件更新：查询 GitHub Releases、下载并校验 SHA-256、替换 Windows 程序文件或 macOS .app |
|  | `internal/edition/` | `Compat` 常量：Windows 兼容版用 `-tags compat` 编译，检查更新只取兼容版、数据放在程序目录 |
|  | `internal/ui/` | 桌面界面（各文件分工见 `internal/ui/app.go` 开头的说明） |
|  | `tests/` | 基于模拟器的集成测试 |
| 平台代码 | `platform/` | 各操作系统专用的 Go 代码：`windows.go`（按进程号追加启动日志、获取屏幕可用区域、显卡不支持 OpenGL 时弹窗引导下载兼容版、兼容版把数据放到程序目录、有 Mesa 时用 llvmpipe），`env.go`（改过的环境变量给子进程时换回原值），`font_windows.go`（中文字体按微软雅黑 UI、微软雅黑、等线、黑体、宋体依次找），`other.go`（macOS、Linux）；`window.go` 按可用区域和 DPI 缩放限制窗口尺寸 |
|  | `platform/macos/` | `Info.plist` 模板 |
|  | `platform/windows/` | Windows 绿色版说明模板 `README.txt`，打包时替换版本号、附加 MIT 许可全文，使用 UTF-8 BOM 和 CRLF |
| 文档 | `README.md`、`docs/` | 首页；`guide.md` 使用说明、`points.md` 点表格式、`faq.md` 常见问题、`development.md` 开发与发布、`sqlite-storage.md` 数据文件说明、`platform-parity/` 平台差异文档 |
| 打包编译 | `build/` | `macos.sh`（.app 和 DMG）、`windows.sh`（交叉编译绿色版 zip）、`linux-web.sh`（Linux Web 版 x64 / ARM64 / LoongArch64 的 tar.gz）、`cli.sh`（modbus-cli 五个平台的包）、`smoke.sh`（在本机架构上运行打好的包）、`release/`（本机发版工具，见 [打包与发版](#打包与发版)）、`icon/`（图标生成器） |
|  | `.github/workflows/` | `test.yml` 在发布的每种架构上跑 vet 和测试；`package.yml` 打 Windows 标准版与兼容版、macOS 两个包、Linux Web 三个包和 modbus-cli 五个包，再在各架构上冒烟验证（GitHub 规定的位置） |

桌面版没有 Linux 安装包：同一份代码可以在 Linux 上编译运行（见 [从源码编译](#从源码编译)），持续集成里每次都测；Linux 网关和服务器上用 Web 版。编译输出在 `dist/`、`bin/`。主分支的 `dist/` 只跟踪当前版本的发布摘要，历史版本可在 [GitHub Releases](https://github.com/xiaolengWangWang/modbus-ai-studio/releases) 查阅。

寄存器检测集中在 `internal/ui/`：`registerprobe.go` 管理参数表单、进度和轮询暂停恢复；`registerprobe_connection.go` 管理独立检测连接、断线重连与请求重试；`registerprobe_scan.go` 执行批量检测、异常地址定位和超时复核；`registerprobe_result.go` 展示统计、具体地址并处理复制和应用范围。`registerprobe_test.go` 和 `robustness_test.go` 覆盖协议、点表分段、断线重连与检测状态恢复；`import_load_test.go` 覆盖 1000 点 CSV / XLSX 的后台导入与建窗数量。`scan.go` 负责从站、串口参数扫描和通信诊断计数器。

AI 界面由 `ai.go` 管理设置、来源、异步请求与取消；`ai_context.go` 在界面线程复制冻结证据并校验日志帧，`ai_report.go` 用纯文本显示报告并导出冻结证据。`ai_test.go` 和 `ai_workflow_test.go` 覆盖隐私默认值、快照不可变、最小连接测试、来源切换、无效帧、未知历史字段、报告导出、取消 / 关闭、重试保留上次报告、范围数量匹配和亚毫秒延迟。`internal/ai/client_test.go` 使用本地 HTTP 测试服务验证请求、证据引用、错误、重定向、超时及大小边界；CI 不需要实际 API Key，不请求外部模型。调试截图的 AI 报告使用本地合成响应。

`toolbar.go` 的分组换行与面板布局根据当前宽度预留工具栏高度，供主窗口、读取窗口、报文区和 AI 助手使用。读取窗口嵌套诊断区按实际宽度计算高度，顶部滚动区域显式保留完整内容范围，表格独立布局。`gui_test.go` 验证窄面板按钮、查找输入框、计数、AI 顶部操作以及空记录 / 无匹配 / 暂停提示；回归同时覆盖窄读取窗口、完整错误宽度、矮窗口滚动、实际连接过程和检测期间的状态恢复；原生截图另覆盖紧凑 AI 窗口、报文无匹配与读取诊断滚动。

`dist/vX.Y.Z/` 分版本保留安装包、校验值和发布记录；`go run ./build/release clean` 只清理当前版本的临时下载目录。发版不用 `bin/` 里的脚本，`bin/` 只放编译输出和 `go-winres` 这类工具；源码、资源和测试按上表存放。

## 常用命令

```sh
go run ./cmd/modbus-ai              # 运行桌面应用（启动时为空；“文件 → 示例与恢复 → 打开换热站示例”加载示例并连接内置模拟器）
build/macos.sh                      # 打包 dist/vX.Y.Z/ 下的 Intel 与 Apple Silicon .app 和 DMG（版本号取自 cmd/modbus-ai/main.go）
build/windows.sh                    # 交叉编译 Windows x64 标准版与兼容版 zip（需要 brew install mingw-w64）
build/linux-web.sh                  # 编 Linux Web 版 x64 / ARM64 的 tar.gz（不需要 cgo；装了加密软件的电脑上会因说明被加密而停止）
go run ./cmd/modbus-web -listen 127.0.0.1:8502 -data /tmp/web   # 本机运行 Web 版，终端打印地址和访问口令

go build -o bin/ ./cmd/...

# 模拟器：TCP 或 RTU over TCP，可注入延迟、丢包、CRC 错误、慢应答
./bin/modbus-sim -listen 127.0.0.1:1502 -mode rtu-over-tcp -slow 600:4:1035ms

# 主站
./bin/modbus-cli -target 127.0.0.1:1502 -mode rtu-over-tcp -type float32 -order CDAB -trace read 40001 4
./bin/modbus-cli -target 127.0.0.1:1502 -mode rtu-over-tcp -type float32 -order CDAB write 40347 16
./bin/modbus-cli -target 127.0.0.1:1502 detect
./bin/modbus-cli -target 127.0.0.1:1502 -type uint64 -order CDAB write 40701 72623859790382857   # 64 位整型精确写入
./bin/modbus-sim -listen 127.0.0.1:1503 -mode ascii-over-tcp
./bin/modbus-cli -target 127.0.0.1:1503 -mode ascii-over-tcp -trace read 40001 2
./bin/modbus-cli -port /dev/cu.usbserial-110 -mode ascii -databits 7 -parity E read 40001 10
./bin/modbus-cli -port /dev/cu.usbserial-110 -baud 9600 read 40001 10
```

## 测试

```sh
go test ./...                       # 单元测试、集成测试、界面测试
go test -race -count=3 ./...        # 并发与稳定性
```

- 界面测试用 Fyne 的软件渲染驱动，不需要显示器和显卡。
- `MODBUS_AI_SNAPSHOT=<目录> go test -run 'TestUIWithBuiltinSimulator|Test64BitPoints' ./internal/ui` 会把测试中的界面存成 PNG，用来检查布局；该命令生成 `modbus-ai-ui.png` 和 `modbus-ai-packet.png`；当前 `assets/screenshots/` 的主窗口、报文和 AI 图使用下面的原生调试构建生成。
- 要看真实 OpenGL 渲染，用调试构建：`go build -tags capture -o /tmp/cap ./cmd/modbus-ai && CAPTURE_DIR=/tmp /tmp/cap`。它按 `internal/ui/capture.go` 的剧本操作界面（打开示例、读取定义、写入、字节序、历史报文、报文筛选、960 / 1024 宽布局，以及 AI 报告、发送内容、设置、故障 / 日志来源、导出对话框、紧凑 AI 布局、报文无匹配提示、窄读取窗口、诊断滚动和 AI 重试失败保留报告、证据详情与完整 JSON、窄设置页、检测结果和暂停读数字节序调整 / 生效），每步存一张截图后退出，共 32 张；终端没有屏幕录制权限也能用。运行时应隔离用户数据目录；AI 使用本地合成响应，截图不是实际 DeepSeek 诊断结果。
- 真实接口回归仅在显式启用时运行：设置 `MODBUS_AI_LIVE_TEST=1` 后执行 `go test -tags deepseek_live ./internal/ui -run '^TestDeepSeekLiveDiagnosticWorkflow$' -v -count=1 -timeout 4m`。它读取环境变量或已有加密密钥，不修改设置，仅向官方接口发送三个合成场景，产生实际 API 用量。可设置 `MODBUS_AI_LIVE_REPORT_DIR` 保存合成诊断报告；常规测试不编译此文件。
- 持续集成（`.github/workflows/test.yml`）在发布的每种架构上测：Windows x64、macOS Intel（`macos-15-intel`）、macOS Apple Silicon、Linux x64 跑 `go vet` 和全部测试，Windows 以外加 `-race`；Linux x64 和 Linux ARM64（`ubuntu-24.04-arm`）再用 `CGO_ENABLED=0` 测 Web 版和 modbus-cli 用到的全部包（发布时就这样编）。只在推分支和 Pull Request 时运行，发版推 tag 不重跑。
- `cmd/modbus-cli` 的测试把测试程序自己当成 modbus-cli 再运行，对内置模拟器读写线圈和寄存器、识别协议、扫描站号、发自定义请求、按点表读写、检测寄存器（含报告文件），检查 JSON 输出和退出码。`internal/web` 的测试同样对内置模拟器检测寄存器，检查读取表暂停与恢复、停止和报告 zip。寄存器检测的算法在 `internal/probe`，桌面版、Web 版、modbus-cli 共用。

## 桌面只读诊断与配置导出

| 模块 | 输入 | 输出和约束 |
| --- | --- | --- |
| `internal/diag/link_health.go` | 主连接的终态请求及独立帧事件 | 按站号和功能码累计计数。每组仅保留 256 个正值成功 RTT，在锁外按最近秩计算分位数。 |
| `internal/diag/checklist.go` | `ChecklistSample` 切片、时间和预警选项 | `EvaluateChecklist` 无设备句柄。对行、选项、范围和 UTC 时间等结构化数据计算指纹，计算时将摘要字段置空。 |
| `internal/export/ecosystem.go` | 点表副本、目标平台、连接配置 | `Preflight` 核对点表，`Generate` 再检查平台参数。发生 ERROR 时不可复制或保存。 |
| `internal/ui` | 主连接观察器、各读取窗口的缓存和工作区点表 | 入口在 `app.go`。点检与配置导出不调用 Modbus 客户端。缓存按窗口分别取样，各行保留最近成功时间。 |

### 链路体检规则

计数覆盖当前主连接会话。只有正值的成功响应耗时进入滑动窗口。以下条件用于提示排查方向，不能单独认定硬件故障。

| 观察项 | 提示条件 |
| --- | --- |
| 校验错误 | 同组至少 3 次，且占比达到 5% |
| 超时 | 每站跨功能码合计至少 5 次请求才参与对照。至少 3 次超时且占比达到 20% 视为频繁。只有一个样本站时不推断全总线故障。 |
| 抖动 | 同组至少 20 个有效 RTT，P95 减 P50 至少 50 ms，且不小于 P50 |
| 晚到与不匹配 | 会话内两类帧合计至少 3 次 |
| 异常码 | 同组同一异常码至少 3 次，且占请求的比例达到 10% |
| 非标准响应 | 同一站号和功能码至少 3 次，且占该组请求的比例达到 10% |
| 连接不稳定 | 会话连接错误累计至少 3 次 |

工作台提示文本保留全会话结论，明细最多列目标站前 8 个功能码，每组最多 8 个异常码。链路体检与点检分别评级，不能用一个评级替代另一个。

### 回归验证

```sh
go test -race ./internal/diag ./internal/export
go test ./internal/ui -count=1 -run 'Checklist|ExportCenter|CommunicationQuality|Workbench|DiagnosticBundle'
go vet ./internal/diag ./internal/export ./internal/ui
python3 scripts/check_docs.py
```

离线样例可用 INT16、UINT16、INT32、UINT32、FLOAT32、INT64、UINT64、FLOAT64 的全部字节序组合，编码值 246、倍率 0.5，预期 28 个工程值均为 123。追加位 3 和长 3 字节的 BA 字符串，核对原始字 8 和字符串 ABC。另测倍率 0.501，整数源经定点数转换后应保留 123.246。测试接收端限于本地模拟设备。

## 打包与发版

`build/macos.sh` 在 macOS 上打 Intel 和 Apple Silicon 两个 .app 和 DMG（ad-hoc 签名，最低 macOS 12）；`build/windows.sh` 在 Linux / macOS 上用 mingw-w64 交叉编译 Windows x64 绿色版，打两个 zip（静态链接，只依赖系统 DLL）：普通版；兼容版 `-Windows-x64-Compat.zip` 用 [go-legacy-win7](https://github.com/thongtech/go-legacy-win7) 工具链加 `-tags compat` 编译（能在 Win7 / 8 / 8.1 上运行），exe 旁边带 [mesa-dist-win](https://github.com/pal1000/mesa-dist-win) 的 `opengl32.dll`、`libgallium_wgl.dll`（llvmpipe 软件渲染，不依赖显卡）和 `Mesa-LICENSE.txt`，数据放在程序目录的 `data` 文件夹。两者的版本和 SHA-256 写在脚本开头，下载后缓存在 `~/.cache/modbus-ai-studio`，解开 Mesa 的 .7z 要 `7z`；`build/linux-web.sh` 用 `CGO_ENABLED=0` 编 Linux Web 版 x64、ARM64 和 LoongArch64，各打一个 tar.gz（`modbus-web` 加 `README.txt`，打包时写上可执行位）；`build/cli.sh` 用 `CGO_ENABLED=0` 交叉编译 modbus-cli 的 Windows x64、macOS Intel / Apple Silicon、Linux x64 / ARM64，各打一个包（程序加 `README.txt`，说明是 `modbus-cli manual` 的输出）。Actions 分别使用 Ubuntu 和 macOS runner，Web 版、modbus-cli 和 Windows 版都在 Ubuntu 上打。

打完包，`package` 工作流的 `smoke` 任务在 Windows x64、macOS Intel、macOS Apple Silicon、Linux x64、Linux ARM64 五种机器上各运行一次 `build/smoke.sh`：解开本机架构的 modbus-cli 包，对内置模拟器写入、回读；Linux 上启动 Web 版并打开页面；Windows、macOS 上确认桌面版程序是本机架构、`-version` 能运行（runner 没有显卡，不开窗口）；Windows 兼容版用软件渲染，真的启动一次，从 `data\ModbusAIStudio\app.sqlite3` 的运行日志检查窗口启动情况。任何一种机器没通过，`package` 就算失败，发版停在 prepare。

Windows 标准版将启动日志保存到 `%AppData%\ModbusAIStudio\app.sqlite3`，兼容版优先使用程序目录的 `data\ModbusAIStudio\app.sqlite3`。排查启动和字体加载问题时，在“调试 → 结果与文件 → 保存的结果…”中导出相关运行日志。主窗口默认尺寸为 1152 × 648，按屏幕可用区域和 DPI 缩放。

### GitHub 全平台发布

1. 以 `cmd/modbus-ai/main.go` 的 `version` 为版本来源。同步修改 Windows 包内说明、README、使用说明和平台差异文档。用 `git add -f dist/vX.Y.Z/release-X.Y.Z-summary.md` 加入当前版本摘要，同时移除上一版在主分支中的摘要，首行为 `# Modbus AI Studio X.Y.Z`，校验值由发版工具生成。运行 `python3 scripts/check_docs.py`。
2. 按 [cloud-release 工作流](../.github/workflows/cloud-release.yml) 核对触发方式。普通 main 推送执行准备。仅在 main 手动运行工作流并选择 `publish=true` 时，工作流将在准备完成后公开发布到 GitHub。仅验证时请勿打开发布开关。
3. 核对同一提交的源码、UI、依赖和各项吞吐验收。准备阶段调用 `go run ./build/release prepare`，检查测试、触发或复用全平台打包，核验安装包结构、版本和摘要，生成带 SHA-256 的说明及制品清单。LoongArch64 的 Web 包另用 QEMU 冒烟测试。
4. 核对两个 Windows ZIP 内的 `ModbusAIStudio.exe`。[`scripts/check_release.py`](../scripts/check_release.py) 对标准版主程序强制执行 31,457,280 字节上限。兼容版只记录实际大小。检查对象是 EXE 文件，Mesa 库不计入。
5. 发布后确认标签指向目标提交，Release 已公开、非预发布，并逐一核对 12 个安装包和 5 个平台差异文件的名称与摘要。GitHub 发布不意味着 Gitee 镜像已同步。

若版本标签已指向其他提交，准备流程会跳过该版本。已发布的标签不能用于另一份代码，请为下一次发布更新版本号。真实设备的持续采集、断电恢复和持久性验证可单独安排，发布说明中应区分自动化测试和已实际完成的现场验证。

安装包文件名不要改：程序检查更新时同时查 Gitee 和 GitHub，按结尾（`-Windows-x64.zip`、`-macOS-Intel.dmg`、`-macOS-AppleSilicon.dmg`）找本机的安装包；兼容版（`-tags compat`）只认 `-Windows-x64-Compat.zip`，免得更新成 Win7 上起不来的普通版，普通版按结尾也不会取到兼容版。Web 版的包（`ModbusAIStudio-Web-x.y.z-Linux-x64.tar.gz`、`-Linux-arm64.tar.gz`）只随发布上传，检查更新不认它们，Web 版没有自动更新，换新版本时替换程序后重启。modbus-cli 的包用小写的 `modbus-cli-x.y.z-windows-x64.zip` 这类名字，结尾和安装包不同。桌面更新器仅匹配以 `ModbusAIStudio-` 和对应版本号开头的安装包。

macOS 与 Linux Web 的差异源文件在 `docs/platform-parity/`。每次优化对应平台时，核对 Windows 标准版与兼容版的功能，更新目标平台状态、缺失原因、`补齐` / `暂缓` / `不适用` 决定及验证依据。构建时为五个非 Windows 桌面及 Web 包各生成一份 `<包名>-differences.md`；发版工具检查明文、版本、包名、处理决定和 SHA-256，并随包一起发布。共用功能改在核心代码；已发布固定版本的缺陷改在对应维护分支。

云端 GitHub 发布使用工作流提供的令牌。独立运行本地双平台发布工具时，还需另行配置镜像凭据。不要把令牌、配置文件或未脱敏的现场报文提交到仓库。

### Windows 安装包核对

标准版和兼容版使用同一份 [Windows 说明模板](../platform/windows/README.txt)。构建时 [windows.sh](../build/windows.sh) 替换版本占位符，并在文件末尾附加完整的 [MIT 许可证](../LICENSE)。兼容版另保留 `Mesa-LICENSE.txt`。

为兼容 Windows 3.0.x 更新器，3.1.0 起 ZIP 将 MIT 全文放入 `README.txt`；3.1.0 及以上更新器也能接受独立的 `LICENSE` 文件。跨版本升级时的处理办法见[本版说明](../dist/v3.3.0/release-3.3.0-summary.md)。

在 Windows 上运行安装包和更新器的回归测试。

```powershell
python scripts/check_docs.py
go test ./build/release ./internal/update -run 'Test(CheckReadme|UnpackWindows|InstallZip)' -count=1
```

需要手动分发 7z 时，参见 [Windows ZIP 转 7z](../build/zip-to-7z.md)。自动更新仍使用 ZIP。

## Linux Web 版

`modbus-web` 在网关或服务器上运行，用浏览器调试设备。连接、读取表、写入回读、协议识别和报文监视都在服务端执行，页面只负责显示和操作，多个浏览器看到的是同一份状态；状态变化和新报文通过 Server-Sent Events 推给页面，页面重连时带上最后一条报文的序号，服务端补发中间漏掉的。页面、样式和脚本在 `internal/web/static/`，用 `embed` 编进程序，不依赖外部资源。

- 安全：访问口令首次启动时随机生成，存在数据目录的 `web-password`；同一来源 5 分钟内输错 5 次暂时拒绝；写操作只接受 JSON 且 Origin 必须是本站，页面带 CSP。跨网访问用 `-cert` / `-key` 开 HTTPS。
- 记录：收发报文按天写入数据目录的 `records-v1.6.0/packets-YYYYMMDD-NNN.sqlite3`，表结构与桌面版相同，页面上可下载，桌面版历史报文用“打开文件…”只读查看（文件名不是桌面版的编号格式，不出现在它的文件列表里）。
- 编译：Linux Web 版不需要 cgo；应用库与报文库统一使用纯 Go 的 `modernc.org/sqlite`，驱动实现分别位于 `internal/appstore/driver.go` 和 `internal/recorder/driver.go`。
- 断线原因判断与桌面版共用 `internal/transport/netcause.go`。

## SQLite3 存储

应用直接读写标准 SQLite3 文件，不编译或附带 `sqlite3.exe`。会话、报文、日志的字段、压缩标记、索引及兼容规则见 [SQLite3 数据文件与表结构](sqlite-storage.md)。大字段采用无损 zlib 压缩，查询条件保留原样；历史列表先选择最近的会话，再只统计这些会话。数据库迁移和压缩的公共逻辑集中在 `internal/recorder/`，基础表和版本化迁移由打开报文库的逻辑统一执行。

CI 在桌面平台验证 Fyne 原生界面，在 `CGO_ENABLED=0` 下验证 Web、CLI 与两套 SQLite 存储实现；SQLite 驱动本身不再区分 cgo / 纯 Go 构建。

## 协议引擎的约定

- 所有模式都按长度分帧，超时只用于异常恢复。
- 同一连接同一时刻只有一个未完成请求；响应必须通过 Transaction ID（TCP）或 Slave / 功能码 / 字节数 / 回显（RTU）校验才被采用。
- 超时后等待保护间隔并清空接收缓冲，期间收到的字节记为 `LATE_RESPONSE`，不会错配到下一条请求。
- 读请求超时或 CRC 错误后重试（默认 1 次），写请求不重试。
- 每条收发都通过 `Observer` 输出，状态值与 SQLite `packets.status` 一致。

### Apple Silicon 测试与发布排队

Apple Silicon 核心测试与界面测试共用同一台 macOS 运行机。执行 `bash build/test-ui-shard.sh all 4` 会编译一次带竞态检测的测试程序，将全部界面用例分为四组，每次并行两组。每组单独生成清单、截图和耗时日志。任一组失败都会使任务失败。Linux 继续在两台运行机上分组测试。

当工作流标为失败时，发布工具检查最近一轮的任务清单。只有中断或超时且没有实际失败项时才会重跑失败任务，最多再试两次。安装包已压缩，上传时不做二次压缩。Windows、Linux 启动验证仅下载 Linux 构建产物，macOS 同时需要桌面安装包和 Linux 构建出的命令行工具。

若 Gitee 令牌所属账号与仓库所有者不同，运行发布命令前设置 `GITEE_USERNAME` 为令牌所属账号的登录名。
