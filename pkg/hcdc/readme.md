# HCDC

HCDC 是一个 MySQL/MariaDB 到 Doris 的 CDC（Change Data Capture）数据同步引擎，采用「binlog 采集 → 本地日志文件 → Doris 消费」三段式架构：

- **采集端**（[canal](canal)）：订阅源库 binlog，全量 dump + 增量续传，把 DDL/DML 事件序列化（hbuf）写入本地日志文件
- **日志文件**：按事务边界切隔（时间 / 行数双阈值），文件名 `{unixnano}_{instanceId}.log`，消费端按字典序交错消费多实例日志
- **消费端**（[doris](doris)）：定时扫描日志文件，把行缓冲通过 Stream Load（MERGE + `__op` 列）上传 Doris，DDL 同步执行并保存表结构快照

## 特性

- **全量 + 增量无缝衔接**：启动先 dump 全量（一致性快照事务），随后从快照位点接增量 binlog
- **断点续传**：消费位点持久化在 Doris `cdc_record.log_position` 表，重启后按位点恢复，离线期间的数据自动补齐
- **幂等重放**：消费位点与文件位点区间比对，重复事务依赖 Doris UNIQUE KEY + MERGE 语义幂等兜底
- **DDL 同步**：CREATE/ALTER/DROP TABLE、CREATE/DROP DATABASE、RENAME、TRUNCATE 同步到 Doris（ALTER 携带完整建表 SQL，幂等比对列集合）
- **表结构快照**：DDL 后的结构版本持久化在 `cdc_record.log_table` 表，重启时按位点选取对应结构版本
- **多实例支持**：多源实例（InstanceId）独立位点、交错消费，避免单实例日志量大时饿死其他实例
- **监控埋点**：采集/上传吞吐、DDL、扫描错误、积压、延迟分层统计，`-report` 周期打印
- **事务完整**：日志文件在事务边界切隔，事务中的行不跨文件拆分；写入先落 `.temp` 再原子改名

## 目录结构

| 路径 | 说明 |
|---|---|
| [canal](canal) | 源端采集：binlog 订阅、dump 全量、事件转日志、监控 |
| [doris](doris) | 目标端消费：日志扫描、Stream Load 上传、DDL 执行、位点与快照持久化 |
| [ddl](ddl) | 日志协议（hbuf 序列化）：File/Row/Insert/Update/Delete/DDL 结构 |
| [cdc.go](cdc.go) | 引擎装配：canal 与 doris 编排、监控面板数据接口 |
| [cmd](cmd) | `hcdc` 可执行入口与示例配置 |
| [docker-compose.yml](docker-compose.yml) | 本地测试环境：MariaDB 10.6 / MySQL 8.4 / Doris 3.0.8 |

## 快速开始

### 1. 启动本地测试环境

在仓库根目录启动本仓库提供的 MariaDB 和 Doris。

```bash
docker compose -f pkg/hcdc/docker-compose.yml up -d mariadb doris-all
```

| 服务 | 端口映射 | 说明 |
|---|---|---|
| MariaDB | `3406:3306` | 源库（root/123456） |
| MySQL | `3407:3306` | 备选源库（root/123456） |
| Doris FE | `9430:9030` | MySQL 协议查询入口 |
| Doris BE | `8440:8040` | Stream Load 上传端口 |

> 端口按实际环境调整；compose 里端口冲突时改为宿主机其他端口即可。

### 2. 启动同步

使用上一步启动的本地测试环境时，显式传入该 Compose 的端口。

```bash
go run ./pkg/hcdc/cmd \
  -config '' \
  -mysql 127.0.0.1:3406 -mysql-user root -mysql-pass 123456 \
  -doris 127.0.0.1:9430 -doris-user root -doris-load http://127.0.0.1:8440/ \
  -log-dir ./logs -schemas '^game$' -instance-id 1 -server-id 61100
```

命令行默认值和[示例 YAML](cmd/config.yaml)对应 `game_dev` 环境。运行 `go run ./pkg/hcdc/cmd -config pkg/hcdc/cmd/config.yaml` 可从仓库根目录加载示例。当前工作目录下存在 `config.yaml` 时会自动加载，`-config ''` 可禁用自动加载。

### 3. 验证同步

```sql
-- 源库写入
INSERT INTO game.users VALUES (1, 'alice', 25);

-- Doris 查询（几秒内可见）
SELECT * FROM game.users WHERE id = 1;

-- 位点持久化
SELECT * FROM cdc_record.log_position;
```

## 配置说明

### 命令行参数

| flag | 默认值 | 说明 |
|---|---|---|
| `-mysql` | 127.0.0.1:3316 | 源库地址 host:port |
| `-mysql-user` / `-mysql-pass` | root / 123456 | 源库账号密码 |
| `-doris` | 127.0.0.1:9130 | Doris FE 地址（MySQL 协议） |
| `-doris-user` / `-doris-pass` | root / 空 | Doris 账号密码 |
| `-doris-load` | http://127.0.0.1:8140/ | Stream Load 上传地址 |
| `-log-dir` | `CDC_LOG_DIR` 或 `./logs` | YAML 未指定日志目录时使用的共用目录 |
| `-schemas` | 正则列表 | 同步的库（逗号分隔正则） |
| `-instance-id` | 1 | 源实例 ID（日志文件名与位点归属，多源实例须唯一） |
| `-server-id` | 61100 | binlog 订阅 server-id（同源实例内唯一） |
| `-flavor` | mariadb | 源库类型：mariadb / mysql |
| `-log-interval` | 1s | Canal 日志切隔和 Doris 扫描的共用间隔（最小值 1s） |
| `-report` | 10s | 指标打印间隔 |
| `-monitor-addr` | 127.0.0.1:8080 | 监控 HTTP 监听地址，可通过 `CDC_MONITOR_ADDR` 设置，传入 `-monitor-addr ''` 可关闭 |
| `-config` | ./config.yaml | YAML 配置文件路径（`''` 禁用） |

### YAML 配置（[config.yaml](cmd/config.yaml)）

```yaml
LogDir: ./logs
LogInterval: 1s

Canals:
  - Host: 127.0.0.1:3316
    User: root
    Password: "123456"
    ServerID: 61100
    Flavor: mariadb
    IncludeDBs: ["^game$"]     # 同步的库（正则列表）
    ExcludeDBs: []
    IncludeTables: []          # 同步的表（正则列表，空表示库内全部表）
    ExcludeTables: []
    InstanceId: 1
    BatchSize: 10000           # dump 全量每批行数（默认 10000，上限 100000）

Doris:
  Host: 127.0.0.1:9130
  Username: root
  Password: ""
  Schema: ""
  LoadURL: http://127.0.0.1:8140/
  SchemaPrefix: ""             # 业务库和 cdc_record 记录库共用的目标库名前缀
  MaxBadConnRetries: 3         # ErrBadConn 重试次数
  Params: "interpolateParams=true"
```

`Doris.SchemaPrefix` 默认为空。设置为 `dev_` 时，源库 `shop` 同步到 `dev_shop`，位点和表结构快照保存在 `dev_cdc_record`。升级前已配置前缀的实例如需从原位点续传，请在启动前将原 `cdc_record` 中对应实例的 `log_position` 和 `log_table` 记录迁移到带前缀的库。程序不会自动迁移。

顶层 `LogDir` 供所有 Canal 写入和 Doris 消费。旧配置可继续使用子项的 `LogDir`，所有已填写的目录需一致。相对路径以进程的工作目录为准。

顶层 `LogInterval` 使用 `1s`、`5s` 等时长。省略时使用命令行参数 `-log-interval` 的值。旧 YAML 若同时填写 `Canals[].Duration` 和 `Doris.ScanInterval`，两者需一致。启动脚本中的 `-duration` 和 `-scan-interval` 统一改为 `-log-interval`。

## 监控指标

启动 HCDC 后打开 `http://127.0.0.1:8080/` 查看 Doris 上传和积压汇总、各源实例的采集与复制延迟、持久化与内存 GTID 位点，以及按库统计的建表快照。页面可选择实例和刷新间隔，也可以手动刷新。页面和只读 JSON 接口 `GET /api/monitor?instanceId=1` 由同一个进程提供。省略实例 ID 时使用 ID 最小的已配置实例。

`-report` 周期打印：

```text
Capture: rows=1000000 bytes=110679576 errors=0 | Upload: files=116 rows=1000058 bytes=119682463 errors=0 avgMs=114 maxMs=1333
DDL: count=1 errors=0 create=1 alter=0 drop=0 | Scan errors=0 | Backlog: files=0 bytes=0 | Replication lag=0s
```

- **采集**：binlog 行数 / 字节数 / 错误
- **上传**：Stream Load 文件数 / 行数 / 字节数 / 错误 / 平均与最大耗时
- **DDL**：同步的 DDL 数量与类型分布
- **积压**：日志目录待消费文件数与字节数（积压清空即同步追平）
- **延迟**：采集到消费的复制延迟（秒）

## 测试记录

### 全流程测试（2026-12-06，本地 Docker）

环境：MariaDB 10.6（:3316）+ Doris 3.0.8（:9130/:8140），`-scan-interval 1s -duration 2s`。

| 场景 | 操作 | 结果 |
|---|---|---|
| 全量同步 | 启动前 100 行 → dump 建库建表 + 数据上传 | 通过，行数与内容一致 |
| 增量 INSERT | 单行 + 批量 20 行 | 通过 |
| 增量 UPDATE | 批量 10 行（age +1、balance ×2） | 通过 |
| 增量 DELETE | 批量 6 行 | 通过 |
| ALTER TABLE | 加列 status + 新列数据 INSERT/UPDATE | 通过，Doris 结构与数据同步 |
| CREATE/DROP TABLE | 临时表创建后删除 | 通过，Doris 表同步增删 |
| 位点持久化 | cdc_record.log_position / log_table | 通过，位点随消费推进 |
| 断点续传 | 停进程 → 离线 2 INSERT + 1 UPDATE + 1 DELETE → 重启 | 通过，重启后按位点补齐 |

### 压死测试（2026-12-06，本地 Docker）

| 负载 | 数据量 | 结果 |
|---|---|---|
| 全量 dump | 50 万行（61MB） | 无丢失，约 10 秒完成 |
| 增量 INSERT | 4 并发 × 12.5 万行，2 秒内写入 | 无丢失，COUNT/SUM 与源完全一致 |
| 混合负载 | 并发 10 万 INSERT + 20 万 UPDATE + 10 万 DELETE | 无丢失，抽样逐行一致 |

汇总：累计采集 160 万行 / 180MB，上传 194MB / 140 个文件，0 错误，上传平均耗时 129ms（最大 1678ms），源端与 Doris `COUNT(*)` 与 `SUM(amount)` 完全一致。

> 首轮压测曾发现 **LogEvent 并发竞态丢行**（ticker 定时 flush 与 binlog 追加并发，追加落入被重置的旧缓冲，丢失约 3.3 万行 / 100 万行），已通过缓冲互斥锁修复（见 [event.go](canal/event.go)），回归压测 160 万行无丢失。

## 性能评估

基于上述压测数据推算可支撑的业务量（本地 Docker 单 FE + 单 BE 环境，生产环境通常更高）。

### 实测吞吐基准

| 指标 | 实测值 |
|---|---|
| 全量同步 | 50 万行 / 约 10 秒（≈ 5 万行/秒） |
| 增量消化 | 50 万行（4 并发 2 秒写入）< 60 秒追平（≈ 1 万行/秒持续） |
| 混合负载 | 40 万行事件 < 60 秒追平 |
| 单文件上传 | avg 129ms，约 1.4MB/文件 |
| 瞬时洪峰吸收 | 2 秒写入 50 万行（25 万行/秒）不丢不报错 |

**持续同步吞吐约 1 万行/秒，短时洪峰 25 万行/秒可缓冲消化。**

### 业务量换算

按压测行均 120 字节、单次业务操作 ≈ 1.5 行 binlog 事件（INSERT=1、UPDATE=2、DELETE=1）估算：

| 场景 | 支撑量级 |
|---|---|
| 持续写入 TPS | 约 6000–10000 TPS（混合 DML） |
| 日同步行数 | 约 8000 万行/天（持续满负荷） |
| 日同步数据量 | 约 100 GB/天 |

对照典型业务：

- 中型游戏/电商（日活 100 万、日变更 1000 万行 ≈ 1.2GB）→ 仅占吞吐约 12%，游刃有余
- 千万级用户平台（日变更 5000 万行）→ 占约 60%，单引擎可扛
- 亿级变更/天 → 到达上限，需扩容

### 瓶颈与提升空间

1. **消费端串行上传是主瓶颈**：`scanLock` 互斥 + 单线程 `flushRows` 串行 Stream Load，129ms/文件的固定开销在小文件多时占比高，多表/多实例并行上传可提升数倍
2. **2s 文件切隔产生小文件**：增大 `LogInterval`（如 10s）会减少切隔频率，同时降低 Doris 的扫描频率。
3. **环境限制**：本地 Docker 单 FE + 单 BE（内存 12G 限额），生产 Doris 多 BE 时上传瓶颈后移，吞吐通常更高
4. **采集端无压力**：25 万行/秒洪峰下采集无积压无错，瓶颈不在 canal

### 洪峰缓冲能力

日志文件落盘天然是削峰缓冲：**2 秒内 25 万行/秒的写入洪峰全部无损吸收**，消费端后续追平。洪峰上限取决于磁盘空间——每百万行约 120MB 日志，例如 5 分钟持续 25 万行/秒洪峰需约 9GB 日志目录空间，消费端在洪峰结束后约 20 分钟追平。

> 结论：当前配置单引擎稳定支撑约 **1 万 TPS / 8000 万行/天**，可轻松覆盖百万级 DAU 的中型业务；更大的量优先做消费端并行化 + 调大切隔窗口，可再提升数倍。
