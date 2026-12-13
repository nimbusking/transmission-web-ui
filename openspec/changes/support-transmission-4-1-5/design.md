# Design

## Context

前端能力判断全部基于`rpc-version`（≥16准入、≥17用trackerList）和3.00/4.0.0–4.0.5版本前缀（`services/rpc.ts`、`domain/limits.ts`、`domain/tracker-edit.ts`、`SettingsDialog.vue`），不存在4.1.4专属分支。4.1.5与4.1.4均报告rpc-version 19，前端代码无需变化，仅需验证证据。

版本锁定点（`git grep`确认）：

| 位置 | 现状 | 处理 |
| --- | --- | --- |
| `release/synocommunity.sh:89` | `[ "$version" = 4.1.4-32 ] \|\| fail` | 改为白名单case |
| `release/synocommunity.sh:2`、`synology-check.sh:32` | 注释/提示写4.1.4-32 | 文案同步 |
| `release/install-login-entry.sh:55` | `grep '^version="4.1.4-32"'` | 白名单 |
| `release/install-transmission-web-ui.sh` | 由`scripts/build-installer.mjs`生成 | 只改源文件后重新生成，不手改 |
| `scripts/release.mjs:56,61` | manifest兼容列表/套件版本 | 增加4.1.5、4.1.5-33 |
| `lab/compose.yaml`、`lab/Dockerfile.synocommunity`、`lab/synocommunity-*` | 仅4.1.4 | 新增4.1.5 |
| `scripts/test-*.mjs` | 四版端口列表 | 增加4.1.5 |

`release/installer/login-entry.sh`与`main.sh`本身无版本门禁，登录入口端口与nginx逻辑不变。

## Decisions

**D1 精确白名单（用户确认）**：`synocommunity.sh`使用
```sh
case "$version" in 4.1.4-32|4.1.5-33) :;; *) fail 'Automatic XDG attachment is validated only for SynoCommunity 4.1.4-32 and 4.1.5-33';; esac
```
白名单只在该脚本定义一处；`install-login-entry.sh`独立使用同样两个值。不引入版本比较或范围匹配。

**D2 XDG注册记录兼容**：`.synocommunity-xdg`第4行记录接入时的套件版本，现有代码只校验第1–3行。保留该行为：4.1.4-32时接入、升级为4.1.5-33后的注册仍有效，热更新判断（`main.sh`第552行）不依赖第4行，不迁移、不改写旧注册。新接入时第4行写入当时实际版本。

**D3 供应方脚本一致性以证据记录**：inspect现已输出`service-setup`/`start-stop-status`的SHA256。实施时用spksrc提交`1d44e7abd1d4e8ffc44090b4a2f2d4e5b24309f6`的同名文件核对与4.1.4-32所用提交`5e012dab…`摘要一致，记录到`lab/synocommunity-sources.json`（新增4.1.5-33条目）；若不一致，停止并报告，不自行扩大适配。不在运行时强制比对摘要（保持现有行为，避免超出范围）。

**D4 XDG查找逻辑核对**：现有接入依赖daemon的XDG `public_html`查找顺序（docs/synology.md引用4.1.4 `libtransmission/platform.cc`）。实施时比对4.1.4（a6d907d）与4.1.5（004527f8）该文件；若查找顺序或环境变量有变化，停止并报告。

**D5 实验环境**：新增`tr415`（127.0.0.1:19087）及`tr415-auth`（127.0.0.1:19086，auth profile），镜像`twui-lab/transmission:4.1.5`，`SOURCE_COMMIT=004527f8d1e96dd853a041fa56a88f699201ed79`，沿用`lab/Dockerfile`和固定基础镜像；独立卷，不改动现有服务、端口和卷。SynoCommunity模拟改以4.1.5镜像为主，INFO版本可参数化以同时覆盖4.1.4-32→4.1.5-33升级。

**D6 不支持版本用例**：`test-synocommunity.mjs`现以`4.1.4-33`模拟未知版本；改为白名单外的`4.1.6-34`，断言inspect/attach拒绝且不改动链接。

**D7 版本号**：`package.json`升至2.1.8（关于页与诊断manifest反映新交付）；release归档版本同为2.1.8。此项待审批确认。

## Verification

1. `npm run check`（lint/typecheck/unit/build/size）全通过，`src/`除版本号外无diff。
2. 生成安装器后`npm run test:installer`、`test:installer:cwd`、`test:installer:login`、`test:login-entry`通过。
3. 实验环境五版：`test:rpc`、`test:controls`、`test:download`、`test:match`、`test:settings`在4.1.5上通过，原四版结果不退化。
4. `test:synocommunity`覆盖：4.1.5-33 inspect/attach/detach；4.1.4-32接入后升级4.1.5-33再热更新；4.1.6-34拒绝。
5. Docker浏览器e2e至少运行login、workspace、operations、settings、details及shared-compatibility针对4.1.5的路径（具体以实施时可用目标为准，跳过项须列出原因）。
6. 证据写入`docs/validation-evidence/transmission-4.1.5/`，区分Linux模拟与NAS实机。

## NAS实机门禁

- 实施前（G0）：用户执行只读核查命令，确认套件4.1.5-33运行、`.synocommunity-xdg`三行一致、`current`指向2.1.7、XDG链接存在、RPC端口为9093且需认证（绑定地址沿用原daemon设置，登录入口方案只改端口）、nginx登录入口受管且`nginx -t`通过。（2026-12-13更正：原稿“9093仅本机监听”与已有登录入口设计不符。）任一不符则先报告，不纳入本变更自行修复。
- 实施后（G5）：用户运行2.1.8安装器`--check`再正式安装（预期走热更新、不重启套件），验收关于页显示2.1.8/4.1.5/19、登录、列表、启停、详情；保留`--restore`回退路径。

## Risks

- 真实DSM套件升级行为（var/HOME保留、ACL）无法在本机复现 → 依赖NAS实机门禁。
- 4.1.5修复了“3.00升级时进度未迁移”等底层问题，不影响前端，但用户实际任务状态仅能实机观察。
