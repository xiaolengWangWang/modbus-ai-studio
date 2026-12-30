# SQLite3 数据文件与表结构

程序直接读写标准 SQLite3 文件，SQLite 引擎随 Go 程序使用，不构建或附带 `sqlite3.exe` 等命令行工具。桌面版默认在数据目录的 `records-v1.6.0` 子目录下写入 `packets.sqlite3`、`packets-000001.sqlite3`；按天记录（Web 版）时在 `records-v1.6.0` 下写入 `packets-YYYYMMDD-001.sqlite3`。同一记录目录中已有的 `.db` 报文库（如 `packets.db`、`packets-000001.db`）升级后照样列出、接着写；此前版本留在上一级目录中的旧文件保留不删，可在“历史报文…”点“打开文件…”只读查看。

桌面版另有 `app.sqlite3`，保存应用设置、运行日志、工作区快照、寄存器检测和 AI 诊断结果，与报文轮转库分开；50 MB 限制只适用于报文库。旧 `app.log` 首次导入后保留原件。Windows 标准版位于 `%AppData%\ModbusAIStudio`，兼容版优先使用程序目录的 `data\ModbusAIStudio`，不可写时回退至用户配置目录。Windows 保存的 AI 密钥使用当前用户 DPAPI 加密；复制到其他用户或计算机后可能需要重新输入。

软件内可查看历史报文及保存的结果，无需安装 SQLite 工具。主动导出的工作区 JSON、检测报告 Markdown / JSONL / CSV 和 AI 报告 Markdown 仍可使用。应用库含本地数据，不应将整库作为故障日志发送；需要排查时可通过“调试 → 结果与文件 → 保存的结果…”选择运行日志（最近 10000 条）并复制或导出文本。工作区变化时记录快照，退出时补存；重启自动恢复最新一个窗口，其余可从历史快照手动恢复。安装包不包含用户数据。

备份时先退出所有应用实例及数据库管理工具，再复制整个数据目录。运行期间 SQLite 的 WAL 文件可能含有尚未合并的数据，不能只复制主库；在线备份应使用 SQLite 一致性快照。Web 版继续按天记录报文并将访问口令存入 `web-password` 文件，CLI 不使用桌面应用库。

报文库基础表定义位于 `internal/recorder/recorder.go`，AI 操作的增量迁移位于 `internal/recorder/ai_operations.go`。下面说明字段含义和查询方式，不维护另一份建表脚本。

## 表与关联

| 表 | 用途 | 主键与关联 |
| --- | --- | --- |
| `sessions` | 一次设备连接的起止、协议、目标和窗口 | `id` 为整数主键；会话编号跨进程随机起点递增，不能作为时间使用 |
| `ai_runs` | 一轮桌面自主调试的授权范围、授权到期时间和执行状态 | `run_id` 为随机编号，按 `session_id` 和 `connection_id` 区分设备会话和连接代次 |
| `ai_operations` | 工具名、调用来源、站号、功能码、偏移、数量、起止时间、执行状态和控制结论 | 联合主键为 `run_id, step_no`，步骤编号对应报告中的 T 编号 |
| `ai_operation_requests` | 每个读取步骤实际发出的请求编号 | 联合主键为 `run_id, step_no, request_id`，可排除同期手动操作和后台轮询 |
| `control_packets` | 控制操作的逐帧 TX、RX 和错误，包括控制前读取原值及写后验证 | 与采集表共用字段，另有 `control_group` 关联同一次控制 |
| `control_exchanges` | 每次控制请求的发送值、应答时间、结果及验证结论 | 按会话、连接代次、控制组和请求编号关联 |
| `capture_blocks` | 每次传输实际读写的字节、网卡捕获的包和采集状态，按连接分块无损保存 | 按会话、连接代次和块内顺序读取 |
| `packets` | 采集请求、接收和失败结果；旧版本的历史记录仍在原表 | `id` 为文件内整数主键；`session_id` 引用 `sessions.id`，删除会话时级联删除 |
| `events` | 连接、故障、恢复及诊断日志 | `id` 为文件内整数主键；`session_id` 同样引用会话 |
| `anomalies` | 异常收发的原始报文，每行带同一请求的发送帧 | `id` 为文件内整数主键；`session_id` 同样引用会话 |

跨文件继续写入的会话会复制其元数据到新文件。`packets.id`、`events.id`、`anomalies.id` 仅在各自文件内唯一；跨文件定位记录时需要同时保存文件路径。外键在写入连接上启用。

### sessions

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `id` | INTEGER PRIMARY KEY | 会话编号 |
| `started_at` | INTEGER NOT NULL | 开始时间，Unix 毫秒 |
| `ended_at` | INTEGER，可为 NULL | 结束时间，Unix 毫秒；NULL 表示未正常结束，也可能仍在连接 |
| `protocol` | TEXT NOT NULL | `MODBUS_TCP`、`RTU_OVER_TCP`、`ASCII_OVER_TCP`、`MODBUS_RTU`、`MODBUS_ASCII` |
| `target` | TEXT NOT NULL | IP 与端口，或串口及通信参数 |
| `window` | INTEGER NOT NULL | 主窗口编号 |

### packets

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `id` | INTEGER PRIMARY KEY | 文件内报文编号，排序和游标使用此字段 |
| `session_id` | INTEGER NOT NULL | 所属会话 |
| `time` | INTEGER NOT NULL | 记录时间，Unix 微秒 |
| `request_id` | INTEGER NOT NULL | 同一请求的 TX 与结果行共用的请求编号 |
| `connection_id` | TEXT NOT NULL，默认空串 | 连接代次；旧记录为空 |
| `direction` | TEXT NOT NULL | `TX` 或 `RX` |
| `protocol` | TEXT NOT NULL | 协议名称，与会话协议取值一致 |
| `slave`、`tx_id` | INTEGER NOT NULL | 站号、Modbus TCP Transaction ID |
| `function` | INTEGER NOT NULL | 功能码数值，例如 3 表示 FC03 |
| `address`、`count` | INTEGER NOT NULL | 请求起始地址（协议零基偏移）、数量 |
| `raw` | BLOB，可为 NULL | 原始报文字节，或其 zlib 压缩结果；超时等无报文时为 NULL |
| `raw_codec` | INTEGER NOT NULL，默认 0 | 0 原文，1 zlib，2 从行字段重建整帧，3 保存功能码后的数据并重建协议封装 |
| `status` | TEXT NOT NULL | `SENT`、`SUCCESS`、`TIMEOUT`、`EXCEPTION`、`NONSTANDARD`、`CRC_ERROR`、`CONNECTION_ERROR`、`PARSE_ERROR`、`CANCELLED`、`LATE_RESPONSE`、`UNEXPECTED`。`NONSTANDARD`是事务号、Unit ID 与请求一致，但既不是正常响应也不是标准异常的帧，例如功能码 89 原样回显读请求的地址和数量 |
| `rtt_us` | INTEGER NOT NULL | 响应耗时，微秒；发送行通常为 0 |
| `error` | TEXT，可为 NULL | 错误文字 |

### 控制记录与原始抓包

桌面实时和历史窗口以及 Web 实时报文页提供“采集报文”和“控制报文”切换，同一类别内可继续按收发方向、错误或字节搜索。新库按操作来源归类。历史旧库可以通过标准写功能码辨认控制帧，旧记录中的普通读请求缺少控制组时无法追认其用途。

`control_exchanges.kind` 中，`BASELINE` 为下发前读取的原值，`WRITE` 为实际指令，`READBACK` 为写后验证，`VERDICT` 为控制结论。超时行的 `feedback_at` 为空。按 `(session_id,connection_id,group_id)` 查整组，按请求编号关联 `control_packets`。轮转文件各自拥有独立行号。

桌面、Web 和 CLI 共用传输记录器。CLI 的 `-db` 可指定文件。TCP 在拨号前尝试启动本机 tcpdump 或 Wireshark dumpcap，Windows 使用 Npcap；串口直接记录应用层。抓包权限或后端不可用时，相应连接事件会记下原因。TCP 的握手、重传、关闭和采集失败状态都属于连接级记录。原始记录包含时间、方向、链路类型、原始长度及捕获字节。Windows 失败拨号无法确认本地端口时，会记录该次网络采集不完整。使用 `Recorder.WalkCapturesFile` 按连接读取块中的各条原始记录。

### events

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `id` | INTEGER PRIMARY KEY | 文件内事件编号 |
| `session_id` | INTEGER NOT NULL | 所属会话 |
| `time` | INTEGER NOT NULL | 日志时间，Unix 毫秒 |
| `kind` | TEXT NOT NULL | `CONNECT`、`CONNECT_FAIL`、`READ_FAIL`、`READ_OK`、`DISCONNECT`、`RECONNECT` |
| `detail` | TEXT NOT NULL；压缩时存为 BLOB | 事件结论 |
| `window` | INTEGER NOT NULL，默认 0 | 读取窗口编号；连接事件为 0 |
| `analysis` | TEXT NOT NULL，默认空串；压缩时存为 BLOB | 原因分析和报文字段解析 |
| `tx`、`rx` | BLOB，可为 NULL | 原始请求、响应，或各自的 zlib 压缩结果 |
| `data_codec` | INTEGER NOT NULL，默认 0 | 按位标记压缩字段：1 TX、2 RX、4 analysis、8 detail；各位可组合 |

### anomalies

`packets` 里状态不是 `SENT`、`SUCCESS`、`CANCELLED` 的行，同时写一行进这张表，和 packets 在同一个事务里。取消是断开或停止轮询造成的，不算异常数据。每行把收到的异常字节和同一请求发出的请求帧放在一起，查一次就能看到“发了什么、回了什么”；packets 表照常保留全部记录。历史报文窗口的“异常报文”页读这张表，不受报文页只显示最后 5000 条的限制。

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `id`、`session_id` | INTEGER NOT NULL | 文件内编号、所属会话 |
| `time` | INTEGER NOT NULL | 异常那一行的时间，Unix 微秒 |
| `request_id`、`connection_id` | INTEGER / TEXT | 与 packets 相同，可以据此回到 packets 表找同一请求的全部行 |
| `direction` | TEXT NOT NULL | 异常那一行的方向：多为 `RX`；发送失败为 `TX` |
| `protocol`、`slave`、`tx_id`、`function`、`address`、`count` | | 与 packets 相同 |
| `status`、`error`、`rtt_us` | | 异常那一行的状态、错误文字、耗时 |
| `tx_time` | INTEGER，可为 NULL | 同一请求的发送时间，Unix 微秒 |
| `tx_raw` | BLOB，可为 NULL | 同一请求发出的原始请求帧；晚到帧（`LATE_RESPONSE`）不一定属于当时的请求，不配对，为 NULL；发送失败时为发送的帧 |
| `rx_raw` | BLOB，可为 NULL | 异常那一行收到的原始字节；超时为 NULL |

Modbus 帧不超过 260 字节，这张表的报文不压缩，管理工具可以直接查看。如果已有报文库缺少这张表，按路径只读查看时当作没有异常记录，不修改文件；作为当前写入文件打开时自动建表，表里只有之后的异常。

```sql
SELECT time, status, hex(tx_raw), hex(rx_raw), error
FROM anomalies
WHERE session_id = ?
ORDER BY id DESC
LIMIT 100;
```

## AI 自主操作查询

迁移编号为 `2026123001`。首次以可写方式打开报文库时，新增三张严格类型表、查询索引和视图。只读打开旧卷不修改文件，不根据旧报文猜测操作来源。外键随会话级联清理。时间使用 Unix 毫秒。

`ai_operation_history` 视图按轮次和步骤显示操作，可用下列查询定位某轮调试的实际读取报文。

```sql
SELECT a.step_no, a.tool, q.request_id, p.direction, p.status
FROM ai_operation_history AS a
JOIN ai_operation_requests AS q USING (run_id, step_no)
LEFT JOIN packets AS p ON p.session_id = a.session_id
 AND p.connection_id = a.connection_id AND p.request_id = q.request_id
WHERE a.run_id = ? ORDER BY a.step_no, q.request_id, p.id
```

控制步骤按 `session_id`、`connection_id` 和 `control_group = control_exchanges.group_id` 关联控制前原值、写入和回读。工具调用完成与控制生效分别查看 `status` 和 `verdict`。分卷时按 `run_id` 和 `step_no` 对照各卷，以有结束时间的记录为准。缺少结束记录时应视为结果未知。请求关联在该步结束时一起提交，进程中途退出可能只留下开始记录。

新表不复制原始报文、原始写入值、提问、模型回复或密钥。原有控制表仍保存控制值，正式诊断报告及冻结证据仍由桌面应用库保存。保留期清理以已结束调试的结束时间为准，未记录结束的轮次至少保留 24 小时后才会按清理截止时间处理。

## 压缩与兼容

大于等于 256 字节的报文、日志文本使用 zlib BestSpeed 尝试无损压缩，只在结果更小时保存压缩数据。常见短帧在逐字节校验可重建后保存为编码 2 或 3，其余短帧保存原文；协议、时间、会话编号、状态等查询字段不压缩。压缩和解压的工作内存复用，通信回调只复制报文并入队，压缩在后台批量写盘时完成。

普通日志文本仍存为 TEXT。SQLite 的普通表允许 TEXT 亲和列保存 BLOB，因此压缩后的 `detail`、`analysis` 存在原列中，由 `data_codec` 区分。[SQLite 类型说明](https://sqlite.org/datatype3.html)

应用查询时自动还原。数据库管理工具可以直接查看表结构、编号、时间、状态及短文本；读取压缩字段需要按 codec 解码。例如 Python 自带的 sqlite3 与 zlib 模块即可读取，不需要 SQLite 命令行程序：

```python
import sqlite3
import zlib

with sqlite3.connect("file:packets.sqlite3?mode=ro", uri=True) as db:
    for raw, codec in db.execute(
        "SELECT raw, raw_codec FROM packets WHERE session_id = ? AND raw_codec IN (0,1) ORDER BY id DESC LIMIT 100",
        (session_id,),
    ):
        raw = zlib.decompress(raw) if codec == 1 else raw

    for analysis, codec in db.execute(
        "SELECT analysis, data_codec FROM events WHERE session_id = ? ORDER BY id",
        (session_id,),
    ):
        if codec & 4:
            analysis = zlib.decompress(analysis).decode("utf-8")
```

旧文件可直接读取；作为当前写入文件打开时自动补 codec 列，已有记录默认为原文，不修改原始内容。只读历史查询不会迁移旧文件。新压缩记录需使用支持 codec 的版本读取；程序不会通过猜测字节头来解码旧报文。损坏或未知编码明确报错，压缩数据解压后最多 64 MiB，超过此大小的原文不压缩。

## 大数据量查询

| 索引 | 查询用途 |
| --- | --- |
| `sessions_recent(started_at DESC, id DESC)` | 最近会话，时间相同时以编号排序 |
| `packets_session(session_id, id)` | 按会话取最后若干条报文、游标分页、会话计数 |
| `packets_time(time)` | 按时间定位和清理报文 |
| `events_session(session_id, id)` | 会话日志、故障与断开计数 |
| `anomalies_session(session_id, id)` | 按会话取最后若干条异常报文 |
| `anomalies_time(time)` | 按时间定位和清理异常报文 |

历史会话列表先按索引取最近 N 个会话，再统计这些会话的报文与事件。统计只读状态等元数据，不读取或解压 BLOB。报文列表使用 `ORDER BY id DESC LIMIT ?`，只解压返回行。

外部工具分页可用编号游标，避免大量 OFFSET 跳过行：

```sql
SELECT id, time, direction, function, address, count, status
FROM packets
WHERE session_id = ? AND id < ?
ORDER BY id DESC
LIMIT 100;
```

上述查询定位单个文件；主文件上限为 50,000,000 字节，按文件实际页大小向下取整设置页数限制，索引也计入上限。初始化和旧库升级前就设置限制，写满或升级空间不足时自动换文件，旧文件保留。已有超过上限的旧文件不删除或缩减，新写入使用续建文件。查询成本取决于选中会话的实际数据量，读取全部日志仍需要遍历该会话全部事件。可用 `EXPLAIN QUERY PLAN` 检查索引使用，输出格式仅用于诊断。[SQLite 查询计划说明](https://sqlite.org/eqp.html)

本机 pure Go 驱动基准（相同数据、每项 3 次）：2000 个会话、20 万条报文、2 万条事件，查询最近 20 个会话的统计从约 5.550 秒降到 3.171 毫秒；500 条同会话报文批量写入从 9.710 毫秒降到 6.201 毫秒。这些数值用于比较本次改动，实际耗时随设备、驱动和数据分布变化。

## 写入与文件可靠性

默认队列容量 4,096 条，累计 100 条、事务估算载荷达到 16 MiB 或距上次刷新 150 毫秒时提交；同一批中的同一会话只检查一次。队列满时拒收新记录并增加独立计数，已接收记录不因队列容量被丢弃。写盘失败会保留失败批次、停止接收新数据并报告原因和条数；关闭时等待已接收记录处理完毕，并返回后台写入错误。记录器提供 `accepted`、`rejected_full`、`rejected_closed`、`rejected_write_failed`、`committed`、`uncommitted` 和 `outcome_unknown` 计数；正常关闭时验收 `accepted = committed`，故障关闭时分别报告未提交和结果待核对数量。多个调用方同时关闭也等待同一次关闭完成。同步日志、创建会话和结束会话在关闭后返回 ErrClosed，跨天也不会重新打开数据库。

旧库升级在 BEGIN IMMEDIATE 写锁内检查并新增列，失败时整次回滚。应用库与报文库统一使用 `modernc.org/sqlite` 纯 Go 驱动，共用经过转义的文件 URI，特殊字符路径不会读到其他文件。

WAL 支持查询与写入并行；运行中的数据库可能还有 `-wal`、`-shm` 文件。导出使用 `recorder.Snapshot`（VACUUM INTO），生成包含已提交 WAL 数据的独立 SQLite3 文件，不覆盖已有目标。仍在异步队列中的记录需等写盘或正常关闭后才进入快照。[SQLite WAL 说明](https://sqlite.org/wal.html)

## 验证命令

```sh
go test -count=1 ./internal/recorder
go test -run '^$' -bench 'BenchmarkSessionsLargeArchive|BenchmarkInsertBatchSameSession|BenchmarkEncodeData|BenchmarkDecodeData' -benchmem -benchtime=3x ./internal/recorder
```

CI 在桌面原生构建及 `CGO_ENABLED=0` 环境中验证同一套 `modernc.org/sqlite` 驱动；所有平台写入标准 SQLite3 文件。

## 连接池与启动检查

应用数据库（appstore）使用独立写读连接池：写池最多 1 个连接；读池只读打开，最大连接数为 min(4, CPU 数)，最大空闲连接数为 min(2, 最大连接数)，空闲连接 5 分钟回收。Get/List 通过只读池查询，Put/Append/PutIfAbsent/ImportLegacyLog 通过单写池提交。启动时对两池执行有 5 秒超时的 PingContext；写池验证 journal_mode=wal、foreign_keys=1、busy_timeout 不低于 5000 ms，读池验证 query_only=1。

报文记录器写连接启动时同样执行 PingContext，并验证 WAL、外键和 busy_timeout；验证失败会关闭连接并终止打开数据库。报文记录器桌面读池按 min(4, CPU 数) 配置，最大空闲连接 min(2, 最大连接数)，空闲 5 分钟回收；Web 读池按 min(8, CPU 数) 配置，最大空闲连接 min(4, 最大连接数)，空闲 3 分钟回收。读池使用 mode=ro 与 query_only=1，打开时 PingContext 验证；读查询使用独立 readMu，避免读操作与写事务互斥；轮转时先打开并验证新读池，再在 readMu 独占区内切换并关闭旧读池。
