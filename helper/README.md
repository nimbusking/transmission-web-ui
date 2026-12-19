# twui-helper：群晖后台迁移服务

`twui-helper` 是 Transmission Web UI 的可选 DSM 套件，从 Web UI 2.2.1 开始提供，当前构建 `1.1.0-0004` 随 2.3.0 发布。Transmission 原生的跨盘移动会阻塞整个 daemon；它把这类移动交给套件在后台完成，迁移期间 Transmission 和网页照常响应。

1.1.0 起它还负责智能上传限流：按用量和时段持续调整 Transmission 的上传限速，使用说明见 [docs/upload-policy.md](../docs/upload-policy.md)，设计与公式见 `openspec/changes/add-smart-upload-policy/design.md`。

本文是面向维护者的完整说明：安装、架构、与 Transmission 和 Web UI 的交互、技术实现。日常使用、预检原因代码、排障和 NAS 验收清单见 [docs/helper.md](../docs/helper.md)。

| 项目     | 值                                                                         |
| -------- | -------------------------------------------------------------------------- |
| 服务版本 | `1.1.0`，SPK 构建 `1.1.0-0004`                                             |
| API      | `v1`，前缀 `/transmission/helper/v1`                                       |
| 平台     | Synology DSM 7.0+（`os_min_ver="7.0-40000"`），`arch="x86_64"`             |
| 语言     | Go，只用标准库（`go.mod` 无依赖）                                          |
| 监听     | `127.0.0.1:9095`（只允许回环地址，配置为其他地址时拒绝启动）               |
| 运行身份 | 套件用户 `twui-helper`（`conf/privilege` 中 `run-as: package`），不是 root |

## 目录

- [1. 为什么需要它](#1-为什么需要它)
- [2. 安装](#2-安装)
- [3. 总体架构](#3-总体架构)
- [4. 与 Web UI 的交互](#4-与-web-ui-的交互)
- [5. 与 Transmission 的交互](#5-与-transmission-的交互)
- [6. 迁移作业的实现](#6-迁移作业的实现)
- [7. 存储、配置与记录](#7-存储配置与记录)
- [8. 安全边界](#8-安全边界)
- [9. SPK 打包与生命周期](#9-spk-打包与生命周期)
- [10. 代码结构与测试](#10-代码结构与测试)
- [11. 已知限制](#11-已知限制)

## 1. 为什么需要它

Transmission 的 `torrent-set-location` 在 `move: true` 时，如果源和目标不在同一个文件系统，会在 session 线程里同步复制全部数据（上游 issue #2462）。复制期间所有 RPC 都在排队：Web UI 无响应，其他任务的上传下载也停顿。

实测（DS923+，DSM 7.4.1）：

| 方式                | 数据                     | 迁移期间 `session-get` 最长响应 |
| ------------------- | ------------------------ | ------------------------------- |
| 原生 `move: true`   | 5 GiB → USB NTFS         | 54.1 s，整段阻塞                |
| twui-helper（0001） | 1 GiB → USB NTFS，不限速 | 7.2 s（缓存集中写入导致）       |
| twui-helper（0002） | 1 GiB → USB NTFS，不限速 | 39 ms                           |
| twui-helper（0002） | 1 GiB USB → btrfs        | 263 ms                          |

思路：Transmission 只做它瞬间就能完成的事（`move: false` 改指向、停止、启动、校验），文件复制和删除由一个独立进程完成。Transmission 本身不需要任何修改。

## 2. 安装

### 前提

1. 群晖已安装 SynoCommunity Transmission（4.1.4-32 或 4.1.5-33）。
2. 用 Web UI **2.2.1 或以上**的一体化安装器接入，并使用**群晖登录入口**模式（DSM nginx 在 9091 提供页面并代理 RPC，Transmission RPC 移到 9093）。登录入口模板必须是 v2，它包含 `/transmission/helper/` 路由。旧的 v1 入口在重新运行 2.2.1 安装器时会在同一事务里自动升级，失败自动回滚。
3. 不支持：Docker、只做了 XDG 接入的部署、非群晖 Linux、arm64。

### 步骤

1. 从 GitHub Release 下载 `twui-helper-1.1.0-0004-x86_64.spk` 和 `.sha256`，执行 `sha256sum -c` 校验。
2. DSM **套件中心 → 手动安装**，上传 SPK。这是未签名的第三方套件，DSM 会提示风险。
3. 安装向导：

   | 字段       | 环境变量          | 说明                                                                                |
   | ---------- | ----------------- | ----------------------------------------------------------------------------------- |
   | RPC 地址   | `wizard_rpc_url`  | 默认 `http://127.0.0.1:9093/transmission/rpc`                                       |
   | RPC 用户名 | `wizard_rpc_user` | 与 Web UI 登录相同                                                                  |
   | RPC 密码   | `wizard_rpc_pass` | 与 Web UI 登录相同，只写入 600 权限的 `config.json`                                 |
   | 授权根目录 | `wizard_roots`    | 必填，绝对路径，逗号、分号或换行分隔，例如 `/volume1/video,/volumeUSB1/usbshare1-2` |

4. **共享文件夹授权**：控制面板 → 共享文件夹 → 编辑 → 权限 → 下拉框切到“系统内部用户”→ 给 `twui-helper` 勾选“可读写”。每个作为源或目标的共享文件夹（包括 USB 盘对应的 `usbshare*`）都要授权。同时确认 `sc-transmission` 对目标目录有读写权限。
5. 在 Web UI **设置 → 额外设置 → 后台迁移**中确认服务就绪、每个根目录显示“正常”。

### 维护

- **新增根目录**：先完成共享文件夹授权，再以套件用户运行配置更新（`wizard_roots` 会整体替换原列表）：

  ```sh
  sudo -u twui-helper env wizard_roots='/volume1/video,/volumeUSB1/usbshare1-2,/volume1/music' \
    /var/packages/twui-helper/target/bin/twui-helper \
    -upgrade-config /var/packages/twui-helper/var/config.json
  sudo synopkg restart twui-helper
  ```

- **升级**：手动安装更高构建号的 SPK，向导字段留空表示保留原值（实测 0001 → 0002 前后 `config.json` 完全一致）。
- **卸载**：只删除 `/var/packages/twui-helper/var/` 下套件自己的数据，不碰共享文件夹里的文件。卸载后 Web UI 回到原生移动。

## 3. 总体架构

```mermaid
flowchart LR
  Browser[浏览器 Web UI] -->|"/transmission/web/ 静态资源"| Nginx
  Browser -->|"/transmission/rpc"| Nginx
  Browser -->|"/transmission/helper/v1/*"| Nginx
  subgraph NAS[DSM]
    Nginx[DSM nginx :9091<br/>登录入口模板 v2]
    Nginx -->|"proxy :9093"| TR[Transmission daemon<br/>sc-transmission]
    Nginx -->|"proxy :9095"| Helper[twui-helper<br/>套件用户 twui-helper]
    Helper -->|"RPC 方法白名单"| TR
    Helper -->|"复制 / 校验 / 删除"| FS[(共享文件夹<br/>btrfs / USB NTFS)]
    TR -->|"读写种子数据"| FS
    Helper --> Data[(/var/packages/twui-helper/var<br/>config / settings / jobs / log)]
  end
```

三个原则：

1. **同源**：浏览器只访问 9091 一个源。helper 不对外监听，CORS、Cookie、第二套登录都不需要。
2. **职责分离**：Web UI 只负责发起迁移和显示状态；helper 负责所有文件操作和 Transmission 状态切换；Transmission 只执行瞬间完成的 RPC。
3. **可选**：没有 helper 时 nginx 对 `/transmission/helper/` 返回 502。Web UI 识别为“未安装”，页面和 RPC 不受影响。

## 4. 与 Web UI 的交互

### 地址发现与认证

- 默认地址由 RPC 地址推导：`deriveHelperBaseUrl()` 取 RPC 的同源 origin，拼成 `<origin>/transmission/helper/v1`。RPC 跨源或带用户名密码时不启用。`app-config.json` 的 `helperUrl` 可以覆盖，设为 `null` 表示关闭。
- 认证复用 RPC 登录：`HelperClient` 每次请求都附带 RpcClient 当前的 `Authorization: Basic` 头。helper 不保存会话，每次用同一组账号密码向 Transmission 执行一次 `session-get` 来验证。验证通过的结果以 SHA-256 摘要缓存 60 秒，缓存最多 128 条，原文不缓存。
- nginx 对 helper 路由转发 `Authorization`，隐藏 `WWW-Authenticate`（避免浏览器弹出 Basic 框），关闭缓存，`proxy_read_timeout 30s`。

### HTTP API（v1）

除 `health` 外都需要认证。POST/PUT 必须是 `application/json`，否则返回 415；请求体不超过 64 KiB。所有响应带 `Cache-Control: no-store`。访问日志只记录方法、路径、状态码和耗时，不记录请求头和请求体。

| 方法与路径                         | 作用                                                                                                       |
| ---------------------------------- | ---------------------------------------------------------------------------------------------------------- |
| `GET /health`                      | 免认证，只返回 `service`、`version`、`api`                                                                 |
| `GET /status`                      | 版本、运行设置、每个根目录的状态（ok / denied / missing）、`active_jobs`、`attention_jobs`、`capabilities` |
| `PUT /settings`                    | 修改 `enabled`、`limit_mbps`（0–10000）、`delete_source_default`                                           |
| `POST /relocations/preflight`      | 只读预检：`{hashes, target}` → 每个任务的分组与原因                                                        |
| `POST /relocations`                | 提交批次：`{request_id, target, hashes, verify, delete_source}`，同一个 `request_id` 重复提交返回同一结果  |
| `GET /relocations?state=active`    | 进行中的作业                                                                                               |
| `GET /relocations?state=attention` | 未确认的异常作业（failed / needs_review / done_with_warnings）                                             |
| `GET /relocations/batches`         | 已结束批次分页，`limit` 默认 20、最大 100，`before` 为不透明游标（结束时间 + 批次 ID 的 base64url）        |
| `GET /relocations/{id}`            | 单个作业的完整记录：文件、事件、警告、残留路径、迁移期间的 RPC 延迟统计                                    |
| `POST /relocations/{id}/cancel`    | 取消；只在 queued / preflight / copying 阶段有效，否则返回 409                                             |
| `POST /relocations/{id}/ack`       | 确认异常作业；不需要确认时返回 409                                                                         |
| `POST /relocations/clear`          | 删除已结束且无需处理的记录，返回 `{removed}`；未确认的异常保留                                             |
| `POST /diagnostics/roots`          | 根目录诊断（真实路径、文件系统类型、权限）                                                                 |

智能上传限流接口（1.1.0 起，`capabilities` 含 `upload-policy` 时可用）：

| 方法与路径                               | 作用                                                     |
| ---------------------------------------- | -------------------------------------------------------- |
| `GET /upload-policy`                     | 开关、阶段、状态、配置、生效限速与原因、各窗口用量、警告 |
| `PUT /upload-policy`                     | 局部更新；未知字段返回 400，备用限速冲突返回 409         |
| `GET /upload-policy/history?days=`       | 每日上传量，1–90 天                                      |
| `GET /upload-policy/audit/report?hours=` | 验收报告，1–720 小时                                     |
| `GET /upload-policy/audit?hours=`        | 下载审计日志原文（JSONL）                                |

错误统一为 `{"error": {"code", "message"}}`。401 表示 Transmission 拒绝了这组凭据；502 表示无法连接 Transmission 来验证凭据。

### 前端状态机与轮询

`src/services/helper.ts` 负责请求、超时与错误分类（network / timeout / cancelled / auth / http / protocol / api）。`src/stores/app.ts` 维护服务状态：

| 状态           | 含义                                        | 前端表现                     |
| -------------- | ------------------------------------------- | ---------------------------- |
| `absent`       | 404 或 502：未安装、未运行或登录入口不是 v2 | 隐藏入口，更改目录走原生移动 |
| `incompatible` | `service` 或 `api` 不匹配                   | 提示版本不兼容，走原生移动   |
| `unauthorized` | 401                                         | 提示凭据被拒                 |
| `offline`      | 曾经就绪，现在连不上                        | 保留已知作业，显示离线       |
| `ready`        | 就绪                                        | 启用后台迁移                 |

请求节奏：

- 进行中作业：可见时每 2 s 拉取一次，页面隐藏时每 15 s。
- 没有进行中的作业时不轮询；只在 `ready` 或 `offline` 状态下每 60 s 探测一次（页面隐藏时不探测）。
- “需要处理”和“最近完成”只在打开面板、某个作业进入终态和 60 s 探测时拉取；历史批次在打开“历史记录”和点击“加载更多”时拉取。
- 超时：预检和提交 30 s（与 nginx 的 `proxy_read_timeout` 一致），其他读取 5 s。

### 界面集成

- **更改目录弹窗**（`ActionDialog.vue`）：勾选“移动文件”且服务就绪时自动预检，把任务分为后台迁移 / 同盘移动 / 不支持。确认后先一次性提交后台批次，再执行同盘移动和用户明确选择的原生移动。
- **原生移动保护**（helper 不可用时也生效）：逐个提交，任一结果未知就停止派发剩余项，并区分“已确认 / 结果未知 / 未发送”。
- **操作锁**：进行中的作业对应的任务禁止删除、更改目录、重命名、校验和目录匹配。
- **迁移面板**（`RelocationPanel.vue`）：进行中 / 需要处理 / 最近完成（24 h，按批次折叠）/ 历史（分页）。
- **入口**：状态栏徽标只在有进行中作业、有待处理异常、离线但存在已知进行中作业，或某批刚结束后的 5 s 内显示。工具栏按钮在服务 ready / offline 时显示；关闭“启用后台迁移”后隐藏，但仍有进行中或待处理作业时继续显示。
- **设置页**：服务版本、根目录状态、运行设置。授权根目录与 RPC 账号不提供网页修改接口。

## 5. 与 Transmission 的交互

helper 用安装时配置的账号直连 `127.0.0.1:9093`，自己处理 `X-Transmission-Session-Id` 409 握手。`rpc.go` 用白名单限制可以调用的方法，名单外的方法在发出前就被拒绝：

| 方法                   | 用途                                                               |
| ---------------------- | ------------------------------------------------------------------ |
| `session-get`          | 校验调用方凭据；迁移期间每秒采样一次，记录 Transmission 的响应延迟 |
| `torrent-get`          | 读取目录、状态、文件列表、错误、完成度                             |
| `torrent-stop`         | 切换前停止任务                                                     |
| `torrent-set-location` | 只允许 `move: false`：数据已经复制到位，只改 Transmission 的指向   |
| `torrent-verify`       | 可选的切换后完整校验；失败回滚后在源目录重新校验                   |
| `torrent-start`        | 恢复迁移前的运行状态                                               |

智能上传限流另外使用两个方法：

| 方法            | 限制                                                                                                                                                                                      |
| --------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `session-stats` | 只读，取累计上传量                                                                                                                                                                        |
| `session-set`   | 只允许 `speed-limit-up`、`speed-limit-up-enabled`、`peer-limit-global` 三个字段；策略写入的限速不得低于 10 KB/s（Transmission 中 0 等于不限速），只有关闭策略、恢复用户原值时才允许写回 0 |

策略从未启用时不会发出 `session-set`。没有 `torrent-remove`、`torrent-set` 等方法，也就不可能删除任务。

关键判断：

- **错误分类**：只有 Transmission `error == 3`（本地数据错误）会阻止迁移或判定校验失败；Tracker 警告和错误（1、2）只记录为事件。
- **每次写之前先读**：切换前确认 `downloadDir` 仍是源目录、文件列表（相对路径 + 大小）与作业记录一致，有变化就转为 `needs_review`，不切换。
- **读回确认**：`set-location` 后重新读取 `downloadDir`，必须等于目标目录。
- **等待状态**：停止后最多等 60 s 才视为 stopped；校验没有超时，一直等到离开 check-wait / checking 状态。

## 6. 迁移作业的实现

### 预检分组

对每个任务读取 `torrent-get` 并解析真实路径（逐级解析符号链接，禁止 `..`），然后分组：

- `native_same_fs`：源和目标在同一设备，由 Transmission 原生瞬间改名。
- `helper`：跨文件系统，且满足全部条件。
- `unsupported`，原因码有：`disabled`、`busy`（已有作业）、`error`、`checking`、`incomplete`、`partial_selection`（有未勾选文件）、`source_outside_roots`、`target_outside_roots`、`root_unavailable`、`already_there`、`target_exists`、`missing_files`、`no_space`。
- 空间要求：总大小 + max(1%，256 MiB)。同一批次的任务累计计算。

提交时（每批最多 200 个任务）以服务端重新预检的结果为准，被拒绝的任务在响应中单独列出。

### 状态机

```mermaid
stateDiagram-v2
  [*] --> queued
  queued --> preflight
  preflight --> copying
  copying --> publishing
  publishing --> switching
  switching --> verifying: verify=true
  switching --> starting: verify=false
  verifying --> starting
  verifying --> failed: 校验不完整，回滚源目录
  starting --> cleaning
  cleaning --> done
  cleaning --> done_with_warnings: 源文件有残留
  queued --> cancelled
  preflight --> cancelled
  copying --> cancelled
  preflight --> failed
  copying --> failed
  publishing --> failed
  publishing --> needs_review
  switching --> needs_review
  verifying --> needs_review
  starting --> needs_review
```

作业逐个串行执行（单 worker），避免多个大复制争抢同一块盘。每个阶段：

1. **preflight**：执行写操作前再做一次只读检查。服务在作业被接受后才被停用，不影响已接受的作业。
2. **copying**：
   - 逐个文件复制到 `<目标>/<顶层名>.twui-partial/...`，新文件用 `O_EXCL` 创建，不会覆盖已有文件。
   - 4 MiB 缓冲，边写边计算 SHA-256。
   - **每写入 32 MiB 执行 `fdatasync` 并对这一段 `posix_fadvise(DONTNEED)`**。不这样做的话，内存大的 NAS 会把整份数据堆在页缓存里，最后一次性写入 ntfs-3g，期间 Transmission 访问同一块盘会卡住（0001 实测 7.2 s）。刷盘耗时计入限速预算。
   - 写完后 `fsync`，丢弃整份缓存，再从磁盘读回计算 SHA-256，与写入时的结果比对。
   - 尽量保留 mtime；NTFS 上 `chtimes` 返回 EPERM 时只记录一条警告，作业仍算成功。
   - **不对目标文件 `chmod`**，以继承共享文件夹的群晖 ACL（0001 的 chmod 会把文件切回 Linux 权限模式）。
   - 限速对进行中的作业即时生效。进度每 2 s 落盘一次。
3. **publishing**：先确认所有顶层目标都不存在，再逐个把 `.twui-partial` rename 为正式名称。发布到一半失败时转 `needs_review`，不自动删除。
4. **switching**：读取并核对任务 → 记录原运行状态 → `torrent-stop` 并等待停止 → `torrent-set-location move:false` → 读回核对。
5. **verifying**（可选）：`torrent-verify` 并等待完成。完成度 < 100% 或出现本地错误时，把任务指回源目录并重新校验，作业标记为 `failed`。此时源文件完好，目标副本列为残留。
6. **starting**：迁移前在运行的任务执行 `torrent-start`。
7. **cleaning**：选择了删除源文件时，删除源目录下本任务的顶层条目。删除失败的路径记入 `residual_files`，作业结束为 `done_with_warnings`。

### 取消与失败

- 只有 queued / preflight / copying 可以取消。取消后删除 staging，任务和源文件不变。阶段切换在锁内重新检查取消标记，避免取消与“进入 publishing”产生竞争。
- 进入 publishing 之后，只有 daemon 关停才会中断，用户不能取消。
- preflight / copying / publishing 中失败时清理 staging；之后的阶段一旦出错就转 `needs_review` 并保留现场，事件里写明需要人工检查的路径。

### 重启续接

启动时加载 `jobs/` 下的全部作业并逐个核对：

| 中断时的阶段                                | 处理                                                                      |
| ------------------------------------------- | ------------------------------------------------------------------------- |
| queued                                      | 保持排队                                                                  |
| preflight / copying                         | 删除 staging，进度清零，回到 queued 重新复制（此前没有动过 Transmission） |
| publishing                                  | 全部已发布则进入 switching，否则转 `needs_review`                         |
| switching / verifying / starting / cleaning | 原阶段重入；这些步骤都会先读取 Transmission 实际状态，重复执行是安全的    |

收到 SIGTERM（套件停止）时保留当前阶段，记录 “interrupted by shutdown”。实测复制中途停止、启动套件两次，作业都完整结束。

### 记录保留

- 已结束的作业最多保留 30 天、200 条，超出的自动删除；未确认的异常作业不受限制。
- `ack` 记录 `acknowledged_at`，不修改 `updated_at`，因此不影响排序和保留期。
- 没有存活作业的批次记录立即删除。

## 7. 存储、配置与记录

数据目录 `PKGVAR` = `/var/packages/twui-helper/var`（实际位于 `/volume1/@appdata/twui-helper`）：

| 文件                     | 权限     | 内容                                                                                                |
| ------------------------ | -------- | --------------------------------------------------------------------------------------------------- |
| `config.json`            | 600      | `listen`、`rpc_url`、`rpc_user`、`rpc_pass`、`roots`、`data_dir`；安装向导或 `-upgrade-config` 写入 |
| `settings.json`          | 600      | 运行设置：`enabled`、`limit_mbps`、`delete_source_default`；网页修改                                |
| `jobs/*.json`            | 700 目录 | 每个作业一个文件，外加批次索引                                                                      |
| `twui-helper.log`        | 644      | 启动信息、访问日志、作业事件（不含凭据）；达到 10 MiB 由服务自动轮转，保留 3 份历史                 |
| `upload-policy.json`     | 600      | 智能限流的开关、阶段、配置和开启前的原始设置                                                        |
| `upload-ledger.json`     | 600      | 用量账本、冷却和恢复期；损坏时改名为 `.corrupt-<时间>` 保留                                         |
| `upload-audit.jsonl`     | 600      | 审计日志；5 MiB 轮转，保留 5 份历史                                                                 |
| `twui-helper.stderr.log` | 644      | 只承接运行时崩溃等无法写入正常日志的输出；启动时超过 1 MiB 轮转                                     |

所有 JSON 都是原子写入：先写临时文件、`fsync`，再 rename 覆盖。安装配置与运行设置分开存放，网页无法修改安装配置。

## 8. 安全边界

1. **网络**：只监听回环地址，外部只能经由 nginx 的同源路由访问。
2. **身份**：每个请求都必须携带 Transmission 认可的凭据，与 RPC 权限对等，没有额外账号体系。
3. **操作面**：Transmission 方法白名单；`set-location` 只允许 `move: false`。
4. **文件系统**：两层授权，必须同时放行。第一层是 DSM 共享文件夹权限（套件用户默认没有任何权限）；第二层是 `roots` 前缀匹配，在解析符号链接后的真实路径上判断，拒绝 `..` 和越界路径。
5. **数据安全**：先复制、读回比对 SHA-256，再切换，最后才删除源文件；目标已存在时不覆盖；后半段出现任何不确定都保留现场，交给人判断。
6. **进程**：非 root。凭据只存在于 600 权限的配置文件和内存中，不写日志，不出现在 API 响应里。

## 9. SPK 打包与生命周期

`packaging/spk/`：

- `build.sh`：交叉编译 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0`，生成 `INFO`（由 `INFO.in` 填入版本号）、图标、`package.tgz`，输出到 `dist/twui-helper-<版本>-x86_64.spk` 和 `.sha256`。
- `conf/privilege`：`run-as: package`，DSM 自动创建同名系统内部用户。
- `WIZARD_UIFILES/`：安装、升级、卸载向导。
- `scripts/`：
  - `postinst`：`-init-config` 根据向导环境变量生成 `config.json`（已存在时不覆盖）。
  - `postupgrade`：`-upgrade-config`，只更新非空字段。
  - `start-stop-status`：启停与状态（`ctl_stop="yes"`）。
  - `preuninst` / `postuninst`：卸载时只清理 `PKGVAR`。
- `test.sh`：16 个场景的打包与脚本测试，回归流程中自动运行。

当前构建号历史：

| 构建         | 说明                                                                                                                                                  |
| ------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------- |
| `1.0.0-0001` | 随未公开的 2.2.0 验收构建，在 NAS 上发现 USB 卡顿和 ACL 丢失                                                                                          |
| `1.0.0-0002` | 随 2.2.1 发布：每 32 MiB 刷盘、不 chmod；API 新增确认、清除、批次分页；保留期改为 30 天 / 200 条                                                      |
| `1.0.0-0003` | 随 2.2.2 发布：服务运行期间按大小自动轮转日志（10 MiB，保留一份 `.1`）；崩溃输出单独写入 `twui-helper.stderr.log`，启动失败时把本次新增部分附进主日志 |
| `1.1.0-0004` | 随 2.3.0 发布：新增智能上传限流、审计日志与验收报告；运行日志保留份数由 1 增为 3                                                                      |

## 10. 代码结构与测试

| 文件                                         | 职责                                                                                                                                                           |
| -------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `main.go`                                    | 参数（`-config` / `-init-config` / `-upgrade-config` / `-log-file` / `-log-max-bytes`）、启动、优雅退出                                                        |
| `logfile.go`                                 | 按大小轮转的日志文件：每次写入前读取文件真实大小（启动脚本也会追加），超限时依次后移历史文件再写新文件；运行日志与审计日志共用；轮转失败继续写原文件，不丢日志 |
| `config.go`                                  | 配置加载与校验、运行设置、向导环境变量解析、原子写                                                                                                             |
| `auth.go`                                    | 凭据校验与 60 s 摘要缓存                                                                                                                                       |
| `rpc.go`                                     | Transmission RPC 客户端、方法白名单、会话握手                                                                                                                  |
| `paths.go`                                   | 根目录状态、真实路径解析、同设备判断、可用空间、诊断                                                                                                           |
| `api.go`                                     | HTTP 路由、中间件、请求校验                                                                                                                                    |
| `jobs.go`                                    | 作业存储、预检、批次提交、幂等、列表与分页、保留期、重启核对                                                                                                   |
| `steps.go`                                   | 作业执行循环与各阶段实现、RPC 延迟采样                                                                                                                         |
| `copy.go`                                    | 复制、哈希、限速、增量刷盘、读回                                                                                                                               |
| `policy_rules.go`                            | 各层规则的纯函数计算与配置校验                                                                                                                                 |
| `policy_ledger.go`                           | 5 分钟格的用量账本、每日合计、冷却与恢复期                                                                                                                     |
| `policy_controller.go`                       | 单一执行队列：采样、写入与读回、接管、恢复、退出降速                                                                                                           |
| `policy_api.go`                              | 智能上传限流接口                                                                                                                                               |
| `policy_audit.go` / `policy_audit_report.go` | 审计采集与独立重算的验收报告                                                                                                                                   |
| `fadvise_*.go` / `fdatasync_*.go`            | Linux 系统调用封装（其他平台为空实现，便于本机测试）                                                                                                           |

测试：

```sh
cd helper && go test -race ./...     # 单元测试（覆盖率约 81%）
sh packaging/spk/test.sh             # SPK 打包与脚本
npm run test:helper:lab              # Docker lab：真实 Transmission + nginx v2 + helper 端到端
```

`lab/compose.yaml` 的 `helper` profile 用生产 nginx 模板 v2、真实 Transmission 和真实 helper 二进制做联调，其中包括“迁移期间 RPC 最大延迟 < 2 s”的检查。`npm run regress -- --release` 会运行以上全部测试以及三浏览器的后台迁移 e2e。

## 11. 已知限制

- 只发布 x86_64；只支持群晖登录入口模式。
- 只迁移已完成、全部文件已勾选的任务；部分下载的任务请用原生移动或先下载完成。
- 同一时间只执行一个作业，批次内按顺序串行。
- NTFS 等 FUSE 文件系统上不能保留 mtime（只影响时间戳，数据已校验）。
- 授权根目录只能通过安装向导或 SSH 修改。
- 进程被 `kill -9` 等方式异常终止后，DSM 是否自动拉起未验证（NAS 重启后自动启动已在 DS923+ 上验证）。
