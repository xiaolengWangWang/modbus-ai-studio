# Modbus AI Studio 2.10.0

Linux Web 版和 modbus-cli 现已支持 Windows、macOS 桌面版的三项功能。可查看链路质量、生成只读现场点检报告，或把点表导出为 Telegraf TOML、viSCADA CSV 和 Node-RED JSON。

## Linux Web 版

在读取窗口上方选择 **体检与导出**。常规轮询继续进行，以下操作不额外访问设备。

- **链路体检** 按站号和功能码查看成功率、超时、校验错误、异常码和响应耗时分位数。支持下载文本统计。自动重连保留统计，手动重建连接后重新计数。
- **现场点检** 可选全部窗口或单个窗口，支持零值和死值预警。死值判断使用最近两次连续成功的轮询。按状态筛选后下载的 HTML、Markdown、CSV 仍包含本次点检的全部点位和相同的数据指纹。
- **配置导出** 支持预检、预览、复制和下载。修改参数后需重新生成。单次点检或导出最多处理 10,000 个点。导出配置时请按站号分开处理。

## 命令行工具

使用 `get` 读取设备时加上 `-snapshot` 保存快照。以下示例中，只有第一条命令会连接设备。请将地址和文件名换成现场参数。

```sh
modbus-cli -target 192.168.1.10:502 -points points.csv -snapshot current.json get
modbus-cli health current.json
modbus-cli -warn-zero -report checklist.html checklist current.json
modbus-cli -points points.csv -target 192.168.1.10:502 -out collector.conf export telegraf
```

`health` 支持合并同一链路的多份快照，按原始响应耗时重算分位数。要比较死值，可使用 `checklist current.json previous.json`，两份快照需来自相同连接参数和站号，较新的在前。快照、点检报告和配置均写入新文件，请妥善保管现场数据。

## 升级提示

- Windows 与 macOS 保留原有菜单。各端共用链路统计和死值判定逻辑，字节序或倍率改变后不再把两次读数判为死值。
- Telegraf 同一寄存器的多个位点沿用 2.9.1 的合并字段名，例如 `reg_4x_0`。沿用旧仪表盘时请核对字段映射。Telegraf 和 Node-RED 需明确指定 TCP 或 RTU 串口。
- Linux Web 版请替换服务程序并重启。Web 和 CLI 未新增桌面 AI 助手或自动更新。本次使用内置模拟器验证，尚未在真实工业设备上验收。

[使用手册](https://github.com/xiaolengWangWang/modbus-ai-studio/blob/v2.10.0/docs/guide.md) · [下游配置映射](https://github.com/xiaolengWangWang/modbus-ai-studio/blob/v2.10.0/docs/points.md#下游配置映射)
