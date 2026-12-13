# 统一回归验证

## Why
每次版本更新的验证目前靠人工拼接：十余条 npm 命令分散执行，版本列表散落在 compose 和 5 个测试脚本里，结果散落在 `artifacts/` 各处。浏览器里的基础操作（登录、启动、暂停、详情）在真实 daemon 上没有自动化，最后要用户在 NAS 上亲手点击验收。环境问题（数据盘、SELinux 标签、镜像拉取）也要到测试中途才暴露。

目标：版本更新时，本机用一条命令跑完全部回归并生成报告；NAS 安装后再用一条命令完成实机验收。用户只审核最终报告，不再手动点击。

## What Changes
- 新增统一入口：
  - `npm run regress`：本机全流程回归，按阶段执行并汇总报告；
  - `npm run regress -- --release`：对已提交代码打包，并对**发行包本身**回归；
  - `npm run accept:nas`：NAS 安装后的实机验收，含临时测试任务的启停操作。
- 新增环境预检 `npm run regress:preflight`，在开跑前发现 Docker、磁盘、SELinux、端口、镜像问题。
- 新增版本矩阵单一来源 `lab/regression-matrix.json`，现有协议回归脚本改为读取它。
- 新增真实 daemon 浏览器功能回归 `tests/regression/`，覆盖登录、添加、启动、暂停、校验、详情、限速、队列、删除、关于页、移动端入口。
- 上一发行版的基线安装器由入口从上一个 git tag 自动构建，NAS 复刻模拟的套件版本对改为从白名单读取。
- 每次生成 `docs/validation-evidence/<版本>/REPORT.md`，随提交入库。
- 新增能力规格 `regression-validation`。

## Out of Scope
- 不改 `src/` 业务代码，不改安装器行为。
- 不改版本准入策略：仍为精确白名单，每次适配仍走 openspec 并由用户审批。
- 不接入 CI / GitHub Actions；回归只在本机运行。
- 不自动在 NAS 上安装，不自动发布 GitHub Release；这两步仍由用户执行或确认。
- 不删除现有单项命令（`test:rpc` 等），它们仍可单独运行。
- 不删除 Transmission 3.00 支持；3.00 移出默认矩阵，保留可选。
- 不改 mock e2e 用例内容，只改由入口决定何时运行。

## Impact
- 新增：`scripts/regress.mjs`、`scripts/regress-preflight.mjs`、`scripts/accept-nas.mjs`、`scripts/regress-report.mjs`、`lab/regression-matrix.json`、`tests/regression/`、`playwright.regression.config.ts`。
- 修改：`scripts/test-{rpc,controls,download,match,settings}.mjs` 的版本列表改读矩阵；`lab/compose.yaml` 的 Web 目录可由环境变量指定；`tests/install/nas-simulation.py` 与 `scripts/test-login-installer.sh` 的基线和版本对参数化；`package.json` 增加命令。
- 文档：`docs/validation.md` 增加“统一回归”一节，说明版本更新标准流程。
