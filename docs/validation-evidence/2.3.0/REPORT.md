# 统一回归验证报告 v2.3.0

## 1. 抬头

| 项目 | 内容 |
| --- | --- |
| 版本 | `2.3.0` |
| Commit | `740e8d70297c5f87a5990dbb8ab122c56b20c3b6` |
| 构建 ID | `2.3.0-740e8d70297c-be0f9d35b8f5d9d0a02c` |
| 日期 | 2026-12-18T18:07:55.243Z |
| 回归矩阵 | default（4.0.0, 4.0.6, 4.1.4, 4.1.5） |
| 浏览器选择 | chromium, firefox, webkit（mock e2e：运行） |
| 浏览器选择原因 | 已强制指定 mode=all，运行 Chromium/Firefox/WebKit 及全量 mock e2e |
| 包类型 | 候选包 |
| 总耗时 | 28m29.3s |
| **总结论** | **PASS** |

> 当前为**候选包**自查结果（工作区可能含未提交改动），不得直接发布；正式发布请在提交后执行 `npm run regress -- --version 2.3.0 --release`。

## 2. 阶段总表

| 阶段 | 项目 | 结果 | 重试 | 耗时 | 日志 |
| --- | --- | --- | --- | --- | --- |
| P | preflight | PASS | 0 | 332ms | `artifacts/regression/2.3.0/logs/P-preflight.log` |
| S0 | format:check | PASS | 0 | 2.7s | `artifacts/regression/2.3.0/logs/S0-format-check.log` |
| S0 | lint | PASS | 0 | 2.5s | `artifacts/regression/2.3.0/logs/S0-lint.log` |
| S0 | typecheck | PASS | 0 | 4.5s | `artifacts/regression/2.3.0/logs/S0-typecheck.log` |
| S0 | test | PASS | 0 | 2.4s | `artifacts/regression/2.3.0/logs/S0-test.log` |
| S0 | build | PASS | 0 | 7.8s | `artifacts/regression/2.3.0/logs/S0-build.log` |
| S0 | check:size | PASS | 0 | 103ms | `artifacts/regression/2.3.0/logs/S0-check-size.log` |
| S0 | spec:validate | PASS | 0 | 186ms | `artifacts/regression/2.3.0/logs/S0-spec-validate.log` |
| S0 | test:installer | PASS | 0 | 791ms | `artifacts/regression/2.3.0/logs/S0-test-installer.log` |
| S0 | helper:go | PASS | 0 | 1m15.6s | `artifacts/regression/2.3.0/logs/S0-helper-go.log` |
| S0 | spk:test | PASS | 0 | 24.5s | `artifacts/regression/2.3.0/logs/S0-spk-test.log` |
| S4 | package:nas | PASS | 0 | 18.4s | `artifacts/regression/2.3.0/logs/S4-package-nas.log` |
| S4 | verify-package | PASS | 0 | 27ms | `artifacts/regression/2.3.0/logs/S4-verify-package.log` |
| LAB | lab:rebuild | PASS | 0 | 59.4s | `artifacts/regression/2.3.0/logs/LAB-lab-rebuild.log` |
| HELPER | helper:lab | PASS | 0 | 1m46.0s | `artifacts/regression/2.3.0/logs/HELPER-helper-lab.log` |
| S1 | test:rpc | PASS | 0 | 2.3s | `artifacts/regression/2.3.0/logs/S1-test-rpc.log` |
| S1 | test:controls | PASS | 0 | 1.5s | `artifacts/regression/2.3.0/logs/S1-test-controls.log` |
| S1 | test:match | PASS | 0 | 4.9s | `artifacts/regression/2.3.0/logs/S1-test-match.log` |
| S1 | test:settings | PASS | 0 | 15.9s | `artifacts/regression/2.3.0/logs/S1-test-settings.log` |
| S1 | test:download | PASS | 0 | 53.5s | `artifacts/regression/2.3.0/logs/S1-test-download.log` |
| S2 | browser:functional | PASS | 0 | 8m17.0s | `artifacts/regression/2.3.0/logs/S2-browser-functional.log` |
| S2 | browser:mock-e2e | PASS | 0 | 8m10.5s | `artifacts/regression/2.3.0/logs/S2-browser-mock-e2e.log` |
| S3 | baseline:build | PASS | 0 | 16.1s | `artifacts/regression/2.3.0/logs/S3-baseline-build.log` |
| S3 | test:installer:cwd | PASS | 0 | 4.1s | `artifacts/regression/2.3.0/logs/S3-test-installer-cwd.log` |
| S3 | test:synocommunity | PASS | 0 | 55.1s | `artifacts/regression/2.3.0/logs/S3-test-synocommunity.log` |
| S3 | test:installer:login | PASS | 0 | 2m9.4s | `artifacts/regression/2.3.0/logs/S3-test-installer-login.log` |
| S3 | test:login-entry | PASS | 0 | 1m12.0s | `artifacts/regression/2.3.0/logs/S3-test-login-entry.log` |
| S3 | test:nas-simulation | PASS | 0 | 1m2.0s | `artifacts/regression/2.3.0/logs/S3-test-nas-simulation.log` |

NAS 复刻模拟（`nas-simulation.json`）：PASS（7/7 子步骤通过；套件升级路径 `4.1.4-32` → `4.1.5-33`）。

## 3. 版本 × 用例矩阵

### 3.1 协议回归（S1）

| Transmission 版本 | rpc | controls | match | settings | download |
| --- | --- | --- | --- | --- | --- |
| 4.0.0 | ✓ | ✓ | ✓ | ✓ | ✓ |
| 4.0.6 | ✓ | ✓ | ✓ | ✓ | ✓ |
| 4.1.4 | ✓ | ✓ | ✓ | ✓ | ✓ |
| 4.1.5 | ✓ | ✓ | ✓ | ✓ | ✓ |

### 3.2 浏览器功能回归（S2，R1–R14）

| Transmission 版本 | 浏览器 | R1 | R2 | R3 | R4 | R5 | R6 | R7 | R8 | R9 | R10 | R11 | R12 | R13 | R14 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 4.0.0 | chromium | 不适用 | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| 4.0.0 | firefox | 不适用 | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| 4.0.0 | webkit | 不适用 | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| 4.0.6 | chromium | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| 4.0.6 | firefox | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| 4.0.6 | webkit | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| 4.1.4 | chromium | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| 4.1.4 | firefox | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| 4.1.4 | webkit | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| 4.1.5 | chromium | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| 4.1.5 | firefox | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| 4.1.5 | webkit | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |

### 3.3 关于页截图（Chromium）

- Transmission 4.0.0：![Transmission 4.0.0 关于页](screenshots/about-4.0.0-chromium.png)
- Transmission 4.0.6：![Transmission 4.0.6 关于页](screenshots/about-4.0.6-chromium.png)
- Transmission 4.1.4：![Transmission 4.1.4 关于页](screenshots/about-4.1.4-chromium.png)
- Transmission 4.1.5：![Transmission 4.1.5 关于页](screenshots/about-4.1.5-chromium.png)

## 4. 失败详情

无失败项。

## 5. 未执行项、基础设施重试与运行观察

### 5.1 未执行项及原因

无未执行项。

### 5.2 基础设施重试记录

无基础设施重试。

### 5.3 浏览器 ResizeObserver 通知统计

`resize-observer-notifications` 附加记录：共 **4** 次（涉及 4 个用例）：

| Transmission 版本 | 浏览器 | 用例 | 次数 |
| --- | --- | --- | --- |
| 4.0.0 | webkit | R7 详情 | 1 |
| 4.0.6 | webkit | R7 详情 | 1 |
| 4.1.4 | webkit | R7 详情 | 1 |
| 4.1.5 | webkit | R7 详情 | 1 |

## 6. 旁路服务

### 6.1 旁路服务测试概览

| 项目 | 结果 | 耗时 | 日志 |
| --- | --- | --- | --- |
| Go 单元测试与静态检查（`S0/helper:go`） | PASS | 1m15.6s | `artifacts/regression/2.3.0/logs/S0-helper-go.log` |
| SPK 打包与生命周期脚本测试（`S0/spk:test`） | PASS | 24.5s | `artifacts/regression/2.3.0/logs/S0-spk-test.log` |
| Helper Lab 集成与浏览器 E2E（`HELPER/helper:lab`） | PASS | 1m46.0s | `artifacts/regression/2.3.0/logs/HELPER-helper-lab.log` |

- `helper:lab` 子步骤：`lab:helper:up`=PASS，`test:helper:lab`=PASS，`test:e2e:helper`=PASS，`lab:helper:down`=SKIPPED
- 套件元数据：`twui-helper` v1.1.0（API v1，x86_64，DSM 7.0-40000），产物 `twui-helper-1.1.0-0004-x86_64.spk`

### 6.2 Helper Lab 检查项（11 项）

- Helper 版本：twui-helper 1.1.0 (API v1) · 进程 UID/GID：daemon=0:0, helper=1500:1500
- 根目录文件系统：`/srv/twui-a` (ext2/3/4, ok=true)；`/srv/twui-b` (tmpfs, ok=true)
- 汇总：11 PASS / 0 FAIL / 1 INFO（共 12 项）

| # | 检查项 | 结果 | 详情 |
| --- | --- | --- | --- |
| 1 | 1. 模板路由：网页 /transmission/web/ 返回 200 | **PASS** | status=200 |
| 2 | 1. 模板路由：未认证 RPC 返回 401 且无 WWW-Authenticate | **PASS** | status=401, www-authenticate=null |
| 3 | 1. 模板路由：helper /health 返回 200 且仅有 service/version/api | **PASS** | status=200, body={"api":1,"service":"twui-helper","version":"1.1.0"} |
| 4 | 1. 模板路由：未认证 helper /status 返回 401 且无 WWW-Authenticate | **PASS** | status=401, www-authenticate=null |
| 5 | 1. 环境就绪：非 root helper (uid 1500) 读写双卷就绪 | **PASS** | daemon=0:0, helper=1500:1500, roots=[{"path":"/srv/twui-a","status":"ok"},{"path":"/srv/twui-b","status":"ok"}] |
| 6 | 2. 后台迁移（V07）：双种子完成、校验通过且源文件已清理 | **PASS** | phases=HelperMulti:done,HelperSingle.bin:done, sourcesDeleted=true, targetsPresent=true |
| 7 | 2. 后台迁移（V07）：迁移期间 RPC 最大延迟 < 2 s | **PASS** | samples=84, errors=0, median=1.1ms, p95=1.5ms, max=2ms, total=16765ms |
| 8 | 3. 原生对照：直接 move:true 延迟记录（仅记录数据，不判 FAIL） | **INFO** | size=120MiB, moved=true, samples=1, errors=0, median=12.4ms, p95=12.4ms, max=12.4ms, total=28ms |
| 9 | 4. 同盘路由：目标 /srv/twui-a/sub 预检返回 native_same_fs | **PASS** | status=200, route=native_same_fs, reason=none, readOnly=true |
| 10 | 5. 取消：作业变为 cancelled、无残留 .twui-partial 且种子保持原状 | **PASS** | cancelStatus=200, phase=cancelled, partials=[], dir=/srv/twui-a, status=6 |
| 11 | 6. 服务离线：停服期间 helper health 返回 502，网页 200 且 RPC 正常 | **PASS** | helperHealth=502, web=200, rpcVersion=4.1.5 (004527f8d1) |
| 12 | 6. 服务离线：重启 helper 后作业经对账完成 | **PASS** | phase=done, restartEvent=true, dir=/srv/twui-b, percentDone=1 |

### 6.3 RPC 延迟与原生对照数据

| 组别 | 数据量与设置 | 采样数 | 错误数 | Median (ms) | P95 (ms) | Max (ms) | 总耗时 (ms) | 判定 |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| 后台迁移（helper, V07） | 151 MiB（多文件 91 MiB + 单文件 60 MiB），`limit_mbps=30`，`verify=true` | 84 | 0 | 1.1 | 1.5 | 2 | 16765 | PASS (< 2000 ms) |
| 原生移动（`move:true`） | 120 MiB 单文件至 tmpfs（`/srv/twui-b`） | 1 | 0 | 12.4 | 12.4 | 12.4 | 28 | 仅记录数据（不判 FAIL） |

### 6.4 Helper 浏览器 E2E（`test:e2e:helper`）

- 汇总：5 PASS / 0 FAIL / 0 SKIP（共 5 项）

| 用例 | 结果 | 耗时 |
| --- | --- | --- |
| Real helper lab end-to-end flows › background relocation succeeds and moves task to /srv/twui-b | ✓ | 6.6s |
| Real helper lab end-to-end flows › same-fs target routes through native_same_fs | ✓ | 2.1s |
| Real helper lab end-to-end flows › unsupported incomplete item is skipped by default while eligible item relocates | ✓ | 8.7s |
| Real helper lab end-to-end flows › task lock disables destructive actions during copying and cancel stops the job cleanly | ✓ | 5.3s |
| Real helper lab end-to-end flows › helper stops mid-copying, panel shows offline notice, and job completes after restart | ✓ | 15.1s |

## 7. 包

- 包类型：**候选包**
- 安装器：`install-transmission-web-ui.sh` — SHA256 `8fd4ecfa1459a2339c6ba03c8df804c742c5d119b14671ca0c002519dbe09e6b`
- 归档包：`transmission-web-ui-2.3.0.tar.gz` — SHA256 `01d79032a0210ede49907dfa11813a85f8efc18990c0bcfc0eb0902221c37024`
- 旁路服务 SPK：`twui-helper-1.1.0-0004-x86_64.spk`（twui-helper v1.1.0 / API v1 / x86_64） — SHA256 `290f60139f3819fb2855f6ad7cf8d582b47a547c7c52b654899ef68ac8916132`
- 校验结果：`manifest.json` 版本 `2.3.0`，`diagnostics-manifest.json` commit `740e8d70297c5f87a5990dbb8ab122c56b20c3b6`
- 发布限制：当前为候选包，仅供自查，不得发布。

## 8. NAS 实机验收

> **说明**：本节来自本机 lab 模拟（`accept-nas-selftest`），非 NAS 实机。

- 验收结论：**PASS**
- 验收时间：2026-12-18T18:08:44.758Z ～ 2026-12-18T18:08:51.680Z
- 界面版本：`2.3.0`
- Transmission / RPC：4.1.5 (004527f8d1) / RPC 19
- 检查项通过情况：17 / 17 通过
- 拦截记录数：0 条
- 设置前后不变：是
- 临时任务清理结果：已清理（确认不存在）
- 目标已有任务数：2
- 旁路服务探测：[WARN] 旁路服务探测异常（HTTP 409）

| 检查项 | 结果 | 说明 |
| --- | --- | --- |
| A0 RPC 基线读取 | PASS | 已连接 Transmission 4.1.5 (004527f8d1)（RPC 19），当前任务数 2 |
| A1 登录页与登录成功 | PASS | 登录页可用，认证后成功进入工作区并显示已连接 |
| A2 关于页版本核对与截图 | PASS | UI 版本 v2.3.0、Transmission 4.1.5 (004527f8d1)、RPC 19 一致，已保存关于对话框截图 |
| A3 任务列表数量核对 | PASS | 界面标题与侧栏 All transfers 计数均与 RPC torrent-get 一致（共 2 条，虚拟滚动当前渲染 2 行） |
| A4 已有任务详情只读切换 | PASS | 已只读打开首条已有任务详情并切换全部 4 个标签，未触发任何操作按钮 |
| A5 设置对话框只读打开与关闭 | PASS | 设置对话框可正常打开并按 Esc 关闭，未保存设置 |
| B0 确认临时任务哈希不存在 | PASS | 目标上不存在该临时任务哈希 |
| B1 界面添加临时任务（不启动） | PASS | 已添加私有临时任务且初始为已暂停状态，RPC 读回一致 |
| B2 启动临时任务 | PASS | 临时任务启动成功（RPC status=4，界面状态一致） |
| B3 暂停临时任务 | PASS | 临时任务暂停成功（RPC status=0，界面显示 Paused） |
| B4 重新校验临时任务（确认对话框） | PASS | 重新校验确认对话框提交成功，校验完成并回到已暂停状态 |
| B5 临时任务详情与标签切换 | PASS | 已切换 Overview / Files / Servers / Peers 4 个标签并核对临时任务信息 |
| B6 界面删除临时任务并勾选删除数据 | PASS | 界面删除并勾选删除数据成功，RPC 确认临时任务已不存在 |
| 清理确认（临时任务已移除） | PASS | 已确认临时任务哈希不存在于目标 daemon |
| 设置不变（session-get 前后比对） | PASS | 前后 session-get 配置一致（已剔除易变字段：session-id, download-dir-free-space） |
| RPC 安全拦截（零违规写请求） | PASS | 全程未发现越权写请求或 session-set |
| 页面运行无未捕获异常 | PASS | 全程无 pageerror |

- 关于页截图：![NAS 关于页](screenshots/nas-about.png)
