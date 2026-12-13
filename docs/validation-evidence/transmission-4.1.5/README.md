# Transmission 4.1.5 / SynoCommunity 4.1.5-33 适配验证证据

变更：`openspec/changes/support-transmission-4-1-5`。日期 2026-12-13。本文件区分 **本机已执行**、**待执行（Docker）** 与 **NAS 实机**。

## 上游核对（已执行）
- `git ls-remote`：tag 4.1.4 = a6d907d9ea2313143af714d7830feb6c1b60b84c，tag 4.1.5 = 004527f8d1e96dd853a041fa56a88f699201ed79。
- `libtransmission/platform.cc`（Web资源/XDG查找）在两tag间逐字节相同。
- spksrc 5e012dab（4.1.4-32）与 1d44e7ab（4.1.5-33）：`start-stop-status` SHA256 029477bc5300a99e59a5224128d99846ef0c2bf9f828bc16a6bfd9cbea07d31f、`service-setup.sh` SHA256 edd129b9175ffc89d357309cc80bb2629118cd81ba68715066892a63b8c217a0，两提交一致。
- 上游4.1.5发布说明无RPC变更；用户NAS“关于”实测 Transmission 4.1.5、RPC版本19（与4.1.4相同）。

## 本机已执行（无需Docker）
| 检查 | 结果 |
| --- | --- |
| `npm run check`（lint/typecheck/unit/build/size） | 通过；20文件170用例；JS/CSS gzip 399.9 KiB ≤ 800 KiB |
| `openspec validate support-transmission-4-1-5 --strict`、`npm run spec:validate` | 通过 |
| `npm run format:check` | 仅`tests/fixtures/diagnostics/{pause-timeout,production-pause}.v1.json`告警，HEAD中同样存在，非本变更引入 |
| `npm run test:installer` | 回归、故障注入、归档规范化、内嵌辅助脚本字节一致均通过 |
| shell/py/mjs语法（`sh -n`、`py_compile`、`node --check`） | 通过 |
| 版本门禁行为（伪造INFO调用`synocommunity.sh --inspect`） | 4.1.4-32、4.1.5-33通过门禁（后续因无sc-transmission账户停止）；4.1.6-34、4.1.4-33在门禁拒绝；`install-login-entry.sh`正则同样仅接受两版本 |
| 生成安装器diff | 仅3行，均来自`synocommunity.sh`/`synology-check.sh` |
| `src/` diff | 无 |

## 交付物（`npm run package:nas -- --version 2.1.8`，本地未提交工作区，基于6d8db3e）
| 文件 | SHA256 |
| --- | --- |
| `artifacts/nas-2.1.8/install-transmission-web-ui.sh` | 0c923cba036e211b6a266e3d17d080e4ff4a2d5572ff050279370f96a591888d |
| `artifacts/nas-2.1.8/transmission-web-ui-2.1.8.tar.gz` | 3338d02e2a10a2dbc7792fd835b8381b48dc2e3a7c7ad94fbba1e59c692f2ab5 |
| 升级基线 `artifacts/baseline-2.1.7/install-transmission-web-ui.sh`（HEAD 6d8db3e worktree构建） | 54759d1a049da3e10e22210f4665eeb0801fc08c01cccb31c9e674898583c287 |

manifest：version/uiVersion 2.1.8，transmission `3.00,4.0.x,4.1.4,4.1.5`，synocommunity.versions `4.1.4-32,4.1.5-33`；web构建版本2.1.8。上表为提交前候选包（NAS复刻模拟所用）。正式发布包在本变更提交后以同一命令重新打包，其摘要见包旁`.sha256`文件，不回写本文件，以免再次提交改变发布commit。

## Docker实测（2026-12-13，本机Docker迁至新数据盘并按既有规则restorecon后执行）
| 检查 | 结果 |
| --- | --- |
| `npm run test:rpc` | 3.00/4.0.0/4.0.6/4.1.4/4.1.5普通实例全部passed；4.0.6/4.1.4/4.1.5认证实例401→Basic通过 |
| `npm run test:controls` | 五版passed |
| `npm run test:match` | 五版passed |
| `npm run test:settings` | 3.00:23、4.0.0:24、4.0.6:24、4.1.4:25、4.1.5:25字段保存/读回 |
| 下载回归（用户要求收敛至4.0+，使用`.lab/test-download-4x.mjs`临时副本，仅删除3.00一行，仓库脚本不变） | 4.0.0/4.0.6/4.1.4/4.1.5真实下载1 MiB，SHA256 b8c3c8bd…一致，passed |
| `npm run test:nas-simulation`（agy运行一次、监督方独立复跑一次，结果一致） | 步骤a–g全部通过，见`nas-simulation.json` |

NAS复刻模拟要点：/volume1/@appstore、@appdata、@apphome路径与无HOME进程环境按G0复刻；真实4.1.4→4.1.5二进制切换后3个任务、rpc-port 9093、认证、XDG与登录入口保留；2.1.7安装器在4.1.5-33下`--check`被拒（复现阻断）；2.1.8 `--check`通过并热更新：daemon PID 2031与进程启动时间不变、synopkg零调用，current→2.1.8、previous→2.1.7，52个静态资源经9091 HTTP SHA256全匹配，经9091认证RPC为4.1.5/rpc 19；`--restore`回2.1.7与再升2.1.8同样零重启。日志与证据中测试密码出现0次。
差异：非DSM内核/BusyBox工具集；套件升级以INFO+二进制切换模拟，不含DSM Package Center解包/钩子/ACL；网络隔离、仅3个小任务。上述仍由G5实机验收覆盖。

## 其余Docker实测
| 检查 | 结果 |
| --- | --- |
| `npm run test:synocommunity` | 通过：4.1.5-33 inspect/attach/detach、升级/回滚、4.1.4-32仍被接受、4.1.6-34拒绝、恢复原UI后RPC握手正常 |
| `npm run test:installer:cwd` | 通过 |
| `TWUI_TEST_BASELINE_INSTALLER=…/baseline-2.1.7 TWUI_TEST_INITIAL_PACKAGE_VERSION=4.1.4-32 npm run test:installer:login` | 通过：升级/恢复零服务调用 |
| `npm run test:login-entry` | 通过（chromium/firefox/webkit 6/6，真实4.1.4网关）；首轮因新Docker数据目录拉取Playwright镜像超时，重跑通过 |
| 真实浏览器冒烟（`.lab/smoke`临时脚本，不入库） | 通过：2.1.8预览经代理连接lab 4.1.5认证实例，登录→列表→关于页显示v2.1.8、4.1.5 (004527f8d1)、RPC 19 |
| 全量mock e2e | 未执行：用户要求回归收敛，且`src/`无变更 |

## NAS实机（用户执行）
- G0只读核查（2026-12-13，DS923+）：通过。套件4.1.5-33运行；daemon `/volume1/@appstore/transmission/bin/transmission-daemon --config-dir /volume1/@appdata/transmission`，无HOME/XDG/Web覆盖环境；`current`→`releases/2.1.7/web`，`previous`→2.1.6；`.synocommunity-xdg`前三行与`/volume1/@apphome/transmission/.local/share/transmission/public_html`→prefix/current一致，第4行4.1.4-32；登录入口受管、web→releases版本目录、`nginx -t`通过；9091(nginx) web 200 / rpc 401，9093(daemon) 401，rpc-port 9093、认证开启、rpc-bind-address 0.0.0.0（既有设置）。结论：满足2.1.8热更新条件（package-hot-update=1，login existing）。
- G5安装验收（2026-12-13，DS923+）：使用提交27740e0重新打包的`install-transmission-web-ui.sh`（SHA256 073b2db19e7c9c34b786a5687195d9151c75f042354e6372d13e8f84fa0025e2）安装成功；用户确认关于页显示UI 2.1.8、Transmission 4.1.5，任务启停与详情查看正常。该正式包在本机NAS复刻模拟中步骤a–g全部通过。
