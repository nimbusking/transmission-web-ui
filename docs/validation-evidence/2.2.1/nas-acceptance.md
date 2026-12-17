# 2.2.1 NAS 实机验收记录

- 设备：Synology DS923+，DSM 7.4.1，内存 32 GB；SynoCommunity Transmission 4.1.5-33（约 1300 个任务）
- 存储：`/volume1`（btrfs，共享文件夹启用群晖 ACL）；`/volumeUSB1/usbshare1-2`（外接 USB，NTFS，ntfs-3g/fuseblk）
- 日期：2026-12-17
- 测试数据：1 GiB 伪随机文件 `twui-test-1g.bin` 及其种子，放在独立目录 `_twui_test`，未使用任何生产任务
- 迁移期间的响应测量：在 NAS 上每 0.2 s 调用一次 `session-get`，同时读取作业记录中的 `rpc_latency`

## 2.2.0 验收构建（SPK 1.0.0-0001）

| 项目                            | 结果             | 证据                                                                                                                                              |
| ------------------------------- | ---------------- | ------------------------------------------------------------------------------------------------------------------------------------------------- |
| 安装器登录入口 v1 → v2          | 通过             | `--check` 识别 v1 并提示同一事务升级；安装后网页 200、未认证 RPC 401 且无 `WWW-Authenticate`、`/transmission/helper/v1/health` 由 404 变为 502    |
| DSM 接受 `arch="x86_64"` 的 SPK | 通过             | 套件中心手动安装成功；health 200 且只返回 `service`、`version`、`api`                                                                             |
| 运行边界                        | 通过             | 进程用户 `twui-helper`（非 root）；`config.json` 为 600、属主套件用户；只监听 `127.0.0.1:9095`；未认证 `/status` 401，表单 POST 415               |
| 共享文件夹授权                  | 通过             | 授权前根目录为 denied，授权后为 ok；通过 SSH `-upgrade-config` 追加根目录后服务读到新列表                                                         |
| 跨盘迁移（btrfs ↔ USB）         | 通过，但发现问题 | 双向完成、源文件删除、无 `.twui-partial` 残留；**往 USB 不限速时 Transmission 卡顿 7241 ms**（两次复现）；限速 30 MiB/s 时最长 41 ms              |
| 迁移后的文件权限                | **发现问题**     | 迁回 btrfs 的文件为 “It's Linux mode”，不再继承共享文件夹 ACL（复制后的 `chmod` 所致）                                                            |
| 复制中取消                      | 通过             | 取消时已复制 60 MiB；作业 `cancelled`，目标无残留，源文件与任务状态不变                                                                           |
| 复制中停止套件后恢复            | 通过             | 连续停止、启动两次，每次记录 “interrupted by shutdown” 与 “staging discarded, restarting from queued”，最终 `done`；期间 Transmission 最长 533 ms |

## 2.2.1（SPK 1.0.0-0002）

| 项目                  | 结果             | 证据                                                                                                                                                                               |
| --------------------- | ---------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 安装器 2.2.0 → 2.2.1  | 通过             | 部署后 `diagnostics-manifest.json` 为 2.2.1 / `e673fcc`                                                                                                                            |
| SPK 0001 → 0002 升级  | 通过             | 升级向导留空；`config.json` 的 SHA256 升级前后一致（`39807fc5…`）；`settings.json`、作业记录、三个授权根目录均保留                                                                 |
| 不限速迁往 USB NTFS   | 通过             | Transmission 最长 **39 ms**（probe 105 次采样）；作业 `rpc_latency.max_ms` 21.4、`over_2s` 0；复制约 12.6 s（修复前约 11.1 s）                                                     |
| 迁回 btrfs 并检查 ACL | 通过             | 文件带 `+`；`synoacltool` 显示 `is_inherit`，继承 administrators、users、sc-transmission 等权限；Transmission 最长 263 ms；任务 100% 做种                                          |
| mtime 警告文案        | 通过             | NTFS 目标作业为 `done`，面板显示本地化说明                                                                                                                                         |
| 迁移面板与入口        | 通过（用户目视） | 三分区、最近完成折叠、历史记录、清除已完成；空闲时状态栏无徽标                                                                                                                     |
| `accept:nas`          | 通过             | 用户执行，17/17；1296 个已有任务只读核对，临时私有任务添加/启动/暂停/校验/删除后已清理，`session-get` 前后一致，越权写请求 0；旁路服务 1.0.0 API 兼容。详见 [REPORT.md](REPORT.md) |

## 后续补充

- NAS 重启后套件自动启动：2026-12-17 用户升级到 SPK `1.0.0-0003` 后重启 NAS，套件自动启动，见 [2.2.2 NAS 验收记录](../2.2.2/nas-acceptance.md)。
