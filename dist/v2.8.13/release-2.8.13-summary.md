# Modbus AI Studio 2.8.13

## 主要更新

- **`.mbraw` + PCAPNG 双轨时间线引擎（PR #34）**：新增纯 Go 零外部依赖的双轨时间线对齐与根因判定引擎（`internal/diag/timeline.go`），支持 Ethernet（含 802.1Q / QinQ VLAN）、BSD/macOS Loopback、Raw IP、Linux SLL/SLL2、IPv4/IPv6 与 TCP 6 位控制标志解码及重传检测，将应用层 Modbus/EVR1 帧与网络层 PCAPNG 帧按时间戳合并，精准区分 7 类根因（`NETWORK_RST`、`NETWORK_RETRANSMIT`、`NETWORK_FIN`、`PROTOCOL_EXCEPTION`、`SLAVE_TIMEOUT`、`INSUFFICIENT_NETWORK`、`HEALTHY`）。
- **SQLite 与离线证据包双源加载（PR #34）**：录制库（`internal/recorder/timeline.go`）新增 `LoadDualTrackSession`（读取活动库或指定库 `packets` + `capture_blocks` 网络抓包）与 `LoadDualTrackEvidenceFiles`（直接校验扫描离线 EVR1 `.mbraw` 与 `.pcapng` 文件）。
- **诊断工作台与 AI 只读证据包闭环（PR #35）**：`diag.DiagnosticBundle` 新增可选 `DualTrack` 段落，诊断工作台对比详情与 AI 诊断面板在存在网络抓包时自动附带 ±15s 双轨时间线结论，保持 100% 只读边界与体积红线。
