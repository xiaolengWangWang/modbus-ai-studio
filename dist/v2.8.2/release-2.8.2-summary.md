# Modbus AI Studio 2.8.2

## 本次更新

- 完成 SQLite v1.6.0 记录存储路径的性能与可靠性整改，并通过持续压力测试。
- 完成 EVR 与 NETWORK 证据记录路径的持续压力测试。
- 加强 Windows 安装更新过程的文件保护、互斥、备份和回滚处理。
- 完成 Windows、Linux（x64、ARM64、LoongArch64）及 macOS（Intel、Apple Silicon）构建。
- 完成 Windows、Linux、macOS 安装包 Smoke Test，以及 LoongArch64 QEMU 启动验证。

## 发布说明

本版本的自动化构建和 Smoke Test 已通过。SQLite v1.6.0 在实际生产采集链路中的切换、持续运行和故障恢复，仍须按项目现场验收记录确认；自动化压力测试结果不替代生产环境验收。

