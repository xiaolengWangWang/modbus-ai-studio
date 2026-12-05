# v2.7.0 CI 加速

基线：v2.6.0 Apple Silicon internal/ui 840.470 秒（run 47471317332）。

- 保留原有五平台核心测试矩阵。Apple Silicon UI race 分为三个独立 runner，Linux x64 UI race 分为两个。Intel、Windows、ARM64 Web/CLI 覆盖不变。
- 动态枚举顶层测试，确定性排序取模，每个分片非空，保留测试名单和截图 7 天。保留原有断言、25m 测试超时、vet、race 和无 cgo 测试。
- go.sum 缓存键显式指定；Linux apt 安装失败才更新索引，保留 CJK 字体。
- 整个 test.yml 和 package.yml 均需通过才能发布，打包及冒烟测试不变。
- 并行可能增加计费分钟和排队时间，分片隔离可能改变跨测试共享状态的复现情况。实际加速待 CI 测量，不承诺固定倍数。
