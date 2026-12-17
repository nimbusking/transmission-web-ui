# Tasks

角色：**agy** 负责实现；**Claude** 负责逐阶段审查 diff、独立复跑测试、检查设计符合性；**用户**负责审批与 NAS 实机验收。每个阶段结束都由 Claude 复核通过后才进入下一阶段。所有实现都在分支 `feat/relocation-helper` 上进行（从 main 创建），`poc/synology-helper` 只作为参考。

## 0. 门禁

- [x] 0.1 用户审批本提案，并对 Q1–Q5 给出明确结论（版本号、删除源文件的默认值、原生保护是否纳入、SPK 交付方式、架构范围）。2026-12-16 用户批准，Q1–Q5 全部采用建议：2.2.0 / helper 1.0.0 / API v1；默认删除源文件；纳入原生最小保护；SPK 独立附件手动安装；只发布 x86_64。
- [x] 0.2 从 main 创建 `feat/relocation-helper`，迁入 PoC 的 `helper/` 与 `packaging/spk/`（保留提交来源说明），确认 `go test -race ./...` 通过后作为基线。

## 1. 旁路服务核心（helper/）

- [x] 1.1 按 D2 拆分模块：`config`、`paths`、`rpc`、`auth`、`jobs`/`steps`、`copy`、`api`。删除 PoC 的 `probe/fs` 与 `probe/latency` 接口，暂存后缀改为 `.twui-partial`，包名与版本常量改为 `twui-helper` 1.0.0、`api=1`。（V01）
- [x] 1.2 根目录可用性：启动时不要求可访问；每次预检和执行前重新检测并报告 `ok`、`missing`、`denied`。（V06）
- [x] 1.3 预检接口与路由判定：覆盖全部原因代码；比较 `st_dev` 判定同盘；空间余量为总量加 max(256 MiB, 1%)；文件清单缺失或只选部分文件时拒绝。（V02）
- [x] 1.4 批量提交接口：`request_id` 幂等；只接受路由为 `helper` 的项；单批不超过 200 项；对同一 hash 的活动作业去重。（V05）
- [x] 1.5 状态机：执行前再次预检；切换前比对目录与文件清单，不一致即 `needs_review`；校验失败回滚；新增 `done_with_warnings`；源文件删除只针对清单内的文件，保留非空目录。（V03）
- [x] 1.6 取消（只在排队、预检、复制阶段允许，删除暂存）与重启对账（按 D7 逐阶段处理）。（V04）
- [x] 1.7 复制：`fsync` 后执行 `posix_fadvise DONTNEED`（amd64 原始系统调用）再读回；全局限速可动态修改；修改时间尽力保留并计数。（V06）
- [x] 1.8 运行时设置 `settings.json`（启用开关、限速、默认删除源文件），原子写入；状态接口；根目录自检接口。（V05、V06）
- [x] 1.9 认证、415/413/400、统一错误格式、健康接口最小字段、日志中不出现凭据；历史保留 30 天或 500 条。（V05、V06）
- [x] 1.10 `go vet`、`gofmt`、`go test -race -count=10` 全部通过，测试覆盖 V01–V06 列出的分支。

## 2. 套件（packaging/spk）

- [x] 2.1 包名改为 `twui-helper`，`arch="x86_64"`，版本 `1.0.0-0001`；`build.sh` 输出 SPK 与 SHA256。（V14）
- [x] 2.2 安装向导增加授权根字段（至少一项，绝对路径）；新增升级向导（留空表示保持不变）；`postinst` 和 `postupgrade` 只补齐缺失项，不覆盖现有配置。（V14）
- [x] 2.3 启停脚本：日志轮换；进程无法启动时，在日志中写明原因。卸载时删除私有数据。（V14）
- [x] 2.4 脚本测试：模拟 DSM 环境变量，覆盖安装、升级保留、特殊字符密码、启停与状态。（V14）

## 3. 安装器与登录入口模板

- [x] 3.1 `release/login-nginx.conf` 升级为 v2（D10）；v1 模板原样保存为识别资料，并在构建时内嵌。
- [x] 3.2 `release/installer/login-entry.sh`：识别 v1/v2；在同一事务内完成 v1→v2 升级与验证（网页 200、RPC 401、helper 健康路径 200 或 502）；回滚和 `--restore` 恢复事务前的版本。`install-login-entry.sh` 同步改用 v2。（V08）
- [x] 3.3 重新生成单文件安装器，确认 diff 只来自上述源文件。（V08）
- [x] 3.4 安装器测试与 NAS 模拟：v1→v2 升级、首次安装 v2、配置被篡改时拒绝、`nginx -t` 失败时回滚、`--restore`。（V08）
- [x] 3.5 `scripts/release.mjs`：发布附件加入 SPK 及其摘要，manifest 记录 helper 版本与 API 版本。
- [x] 3.6 `scripts/accept-nas.mjs`：增加只读 helper 探测，并报告结果分类。（V16）

## 4. lab 环境

- [x] 4.1 `lab/compose.yaml` 增加 profile `helper`：`tr415-helper`（开启认证）、`helper`（多阶段构建，非 root 且 uid 不同于 daemon）、`helper-nginx`（v2 模板加 `dist/`）。两个共享卷（普通卷与 tmpfs）挂载到相同的绝对路径。（V07）
- [x] 4.2 lab 脚本：生成小测试种子；对同一数据量分别执行后台迁移与原生移动，比较 RPC 延迟（判定标准：后台迁移最大值 < 2 s，原生对照出现明显阻塞）。（V07）

## 5. Web UI

- [x] 5.1 `services/helper.ts`：客户端、六种状态、超时、复用登录会话的 `Authorization`；配套单元测试。（V09）
- [x] 5.2 store：探测时机（登录、重连、60 s 复查、页面隐藏暂停）；活动作业与任务锁集合；轮询策略（2 s / 15 s / 停止）。（V09、V11）
- [x] 5.3 设置 → 额外设置 → 后台迁移分区（D11）。（V09）
- [x] 5.4 `ActionDialog` 移动流程：预检分组、不支持项的原生选项与阻塞警告、删除源文件选项、确认后先提交后台批次再执行原生项、预检失败时回退。（V10）
- [x] 5.5 迁移面板与入口（工具栏、状态栏徽标）：进度、阶段、取消、离线提示、终态原因。（V10、V11）
- [x] 5.6 任务锁：禁用删除、更改目录、重命名、校验、目录匹配，并标注“迁移中”。（V11）
- [x] 5.7 原生最小保护：`torrent-set-location` 批次首个结果未知即停止，报告三类结果；其他批量操作不变。（V12）
- [x] 5.8 i18n（中英文）、窄屏、明暗主题、键盘与焦点。（V13）
- [x] 5.9 单元测试与 e2e：mock 场景（六种状态、首项未知即停）和 helper profile 真实场景（成功、同盘、不支持、取消、服务离线、任务锁）。（V09–V13）

## 6. 回归集成

- [x] 6.1 `scripts/regress.mjs` 纳入 Go 测试、SPK 脚本测试、helper lab 与 e2e、安装器 v1→v2 测试，报告中增加对应字段。（V15）
- [x] 6.2 `npm run check`、`spec:validate`，以及 `openspec validate add-synology-relocation-helper --strict` 全部通过。

## 7. 文档与版本

- [x] 7.1 新增 `docs/helper.md`：安装、共享文件夹授权、配置、升级、卸载、残留暂存清理、排障，以及 NAS 验收清单。
- [x] 7.2 更新中英文 README、`docs/synology.md`、`docs/deployment.md`、`docs/integrated-installer.md`。
- [x] 7.3 `package.json` 版本改为 2.2.0（以 Q1 结论为准）。

## 8. 监督复核（Claude）

- [x] 8.1 每个阶段：审查 diff，确认范围未超出本设计和 Out of Scope；独立复跑该阶段的测试并记录结果。
- [x] 8.2 提交后执行 `npm run regress -- --version 2.2.0 --release`，审阅 `docs/validation-evidence/2.2.0/REPORT.md`；结束后停止 lab 容器。
- [x] 8.3 最终设计符合性检查：逐条对照 D1–D14 与各规格的 Scenario，列出偏差及处理结论。

## 9. 实机验收（用户）

- [x] 9.1 用户在 NAS 上安装新版安装器（v1→v2 自动升级）和 `twui-helper` SPK，授予共享文件夹权限。
- [x] 9.2 按 `docs/helper.md` 用测试种子完成一次后台迁移（含删除源文件），确认迁移期间 Web UI 可用；运行 `npm run accept:nas`（只读）。（2026-12-17 完成，`accept:nas` 17/17）
- [x] 9.3 记录证据到 `docs/validation-evidence/2.2.1/nas-acceptance.md`（2.2.0 仅为验收构建，证据合并记录在 2.2.1 下）。

## 10. 2.2.1：NAS 验收反馈（2026-12-17）

- [x] 10.1 增量刷盘：每 32 MiB `fdatasync` 并丢弃该段缓存，刷盘耗时计入限速；单元测试覆盖调用次数与错误路径。（V17）
- [x] 10.2 目标文件不执行 `chmod`，按目标目录继承权限（群晖 ACL）；单元测试证明没有 chmod。（V17）
- [x] 10.3 迁移面板把 mtime 警告显示为本地化说明，原文保留为提示。
- [x] 10.4 服务端：`acknowledged_at`、`state=attention`、`/relocations/{id}/ack`、`/relocations/clear`、`/relocations/batches` 分页、`/status.attention_jobs`；保留期 30 天 / 200 条，未确认异常作业不自动清理。（V18）
- [x] 10.5 前端：面板分区（进行中 / 需要处理 / 最近完成）、历史分页、确认与清除、入口按需显示、无活动作业时不轮询。（V19）
- [x] 10.6 SPK 版本 `1.0.0-0002`；Web UI 版本 2.2.1；文档与发行说明（Claude）。
- [x] 10.7 Claude 审查并复跑测试；`npm run regress -- --version 2.2.1 --release`。
- [x] 10.8 用户 NAS 验收：安装器 2.2.0→2.2.1、SPK 0001→0002 保留配置；往 USB 盘不限速迁移时 Transmission 最大响应 < 2 s；迁移后文件继承 ACL；NAS 重启后套件自启；只读 `accept:nas`。（V20）（2026-12-17 全部完成；重启自启在升级到 SPK 0003 后验证，见 `docs/validation-evidence/2.2.2/nas-acceptance.md`）


## 11. 运行期间日志轮转（SPK 1.0.0-0003）

- [x] 11.1 服务按大小轮转日志（10 MiB，保留一份 `.1`），写入前读取真实大小，轮转失败不丢日志；`-log-file`、`-log-max-bytes` 参数；单元测试含外部追加、改名失败与并发写入（agy）。
- [x] 11.2 启停脚本传入 `-log-file`，崩溃输出写入 `twui-helper.stderr.log`，启动失败只附本次新增输出；卸载清理新增文件；`test.sh` 增加运行期轮转场景（agy）。
- [x] 11.3 SPK 构建号 `1.0.0-0003`；更新 `docs/helper.md`、`helper/README.md`、设计 D9（Claude）。

## 归档约束

本变更的 `release-installation` 为 ADDED 增量，依赖基础规格。须待 `rebuild-transmission-web-ui` 与 `integrate-release-installer` 归档后才能归档。
