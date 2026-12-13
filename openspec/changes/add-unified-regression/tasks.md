# Tasks

## 0. 门禁
- [x] 0.1 方案经用户审批（2026-12-13）

## 1. 矩阵与预检
- [x] 1.1 新增 `lab/regression-matrix.json`（D2）（4.x默认，3.00可选）
- [x] 1.2 `scripts/test-{rpc,controls,download,match,settings}.mjs` 的版本列表改读矩阵，单独运行时行为不变（含 `--with-3.00` 等价参数）（scripts/lib/matrix.mjs；未设TWUI_MATRIX时含3.00，与原行为一致）
- [x] 1.3 `lab/compose.yaml` 的 Web 目录支持环境变量指定，默认仍为 `../dist`
- [x] 1.4 新增 `scripts/regress-preflight.mjs` 与 `npm run regress:preflight`（D6）（本机7/7通过）

## 2. 浏览器功能回归
- [x] 2.1 新增 `playwright.regression.config.ts`，在仓库已有 Playwright Docker 镜像中运行
- [x] 2.2 新增 `tests/regression/` 用例 R1–R14（D3），双重断言，用例结束必清理（三浏览器×4版本153通过/3跳过（4.0.0无认证实例，R1跳过）；独立复跑一致，无残留任务）
- [x] 2.3 浏览器自动选择（D4）（当前改动判定为仅Chromium）

## 3. 安装部署参数化
- [x] 3.1 基线安装器按上一 tag 自动构建与缓存（D5）（2.1.7基线可复现，SHA256 54759d1a…与此前一致，二次运行命中缓存）
- [x] 3.2 `test:installer:login`、`test:nas-simulation` 的套件版本对改读矩阵（nas-simulation.py断言91→91、login-integrated.py 32→32）

## 4. 入口与报告
- [x] 4.1 新增 `scripts/regress.mjs` 与 `npm run regress`，实现阶段编排、失败汇总、基础设施重试（D1、D7）（含基础设施重试与仅自测用失败注入；注入验证：其余步骤继续、FAIL、标注不得发布、未重试）
- [x] 4.2 `--release`：工作区干净检查、打包、解出发行包 Web 资源供 S2/S3 使用（未提交工作区拒绝且不删除文件）
- [x] 4.3 新增 `scripts/regress-report.mjs`，生成 REPORT.md（D9）

## 5. NAS 实机验收
- [x] 5.1 新增 `scripts/accept-nas.mjs` 与 `npm run accept:nas`（D8），含凭据隐藏输入、RPC 写请求拦截、设置前后比对、强制清理（复核时修正：port-test移出只读白名单）
- [x] 5.2 用 lab 认证实例模拟 NAS 运行 `accept:nas`，验证：拦截规则会拦下针对其他任务的写请求；中途失败也能清理；报告不含地址与任务名（复核发现1/3概率卡住并遗留临时任务；根因为搜索防抖清空勾选的测试竞态（有trace证据），已修复；新增宿主兜底清理与Ctrl-C清理、场景4超时兜底、场景1×5；独立复跑全部通过）

## 6. 验证与文档
- [x] 6.1 以 2.1.8 为对象完整运行 `npm run regress -- --version 2.1.8`，结果应与 2.1.8 已有人工验证一致，作为首份 REPORT.md 样例（2026-12-13独立运行PASS，24步通过、mock e2e按规则跳过，8m6s）
- [x] 6.2 `docs/validation.md` 增加“统一回归”与版本更新标准流程（D10）
- [x] 6.3 `src/` 与 `release/` 无改动；`openspec validate add-unified-regression --strict` 通过
- [x] 6.4 用户审阅首份报告；用户在 NAS 上运行一次 `accept:nas` 并确认结果（2026-12-13 DS923+，1298个已有任务：首次运行A3因按DOM行数比对虚拟滚动列表失败，修复并增加1300任务自测场景后重跑17/17 PASS，拦截0条、设置不变、临时任务已清理）
