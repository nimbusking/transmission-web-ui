# 群晖旁路服务与后台迁移

## Why

Transmission 在会话线程里同步执行 `torrent-set-location move:true`。跨文件系统移动时，它会逐字节复制完才返回，这期间 RPC、做种和定时器全部停摆。上游 [#2462](https://github.com/transmission/transmission/issues/2462)（nonblocking disk IO）自 2022 年起一直开放，没有实现，短期内不能指望修复。

用户把 5 个种子从 `/volume1` 迁往 USB 盘时，整个 Web UI 长时间不可用，弹窗里 5 项结果全部未知。2026-12-16 在 DS923+ 上完成的 PoC（分支 `poc/synology-helper`，`c27b567`，结果见 `docs/synology-helper-poc.md`）证实：

- 原生移动 5 GiB 到 NTFS（ntfs-3g）USB 盘：`session-get` 最长等待 **54.1 s**，整段阻塞。
- 同样 5 GiB 交给独立进程复制，再执行 `move:false` 切换：迁移期间 RPC **最大 280 ms**，种子只停止做种约 2–7 s。
- 以群晖套件形式安装、以非 root 套件用户运行、经同源 nginx 路由访问、借用 Transmission 账号认证、复制中途停止服务后重启自动恢复，均已实机验证可行。

用户的方向是：Web UI 只负责发起和展示；前端做不到、Transmission 又不能改的能力，统一沉淀到一个以群晖套件安装的旁路服务中。本变更交付这个服务的第一项能力“后台迁移”，并完成 Web UI 和安装器的适配。

## What Changes

- **新增旁路服务 `twui-helper`。** 用 Go 编写，只依赖标准库，只监听本机 `127.0.0.1:9095`，API 前缀为 `/transmission/helper/v1`。在 PoC 基础上补全：批量作业、预检与路由判定、取消、全局限速与开关、历史保留期、授权根不可用时不致启动失败、读回前尽量绕开页面缓存，以及最小化的健康信息。
- **新增 DSM 7 套件交付。** 提供 x86_64 SPK，作为独立的发布附件，由用户在套件中心手动安装。安装向导配置 RPC 账号和授权根目录；升级保留配置；卸载清理私有数据。目录授权仍由管理员在“共享文件夹”中授予套件用户。
- **登录入口 nginx 模板升级到 v2。** 新增 `/transmission/helper/` 同源路由。整合安装器识别 v1/v2 受管模板，在同一事务内把 v1 升级为 v2，失败时恢复 v1。没有安装旁路服务时，该路由返回 502，前端按“未安装”处理。
- **Web UI 适配。**
  - 连接后探测服务状态。
  - 设置页“额外设置”增加“后台迁移”分区。
  - “更改目录”勾选“移动文件”时，先由服务做只读预检，再把每项分到“后台迁移 / 同盘直接移动 / 不支持”三类，确认后一次提交。
  - 新增迁移面板，显示真实复制进度、速度、阶段和错误，可取消排队中或复制中的作业。
  - 迁移中的任务禁止删除、再次改目录、重命名和校验。
  - 原生移动增加最小保护：逐项提交，首个结果未知即停止派发剩余项。
- **验证体系。** 加入 Go 单元与竞态测试；lab 增加“真实 daemon + helper + v2 nginx”的跨文件系统环境；加入浏览器 e2e、安装器模板升级与回滚测试、统一回归报告字段、只读 NAS 验收探测，最后由用户完成 NAS 实机验收。

## 待用户确认的决定

| 编号 | 建议 | 说明 |
| --- | --- | --- |
| Q1 | Web UI 版本 2.2.0，旁路服务 1.0.0，API v1 | 新功能，升次版本号 |
| Q2 | 勾选“移动文件”时，后台迁移**默认在切换成功后删除源文件**，确认页可取消勾选 | 与原生“移动”的语义一致；删除前读回 SHA-256 并确认种子已指向新目录 |
| Q3 | 本变更同时包含原生移动的最小保护（逐项提交、首个结果未知即停止） | 未安装服务的用户也能受益，改动集中在移动工作流 |
| Q4 | SPK 作为独立发布附件手动安装，整合安装器不负责安装或卸载 SPK | 安装器只管理 nginx 路由，避免以 root 调用 `synopkg install` 扩大事务范围 |
| Q5 | 只发布并声明支持 x86_64 | DS923+ 已实测；arm64 未验证，不发布 |

## Out of Scope

- 不修改 Transmission 内核，不向上游提交补丁（以后可另立变更）。
- 不支持 Docker 部署、仅 XDG 接入而没有登录入口 nginx 的部署，以及非群晖 Linux。这些环境的前端会显示“后台迁移不可用”，原生行为保持不变。
- 不迁移未下载完成或只选择了部分文件的任务；不通过服务做同盘迁移（同盘交给原生瞬时改名）；不支持暂停与续传（只能取消，下次从头复制）。
- 不由安装器自动安装 SPK，不申请套件中心上架或签名，不发布 arm64。
- 服务除后台迁移外不提供其他能力，也不提供通用文件管理、任意命令执行或任意路径访问。
- 不修改已有的目录匹配、Tracker、限速等工作流。

## Impact

- 新增：`helper/`（Go 模块，由 PoC 演进）、`packaging/spk/`、`release/login-nginx.conf` v2，以及 v1 模板的识别资料。
- 修改：`release/installer/login-entry.sh` 及其生成的单文件安装器、`scripts/release.mjs`（附带 SPK 与摘要）、`scripts/regress.mjs`、`scripts/accept-nas.mjs`（只读探测）、`lab/`（helper 与 nginx 服务）。
- 前端：新增 helper 客户端、状态与面板组件；修改 `ActionDialog.vue`、`SettingsDialog.vue`、`stores/app.ts`、`services/batch.ts`、i18n 以及相关测试。
- 文档：中英文 README、`docs/synology.md`、`docs/deployment.md`、`docs/integrated-installer.md`，新增 `docs/helper.md`。
- 实施由 agy 完成，Claude 负责审查和独立复跑验证，NAS 实机验收由用户执行。详见[设计](design.md)和[任务](tasks.md)。
