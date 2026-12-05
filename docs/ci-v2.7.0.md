# v2.7.0 CI 加速

基线：v2.6.0 Apple Silicon internal/ui 840.470 秒（run 47471317332）。

- 保留原有五平台核心测试矩阵。Apple Silicon UI race 分为三个独立 runner，Linux x64 UI race 分为两个。Intel、Windows、ARM64 Web/CLI 覆盖不变。
- 动态枚举顶层测试，确定性排序取模，每个分片非空，保留测试名单和截图 7 天。保留原有断言、25m 测试超时、vet、race 和无 cgo 测试。
- go.sum 缓存键显式指定；Linux apt 安装失败才更新索引，保留 CJK 字体。
- 整个 test.yml 和 package.yml 均需通过才能发布，打包及冒烟测试不变。
- 并行可能增加计费分钟和排队时间，分片隔离可能改变跨测试共享状态的复现情况。实际加速待 CI 测量，不承诺固定倍数。

## 第二轮优化与实测基线

run 47476335575：Apple Silicon UI 157.153 / 461.947 / 226.570 秒；Linux x64 UI 275.816 / 306.080 秒。所有 5 个 UI 分片通过，每个平台枚举 246 个顶层测试。与历史 840.470 秒单包相比，Apple Silicon 最慢分片耗时下降约 45%，非端到端工作流数据。macOS Intel 的 TestIndependentPointProbeReleasesMainSocketForSingleClientDevice 失败（单连接设备拒绝 1 次并发连接并触发主会话断线），不降低原断言。

- Apple Silicon 扩展为四个分片；Linux 保持两个分片。每片只编译链接一次 race 测试二进制，随后枚举并执行，从原包目录运行；输出逐测试耗时，供后续实测均衡分片。非 race 测试去重内置 vet，保留完整独立 vet、无 cgo vet 及 race 构建的内置 vet，任何失败阻止发布。
- 连接交接增加可取消的 100ms 等待，并在恢复主连接前检测 socket 是否立即被拒绝。远端释放时序不可由本地 close 保证，仍须用原测试验证，不宣称彻底修复。
- 新配置未完成真实 CI；并行开销、runner 排队和分片不均衡须继续观察。
