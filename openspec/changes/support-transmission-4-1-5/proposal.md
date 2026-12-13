# 适配SynoCommunity Transmission 4.1.5-33

## Why

用户已将群晖SynoCommunity Transmission套件由4.1.4-32升级为4.1.5-33。现有2.1.7前端在NAS上已能连接（“关于”显示Transmission 4.1.5、RPC版本19），但安装交付仍精确锁定4.1.4-32：整合安装器每次安装/升级都先执行`synocommunity.sh --inspect`，其版本门禁会拒绝4.1.5-33，导致此后无法再通过安装器升级、热更新或重新接入Web UI。

上游核对结论（2026-12-13）：
- Transmission 4.1.5（2026-12-08）为安全与缺陷修复版，发布说明未列出任何RPC方法/字段/状态值/握手/认证变化；4.1.5标签的rpc-spec最新记录仍为4.1.1（rpc_version 19、semver 6.0.1），与NAS实测RPC版本19一致。
- SynoCommunity 4.1.5-33（spksrc #7896，提交1d44e7a，2026-12-09）只修改上游版本、源码摘要、SPK_REV及CHANGELOG；`service-setup.sh`、服务账户、`--config-dir`、端口9091和Web资源路径均未变化。

## What Changes

- 安装器SynoCommunity准入由单一`4.1.4-32`改为精确白名单`4.1.4-32`、`4.1.5-33`；不放宽为版本范围，不推断其他版本。覆盖整合安装器内嵌的`synocommunity.sh`、提示文案`synology-check.sh`及独立旧入口`install-login-entry.sh`。
- 发布manifest的兼容声明增加4.1.5及4.1.5-33。
- 实验环境新增从官方4.1.5标签源码构建的daemon（普通及认证两例），保留3.00/4.0.0/4.0.6/4.1.4；RPC、控制、下载、匹配、设置脚本及SynoCommunity模拟纳入4.1.5。
- SynoCommunity模拟增加真实用户路径：4.1.4-32已接入→套件升级为4.1.5-33→新安装器热更新成功；“不支持版本”用例改用白名单外的版本号。
- 更新README（中英）、部署/群晖/安装器文档和规格中“支持版本”表述；界面版本号升为2.1.8（待审批确认）。
- NAS实机：实施前只读核查现有接入状态，实施后由用户执行安装并按清单验收。

## Out of Scope

- 不修改`src/`业务逻辑、RPC协议（继续使用4.1.x保留的旧兼容协议，不切换JSON-RPC 2.0/snake_case）、设置schema、UI交互与样式。
- 不跟进官方4.1.5 Web客户端修复（相对目录提示、错误原因、标签刷新）；本项目已直接显示服务端result文本，用户确认不增加前端拦截。
- 不改Docker安装路径、登录入口nginx配置、9091/9093端口方案及事务/恢复机制。
- 不删除4.1.4支持，不改变3.00/4.0.x行为，不声明支持4.1.6或5.x。

## Impact

影响`release/`安装脚本及其生成的单文件安装器、`scripts/release.mjs`、`lab/`实验镜像与compose、相关验证脚本、文档和`package.json`版本。前端产物仅版本号变化。真实DSM验收由用户在NAS执行，Linux模拟结果不替代实机证据。
