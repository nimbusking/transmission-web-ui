# 智能上传限流架构

本文面向维护者，说明智能上传限流的实现。开启方法、默认规则和验收步骤见[智能上传限流](upload-policy.md)，套件本身的架构见 [twui-helper 技术说明](../helper/README.md)。

## 总体结构

```mermaid
flowchart LR
  UI[Web UI 带宽限制页] -->|"/transmission/helper/v1/upload-policy"| API[policy_api]
  subgraph Helper[twui-helper]
    API --> Ctl[policy_controller<br/>单一执行队列]
    Ctl --> Rules[policy_rules<br/>规则计算]
    Ctl --> Ledger[policy_ledger<br/>用量账本]
    Ctl --> Audit[policy_audit<br/>审计采集]
    Report[policy_audit_report<br/>独立重算] --> API
  end
  Ctl -->|"session-stats / session-get / session-set"| TR[Transmission]
  Ledger --> F1[(upload-ledger.json)]
  Ctl --> F2[(upload-policy.json)]
  Audit --> F3[(upload-audit.jsonl)]
  F3 --> Report
```

- 限速由 NAS 上的套件持续执行，网页只负责配置和显示，关闭网页不影响运行。
- 只使用 Transmission 自带的全局上传限速和全局连接数，不修改 Transmission。
- 审计报告只读审计日志，不读用量账本，因此能发现账本或限速计算的错误。

## 控制循环

定时采样、配置修改、启用、关闭和退出都进入同一个执行队列串行处理，避免旧一轮写入覆盖关闭操作。每 30 秒执行一次：

1. `session-stats` 读取累计上传量，写入账本。
2. `session-get` 读取当前限速、连接数和备用限速。字段缺失或类型不符时，本轮不写入并报告错误。
3. 计算各层允许速度，取最小值，再与最低速度取大。
4. 需要时用 `session-set` 写入，然后读回确认。

降速、状态切换和外部改动立即写入。升速达到 10% 且距上次写入至少 60 秒才写；不足 10% 时，目标持续偏高 10 分钟后再写，避免频繁抖动。

## 规则计算

估算用量 `U = 1.1 × 种子数据上传量`，用来计入协议开销。滚动窗口的允许速度为 `(预算 − U) ÷ H`：

| 窗口    | 默认预算 | H       |
| ------- | -------- | ------- |
| 1 小时  | 1 GB     | 15 分钟 |
| 24 小时 | 10 GB    | 6 小时  |
| 30 天   | 250 GB   | 3 天    |

越接近预算，允许速度越低，因此会平滑降速，不会突然停止。

- **时段**：取时段限速与 `时段剩余预算 ÷ max(15 分钟, 时段剩余时间 ÷ 2)` 中较低者。时段必须覆盖全天且不重叠，占比合计 100%。
- **持续高速**：最近 15 个 5 分钟格中有 12 格高于 200 KB/s 时，降到最低速度 30 分钟。
- **高速总时长**：最近 288 格中有 48 格高速时，上限降为 200 KB/s。
- **多日减半**：前两个自然日都达到日预算的 75%，且前一天不是减半日时，当天预算减半。
- **恢复期**：关闭“线路已被限速”后，日预算和月预算第 1 周为 40%，第 2 周为 70%，第 3 周起为 100%。
- 多个系数同时出现时取最小值，不相乘。

预算固定且采样连续时，任一窗口的估算用量不超过 `预算 + 1.1 × 最低速度 × 窗口时长`。

**1.1 的依据**：在 Transmission 4.1.5、1301 个种子、6 个下载端的环境中对比网卡发送量，400 KB/s 时为 1.048，30 KB/s 时为 1.082。小包较多时可能更高。

## 用量账本

- 5 分钟一格，保留 31 天；每日合计保留 400 天。每 5 分钟和退出时原子写入。
- Transmission 每 360 秒才保存一次累计值，崩溃后可能回退。账本同时比较当前会话上传量、运行时长和会话次数来识别重启，避免漏计。
- 套件停止期间的上传量按停止时长均摊，并标记为估算。
- 运行中按单调时钟推进，修改系统时间不会提前释放预算。
- 文件损坏时改名保留并重新开始，24 小时内按 50% 预算运行。

## 接管与恢复

```mermaid
stateDiagram-v2
  [*] --> off
  off --> enabling: 启用，先保存原值
  enabling --> active: 写入并读回确认
  active --> restoring: 关闭
  restoring --> off: 写回原值并读回确认
```

每次切换都先保存意图，再执行 RPC，读回确认后进入下一阶段；套件重启后按保存的阶段继续。

- **异常时不放开限速**：套件正常停止前先降速（默认约 85 KB/s），异常终止时保留最后一次限速。
- **Transmission 异常重启**：它会先使用自己保存的旧限速，套件最长约 30 秒后重新写入。
- **备用限速**：备用限速会覆盖普通限速，两者互斥。接管时先写好普通限速，再关闭备用限速，期间不会出现不限速。
- **原始设置记录损坏或 RPC 地址改变**：停止写入，等用户确认，不自动把当前值当作原值。

状态优先级：`snapshot_invalid` / `target_mismatch` > `unreachable` > `overridden` > `ineffective` > `ok`。

## RPC 限制

`session-set` 只允许 `speed-limit-up`、`speed-limit-up-enabled` 和 `peer-limit-global`。Transmission 中限速为 0 等于不限速，所以策略写入的限速必须在 10–1000000 KB/s 之间；只有恢复用户原值时才允许写回 0。其他字段在请求发出前就会被拒绝。

## HTTP 接口

前缀为 `/transmission/helper/v1`，认证方式与套件其他接口相同。`GET /status` 的 `capabilities` 包含 `upload-policy` 时可用。

| 方法与路径                               | 作用                                                     |
| ---------------------------------------- | -------------------------------------------------------- |
| `GET /upload-policy`                     | 开关、阶段、状态、配置、生效限速与原因、各窗口用量、警告 |
| `PUT /upload-policy`                     | 局部更新；未知字段返回 400，备用限速冲突返回 409         |
| `GET /upload-policy/history?days=`       | 每日上传量，1–400 天，默认 90 天                         |
| `GET /upload-policy/audit/report?hours=` | 验收报告，1–720 小时                                     |
| `GET /upload-policy/audit?hours=`        | 下载审计日志原文（JSONL）                                |

Transmission 不可达时无法验证凭据，接口返回 502，不放宽认证。

## 审计与报告

审计日志每行一条 JSON，分两类：`interval` 每 5 分钟一条，记录实际上传量、按生效限速累计的允许上传量、各规则生效时长和不限速时长；`event` 即时写入，记录启停、配置修改、外部改动、断联和重启等。

- 上传量直接取自 Transmission 的原始计数，不使用账本算出的增量。
- 生效限速取自读回值，不用策略目标值代替。
- Transmission 断联后恢复时，这段时间的上传量与允许量一并计入，避免误报超速；如果恢复时处于不限速，最后一段计入不限速时长。
- 写入失败不影响限速，只记录告警；残缺行在读取时跳过并计数。

各检查项的判定条件见[验收报告](upload-policy.md#验收报告)。

## 前端

- `src/domain/upload-policy.ts`：数据校验、草稿与差异计算。
- `src/components/UploadPolicySection.vue`、`UploadPolicyReport.vue`：设置分区与验收报告。
- `src/stores/app.ts`：可用性判断与轮询，独立于后台迁移。保存设置和导入配置时统一过滤受管字段，旧草稿不会覆盖智能限流。
- 新版网页连接 1.0.0 套件时，只禁用智能限流并提示升级；旧版网页修改受管字段时，按外部改动处理并重新写入。

## 测试

| 范围                     | 位置                                                                     |
| ------------------------ | ------------------------------------------------------------------------ |
| 规则、账本、控制器、审计 | `helper/policy_*_test.go`，其中 `policy_sim_test.go` 模拟 90 天运行      |
| RPC 白名单               | `helper/rpc_policy_test.go`                                              |
| 前端                     | `tests/unit/upload-policy*.test.ts`、`tests/e2e/upload-policy.spec.ts`   |
| NAS 验收命令             | `tests/unit/accept-nas-audit.test.ts`、`scripts/accept-nas-selftest.mjs` |

设计取舍和完整规格见 [OpenSpec 设计](../openspec/changes/add-smart-upload-policy/design.md)。

## 已知限制

- 运营商的判定标准未公开，策略只能降低风险。
- 设置了“忽略全局限速”的种子不受控制，只能检测并提示。
- 只统计 Transmission 的种子上传，不含 NAS 上的其他程序。
