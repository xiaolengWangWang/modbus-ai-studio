# Modbus AI Studio 2.8.14

本版本在 `v2.8.13` 基础上合入 [PR #36](https://github.com/xiaolengWangWang/modbus-ai-studio/pull/36)，正式开放统一 `v2.9.0` 路线图 **模块 A · P1 点表导入三策略选择器**，让现场多设备/多批次点表导入更灵活且零误覆盖风险。

## 主要更新

1. **纯 Go 无副作用点表策略合并引擎（`internal/points/p1_import.go`）**
   - 新增 `MergeTableWithStrategy` 与 `TableMergeStats`，支持：
     - **替换当前点表（`replace`，默认）**：以新点表完整替换当前工作区点表，保持既有行为 100% 兼容。
     - **追加合并到当前点表（`append`）**：保留原有非冲突点位，同地址/位点以新点表为准更新，返回精确的新增/更新/保留计数。
     - **在新窗口中导入（`new_window`）**：隔离原工作区点表与读取窗口，返回独立新点表。
2. **桌面导入预检统一接入三策略选择栏（`internal/ui/importpreview.go`、`internal/ui/csvpreview.go`）**
   - 在 CSV 编码校验预检与 XLSX / 通用点表预检弹窗顶部统一嵌入策略选择下拉框与实时影响说明。
3. **工作区策略应用与回归验证（`internal/ui/workspace.go`、`internal/ui/p1_import_ui_test.go`）**
   - 新增 `applyImportWithStrategy`：选择「在新窗口中导入」时复用 `openNew()` 沿用协议、目标 IP/端口、串口与只读模式，结果提示展示在新窗口；选择「追加合并」时自动为未覆盖的新点位补建读取窗口并沿用已有站号。
   - 零新增第三方依赖，不触发任何主动设备读写；PR #36 全量 23/23 跨平台 CI 检查通过。

## 说明

- 自动化构建、跨平台 UI 回归及受控 CI 验收结果不等同于真实设备现场生产验收；各平台安装包以本次发布提交的构建与校验结果为准。
