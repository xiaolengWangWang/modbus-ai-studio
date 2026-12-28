# Modbus AI Studio 3.2.4

本次仅发布 Windows x64 标准版与兼容版。macOS、Linux Web 和 CLI 用户请继续使用 [v3.2.3 全平台下载页](https://github.com/xiaolengWangWang/modbus-ai-studio/releases/tag/v3.2.3)。如果 Mac 提示升级到 v3.2.4，请跳过此版本。

修复智能轮询诊断报文关联。整段读取失败、分段读取成功且窗口缺少请求编号时，诊断工作台会选择当前读取范围内最近的成功响应，排除控制报文。没有匹配的响应时不附加错误报文。

精简 Windows 安装说明，保留升级提示。请按原版本选择标准版或兼容版，升级前保留数据目录。
