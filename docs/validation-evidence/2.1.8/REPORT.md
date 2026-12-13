# 统一回归验证报告 v2.1.8

## 1. 抬头

| 项目 | 内容 |
| --- | --- |
| 版本 | `2.1.8` |
| Commit | `fdda17e59ea5da124d8753655eb45dcd982037e3` |
| 构建 ID | `2.1.8-fdda17e59ea5-ba2312f0aa00359848c1` |
| 日期 | 2026-12-13T16:26:41.650Z |
| 回归矩阵 | default（4.0.0, 4.0.6, 4.1.4, 4.1.5） |
| 浏览器选择 | chromium（mock e2e：不运行） |
| 浏览器选择原因 | 相对 2.1.7 未命中界面代码或依赖改动（共检查 67 个变更文件），仅运行 Chromium |
| 包类型 | 候选包 |
| 总耗时 | 8m6.0s |
| **总结论** | **PASS** |

> 当前为**候选包**自查结果（工作区可能含未提交改动），不得直接发布；正式发布请在提交后执行 `npm run regress -- --version 2.1.8 --release`。

## 2. 阶段总表

| 阶段 | 项目 | 结果 | 重试 | 耗时 | 日志 |
| --- | --- | --- | --- | --- | --- |
| P | preflight | PASS | 0 | 271ms | `artifacts/regression/2.1.8/logs/P-preflight.log` |
| S0 | format:check | PASS | 0 | 2.4s | `artifacts/regression/2.1.8/logs/S0-format-check.log` |
| S0 | lint | PASS | 0 | 2.2s | `artifacts/regression/2.1.8/logs/S0-lint.log` |
| S0 | typecheck | PASS | 0 | 4.1s | `artifacts/regression/2.1.8/logs/S0-typecheck.log` |
| S0 | test | PASS | 0 | 2.3s | `artifacts/regression/2.1.8/logs/S0-test.log` |
| S0 | build | PASS | 0 | 7.4s | `artifacts/regression/2.1.8/logs/S0-build.log` |
| S0 | check:size | PASS | 0 | 114ms | `artifacts/regression/2.1.8/logs/S0-check-size.log` |
| S0 | spec:validate | PASS | 0 | 185ms | `artifacts/regression/2.1.8/logs/S0-spec-validate.log` |
| S0 | test:installer | PASS | 0 | 629ms | `artifacts/regression/2.1.8/logs/S0-test-installer.log` |
| S4 | package:nas | PASS | 0 | 10.8s | `artifacts/regression/2.1.8/logs/S4-package-nas.log` |
| S4 | verify-package | PASS | 0 | 25ms | `artifacts/regression/2.1.8/logs/S4-verify-package.log` |
| LAB | lab:rebuild | PASS | 0 | 38.8s | `artifacts/regression/2.1.8/logs/LAB-lab-rebuild.log` |
| S1 | test:rpc | PASS | 0 | 2.2s | `artifacts/regression/2.1.8/logs/S1-test-rpc.log` |
| S1 | test:controls | PASS | 0 | 1.4s | `artifacts/regression/2.1.8/logs/S1-test-controls.log` |
| S1 | test:match | PASS | 0 | 5.1s | `artifacts/regression/2.1.8/logs/S1-test-match.log` |
| S1 | test:settings | PASS | 0 | 9.9s | `artifacts/regression/2.1.8/logs/S1-test-settings.log` |
| S1 | test:download | PASS | 0 | 52.3s | `artifacts/regression/2.1.8/logs/S1-test-download.log` |
| S2 | browser:functional | PASS | 0 | 2m38.5s | `artifacts/regression/2.1.8/logs/S2-browser-functional.log` |
| S2 | browser:mock-e2e | SKIP（相对 2.1.7 未命中界面代码或依赖改动（共检查 67 个变更文件），仅运行 Chromium） | 0 | 0ms | - |
| S3 | baseline:build | PASS | 0 | 32ms | `artifacts/regression/2.1.8/logs/S3-baseline-build.log` |
| S3 | test:installer:cwd | PASS | 0 | 2.3s | `artifacts/regression/2.1.8/logs/S3-test-installer-cwd.log` |
| S3 | test:synocommunity | PASS | 0 | 29.3s | `artifacts/regression/2.1.8/logs/S3-test-synocommunity.log` |
| S3 | test:installer:login | PASS | 0 | 53.1s | `artifacts/regression/2.1.8/logs/S3-test-installer-login.log` |
| S3 | test:login-entry | PASS | 0 | 1m0.3s | `artifacts/regression/2.1.8/logs/S3-test-login-entry.log` |
| S3 | test:nas-simulation | PASS | 0 | 30.4s | `artifacts/regression/2.1.8/logs/S3-test-nas-simulation.log` |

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
| 4.0.6 | chromium | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| 4.1.4 | chromium | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |
| 4.1.5 | chromium | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ | ✓ |

### 3.3 关于页截图（Chromium）

- Transmission 4.0.0：![Transmission 4.0.0 关于页](screenshots/about-4.0.0-chromium.png)
- Transmission 4.0.6：![Transmission 4.0.6 关于页](screenshots/about-4.0.6-chromium.png)
- Transmission 4.1.4：![Transmission 4.1.4 关于页](screenshots/about-4.1.4-chromium.png)
- Transmission 4.1.5：![Transmission 4.1.5 关于页](screenshots/about-4.1.5-chromium.png)

## 4. 失败详情

无失败项。

## 5. 未执行项、基础设施重试与运行观察

### 5.1 未执行项及原因

| 阶段 | 项目 | 原因 |
| --- | --- | --- |
| S2 | browser:mock-e2e | 相对 2.1.7 未命中界面代码或依赖改动（共检查 67 个变更文件），仅运行 Chromium |

### 5.2 基础设施重试记录

无基础设施重试。

### 5.3 浏览器 ResizeObserver 通知统计

`resize-observer-notifications` 附加记录：共 **0** 次。

## 6. 包

- 包类型：**候选包**
- 安装器：`install-transmission-web-ui.sh` — SHA256 `fa372238bfdb49f6059000d00874760b204a29fd55ec6112520b39d6bf642690`
- 归档包：`transmission-web-ui-2.1.8.tar.gz` — SHA256 `d6cca727f4e4892600447aa7fac97d205acabe70fcd27aa10640a1fb3ada634b`
- 校验结果：`manifest.json` 版本 `2.1.8`，`diagnostics-manifest.json` commit `fdda17e59ea5da124d8753655eb45dcd982037e3`
- 发布限制：当前为候选包，仅供自查，不得发布。

## 7. NAS 实机验收

- 验收结论：**PASS**
- 验收时间：2026-12-13T16:53:27.564Z ～ 2026-12-13T16:53:35.483Z
- 界面版本：`2.1.8`
- Transmission / RPC：4.1.5 (004527f8d1) / RPC 19
- 检查项通过情况：17 / 17 通过
- 拦截记录数：0 条
- 设置前后不变：是
- 临时任务清理结果：已清理（确认不存在）
- 目标已有任务数：1298

| 检查项 | 结果 | 说明 |
| --- | --- | --- |
| A0 RPC 基线读取 | PASS | 已连接 Transmission 4.1.5 (004527f8d1)（RPC 19），当前任务数 1298 |
| A1 登录页与登录成功 | PASS | 登录页可用，认证后成功进入工作区并显示已连接 |
| A2 关于页版本核对与截图 | PASS | UI 版本 v2.1.8、Transmission 4.1.5 (004527f8d1)、RPC 19 一致，已保存关于对话框截图 |
| A3 任务列表数量核对 | PASS | 界面标题与侧栏 All transfers 计数均与 RPC torrent-get 一致（共 1298 条，虚拟滚动当前渲染 14 行） |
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
