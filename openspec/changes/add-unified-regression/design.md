# 设计：统一回归验证

## 背景与现状
| 资产 | 现状 | 问题 |
| --- | --- | --- |
| 协议回归 `test:{rpc,controls,match,settings,download}` | 直连真实 daemon，覆盖 RPC 读写 | 版本列表在 5 个脚本里各写一份 |
| mock e2e `tests/e2e/`（约 50 个 spec） | `page.route` 模拟 RPC，覆盖界面逻辑 | 不碰真实 daemon；跑一次三浏览器耗时长 |
| 真实 daemon 浏览器 | 仅 `mobile-real`、`compare`、`runtime` 零散几项 | 没有覆盖登录→添加→启停→详情→删除的主路径 |
| 安装器 `test:installer*`、`test:synocommunity`、`test:nas-simulation`、`test:login-entry` | 完整 | 基线安装器、套件版本对要手工准备 |
| NAS 实机 | 用户手动点击 | 无记录、不可重复 |

## D1 两个入口、六个阶段
`npm run regress -- --version <x.y.z> [--release] [--browsers auto|chromium|all] [--with-3.00] [--keep-lab]`

| 阶段 | 内容 | 失败时 |
| --- | --- | --- |
| P 预检 | D6 | 立即停止，不启动任何容器 |
| S0 静态 | format:check、lint、typecheck、unit、build、check:size、spec:validate、`test:installer` | 停止（后续阶段无意义） |
| S4 打包 | 打包并校验 SHA256、manifest 版本与 commit；解出 `web/` 作为 lab 的 Web 目录 | 停止 |
| S1 协议 | 矩阵内每个版本跑 rpc/controls/match/settings/download | 继续，汇总 |
| S2 浏览器功能 | D3 真实 daemon 用例；`src/` 有改动时加跑全量 mock e2e（D4） | 继续，汇总 |
| S3 安装部署 | installer:cwd、synocommunity、installer:login、login-entry、nas-simulation（D5），候选安装器即 S4 的包 | 继续，汇总 |

S4 编号保留，但在 S0 之后立即执行：S1–S3 的被测对象就是这个包。总结论为 FAIL 时，报告标注该包**不得发布**。

S1–S3 不因单项失败中断，以便一次看到全部问题；任何一项失败，总结论即为 FAIL。

两种模式都对打出的包做回归，区别在于：
- 默认模式允许工作区有未提交改动，包标为“候选包”，仅供自查，不得发布；
- `--release` 模式要求工作区干净且 HEAD 即发布提交，包标为“发行包”。**被测的就是要发的那份文件**，不再出现“提交前候选包测一次、提交后正式包再测一次”。

`npm run accept:nas` 是 NAS 安装之后的独立入口，见 D8。

## D2 版本矩阵单一来源
`lab/regression-matrix.json`：
```json
{
  "daemons": [
    { "version": "3.00",  "port": 19091, "authPort": null,  "default": false },
    { "version": "4.0.0", "port": 19092, "authPort": null,  "default": true },
    { "version": "4.0.6", "port": 19093, "authPort": 19094, "default": true },
    { "version": "4.1.4", "port": 19095, "authPort": 19090, "default": true },
    { "version": "4.1.5", "port": 19087, "authPort": 19086, "default": true }
  ],
  "synocommunity": { "previous": "4.1.4-32", "current": "4.1.5-33" }
}
```
- 默认矩阵为 `default: true` 的版本；`--with-3.00` 加入 3.00。README 的 3.00 支持声明不变。
- 五个协议脚本只把“版本→端口”列表改为读取矩阵；按版本的预期值（如设置字段数）仍留在各脚本内。
- 以后新增 Transmission 版本：矩阵加一行、compose 加一个服务，共两处。

## D3 真实 daemon 浏览器功能用例
新目录 `tests/regression/`，配置 `playwright.regression.config.ts`。页面直接打开 lab daemon 提供的 `/transmission/web/`，与 NAS 上同源、同路径。矩阵中每个版本跑一遍。

| 编号 | 用例 | 断言 |
| --- | --- | --- |
| R1 | 登录（有认证实例的版本） | 错误密码给出提示且不进入；正确密码进入列表 |
| R2 | 列表加载 | 行数、各分类计数与 RPC `torrent-get` 一致 |
| R3 | 添加任务（不自动开始） | 行出现，状态“已暂停” |
| R4 | 启动 | RPC 状态变为下载或排队；侧栏计数随之变化 |
| R5 | 暂停 | RPC 状态为已停止；行进入“已暂停” |
| R6 | 重新校验（含二次确认） | 取消时不发请求；确认后进入校验并结束 |
| R7 | 详情 | 概要、文件、Tracker、Peers 标签可切换；文件名、大小与 RPC 一致；关闭后选中状态保持 |
| R8 | 限速 | 在界面设置下载限速，RPC 读回一致，再恢复 |
| R9 | 队列移动 | 移到顶部和底部，`queuePosition` 读回一致 |
| R10 | 设置对话框（只读） | 打开后下载目录、端口等与 `session-get` 一致；关闭不保存，不发 `session-set` |
| R11 | 删除并删除数据 | 行消失，RPC 中不再存在 |
| R12 | 关于 | UI 版本等于本次版本；Transmission 版本、RPC 版本与 `session-get` 一致 |
| R13 | 移动端入口 390×844 | 旧入口跳转保留查询参数；启动、暂停可用 |
| R14 | 全程 | 无页面错误、无外部域名请求 |

- 每条都做**双重断言**：界面显示正确，且通过 RPC 读回 daemon 的真实状态。
- 用例创建的任务名为 `twui-regress-<uuid>`，使用仓库已有的 `tests/fixtures/torrent.mjs`（私有种子，Tracker 指向本机不存在的端口，不产生外部流量）；每条用例结束必删，删除失败记为 FAIL。
- 每个版本保存关于页截图一张，写入报告。

## D4 浏览器选择
`--browsers auto`（默认）：取 `上一个发布 tag..HEAD` 加工作区改动的文件列表：
- 命中 `src/`、`index.html`、`public/`、`vite.config.*`，或 `package.json` 的依赖字段 → **Chromium、Firefox、WebKit** 跑 D3，并跑全量 mock e2e；
- 否则 → 只用 **Chromium** 跑 D3，不跑 mock e2e。

报告写明选择结果和原因。`--browsers all` / `chromium` 可强制指定。所有浏览器统一在仓库已有的 Playwright Docker 镜像中运行。

## D5 安装部署阶段参数化
- **基线安装器**：自动取当前版本之前最近的 tag（如 2.1.8 之前是 2.1.7），在 `.lab/baseline/<tag>/` 的临时 worktree 里构建，按 tag+commit 缓存，构建完删除 worktree。
- `test:installer:login`：初始套件版本取 `synocommunity.previous`，升级到 `current`。
- `test:nas-simulation`：套件版本对和 daemon 二进制对取自矩阵的 `previous`/`current`，不再写死 4.1.4/4.1.5。
- `test:login-entry`：首次拉取 Playwright 镜像由预检完成，不再因拉取超时失败。

## D6 环境预检
`npm run regress:preflight`，也是 `regress` 的第一步。只检查，不修改系统，不执行 sudo：

| 检查 | 失败时提示 |
| --- | --- |
| Docker 与 containerd 服务可用 | `systemctl status` 输出与 drop-in 中挂载 UUID 提示 |
| Docker 数据目录所在磁盘已挂载、剩余空间 ≥ 20 GB | 当前挂载与空间 |
| SELinux Enforcing 时，Docker 数据目录标签为 `container_var_lib_t` | 给出 `restorecon` 命令，由用户执行 |
| 矩阵端口与 4199、19086–19098 未被占用 | 占用进程 |
| lab 镜像与 Playwright 镜像存在，不存在则先构建或拉取（超时 20 分钟） | 网络或构建错误 |
| Node 版本、`openspec` 可用 | 版本要求 |

全部通过才开跑；lab 每次以**新卷**启动（`down -v` 后 `up`），避免上次残留影响结果。跑完默认 `lab:down`，`--keep-lab` 可保留。

## D7 判定与重试
- 断言失败一律不重试，直接记 FAIL。
- 仅基础设施类错误（镜像拉取超时、Docker 网络创建失败、容器启动超时）自动重试一次，重试写入报告。
- 没有“允许失败”的用例。未执行的项目必须在报告中列出并写明原因，不能静默跳过。

## D8 NAS 实机验收 `accept:nas`
用户安装后，在本机终端执行：
```
npm run accept:nas -- --url http://<NAS地址>:9091 --expect 2.1.9
```
运行时提示输入 Transmission 用户名和密码（不回显、不落盘、不写日志、不进报告）。在本机无头 Chromium 中执行：

**A. 只读检查**
- 登录页可用，登录成功；
- 关于页：UI 版本等于 `--expect`，Transmission 版本、RPC 版本与 `session-get` 一致；
- 任务列表行数与 RPC 一致；
- 打开一个已有任务的详情并切换标签（只读，不点任何操作按钮）；
- 打开设置对话框后关闭，不保存。

**B. 临时测试任务**
- 先确认 NAS 上不存在同 hash 的任务；
- 添加一个内容仅 45 字节的私有种子 `twui-accept-<uuid>`，添加后不启动，放在 daemon 默认下载目录；Tracker 指向 NAS 本机不存在的端口，私有标记禁用 DHT/PEX/LPD，不产生外部流量；
- 依次在界面上：启动 → 暂停 → 重新校验 → 打开详情切换各标签 → 删除并删除数据；每步都用 RPC 读回确认；
- 结束后确认该 hash 已不存在。

**安全约束**
- 浏览器的所有 RPC 请求经拦截检查：只允许读类方法，以及 `ids` 仅含临时任务的写类方法；其他写请求（包括任何 `session-set`）直接拦下并判 FAIL。**你已有的任务不会被任何写操作碰到。**
- 运行前后各取一次 `session-get`，比较设置是否完全一致。
- 无论成功失败都执行清理；清理失败时报告给出手工删除方法（任务名和 hash）。

**隐私**：仓库是公开的。报告只记录数量和通过与否，不记录 NAS 地址、你已有任务的名称；入库截图只有关于页。其余截图只留在 `artifacts/`。

输出 `artifacts/regression/<版本>/nas-acceptance.json`，并合并进 REPORT.md 的“NAS 实机验收”一节。

## D9 报告
`docs/validation-evidence/<版本>/REPORT.md`，由 `scripts/regress-report.mjs` 从各阶段 JSON 生成，内容固定为：
1. 抬头：版本、commit、构建 ID、日期、默认矩阵、浏览器选择及原因、**总结论 PASS / FAIL**；
2. 阶段总表：阶段、项目、结果、耗时；
3. 版本 × 用例矩阵（R1–R14 与协议回归），✓ / ✗ / 不适用；
4. 失败详情：日志摘录与 trace 路径；
5. 未执行项及原因、基础设施重试记录；
6. 发行包：安装器与归档的 SHA256（`--release` 时）；
7. NAS 实机验收（`accept:nas` 之后补入）。

入库：REPORT.md 与每个版本的关于页截图；原始 JSON、trace、日志留在 `artifacts/regression/<版本>/`（不入库）。

## D10 以后版本更新的标准流程
1. 上游核对、openspec 方案，用户审批（不变）。
2. 实施；开发中可随时运行 `npm run regress` 自查。
3. 提交后运行 `npm run regress -- --version <x.y.z> --release`：打包并对发行包回归，生成 REPORT.md。
4. **用户审核 REPORT.md。**
5. 用户在 NAS 安装，然后运行 `npm run accept:nas`。
6. 报告补入 NAS 验收结果并提交；经用户确认后发布 Release。

## 风险与取舍
- `accept:nas` 需要本机能访问 NAS 的 9091，并由用户输入密码，所以这一步要用户在自己的终端执行一条命令；我不保存、也看不到密码。
- 临时任务没有任何 peer，实际不会下载或写入数据；删除时仍选择“删除数据”，确保即使产生文件也会清掉。
- 不跑 mock e2e 的条件依赖 git 差异判断；判断错误时最多多跑，不会少跑（无法确定时按“有改动”处理）。
- 全流程耗时在首次实施后实测，记录在报告抬头，再据此决定是否调整默认矩阵。

## 实施中的修正（2026-12-13）
- 打包移到 S0 之后执行（见 D1），否则 S2、S3 无法以包为被测对象。
- `tests/fixtures/diagnostics/*.v1.json` 是真实导出的诊断原始数据，HEAD 上即不符合 Prettier 格式，且需按字节保留；加入 `.prettierignore`，不改文件内容。否则 S0 每次都会失败。
