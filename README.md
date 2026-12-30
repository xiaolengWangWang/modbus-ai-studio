# Modbus AI Studio

Modbus AI Studio 是面向工业现场的 Modbus 调试与诊断工具，支持 TCP、RTU 和 ASCII。可在 Windows、macOS 桌面上使用，也可通过浏览器访问部署在 Linux 网关或服务器上的 Web 版。

[下载 v3.4.6 全平台正式版](https://github.com/xiaolengWangWang/modbus-ai-studio/releases/tag/v3.4.6) · [查看全部版本](https://github.com/xiaolengWangWang/modbus-ai-studio/releases) · [v3.4.6 更新说明](dist/v3.4.6/release-3.4.6-summary.md)

![主界面](assets/screenshots/main.png)

**桌面工具说明** 打开“帮助 → 工具功能说明”，按菜单分类或输入“无点表”“只写”“巡检”等关键词，查看 39 项工具的入口、用途和操作影响。说明可离线查看，无需配置 AI。

**没有点表时** 打开“搜索站号与寄存器”，用“无点表快搜”定位可能的地址段，或用“全量点位”精确扫描四个数据区。现场操作后按变化方向或同一位翻转缩小范围。[查看操作步骤与延迟设置](docs/guide.md#搜索站号与寄存器)

**桌面自主调试（预览）** 在“AI 诊断助手”中选定站号、功能码和偏移范围，可复查报文与日志、定位异常地址、连续采样和审核点表。默认只读，单次写入需另行授权。[查看授权与操作步骤](docs/guide.md#自主调试桌面预览版)

启用报文记录后，可在“历史报文 → AI 操作”中按连接复查自主调试步骤和控制回读结论。[查看操作记录说明](docs/guide.md#复查-ai-自主操作)

## 快速上手

1. **先看示例**：打开程序，选菜单“文件 → 示例与恢复 → 打开换热站示例”。会打开三个读取窗口并连接内置模拟器；窗口 3 故意应答慢，演示自动分析和一键处理。
2. **连接你的设备**：在顶部选协议，分别填写 IP（也可填主机名）和端口，或选择串口参数，再点“连接”。不确定协议可选择“连接 → 识别协议”。
3. **读数据**：点上方操作栏的“新建读取窗口”，在“定义”里填 Slave ID、功能码、起始地址（手册上的 40001 写法即可）和数量。
4. **按点表显示**：有设备地址表时，用“读取 → 导入点表”导入 xlsx 或 CSV，读取窗口自动按点表显示名称、单位和工程值。

在设备上排查故障时，可先勾选“只读模式”。没有点表时，从[检测结果导出点表草稿](docs/guide.md#导出点表草稿)。

## 桌面版常用操作

| 任务 | 操作 |
| --- | --- |
| 未知设备找站号与有效寄存器 | 选择[调试 → 搜索站号与寄存器](docs/guide.md#搜索站号与寄存器)（桌面端为可缩放独立大窗，Web 版顶部“搜索寄存器”，命令行 `modbus-cli discover`）。支持先“仅搜站号”再勾选扫描、分段或全量搜索、断点续扫、一键“立刻找变化点”、选中行零发包多类型解码预览、批量新建窗口 / 导入点表及 CSV / Markdown / JSON 导出。 |
| 查找能读通的地址 | 选择[调试 → 检测寄存器](docs/guide.md#检测寄存器地址)。可按范围检测，也可对照整段读取和逐点读取的结果。 |
| 排查超时、晚到响应和异常码 | [自动分析](docs/guide.md#出错时的自动分析)提供本地规则判断。需要进一步解释时，打开 [AI 诊断助手](docs/guide.md#deepseek-ai-诊断助手)，先检查发送预览。 |
| 核对写入结果 | [桌面写入验证](docs/guide.md#写入与控制验证)可选原地址回读、仅写入、指定反馈点。 |
| 复查故障 | 打开[调试 → 历史报文](docs/guide.md#报文记录与历史)，按站号、功能码、地址和时间筛选，也可离线回放。 |
| 比较两次检测 | 在“调试 → 结果与文件 → 检测结果对比…”中打开两份 JSONL 报告，核对读取结果、异常和响应时间的变化。 |
| 查看趋势 | 使用[实时趋势和采样对比](docs/guide.md#实时趋势和采样对比)查看当前读数的变化，或打开已保存的趋势文件。 |
| 切换 Windows 主题 | 在“视图 → 主题”中切换配色或跟随系统，无需中断连接。 |

关闭主窗口默认隐藏到托盘，采集继续。要停止本实例的全部连接，请从托盘菜单退出。报文与运行日志分别保存在本地，位置和备份方法见 [SQLite3 数据文件](docs/sqlite-storage.md)。

## 项目工作台

在 [项目工作台](docs/guide.md#项目工作台) 里复核两份采集快照、保存差分结果，并按网关管理设备档案。项目文件可在 Windows、macOS、Linux Web 与命令行之间交换。

| 任务 | 桌面 | Linux Web | 命令行 |
| --- | --- | --- | --- |
| 保存现场读数 | 调试 → 工作台 → 项目工作台 → 保存当前窗口快照 | 体检与导出 → 现场点检 → 快照 JSON | `-snapshot a.json get` |
| 保存与复核项目 | 调试 → 工作台 → 项目工作台 | 项目工作台 | `-out 工位.json diff a.json b.json`、`project 工位.json` |
| 登记设备 | 网关与设备档案 | 网关与设备档案 | `-gateway A -scan-file scan.json -out 新项目.json project` |
| 智能轮询 | 调试 → 轮询与诊断 → 智能轮询 | 读取窗口设置 | `-smart-poll` 与 `get` 配合使用 |
| 导出字段核对 | 保存字段映射 | 字段映射 CSV | `-mapping 字段.csv` 与 `export` 配合使用 |

智能轮询默认关闭。设备搜索由用户主动发起。离线项目保留原始数据，请注意保密。

## 跨平台体检与导出

| 操作 | Windows 和 macOS | [Linux Web 版](docs/guide.md#linux-web-版) | [命令行工具](docs/guide.md#命令行工具) |
| --- | --- | --- | --- |
| [链路体检](docs/guide.md#链路质量体检) | 连接 → 通信质量统计 | 体检与导出 → 链路体检 | `health 当前.json` |
| [只读现场点检](docs/guide.md#只读现场点检) | 调试 → 只读现场点检 | 体检与导出 → 现场点检 | `-report 点检.html checklist 当前.json` |
| [生成下游配置](docs/guide.md#生态配置导出) | 读取 → 导出 → 导出到下游平台 | 体检与导出 → 配置导出 | `export telegraf`、`export viscada` 或 `export nodered` |

桌面版和 Web 版使用当前连接的统计与已有读取缓存，不额外发包。Linux Web 版的 **体检与导出** 在读取窗口上方。

命令行用 `get` 的 `-snapshot 当前.json` 选项在正常读取时保存快照，之后可离线体检、点检。配置导出用 `-points` 指定点表。Telegraf 和 Node-RED 还需指定目标 TCP 地址或 RTU 串口，生成配置时不连接设备。参见[完整命令示例](docs/guide.md#命令行工具)。

## 下载

v3.4.6 同步提供 Windows、macOS、Linux Web 和命令行工具。请按系统和架构选择安装包，并核对发布页中的 SHA-256。

| 文件 | 适用 |
| --- | --- |
| `ModbusAIStudio-3.4.6-Windows-x64.zip` | Windows 10 / 11 64 位。绿色版，解压后双击 `ModbusAIStudio.exe` |
| `ModbusAIStudio-3.4.6-Windows-x64-Compat.zip` | Windows 兼容版：远程桌面、虚拟机、老工控机、显卡驱动有问题，或 Windows 7 / 8 / 8.1 64 位。自带软件渲染，不依赖显卡；数据放在程序目录的 `data` 文件夹 |
| `ModbusAIStudio-3.4.6-macOS-AppleSilicon.dmg` | M 系列芯片的 Mac，macOS 12 及以上 |
| `ModbusAIStudio-3.4.6-macOS-Intel.dmg` | Intel 芯片的 Mac，macOS 12 及以上 |
| `ModbusAIStudio-Web-3.4.6-Linux-x64.tar.gz` | Linux x86-64 网关、服务器上的 Web 版，包括银河麒麟 x86-64 设备的候选包 |
| `ModbusAIStudio-Web-3.4.6-Linux-arm64.tar.gz` | Linux ARM64 上的 Web 版，包括银河麒麟 ARM64 设备的候选包 |
| `ModbusAIStudio-Web-3.4.6-Linux-loong64.tar.gz` | Linux LoongArch64 上的 Web 版，适用于采用标准 LoongArch Linux ABI 且内核为 5.19 或更新版本的设备 |
| `modbus-cli-3.4.6-<系统>-<架构>.zip / .tar.gz` | 命令行工具 modbus-cli：windows-x64、macos-x64 / macos-arm64、linux-x64 / linux-arm64。加 `-json` 输出 JSON，方便脚本和 AI 调用，见 [命令行工具](docs/guide.md#命令行工具) |

Linux 桌面版没有安装包，可以 [从源码编译](docs/development.md#从源码编译)；网关、服务器上用 Web 版，见 [Linux Web 版](docs/guide.md#linux-web-版)。Windows 远程桌面、虚拟机里打不开时用兼容版；macOS 提示无法打开，见 [常见问题](docs/faq.md#安装与运行)。

Windows 同一版本提供标准版和兼容版。每个 macOS、Linux Web 发布包旁有对应的 `-differences.md`，记录与这两个 Windows 包的功能差异、缺失原因和后续处理决定；维护源文件见 [macOS 差异](docs/platform-parity/macos.md)及 [Linux Web 差异](docs/platform-parity/linux-web.md)。

## 文档

- [使用说明](docs/guide.md)：连接、读取、点表、写入验证、自动分析、报文与历史、工作区、只读模式、命令行工具、Linux Web 版、快捷键
- [点表格式](docs/points.md)：点表的列、数据类型、字节序、平台导出的设备属性表
- [常见问题](docs/faq.md)：连不上、超时、断开、异常码、值不对、写入失败、报文记录在哪里、安装问题
- [开发与发布](docs/development.md)：从源码编译、目录结构、测试、打包发版
- [SQLite3 数据文件](docs/sqlite-storage.md)：表结构、无损压缩、查询索引、旧文件兼容与快照导出

## 开源协议与署名说明

本项目采用 [MIT License](LICENSE) 开源，版权归 **xiaolengWangWang** 所有。

你可以自由使用、修改或分发本项目，但请务必：

1. 保留 `LICENSE` 文件及原版权声明（`Copyright (c) 2026 xiaolengWangWang`）；
2. 在衍生项目、二次开发或改名发布时，请在 README 或软件“关于”页面注明原项目出处：
   `基于 [modbus-ai-studio](https://github.com/xiaolengWangWang/modbus-ai-studio) 修改`
