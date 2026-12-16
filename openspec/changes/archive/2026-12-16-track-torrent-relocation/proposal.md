# Proposal

**已终止开发，2026-12-16 归档。**

本提案记录原生迁移进度保护和可选 Go Helper 的历史设计。增强实现已撤回，相关规格未合入现行要求。2.1.9 保留可搜索的目录下拉框、手动输入和 Transmission 原生更改目录操作。

安装测试中，外接 NTFS 卷拒绝了禁止覆盖的重命名操作，也无法提供设计要求的私有暂存目录。独立服务还需要额外的登录凭据与目录授权。本方案已终止，取消相关开发、部署与验收任务。

## Why

用户将五个任务从内置存储转到 USB 盘时遇到连续超时，随后静态页面可用但 RPC 网关返回 504。原生流程需要在首个不确定结果后停止派发，跨盘大文件还需要一条能独立复制、持续显示字节进度并在关闭网页后继续运行的路径。

## What Changes

- 原计划在同一版本交付两种模式。未安装或在“设置 → 额外设置 → 后台迁移”中关闭 Helper 时，保留原有更改目录入口、手填和下拉、移动与仅定位、可选校验，并加入逐项回读和超时保护。
- 可选安装独立 Go 进程。用户主动启用后，它负责受权目录浏览、空间与冲突预检、文件复制、目标核验、调用 Transmission 重新定位及校验、恢复原运行意图和按授权清理源文件。
- 增加后台任务中心、真实复制字节进度、速率与剩余时间估计、限速、并发、暂停、恢复、取消、历史和重启核对。开关与任务授权分离，同一任务不得被两个执行方重复接管。
- 沿用离线单文件安装入口，普通安装无新依赖。增强组件独立校验、安装、停用和回退。核心面向通用 Linux，群晖、进程管理器及容器只做接入适配。

## Capabilities

### New Capabilities

- `torrent-relocation` — 原生更改目录的逐项推进、连接退化、只读核对、安全续行与可选校验。
- `relocation-mode` — 前端开关、执行方选择、受限目录浏览、独立任务中心与跨模式保护。
- `relocation-helper` — 独立后台执行、持久作业、文件与 RPC 安全、真实进度及复原。
- `helper-deployment` — 单文件离线交付、Linux 适配、授权隔离、升级、停用与卸载。

### Modified Capabilities

无。原方案曾计划扩展 [任务操作](../../rebuild-transmission-web-ui/specs/torrent-operations/spec.md)、[设置](../../rebuild-transmission-web-ui/specs/settings-migration/spec.md)、[同步](../../rebuild-transmission-web-ui/specs/torrent-synchronization/spec.md)、[连接](../../rebuild-transmission-web-ui/specs/rpc-connection/spec.md) 和 [单文件安装](../../integrate-release-installer/specs/release-installation/spec.md) 的约定。

## Impact

涉及 Vue 工作台、设置与认证、目录组件、原生调度、Go 可执行程序及本地 SQLite、受管入口与容器模板、构建发布、测试与文档。不修改 Transmission 内核，不要求 DSM、Docker 或 systemd 作为通用运行前提。增强服务新增本地文件权限与独立凭据，须经显式授权。旧版未知操作不会自动转为后台作业。

历史资料包括[设计总览](design.md)、[验收矩阵](verification.md)和[已取消的实施清单](tasks.md)。
