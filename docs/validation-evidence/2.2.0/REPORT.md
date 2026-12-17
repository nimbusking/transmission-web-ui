# 统一回归验证报告 v2.2.0

## 1. 抬头

| 项目           | 内容                                                                                                                                                                                                                                                                                                                                                                                                                |
| -------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 版本           | `2.2.0`                                                                                                                                                                                                                                                                                                                                                                                                             |
| Commit         | `2279791dfc84ec6934c0fa41d3b6cd39d803fa08`                                                                                                                                                                                                                                                                                                                                                                          |
| 构建 ID        | `2.2.0-2279791dfc84-4a16e9c5396dcf5a002e`                                                                                                                                                                                                                                                                                                                                                                           |
| 日期           | 2026-12-16T19:55:44.142Z                                                                                                                                                                                                                                                                                                                                                                                            |
| 回归矩阵       | default（4.0.0, 4.0.6, 4.1.4, 4.1.5）                                                                                                                                                                                                                                                                                                                                                                               |
| 浏览器选择     | chromium, firefox, webkit（mock e2e：运行）                                                                                                                                                                                                                                                                                                                                                                         |
| 浏览器选择原因 | 相对 2.1.8 命中界面或依赖改动（src/components/ActionDialog.vue、src/components/AddDialog.vue、src/components/DetailPane.vue、src/components/DirectoryListInput.vue、src/components/PathInput.vue、src/components/RelocationPanel.vue、src/components/SettingsDialog.vue、src/components/TorrentTable.vue、src/components/WorkflowDialog.vue、src/components/Workspace.vue 等共 24 项），运行三浏览器及全量 mock e2e |
| 包类型         | 发行包                                                                                                                                                                                                                                                                                                                                                                                                              |
| 总耗时         | 24m47.0s                                                                                                                                                                                                                                                                                                                                                                                                            |
| **总结论**     | **PASS**                                                                                                                                                                                                                                                                                                                                                                                                            |

## 2. 阶段总表

| 阶段   | 项目                 | 结果 | 重试 | 耗时    | 日志                                                          |
| ------ | -------------------- | ---- | ---- | ------- | ------------------------------------------------------------- |
| P      | preflight            | PASS | 0    | 290ms   | `artifacts/regression/2.2.0/logs/P-preflight.log`             |
| S0     | format:check         | PASS | 0    | 2.0s    | `artifacts/regression/2.2.0/logs/S0-format-check.log`         |
| S0     | lint                 | PASS | 0    | 1.9s    | `artifacts/regression/2.2.0/logs/S0-lint.log`                 |
| S0     | typecheck            | PASS | 0    | 3.4s    | `artifacts/regression/2.2.0/logs/S0-typecheck.log`            |
| S0     | test                 | PASS | 0    | 2.1s    | `artifacts/regression/2.2.0/logs/S0-test.log`                 |
| S0     | build                | PASS | 0    | 6.1s    | `artifacts/regression/2.2.0/logs/S0-build.log`                |
| S0     | check:size           | PASS | 0    | 98ms    | `artifacts/regression/2.2.0/logs/S0-check-size.log`           |
| S0     | spec:validate        | PASS | 0    | 168ms   | `artifacts/regression/2.2.0/logs/S0-spec-validate.log`        |
| S0     | test:installer       | PASS | 0    | 761ms   | `artifacts/regression/2.2.0/logs/S0-test-installer.log`       |
| S0     | helper:go            | PASS | 0    | 7.7s    | `artifacts/regression/2.2.0/logs/S0-helper-go.log`            |
| S0     | spk:test             | PASS | 0    | 12.6s   | `artifacts/regression/2.2.0/logs/S0-spk-test.log`             |
| S4     | package:nas          | PASS | 0    | 12.1s   | `artifacts/regression/2.2.0/logs/S4-package-nas.log`          |
| S4     | verify-package       | PASS | 0    | 24ms    | `artifacts/regression/2.2.0/logs/S4-verify-package.log`       |
| LAB    | lab:rebuild          | PASS | 0    | 50.5s   | `artifacts/regression/2.2.0/logs/LAB-lab-rebuild.log`         |
| HELPER | helper:lab           | PASS | 0    | 1m48.2s | `artifacts/regression/2.2.0/logs/HELPER-helper-lab.log`       |
| S1     | test:rpc             | PASS | 0    | 2.2s    | `artifacts/regression/2.2.0/logs/S1-test-rpc.log`             |
| S1     | test:controls        | PASS | 0    | 1.9s    | `artifacts/regression/2.2.0/logs/S1-test-controls.log`        |
| S1     | test:match           | PASS | 0    | 4.8s    | `artifacts/regression/2.2.0/logs/S1-test-match.log`           |
| S1     | test:settings        | PASS | 0    | 15.2s   | `artifacts/regression/2.2.0/logs/S1-test-settings.log`        |
| S1     | test:download        | PASS | 0    | 53.1s   | `artifacts/regression/2.2.0/logs/S1-test-download.log`        |
| S2     | browser:functional   | PASS | 0    | 8m3.2s  | `artifacts/regression/2.2.0/logs/S2-browser-functional.log`   |
| S2     | browser:mock-e2e     | PASS | 0    | 7m50.3s | `artifacts/regression/2.2.0/logs/S2-browser-mock-e2e.log`     |
| S3     | baseline:build       | PASS | 0    | 31ms    | `artifacts/regression/2.2.0/logs/S3-baseline-build.log`       |
| S3     | test:installer:cwd   | PASS | 0    | 3.6s    | `artifacts/regression/2.2.0/logs/S3-test-installer-cwd.log`   |
| S3     | test:synocommunity   | PASS | 0    | 35.4s   | `artifacts/regression/2.2.0/logs/S3-test-synocommunity.log`   |
| S3     | test:installer:login | PASS | 0    | 1m18.9s | `artifacts/regression/2.2.0/logs/S3-test-installer-login.log` |
| S3     | test:login-entry     | PASS | 0    | 1m11.1s | `artifacts/regression/2.2.0/logs/S3-test-login-entry.log`     |
| S3     | test:nas-simulation  | PASS | 0    | 44.1s   | `artifacts/regression/2.2.0/logs/S3-test-nas-simulation.log`  |

NAS 复刻模拟（`nas-simulation.json`）：PASS（7/7 子步骤通过；套件升级路径 `4.1.4-32` → `4.1.5-33`）。

## 3. 版本 × 用例矩阵

### 3.1 协议回归（S1）

| Transmission 版本 | rpc | controls | match | settings | download |
| ----------------- | --- | -------- | ----- | -------- | -------- |
| 4.0.0             | ✓   | ✓        | ✓     | ✓        | ✓        |
| 4.0.6             | ✓   | ✓        | ✓     | ✓        | ✓        |
| 4.1.4             | ✓   | ✓        | ✓     | ✓        | ✓        |
| 4.1.5             | ✓   | ✓        | ✓     | ✓        | ✓        |

### 3.2 浏览器功能回归（S2，R1–R14）

| Transmission 版本 | 浏览器   | R1     | R2  | R3  | R4  | R5  | R6  | R7  | R8  | R9  | R10 | R11 | R12 | R13 | R14 |
| ----------------- | -------- | ------ | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 4.0.0             | chromium | 不适用 | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   |
| 4.0.0             | firefox  | 不适用 | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   |
| 4.0.0             | webkit   | 不适用 | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   |
| 4.0.6             | chromium | ✓      | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   |
| 4.0.6             | firefox  | ✓      | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   |
| 4.0.6             | webkit   | ✓      | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   |
| 4.1.4             | chromium | ✓      | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   |
| 4.1.4             | firefox  | ✓      | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   |
| 4.1.4             | webkit   | ✓      | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   |
| 4.1.5             | chromium | ✓      | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   |
| 4.1.5             | firefox  | ✓      | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   |
| 4.1.5             | webkit   | ✓      | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   | ✓   |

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

| Transmission 版本 | 浏览器 | 用例    | 次数 |
| ----------------- | ------ | ------- | ---- |
| 4.0.0             | webkit | R7 详情 | 1    |
| 4.0.6             | webkit | R7 详情 | 1    |
| 4.1.4             | webkit | R7 详情 | 1    |
| 4.1.5             | webkit | R7 详情 | 1    |

## 6. 旁路服务

### 6.1 旁路服务测试概览

| 项目                                               | 结果 | 耗时    | 日志                                                    |
| -------------------------------------------------- | ---- | ------- | ------------------------------------------------------- |
| Go 单元测试与静态检查（`S0/helper:go`）            | PASS | 7.7s    | `artifacts/regression/2.2.0/logs/S0-helper-go.log`      |
| SPK 打包与生命周期脚本测试（`S0/spk:test`）        | PASS | 12.6s   | `artifacts/regression/2.2.0/logs/S0-spk-test.log`       |
| Helper Lab 集成与浏览器 E2E（`HELPER/helper:lab`） | PASS | 1m48.2s | `artifacts/regression/2.2.0/logs/HELPER-helper-lab.log` |

- `helper:lab` 子步骤：`lab:helper:up`=PASS，`test:helper:lab`=PASS，`test:e2e:helper`=PASS，`lab:helper:down`=PASS
- 套件元数据：`twui-helper` v1.0.0（API v1，x86_64，DSM 7.0-40000），产物 `twui-helper-1.0.0-0001-x86_64.spk`

### 6.2 Helper Lab 检查项（11 项）

- Helper 版本：twui-helper 1.0.0 (API v1) · 进程 UID/GID：daemon=0:0, helper=1500:1500
- 根目录文件系统：`/srv/twui-a` (ext2/3/4, ok=true)；`/srv/twui-b` (tmpfs, ok=true)
- 汇总：11 PASS / 0 FAIL / 1 INFO（共 12 项）

| #   | 检查项                                                             | 结果     | 详情                                                                                                            |
| --- | ------------------------------------------------------------------ | -------- | --------------------------------------------------------------------------------------------------------------- |
| 1   | 1. 模板路由：网页 /transmission/web/ 返回 200                      | **PASS** | status=200                                                                                                      |
| 2   | 1. 模板路由：未认证 RPC 返回 401 且无 WWW-Authenticate             | **PASS** | status=401, www-authenticate=null                                                                               |
| 3   | 1. 模板路由：helper /health 返回 200 且仅有 service/version/api    | **PASS** | status=200, body={"api":1,"service":"twui-helper","version":"1.0.0"}                                            |
| 4   | 1. 模板路由：未认证 helper /status 返回 401 且无 WWW-Authenticate  | **PASS** | status=401, www-authenticate=null                                                                               |
| 5   | 1. 环境就绪：非 root helper (uid 1500) 读写双卷就绪                | **PASS** | daemon=0:0, helper=1500:1500, roots=[{"path":"/srv/twui-a","status":"ok"},{"path":"/srv/twui-b","status":"ok"}] |
| 6   | 2. 后台迁移（V07）：双种子完成、校验通过且源文件已清理             | **PASS** | phases=HelperMulti:done,HelperSingle.bin:done, sourcesDeleted=true, targetsPresent=true                         |
| 7   | 2. 后台迁移（V07）：迁移期间 RPC 最大延迟 < 2 s                    | **PASS** | samples=93, errors=0, median=1ms, p95=1.5ms, max=1.6ms, total=18525ms                                           |
| 8   | 3. 原生对照：直接 move:true 延迟记录（仅记录数据，不判 FAIL）      | **INFO** | size=120MiB, moved=true, samples=1, errors=0, median=19.6ms, p95=19.6ms, max=19.6ms, total=34ms                 |
| 9   | 4. 同盘路由：目标 /srv/twui-a/sub 预检返回 native_same_fs          | **PASS** | status=200, route=native_same_fs, reason=none, readOnly=true                                                    |
| 10  | 5. 取消：作业变为 cancelled、无残留 .twui-partial 且种子保持原状   | **PASS** | cancelStatus=200, phase=cancelled, partials=[], dir=/srv/twui-a, status=6                                       |
| 11  | 6. 服务离线：停服期间 helper health 返回 502，网页 200 且 RPC 正常 | **PASS** | helperHealth=502, web=200, rpcVersion=4.1.5 (004527f8d1)                                                        |
| 12  | 6. 服务离线：重启 helper 后作业经对账完成                          | **PASS** | phase=done, restartEvent=true, dir=/srv/twui-b, percentDone=1                                                   |

### 6.3 RPC 延迟与原生对照数据

| 组别                    | 数据量与设置                                                             | 采样数 | 错误数 | Median (ms) | P95 (ms) | Max (ms) | 总耗时 (ms) | 判定                    |
| ----------------------- | ------------------------------------------------------------------------ | -----: | -----: | ----------: | -------: | -------: | ----------: | ----------------------- |
| 后台迁移（helper, V07） | 151 MiB（多文件 91 MiB + 单文件 60 MiB），`limit_mbps=30`，`verify=true` |     93 |      0 |           1 |      1.5 |      1.6 |       18525 | PASS (< 2000 ms)        |
| 原生移动（`move:true`） | 120 MiB 单文件至 tmpfs（`/srv/twui-b`）                                  |      1 |      0 |        19.6 |     19.6 |     19.6 |          34 | 仅记录数据（不判 FAIL） |

### 6.4 Helper 浏览器 E2E（`test:e2e:helper`）

- 汇总：5 PASS / 0 FAIL / 0 SKIP（共 5 项）

| 用例                                                                                                                      | 结果 | 耗时  |
| ------------------------------------------------------------------------------------------------------------------------- | ---- | ----- |
| Real helper lab end-to-end flows › background relocation succeeds and moves task to /srv/twui-b                           | ✓    | 8.6s  |
| Real helper lab end-to-end flows › same-fs target routes through native_same_fs                                           | ✓    | 2.0s  |
| Real helper lab end-to-end flows › unsupported incomplete item is skipped by default while eligible item relocates        | ✓    | 8.6s  |
| Real helper lab end-to-end flows › task lock disables destructive actions during copying and cancel stops the job cleanly | ✓    | 5.0s  |
| Real helper lab end-to-end flows › helper stops mid-copying, panel shows offline notice, and job completes after restart  | ✓    | 14.4s |

## 7. 包

- 包类型：**发行包**
- 安装器：`install-transmission-web-ui.sh` — SHA256 `232f1bf3bea654a46cf5f503716d8f530de8c0516bcd7ea1ec630a8f46e48c8e`
- 归档包：`transmission-web-ui-2.2.0.tar.gz` — SHA256 `0663ce745a8bde7019d1043d43cae13eb5c92048ee10f2a9c8130560b15912b5`
- 旁路服务 SPK：`twui-helper-1.0.0-0001-x86_64.spk`（twui-helper v1.0.0 / API v1 / x86_64） — SHA256 `6ead9a394b8424a1716d643cc03e0494c66bb064203a240f05e5561ad88a6881`
- 校验结果：`manifest.json` 版本 `2.2.0`，`diagnostics-manifest.json` commit `2279791dfc84ec6934c0fa41d3b6cd39d803fa08`

## 8. NAS 实机验收

待执行（npm run accept:nas）
