# SQLite v1.6 实施差距与发版门禁

**适用仓库：** modbus-ai-studio  
**目标版本：** v2.8.0  
**基准规范：** 工业调试工具系列 SQLite 统一数据库设计报告 v1.6（2026-12-05）

本文是实施跟踪文件，不表示未完成项目已经实现或验收通过。PR #2 的 SQLite 驱动统一和队列可靠性改造属于第一阶段，不得将其描述为完整 v1.6 落地。

## 当前已确认的实现

- modernc.org/sqlite v1.60.1 作为桌面、Web 和 CLI 共用的纯 Go SQLite 驱动。
- 在 SQLite 连接打开前启用 sqlite.StrictPragmas(true)。
- 读连接使用 mode=ro 与 query_only(1)；快照使用独立的 mode=rw 连接执行 VACUUM INTO。
- 记录队列容量 4,096；按 100 条、估算载荷 16 MiB 或 150 ms 触发批量提交。
- 队列满、关闭后、写入失败后拒收均有独立计数；提交结果不确定的批次不自动重放。
- 旧库列升级使用事务，并已有并发迁移及回滚测试。
- 现有按天/按大小编号数据库文件机制和 zlib 字段压缩继续保留。

## 与 v1.6 的差距

| 规范项 | 当前状态 | 后续要求 |
| --- | --- | --- |
| 桌面/Web 分档连接池 | 部分完成 | appstore 已分离单写池与只读读池；报文记录器写池单连接；独立 readMu 保护读池轮转，不阻塞 WAL 并发读写；桌面读池 min(4, CPU)、空闲 min(2)、5 分钟回收，Web 读池 min(8, CPU)、空闲 min(4)、3 分钟回收；读池只读并经 PingContext/query_only 验证 |
| 统一事件模型 | 未完成 | 新库采用 schema_migrations、sessions、events、event_payloads；session_uid 跨卷稳定，卷内整数 ID |
| RTT 精度 | 未完成 | 新模型使用 rtt_us INTEGER；未测量为 NULL，实测 0 保留；旧毫秒值按可证实范围迁移 |
| 查询索引与 FTS5 | 未完成 | 建立规范索引、FTS5 外部内容表、维护触发器和导入后 rebuild |
| 管理工具视图 | 未完成 | 提供 v_events_readable、v_session_stats、v_recent_errors，并验证计数一致 |
| 数据访问契约 | 未完成 | 游标携带 volume ID；热表分页不读 BLOB；详情按需读 payload |
| 安全分卷切换 | 部分完成 | 先建并验证候选卷，再原子发布活跃清单；按 session_uid 解析卷内 ID |
| WAL 检查点与封存 | 未完成 | 检查 busy/log/checkpointed；受阻时保留数据库及 WAL 文件组 |
| gzip 归档及保留策略 | 未完成 | 临时文件、同步落盘、校验和、原子发布；归档默认 10 份、解压缓存默认 3 份 |
| .ai.json 诊断包 | 未完成 | 格式版本、卷 ID、UTC 范围、异常 Top 20、故障窗口最多 10 个，默认脱敏且不外发 |
| 10,000 条/秒基准 | 未验收 | 使用真实协议样本记录时长、帧长、提交速率、拒收量、p95/p99、WAL 与磁盘占用 |
| 故障与恢复验收 | 部分完成 | 增加磁盘满、进程中断、候选卷初始化/发布/压缩中断、检查点受阻、跨卷恢复测试 |

## 实施顺序

1. 完成当前分支 CI 与队列故障语义修复；核对 accepted、committed、uncommitted、outcome_unknown 的并发和关闭边界。
2. 实现连接池配置、统一新库 schema、迁移版本表和只读历史库适配。
3. 实现 events 热表、event_payloads 冷表、索引、FTS5、触发器及三类管理视图。
4. 实现 session_uid、卷清单、候选卷验证、原子切换和重启恢复。
5. 实现 WAL 检查点、gzip 归档、校验和、保留上限及解压缓存。
6. 实现受限查询接口和 .ai.json 本地诊断包。
7. 完成真实负载基准、故障注入、旧库样本迁移、外部 SQLite 工具只读验证及各平台安装包 Smoke Test。

## 正式发版门禁

- 当前 PR 的 CI 必须全部通过，PR 代码审核无未解决问题。
- 上述 v1.6 必需项必须实现并由对应测试覆盖；未实现项不得标记为通过。
- 旧库样本须备份；迁移后核对会话、事件、异常、载荷校验和及外键。
- 分卷中断恢复、WAL 检查点受阻和结果不确定批次必须按规范验证。
- 性能报告必须包含实际测量数据，不以单元测试或编译成功替代。
- 只有所有发布目标的构建、安装包 Smoke Test、版本检查和 SHA256 验收通过后，才允许合并 main 并创建 v2.8.0 正式标签。

**当前结论：** SQLite 驱动统一及部分写入可靠性改造已进入 CI；完整 SQLite v1.6 规范尚未完成。PR #2 和 v2.8.0 不得据此提前宣告正式发布。
## 本轮已实施（等待 CI 验证）

- 应用数据 appstore 拆分为单连接写池和只读读池；读池最大连接数为 min(4, CPU 数)，最大空闲连接数为 min(2, 最大连接数)，空闲回收 5 分钟。
- appstore 启动时使用 5 秒 PingContext 检查写池与读池；写池核对 WAL、foreign_keys 和 busy_timeout，读池核对 query_only。
- appstore 的 Get/List 走只读池，Put/Append/PutIfAbsent/ImportLegacyLog 走单写池；Close 同时关闭两池并返回关闭错误。
- 报文记录器启动时增加写连接 PingContext，并核对 WAL、foreign_keys 和 busy_timeout；失败则关闭连接并中止启动。
- 新增只读池隔离测试，覆盖写入拒绝、WAL 模式及提交后读可见性。

**验收边界：** 连接池与启动验证已进入代码实现并等待 CI；统一事件模型、旧库迁移、FTS5、归档恢复和性能验收仍未完成。代码提交后须等待对应 Push/PR CI 全部通过，不能仅凭提交认定通过。

## V2.8.1 分阶段兼容迁移（待 CI）

- 在原有事务迁移内新增 schema_migrations (STRICT)；版本 2026120601 仅表示旧模型身份兼容步骤，不表示完整 v1.6 schema。
- 为旧会话回填稳定 session_uid（由历史随机前缀整数 ID 和开始时间确定），新增唯一索引与插入触发器；跨卷复制同一旧会话保持该 UID。旧卷原始记录不重写为统一模型，仍使用原有整数 ID，尚未完成按 UID 解析卷内 ID；历史库可保留只读。
- 分卷后关闭应用旧读池、检查 WAL TRUNCATE 的 busy/log/checkpointed 结果；失败通过 PendingCheckpoints 暴露，保留旧库及 WAL，不因检查点受阻回退已完成的切换。该状态仅在进程内，持久化清单、重试与封存仍待实现。
- 回归测试：迁移幂等、跨卷身份一致、外部读事务阻塞检查点。尚未完成统一 events/event_payloads、FTS5、归档、故障恢复及性能验收。

## V2.8.1 统一模型独立导出阶段（待 CI）

新增明确的本地命令 `modbus-cli export-unified SOURCE.sqlite3 NEW.sqlite3`。以只读事务转换一个旧卷的 sessions、packets、control_packets 和系统 events；目标采用规范第 4 节 STRICT 热表/冷表、索引、FTS5、触发器和三个管理视图。旧 TX SENT 映射为 SUCCESS，原状态保存在 meta_json；旧零 RTT 无法确定是否实测，保守映射 NULL，新的统一事件支持实测零。系统日志双向原始证据放在独立 legacy_event_evidence 表。保留原库，目标不存在才原子发布（要求文件系统支持硬链接）。导出包含原始报文，不自动外发或脱敏，不是 .ai.json 诊断包。专属 capture_blocks、control_exchanges 和 anomalies 派生表未迁移；源库必须保留。当前不替换实时记录器，不实现跨卷全局分页、持久化卷清单或归档。新增测试覆盖 FTS、视图、载荷隔离、零 RTT、事务回滚和禁止覆盖目标。

## V2.8.1 实时兼容投影及分卷目录（待 CI）

- 同一 SQLite 事务内将新增 packets/control_packets 与系统 events 写入命名隔离的 live_events；旧表仍为事实源。live_event_payloads 保存不超过 4096 字节的报文，较大载荷与 SYS 双向证据仍由旧表保存，摘要限 4096 字节。历史未回填，不包含 capture_blocks 和独立控制 verdict。新增 FTS5、删除同步触发器及 v_live_* 管理视图。旧版本程序直接写入的记录不会自动投影。此阶段不是实时表全面替换。
- 每个 recorder root 增加独立 SQLite 分卷目录 .volumes.sqlite，事务登记候选与已发布状态；候选在初始化失败或进程中断后不参与启动选择，保留原文件；分配编号仍检查所有磁盘文件。发布旧卷的待检查点标记持久化，暂不自动封存或清除。已有多进程写入语义保留，目录不等于独占租约，尚无单一全局 active 指针、全量重启检查点重试或归档恢复。已发布卷缺失或为空时明确报错，不静默跳过。
- 测试覆盖实时记录、FTS、裁剪及候选卷中断后重新启动。完整写入吞吐和多进程故障注入尚待验收。

补充：VolumeStates 提供持久化候选/已发布/待检查点状态；重启测试覆盖待检查点状态保留及已发布卷缺失时拒绝静默回退。并发发布晚于目录扫描时重新核对文件路径，不误判丢失。

## V2.8.1 SQLite 快照归档及吞吐测试（待 CI）

- `modbus-cli archive-snapshot SOURCE.sqlite3 NEW.tar.gz` 使用 VACUUM INTO 一致性快照（含 WAL 已提交数据），固定三项 tar.gz（index.sqlite、manifest.json、checksums.sha256），检查完整性/外键及已知表计数，验证解压后才发布。输出外部 SHA-256，须独立保存。
- `modbus-cli restore-snapshot ARCHIVE.tar.gz EXPECTED_SHA256 NEW.sqlite3` 对实际解析的暂存归档校验 SHA-256、固定文件名/类型/顺序、大小上限、逐项哈希和 SQLite 检查；只发布新文件，不覆盖。暂存文件同步落盘；使用同文件系统硬链接无覆盖发布，不支持硬链接时安全失败。尚未实现父目录同步/归档目录登记，不声称断电持久性完整。
- 当前为手动 SQLite 快照备份，不是第十四节完整封存卷。现有 capture_blocks 随数据库保存；外置 EVR1/PCAPNG 段及相关索引尚未实现，不能自动淘汰源卷，也未实现默认十份保留及三份缓存。源库可能仍在写，快照仅代表其事务时点。归档包含原始数据，仅本地使用；SHA-256 不等于签名，外部预期哈希须可信。
- opt-in 10 秒、100,000 条模拟 Modbus TCP 响应负载，报告实际提交速率、拒收/不确定/未提交、行数、卷数、磁盘及关闭后 WAL 占用；低于 10,000 条/秒或发生拒收即失败，不降级门禁。当前不含真实设备采样、写入延迟 p95/p99 或运行期间峰值 WAL，需单独验收。

## V2.8.1 吞吐优化及快照维护（待 CI）

首次 CI 实测 100000 条输入、98460 条提交、1540 条拒收、9532.9 条/秒；未通过。事务批次由 100 增至 500，仍保留 150 ms 与 16 MiB 批次上限、4096 队列上限；复用投影/载荷预编译语句，使用类型化元数据，保留原有索引、FTS5、双写与验收阈值。不宣称已达标，等待新 CI。该日志未单独测量各 SQL 操作耗时，优化为针对可能开销的工程假设。

新增 opt-in 环境变量 MODBUS_AUTO_SNAPSHOT=1：每分钟检查之前发布的待检查点卷，每轮最多生成一份经过校验的 SQLite 快照。独立目录 .archives；snapshot_archives 登记来源、代次、内部/外部 SHA-256 与验证时间。保留 checkpoint_pending，不标记封存，不删除源库。重复代次不重复登记；进程中断或竞争遗留的未登记归档保留待核对。SnapshotRetentionCandidates 默认列出最近 10 份之外的候选，不自动删除。ArchiveMaintenanceError 暴露维护错误，关闭记录器时取消并等待维护任务。默认不开启后台快照以避免改变既有运行行为。

RestoreCache 为进程内私有临时目录，最多保留 3 份已验证恢复文件，按 LRU 淘汰，通过只读回调串行访问，校验缓存内容、并发请求复用；关闭时清理自身目录。尚未接入 GUI/Web 历史查看，不是跨进程缓存。缺少独占封存租约、外置段归档和自动安全淘汰，不声称完整 v1.6 封存完成。
