# Tasks

## 0. 门禁
- [x] 0.1 方案经用户审批（含D7版本号2.1.8），2026-12-13
- [x] 0.2 用户在NAS执行只读核查并回传结果，接入状态与设计“NAS实机门禁G0”一致（2026-12-13 DS923+：4.1.5-33运行；current→2.1.7；XDG注册前三行一致、第4行4.1.4-32；登录入口existing、nginx -t通过；9091 nginx 200/401，9093 daemon 401，rpc-bind-address 0.0.0.0为接入前既有设置。满足热更新条件。G0原稿“9093仅本机监听”有误，已在design更正）

## 1. 上游核对（不一致即停止并报告）
- [x] 1.1 比对spksrc 5e012dab与1d44e7ab的`service-setup.sh`、`start-stop-status`摘要：两文件SHA256完全一致（029477bc…/edd129b9…），记录到`lab/synocommunity-sources.json`
- [x] 1.2 比对Transmission a6d907d（tag 4.1.4）与004527f8（tag 4.1.5，ls-remote核实）的`libtransmission/platform.cc`：逐字节相同

## 2. 安装器
- [x] 2.1 `release/synocommunity.sh`版本门禁改为D1白名单，注释同步
- [x] 2.2 `release/synology-check.sh`提示文案同步
- [x] 2.3 `release/install-login-entry.sh`版本检查改为白名单
- [x] 2.4 `node scripts/build-installer.mjs`重新生成`release/install-transmission-web-ui.sh`，确认diff仅来自上述源文件（3行，sh -n通过；伪造INFO门禁测试：4.1.4-32/4.1.5-33通过门禁，4.1.6-34/4.1.4-33拒绝）
- [x] 2.5 `scripts/release.mjs` manifest兼容列表增加4.1.5与4.1.5-33

## 3. 实验环境与测试
- [x] 3.1 `lab/compose.yaml`新增tr415（19087）与tr415-auth（19086），不改现有服务（已实现，待Docker实跑）
- [x] 3.2 `test-rpc`、`test-controls`、`test-download`、`test-match`、`test-settings`纳入4.1.5（已实现，待Docker实跑；脚本内无其他按版本写死分支）
- [x] 3.3 SynoCommunity模拟：4.1.5-33 inspect/attach/detach；4.1.4-32接入→升级4.1.5-33→热更新；未知版本改为4.1.6-34（已实现：test-synocommunity.mjs、login-integrated.py、test-login-installer.sh、service-cwd.test.sh镜像tag；待Docker实跑）
- [x] 3.4 unit/e2e中仅描述性“4.1.4”文案如需同步再改，不改断言语义（核查后无需修改：e2e为模拟会话数据，不影响4.1.5适配）

## 4. 文档与版本
- [x] 4.1 `package.json`/lock版本2.1.8
- [x] 4.2 README.md、README.en.md、docs/synology.md、docs/deployment.md、docs/integrated-installer.md支持版本表述（README“已有回归记录”一句已在5.3实测后补4.1.5）
- [x] 4.3 `rebuild-transmission-web-ui`规格不改历史文本；本变更delta作为新口径。本变更MODIFIED依赖基础规格，须待`rebuild-transmission-web-ui`归档后才能归档（历史规格未改；归档顺序约束保留）

## 5. 验证
- [x] 5.1 `npm run check`（20文件/170用例，gzip 399.9KiB）、`spec:validate`及本变更validate通过；format:check仅2个HEAD既有fixture告警，非本变更引入
- [x] 5.2 安装器与登录入口测试套件（test:installer、test:installer:cwd、test:installer:login（2.1.7基线于4.1.4-32→4.1.5-33→2.1.8，零服务调用）、test:login-entry（三浏览器6/6）通过；login-entry首轮因新Docker数据目录拉取镜像超时，镜像就绪后重跑通过）
- [x] 5.3 五版实验daemon脚本测试与Docker浏览器针对性e2e（rpc/controls/match/settings五版通过；download按用户要求收敛4.0+通过；全量mock e2e按用户收敛要求未跑（src无变更），以真实浏览器冒烟替代：2.1.8登录真实4.1.5认证实例，关于页v2.1.8/4.1.5/RPC 19）
- [x] 5.4 `npm run package:nas -- --version 2.1.8`生成交付物并记录SHA256（见证据README；正式提交后需重新打包以使构建commit一致）
- [x] 5.5 证据归档`docs/validation-evidence/transmission-4.1.5/`（docs/validation-evidence/transmission-4.1.5/README.md与nas-simulation.json）
- [x] 5.6 监督复核：逐项对照本设计及Out of Scope，确认`src/`无业务变更（src无diff；范围外文件未改；白名单精确、无范围匹配；XDG注册格式与热更新判断未改；lint/unit/format/validate通过）
- [x] 5.8 NAS复刻安装模拟（用户2026-12-13要求，安装NAS前执行）：按G0实测复刻/volume1路径、无HOME进程环境、settings与登录入口；真实4.1.4→4.1.5二进制升级；2.1.7基线阻断复现、2.1.8热更新、回退与再升级；结果`docs/validation-evidence/transmission-4.1.5/nas-simulation.json`——通过（agy执行+监督独立复跑，步骤a–g全部通过）
- [x] 5.7 用户NAS实机安装验收（G5）（2026-12-13 DS923+，使用提交27740e0重新打包的安装器SHA256 073b2db1…25e2安装成功；用户确认关于页显示UI 2.1.8与Transmission 4.1.5，任务启停与详情查看正常）
