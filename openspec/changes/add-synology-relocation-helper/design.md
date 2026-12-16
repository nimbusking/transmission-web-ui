# 设计

**Transmission Web UI 2.2.0 · 群晖旁路服务 twui-helper 1.0.0 · 后台迁移**

## Context

### 现状

- Web UI 2.1.9 的“更改目录”通过 `services/batch.ts` 逐项调用 `torrent-set-location`，并发数为 1，但单项失败或超时后仍会继续发送后续项。跨盘 `move:true` 期间 daemon 整体停摆，浏览器 20 s 超时，nginx 60 s 返回 504。
- 群晖部署有三种：一是登录入口模式，nginx 在 9091 提供静态页面并把 RPC 转发到 9093（用户的 NAS 使用这种）；二是 SynoCommunity XDG 接入，由 daemon 直接提供页面；三是 Docker。只有登录入口模式能提供同源反向代理。
- 整合安装器在检查时要求现有 `http.transmission-web-ui-login.conf` 与包内模板逐字节一致（`login-entry.sh` 的 `login_inspect`），否则拒绝继续。因此模板变化必须带有显式的版本识别和迁移。

### PoC 已证实的事实（DS923+，DSM 7.4.1-90080）

| 主题     | 事实                                                                                                                                 | 对设计的影响                                                           |
| -------- | ------------------------------------------------------------------------------------------------------------------------------------ | ---------------------------------------------------------------------- |
| 阻塞     | 原生 5 GiB `move:true` 到 USB：RPC 最长 54.1 s；旁路复制期间最大 280 ms                                                              | 旁路复制成立                                                           |
| 套件     | 未签名、`arch="noarch"` 的 SPK 可手动安装；以 `<套件名>` 用户（uid 101503，`synopkgs` 组）运行                                       | 不需要 root                                                            |
| 授权     | 需要管理员在“共享文件夹 → 权限 → 系统内部用户”中授予读写；未授权时进程无法访问根目录                                                 | 根目录不可用时不得导致启动失败，状态要在前端可见                       |
| USB 盘   | ntfs-3g（`fuseblk`），文件属主固定显示为 uid 1024、权限 0777；非属主 `utimes` 返回 EPERM；`rename` 会静默覆盖同名目标；`O_EXCL` 有效 | 修改时间只尽力保留；发布前必须检查目标不存在；`sc-transmission` 可读写 |
| 跨盘     | `copy_file_range` 返回 EXDEV                                                                                                         | 使用读写循环                                                           |
| 页面缓存 | NAS 有 26 GB 文件缓存，读回校验可能命中缓存                                                                                          | 读回前尽量丢弃目标文件的缓存（D8）                                     |
| 资源     | 内存峰值 14 MB；复制并校验 3 GiB 耗 CPU 8 s                                                                                          | 无需额外资源限制                                                       |
| 路由     | 同源 `/transmission/helper/` 经 nginx 原样转发 `Authorization`；服务停止时返回 502，不影响页面和 RPC                                 | 前端以 502/404 判定“不可用”                                            |

## Goals / Non-Goals

**目标**

1. 跨盘移动完整任务时，Transmission 保持可响应，其他任务和 Web UI 可继续使用。
2. 用户只操作一次：在“更改目录”里确认后，复制、核对、切换、恢复运行状态和清理源文件都由服务自动完成，关闭网页也会继续。
3. 进度真实可见（复制字节、速度、阶段），失败原因可理解，任何中断都不会让种子指向不完整的数据，也不会丢失源数据。
4. 未安装服务或服务不可用时，现有行为不退化，原生移动增加最小保护。
5. 为以后的其他旁路能力留出可扩展但受限的结构。

**非目标**：见 proposal 的 Out of Scope。

## Decisions

### D1 部署拓扑

```text
浏览器 ──同源──> nginx :9091（登录入口，模板 v2）
                 ├─ /transmission/web/     静态资源
                 ├─ /transmission/rpc      → daemon 127.0.0.1:9093
                 └─ /transmission/helper/  → twui-helper 127.0.0.1:9095
twui-helper ──RPC（自有凭据）──> daemon 127.0.0.1:9093
twui-helper ──文件读写──> 已授权的共享文件夹
```

- 服务只监听本机 9095，不对外开放端口，不使用 CORS。
- 只有登录入口模式支持服务。其他部署方式下，前端探测得到 404 或 502，显示“不可用”。
- 一个服务实例只绑定一个 Transmission 实例（配置中的 RPC 地址）。

### D2 服务结构（helper/）

沿用 PoC 的模块划分，只依赖标准库：

| 文件                   | 职责                                             |
| ---------------------- | ------------------------------------------------ |
| `main.go`              | 配置加载、启动与优雅退出                         |
| `config.go`            | 配置结构、校验，原子写入运行时设置               |
| `paths.go`             | 授权根的解析、可用性检测与越界检查（含符号链接） |
| `rpc.go`               | Transmission 客户端：409 协商与方法白名单        |
| `auth.go`              | 凭据校验与 60 s 哈希缓存                         |
| `jobs.go` / `steps.go` | 作业存储、队列与各阶段实现                       |
| `copy.go`              | 复制、读回、缓存丢弃与限速                       |
| `api.go`               | HTTP 路由与 JSON 契约                            |

- RPC 方法白名单：`session-get`、`torrent-get`、`torrent-stop`、`torrent-start`、`torrent-set-location`（只允许 `move:false`）、`torrent-verify`。
- 文件操作只发生在授权根内：创建暂存、写入、改名发布、删除已完成作业的源文件。
- PoC 的 `probe/fs`、`probe/latency` 不进入正式接口。根目录自检改为需要认证的 `POST /diagnostics/roots`（见 D6），延迟采样只保留在作业记录中。

### D3 配置与运行时设置

`/var/packages/twui-helper/var/config.json`（权限 600，属主为套件用户）：

```json
{
  "listen": "127.0.0.1:9095",
  "rpc_url": "http://127.0.0.1:9093/transmission/rpc",
  "rpc_user": "…",
  "rpc_pass": "…",
  "roots": ["/volume1/video", "/volumeUSB1/usbshare1-2"]
}
```

`settings.json` 保存可在前端修改的运行时设置，与安装配置分离：

```json
{ "enabled": true, "limit_mbps": 0, "delete_source_default": true }
```

- 根目录在启动时只做解析，不要求可访问。每次预检和执行作业时重新检测，状态分为 `ok`、`missing`（不存在或未挂载）和 `denied`（没有权限）。USB 盘未接入或未授权时，服务照常运行，前端显示对应状态。
- 根目录列表只能通过安装向导、升级向导或 SSH 编辑配置后重启套件来修改，不提供网页修改接口。共享文件夹授权是第一道边界，根目录列表是第二道。

### D4 认证与请求约束

- 除 `GET /health` 外，所有接口都要求 Basic 凭据。服务用这组凭据调用一次 `session-get`：200 视为通过，401/403 视为拒绝，其他错误返回 502。通过的凭据只以哈希形式缓存 60 s，不保存原文，也不写进日志。
- POST/PUT 请求必须是 `Content-Type: application/json`，否则返回 415，阻止跨站表单请求。
- 健康接口只返回 `service`、`version`、`api`，不暴露路径、uid 或根目录。
- 请求体上限 64 KiB；单批最多 200 项。

### D5 迁移准入与路由判定（预检）

前端把冻结的 hash 集合和目标目录提交给 `POST /relocations/preflight`（只读）。服务对每项给出一个路由：

| 路由             | 条件                                                                                                                                                                                                                                                                                                                                       | 前端处理                                             |
| ---------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ---------------------------------------------------- |
| `helper`         | 已全部下载完成且无错误、不在校验中；全部文件为完整的普通文件且大小一致；源目录和目标目录都在可用的授权根内；跨文件系统；目标没有同名顶层项；剩余空间不少于总量 + max(256 MiB, 1%)                                                                                                                                                          | 后台迁移                                             |
| `native_same_fs` | 源目录和目标目录在同一文件系统（比较 `st_dev`）                                                                                                                                                                                                                                                                                            | 原生 `move:true`，瞬间改名                           |
| `unsupported`    | 其他情况，并附 `reason` 代码：`incomplete`、`partial_selection`、`error`（仅 Transmission 本地错误 `error == 3`；`1`/`2` 为 Tracker 警告/错误，不影响数据，不拒绝）、`checking`、`source_outside_roots`、`target_outside_roots`、`root_unavailable`、`target_exists`、`no_space`、`missing_files`、`already_there`、`busy`（已有活动作业） | 显示原因；可选择改用原生移动（带阻塞警告），默认跳过 |

预检同时返回总字节数和目标剩余空间。服务关闭（`enabled=false`）时所有项都返回 `unsupported/disabled`，前端回到原生流程。

### D6 API v1

前缀 `/transmission/helper/v1`。所有响应为 JSON，错误格式为 `{"error":{"code":"…","message":"…"}}`。

| 方法与路径                              | 说明                                                                                                                                                              |
| --------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `GET /health`                           | `{service:"twui-helper", version, api:1}`，无需认证                                                                                                               |
| `GET /status`                           | 版本、`enabled`、`limit_mbps`、`delete_source_default`、各根目录状态、活动作业数                                                                                  |
| `PUT /settings`                         | 修改 `enabled`、`limit_mbps`（0–10000）、`delete_source_default`                                                                                                  |
| `POST /relocations/preflight`           | `{hashes[], target}` → 每项的 `{hash, name, route, reason?, bytes}`，以及汇总                                                                                     |
| `POST /relocations`                     | `{hashes[], target, verify, delete_source, request_id}` → `{batch_id, jobs[]}`；只接受预检结果为 `helper` 的项；`request_id` 用于幂等，同一 ID 重复提交返回原批次 |
| `GET /relocations?state=active\|recent` | 作业摘要列表（不含逐文件明细）                                                                                                                                    |
| `GET /relocations/{id}`                 | 作业详情：阶段、字节、速度、预计剩余时间、事件、错误                                                                                                              |
| `POST /relocations/{id}/cancel`         | 只在 `queued`、`preflight`、`copying` 阶段允许，否则返回 409                                                                                                      |
| `POST /diagnostics/roots`               | 在每个根目录内创建并删除一个临时文件，报告文件系统类型和结果                                                                                                      |

### D7 作业状态机

```text
queued → preflight → copying → publishing → switching → [verifying] → starting → [cleaning] → done
   │          │          │                        │             │            │            │
   └──────────┴──────────┴→ cancelled             └──── review ─┴────────────┘            └→ done_with_warnings
任一阶段失败：switching 之前 → failed（种子未变，暂存已清理）
             switching 及之后 → needs_review（附核对指引）
             verifying 不完整 → 回滚到源目录 → failed（种子保持停止）
```

- **执行顺序**：全局一个工作者，按提交顺序串行执行，不并发复制。
- **preflight**：执行前再预检一次。任务状态与提交时不一致就失败，不做任何写入。
- **copying**：写入 `<顶层名>.twui-partial`；用 `O_EXCL` 创建文件；按 4 MiB 块读写，同时计算 SHA-256；`fsync` 后尽量丢弃缓存（D8），再读回比对；按 `limit_mbps` 限速；尽量保留修改时间，失败只计数并记警告。
- **publishing**：逐个确认目标同名项不存在，再改名发布。发现同名项即失败，不覆盖。
- **switching**：
  - 重新读取任务：`downloadDir` 必须仍是源目录，文件清单（名称和大小）必须一致；否则进入 `needs_review`，不切换。
  - 记录切换前是否在运行，执行 `torrent-stop` 并等待状态变为停止。
  - 执行 `torrent-set-location move:false`，读回确认目录。
- **verifying**（可选）：`torrent-verify` 后等待完成。不完整时改回源目录并重新校验，作业判为失败，种子保持停止。
- **starting**：按切换前的运行状态恢复，检查没有本地错误（`error != 3`）。Tracker 警告/错误（`error` 为 1 或 2）与数据位置无关，只记入事件，不阻断完成或源文件清理。
- **cleaning**（可选）：确认种子仍指向目标，只删除该种子自己的文件，再删除变空的目录（不删除 `@eaDir` 等非空目录）。删除失败计入 `done_with_warnings` 并列出残留文件。
- **持久化**：每次阶段变化都以“写临时文件 → fsync → 改名”的方式落盘。复制进度每 2 s 落盘一次。
- **重启对账**（沿用 PoC 并扩展）：
  - `queued`：继续排队。
  - `preflight`、`copying`：删除暂存，从头复制。
  - `publishing`：全部已发布则继续切换，否则进入 `needs_review`。
  - `switching`、`verifying`、`starting`、`cleaning`：先读取 Transmission 实际状态，再按幂等方式继续。
- **保留期**：终态作业保留 30 天或最近 500 条，超出的清理。

### D8 读回与缓存

`fsync` 之后，对目标文件调用 `posix_fadvise(POSIX_FADV_DONTNEED)`（Linux amd64 原始系统调用 221）再读回，尽量从磁盘读取。ntfs-3g 是 FUSE 文件系统，该调用不一定完全生效，因此设计上不宣称“已从盘面重读”，作业只记录 `readback: "sha256"`。用户需要更强保证时，可勾选“切换后完整校验”。

### D9 套件（packaging/spk）

- 包名 `twui-helper`，显示名“Transmission Web UI Helper”，版本 `1.0.0-0001`，`os_min_ver="7.0-40000"`，`arch="x86_64"`（PoC 用的是 noarch，正式版按实际二进制标注，安装前需实测 DSM 能否接受）。
- `conf/privilege` 设置 `run-as: package`。启停脚本管理 pid 和日志，日志超过 10 MB 时轮换。
- 安装向导：RPC 地址（默认 `http://127.0.0.1:9093/transmission/rpc`）、用户名、密码、授权根目录（多行文本或逗号分隔，至少一项，必须是绝对路径）。
- 升级向导：所有字段留空表示保持不变。`postinst` 只在配置不存在时生成，升级不覆盖。
- 卸载时删除私有数据（配置、作业记录、日志），不触碰共享文件夹中的任何文件。残留的 `.twui-partial` 不会自动删除，在卸载说明中提示。
- 构建脚本输出 SPK 和 SHA256，`scripts/release.mjs` 把它作为发布附件，并写入 manifest。

### D10 登录入口 nginx 模板 v2

- 在现有模板基础上增加：

  ```nginx
  location /transmission/helper/ {
      proxy_pass http://127.0.0.1:9095;
      proxy_set_header Authorization $http_authorization;
      proxy_hide_header WWW-Authenticate;
      proxy_cache off;
      proxy_next_upstream off;
      proxy_read_timeout 30s;
      add_header Cache-Control "no-store" always;
  }
  ```

- 安装器内置 v1 和 v2 两份模板。`login_inspect` 接受现有配置与其中任一份逐字节一致的情况，并记录版本：
  - 现有为 v1：在本次事务中备份 v1 → 写入 v2 → `nginx -t` → reload → 验证网页 200、RPC 401、`/transmission/helper/v1/health` 返回 200 或 502（不能是 404）。任一步失败恢复 v1 并 reload。
  - 首次创建登录入口：直接写入 v2。
  - 现有为 v2：不改动。
  - 两者都不一致：沿用现有行为，拒绝覆盖。
- 回滚和 `--restore` 路径同时接受 v1 与 v2。独立的旧入口 `install-login-entry.sh` 内置模板同步改为 v2。

### D11 Web UI

**服务客户端（`services/helper.ts`）**

- 复用登录会话的 `Authorization` 头，设置 `credentials:'omit'`。读取类请求超时 5 s；预检和提交批次超时 30 s（200 项预检要逐个读取文件元数据，在 USB 盘上可能超过 5 s，超时后误回退到会阻塞的原生移动正是本设计要避免的）。
- 状态：`absent`（404/502）、`offline`（网络错误或 503/504）、`unauthorized`、`incompatible`（`api ≠ 1`）、`disabled`、`ready`。
- 在登录或重连成功后探测一次。状态为 `ready` 或 `offline` 时，每 60 s 复查；页面隐藏时暂停。

**设置 → 额外设置 → 后台迁移**

- 显示：服务状态与版本、各根目录的状态（`missing`/`denied` 附处理指引）、活动作业数。
- 可修改：启用开关、全局限速、默认是否删除源文件。另有“查看迁移任务”按钮。
- 服务不可用时只显示安装说明链接（`docs/helper.md`），不显示可编辑控件。

**更改目录**（勾选“移动文件”时）：

```text
将影响 5 个任务 → 保存目录 [/volumeUSB1/usbshare1-2/drama ▾]
[✓] 将文件移动到新目录   [ ] 切换后完整校验   [✓] 完成后删除源文件
──────────── 预检结果 ────────────
后台迁移   3 项  116.2 GB   Transmission 不受影响，关闭网页后继续
同盘移动   1 项            瞬时完成
不支持     1 项  未下载完成（incomplete）
           [ ] 改用 Transmission 原生移动（期间整个 Transmission 无响应）
                                   [取消]  [确认]
```

- 确认前执行预检；预检失败或服务不可用时，回到原生流程（附带 D12 的保护）。
- 确认后先一次性提交后台批次，再串行执行原生项。全部提交完毕即关闭弹窗，并打开迁移面板。
- “删除源文件”只对后台迁移项生效；它的默认值取自服务设置。

**迁移面板**

- 入口：工具栏按钮和状态栏徽标，例如“迁移 2/5”。面板可收起。
- 每个作业显示：名称、阶段、已复制/总字节、速度、预计剩余时间、错误和事件摘要。批次显示总进度。
- 操作：取消（只在允许的阶段可用）。
- 轮询：有活动作业或面板打开时每 2 s；否则不轮询。页面隐藏时降为 15 s。
- 服务离线时显示“后台服务离线，作业会在服务恢复后继续，不会重复提交”，同时保留最后的快照。

**任务锁**

- 有活动作业的 hash 集合，在 UI 中禁用删除、更改目录、重命名、校验和目录匹配，并显示“迁移中”标签。
- 启动和暂停不受限制：服务在切换时才记录运行状态。

**响应式与本地化**：中英文、窄屏、明暗主题、键盘与焦点，遵循现有规格。

### D12 原生移动最小保护

- `torrent-set-location` 批次改为：逐项提交；某项结果为 `unknown`（超时、网络错误）时立即停止派发，剩余项标为“未发送”。
- 错误提示区分三类：`已确认`、`结果未知，请待 Transmission 恢复后核对目录`、`未发送`。不提供自动重试。
- 只改移动这条工作流，不改变其他批量操作的语义。

### D13 lab 与测试环境

- `lab/compose.yaml` 增加 profile `helper`，包含三个服务：
  - `tr415-helper`：Transmission 4.1.5，开启认证。
  - `helper`：多阶段构建 `helper/`，以独立的非 root uid 运行。
  - `helper-nginx`：v2 模板，同时提供 `dist/` 静态资源。
- 两个数据卷挂载到三个服务中相同的绝对路径：一个是普通卷，一个是 tmpfs，用来构造跨文件系统。
- Playwright e2e 走 `helper-nginx`：后台迁移成功、同盘路由、不支持项、取消、服务中途离线后恢复、任务锁、未安装服务（停掉 helper）时的原生保护。
- 测试数据使用小文件（数十 MiB），并配合限速制造可观察的复制窗口。

### D14 验证与交付流程

- 实施：agy 按 tasks 分阶段实现。Claude 逐阶段审查 diff，独立复跑测试，并做设计符合性检查。
- 回归：`npm run regress -- --version 2.2.0 --release`。报告新增 Go 测试、helper e2e、安装器 v1→v2 升级与回滚的结果。
- 实机：用户安装 SPK 和新版安装器，按 `docs/helper.md` 的验收清单，用测试种子完成后台迁移；`accept:nas` 增加只读的 helper 探测（不提交作业）。

## Risks / Trade-offs

| 风险                               | 缓解                                                                            |
| ---------------------------------- | ------------------------------------------------------------------------------- |
| 复制期间源和目标各占一份空间       | 预检预留余量；删除源文件是显式选项，有默认值                                    |
| 读回可能命中缓存，掩盖坏块         | D8 尽量丢弃缓存；提供“完整校验”选项                                             |
| 复制期间用户在其他客户端改动任务   | 切换前重新比对目录和文件清单，不一致则不切换                                    |
| USB 盘在复制中途被拔出             | 写入失败 → `failed`，种子未变；暂存需要用户清理（事件中给出路径）               |
| 磁盘写满                           | 写入失败 → `failed`，清理暂存                                                   |
| ntfs-3g 的 `rename` 会覆盖同名文件 | 发布前检查；检查与改名之间的竞态在单用户 NAS 上可接受                           |
| 新增一个拥有文件写权限的进程       | 非 root；共享文件夹授权加授权根双重边界；RPC 白名单；只删除已确认作业自己的文件 |
| 模板 v1→v2 升级失败                | 事务内恢复 v1，并验证网页与 RPC                                                 |
| 服务版本与前端不匹配               | 检查 `api` 字段；不兼容时前端回到原生流程                                       |

## Migration Plan

1. 先发布安装器（模板 v2）和 Web UI 2.2.0。没有安装 SPK 时，前端显示“未安装”，行为与 2.1.9 一致，只多了原生保护。
2. 用户安装 SPK，授权共享文件夹，然后在设置页确认服务状态为 `ready`。
3. 回退：
   - 卸载 SPK：前端回到原生流程。
   - 安装器 `--restore`：恢复旧版 UI，同时恢复事务前的 v1 或 v2 模板。
   - 仍在进行中的作业：卸载前，服务会在“停止”时进入可恢复状态；卸载后，残留的暂存需要手动清理（文档说明）。

## 验收矩阵

| 编号 | 内容                                                             | 证据                                              |
| ---- | ---------------------------------------------------------------- | ------------------------------------------------- |
| V01  | 根目录解析、越界与符号链接逃逸                                   | Go 单元测试                                       |
| V02  | 预检路由的全部分支与原因代码                                     | Go 单元测试（fake RPC + 临时目录，同 FS 与跨 FS） |
| V03  | 状态机正常路径；verify 失败回滚；切换前任务变化 → `needs_review` | Go 单元测试                                       |
| V04  | 各阶段重启对账；取消语义                                         | Go 单元测试                                       |
| V05  | 认证、415、请求体上限、幂等 `request_id`、批次上限               | Go 单元测试                                       |
| V06  | 限速、历史清理、根目录不可用时仍能启动                           | Go 单元测试                                       |
| V07  | 真实 daemon 跨 FS 迁移：RPC 最大延迟 < 2 s；原生对照组出现阻塞   | lab 脚本                                          |
| V08  | 模板 v1→v2 升级、首次安装 v2、篡改后拒绝、失败回滚、`--restore`  | 安装器测试与 NAS 模拟                             |
| V09  | 前端六种服务状态与设置分区                                       | 单元测试与 e2e                                    |
| V10  | 更改目录的预检分组、确认、提交与面板                             | e2e（helper profile）                             |
| V11  | 取消、服务离线恢复、任务锁                                       | e2e                                               |
| V12  | 原生最小保护：首项未知即停                                       | 单元测试与 e2e（mock RPC 延迟）                   |
| V13  | 中英文、窄屏、明暗主题、键盘                                     | e2e 截图                                          |
| V14  | SPK 构建、安装与升级脚本、配置权限                               | 脚本测试（模拟 DSM 环境变量）                     |
| V15  | 统一回归报告包含以上结果                                         | `regress --release`                               |
| V16  | NAS 实机：安装、授权、后台迁移、只读验收                         | 用户执行，记录于证据目录                          |
