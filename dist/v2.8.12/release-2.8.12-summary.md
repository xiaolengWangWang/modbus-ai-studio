# Modbus AI Studio 2.8.12

## 主要更新

- **SQLite ±5 帧报文上下文钻取**：录制库（`internal/recorder/context.go`）新增 `ContextAroundPacket` 与 `ContextAroundRequest` 接口（默认半径 `5`、上限 `50`），严格限定在同 `session_id` 内按时间与行 ID 正序返回最多 `2*radius+1` 帧，避免跨会话串帧，并兼容 `connection_id` 与 `raw_codec` 压缩帧解码。
- **诊断台自动挂载与内存兜底**：`readWindow.diagnosticItems()` 自动挂载关联 `PacketID`（优先取 `failedRequest.RequestID`，其次取 `ws.ring` 中同站号/同功能码最新请求）；`Workspace.diagnosticPacketProvider()` 优先查 SQLite ±5 帧（row ID / `ws.recID + requestID` 双路径），未录制或尚未落盘时无缝回退至内存环形缓冲区 ±5 帧。
- **AI 证据包闭环**：诊断台 Dock 面板与独立「诊断工作台」弹窗统一启用 `ContextRadius: 5`，在 `FormatPromptContext()` 中直接附带目标点位关联报文的前后 5 帧原始 HEX 证据，保持 100% 只读，所有写操作仍需人工确认。
