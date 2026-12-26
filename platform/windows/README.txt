Modbus AI Studio {{VERSION}}（Windows x64 绿色版）

双击 ModbusAIStudio.exe 运行，不用安装。
可同时运行多个程序实例，也可用“文件 → 新建窗口”打开独立工作区。
右上角关闭按钮默认隐藏到托盘，采集继续；右键托盘图标选择“退出所有窗口”退出本实例。
“视图 → 关闭按钮隐藏到托盘”可修改关闭行为；窗口大小自动适配屏幕并记住上次设置。
顶部显示连接状态，可直接全部暂停 / 继续读取、切换只读模式。
通信报文可按错误、发送或接收筛选，配合字节查找；“清除筛选”恢复全部报文，计数区显示筛选、保留和累计条数。
“调试 → 检测寄存器”可自动定位、逐个寄存器、按点表分段、逐点独立验证或快速排查，找出读不通的点；可停止、复制结果、导出报告（Markdown 摘要、JSONL 请求与原始报文、CSV 失败清单）。
已有对应功能码的点表时默认按点表分段：连续点位按单次读取上限分段，异常段按每个点的完整宽度单独测试，结果列出点名、地址、类型与原因；整段读通的点记为“整段有返回（未逐点验证）”。
逐点独立验证先整段读、再每个点单独读，列出整段有返回、单独却读不通的点及整段返回的原始值，用来发现数据转发设备给空位补 0 的情况。
Modbus TCP 下收到功能码 89 原样回显请求地址和数量的帧时，记为非标准响应并立即结束这次请求，不当作异常码。
TCP 可直接按连接栏参数开始检测，不必先连接。检测使用独立连接，暂停常规轮询和常规重连；断线后自行重连并重试当前读取一次，反复断线的点列为读取出错，继续测试其他点。持续无法建连超过 30 秒保留结果后停止，检测结束时关闭检测连接，为原主会话重新建立常规连接并恢复原读取状态，避免晚到响应混入常规读取。串口和内置模拟器需先连接。
点表在后台导入，显示进度和预计还要多久，可取消；全部有效点位保留，自动补建读取窗口最多到 16 个，未自动建窗的点仍可按点表检测。
导入结果里的“修改站号…”、“读取 → 修改站号（Slave ID）…”或读取窗口右键，可一次改好全部读取窗口的站号；窗口用了几个站号时先选改哪一组。
“调试 → 搜索站号…”找出在应答的站号：每个站号依次读第一个读取窗口的地址、40001、30001、线圈 1，有一次应答就算找到，可一键让读取窗口改用。
晚到响应标出回的是哪条请求（发送时间、请求号、请求报文）和比超时晚了多久；事务号不是本连接发出的帧标为“非本连接的响应”，
多半是串口服务器 / DTU 把别的主站的响应转了过来，调大超时也收不到。
“调试 → AI 诊断助手”或解析面板“AI解释”打开 DeepSeek：在“模型设置”填写 API Key、保存并测试连接，发送前对提问和证据中的常见密码、令牌、网络地址和邮箱做规则脱敏，请在预览中复核后再开始分析。
“调试 → 项目工作台”可打开两份 v1 快照做离线差分、导出差分 CSV，并按网关导入站号搜索 JSON、管理设备档案（最多 4096 份）。
“调试 → 智能轮询”默认关闭，仅作用于当前窗口：FC03/04 收到非法地址 02 时尝试沿点位边界最多拆分两次读取（两段可能存在时间差）。
“读取 → 导出到下游平台”预检通过后可同时“保存字段映射”CSV；“视图 → 主题”可切换配色或跟随系统；趋势导出文件名默认带当前版本号（如 trend-v{{VERSION}}-YYYYMMDD-HHMMSS.csv）。
读取故障行“AI分析”直接绑定该读取窗口；日志和历史日志也能分析。助手顶部显示对象与所选地址，报告分节显示，可复制或导出带冻结证据的 Markdown 文件。
Windows 使用当前用户 DPAPI 加密保存密钥。默认不发送寄存器值和原始报文，勾选后才包含；AI 提供人工检查建议，不执行设备操作。
启动慢或界面异常时，在“调试 → 保存的结果…”选择运行日志，复制或导出最近 10000 条文本；应用数据保存在 %AppData%\ModbusAIStudio\app.sqlite3（兼容版优先使用程序目录的 data\ModbusAIStudio\app.sqlite3）。应用库包含本地信息，请勿直接发送整个数据库。
- 普通版 ModbusAIStudio-{{VERSION}}-Windows-x64.zip：Windows 10 / 11 64 位，需要显卡支持 OpenGL 2.1。
- 兼容版 ModbusAIStudio-{{VERSION}}-Windows-x64-Compat.zip（约 33 MB）：远程桌面、虚拟机、老工控机、显卡驱动有问题，
  或 Windows 7 / 8 / 8.1 64 位时用它。自带 Mesa 软件渲染（opengl32.dll、libgallium_wgl.dll），不依赖显卡，
  启动稍慢、CPU 占用稍高。数据和日志放在程序目录的 data 文件夹，整个文件夹可以拷走；程序目录不能写时仍放在 %AppData%。
  普通版打不开界面时会弹窗提示下载兼容版；兼容版自动更新时只更新成兼容版。
- 报文记录从 %AppData%\ModbusAIStudio\records-v1.6.0\packets.sqlite3 开始（兼容版在 data\ModbusAIStudio\records-v1.6.0\packets.sqlite3），单个数据库文件上限 50 MB。
  写满后自动创建 packets-000001.sqlite3 等编号文件，旧文件保留，不自动删除；以前版本留在上级目录的 packets.sqlite3 / packets.db 等文件同样保留，可在“历史报文…”点“打开文件…”只读查看。
  在“调试 → 历史报文…”中选择文件查看；这些都是标准 SQLite 3 文件，也可用 SQLite 管理工具打开。
  异常收发另存在 anomalies 表，请求帧和收到的字节成对，历史记录的“异常报文”页查看。

命令行工具 modbus-cli（从发布页单独下载 Windows x64 命令行包）
  解压后在命令行运行 modbus-cli.exe，和本程序用同一套通信核心。加 -json 时每条命令输出一个 JSON 对象，
  方便脚本和 AI 调用；选项写在命令前面。退出码 0 成功，1 通信失败或回读不符，2 命令写错。
  modbus-cli [选项] read  <地址> <数量>   读寄存器（-type / -order / -scale 换算工程值）；-fc 1 读线圈、-fc 2 读离散输入
  modbus-cli [选项] write <地址> <值>     写入并立即回读核对；-fc 5 写线圈（0 / 1）
  modbus-cli [选项] detect               识别 Modbus TCP 还是 RTU over TCP
  modbus-cli [选项] scan [起始 结束] [地址]   搜索应答的站号，默认 1–247；先读给的地址，再读 40001、30001、线圈 1
  modbus-cli [选项] raw <PDU 十六进制>    发任意请求 PDU，例如 raw 08 00 00 12 34
  modbus-cli -points 点表.xlsx points    列出点表里的点（和“导入点表”认同样的文件）
  modbus-cli [选项] -points 点表 get [点名…]     按点名读工程值，带单位和枚举含义
  modbus-cli [选项] -points 点表 set 点名 值      按点表写一个点，检查可写和范围，回读判断是否生效
  modbus-cli [选项] probe [auto|single|quick] <地址> <数量>   检测寄存器，和“检测寄存器”同一套算法
  modbus-cli [选项] -points 点表 probe points|each           按点表分段 / 逐点独立验证；-report 报告.md 另存检测报告
  modbus-cli manual                      完整说明：全部选项、JSON 字段、退出码、示例
  常用选项：-target IP:端口、-port COM3 -baud 9600 -parity N、-mode rtu-over-tcp、-slave 站号、-timeout 3s、-trace
  例：modbus-cli -target 192.168.1.100:502 -json -type float32 -order CDAB read 40001 4

使用说明：https://github.com/xiaolengWangWang/modbus-ai-studio/blob/main/docs/guide.md
常见问题：https://github.com/xiaolengWangWang/modbus-ai-studio/blob/main/docs/faq.md
发布与下载：https://github.com/xiaolengWangWang/modbus-ai-studio/releases

### 3.1.1 安全加固与可靠性修复

- 自动更新加固：优先使用 GitHub 源，校验 HTTPS 下载域名白名单（含 `foruda.gitee.com` 回退镜像）与重定向并拒绝带 userinfo 的地址；安装前校验 SHA-256，缓存目录与临时文件权限收紧；兼容版仅允许匹配的 Mesa 文件；macOS 清理旧备份与安装共享锁。
- 安全与可靠性修复：完善控制区防写、回读部分失败与恢复裁决记录、CLI 参数边界与文件大小上限、AI 密钥换行拦截与脱敏、Web Host/Origin/可信代理/下载限流/测点防重叠/会话隔离/断线停扫、点表归一化/合并/有限值/跨度别名校验、EVR1 与双轨排序/早停、诊断单行转义与坏质量跳过规则、导出精度与节点 ID 防冲突、Recorder.Prune 事务与 smartPoll 一致性。
- 清理与文档：全部 GitHub Actions 固定为 40 位 commit SHA；构建脚本版本号正则收紧；移除未接入的旧版 recorder/v16 死代码与过期资料，同步更新 SQLite 存储、常见问题与发版文档。

### 3.1.0 Windows 自动更新兼容性

本文件末尾附有完整的 MIT 许可证。3.1.0 更新器也能识别后续安装包中的独立 LICENSE 文件。
使用 3.0.x 的用户请先升级至 3.1.0。如果跨版本自动更新提示不允许安装 LICENSE，请手动下载对应版本并覆盖升级。
