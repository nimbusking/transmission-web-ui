# 群晖旁路服务（Helper 套件）PoC 验证清单

日期：2026-12-16　状态：已在 DS923+ 实机执行，结论为路线可行（P2 开机自启未测）　目标设备：DS923+（SynoCommunity Transmission 4.1.5-33）

## 目的

验证“以群晖套件形式安装的独立旁路服务负责跨盘复制，Transmission 只做 `set-location move:false`”这条路线在实机上是否成立。PoC 只回答可行性，不产出正式功能、不改 Web UI、不进入发布。

背景：Transmission 的 `set-location move:true` 在会话线程里同步复制文件，跨盘期间 daemon 整体停摆（上游 [#2462](https://github.com/transmission/transmission/issues/2462) 至今未解决）。上一版 Helper 设计已归档于 `openspec/changes/archive/2026-12-16-track-torrent-relocation/`，失败原因为 NTFS 不支持禁止覆盖的重命名、无法提供私有暂存目录、额外凭据与目录授权负担。本 PoC 针对这三点做简化验证。

## 安全约束

- **不触碰现有任务和设置。** 只使用 PoC 专门生成的测试种子和测试目录，不对已有的约 1300 个任务发出任何写请求。
- 测试目录固定为 `/volume1/video/_trhelper_poc/` 与 `/volumeUSB1/usbshare1-2/_trhelper_poc/`，PoC 服务只接受这两个根目录下的路径。
- 修改现有 9091 登录入口前先备份配置，或改用独立测试端口，验证结束恢复原状。
- PoC 服务只暴露固定接口（健康检查、认证探测、单个迁移作业），不提供任意命令或任意路径操作。

## PoC 产物

| 产物 | 内容 |
| --- | --- |
| `helper/`（临时分支） | Go 静态二进制，linux/amd64；必要时补 arm64 |
| `packaging/spk/` | `INFO`、`package.tgz`、`scripts/start-stop-status` 等、`conf/privilege`（以套件用户运行） |
| 测试数据 | 合成文件：单文件 2 GiB 一个、多文件目录（若干小文件 + 1 GiB）一个，及对应 `.torrent`（私有、无 tracker） |
| 证据记录 | 本文件末尾“结果记录”表，附关键命令输出 |

## 验证项

每项写明通过标准。标注 **【否决】** 的项目失败即判定本路线不可行，或需要重新设计。

### P0 环境记录

- [ ] DSM 版本、CPU 架构（`uname -m`）、Transmission 套件版本与运行用户（预期 `sc-transmission`）。
- [ ] USB 盘文件系统与挂载方式（`mount | grep volumeUSB1`：ntfs3 / ntfs-3g(FUSE) / exfat / ext4）。
- [ ] 源与目标共享文件夹当前的权限设置截图。

通过标准：信息齐全，作为后续结果的前提记录。

### P1 套件打包与安装

- [ ] 最小 SPK 通过“套件中心 → 手动安装”成功安装，记录未签名警告的形式。
- [ ] 套件中心显示运行中，“停止/启动”按钮有效。
- [ ] 进程以套件专用的非 root 用户运行（`ps -o user,pid,cmd`）。

通过标准：无需 SSH 即可完成安装和启停。**【否决】** 无法安装，或 DSM 7 强制要求签名。

### P2 生命周期

- [ ] NAS 重启后服务自动运行。
- [ ] `kill -9` 进程后观察 DSM 是否自动拉起；不拉起则记录，正式版需自带保活或接受该行为。
- [ ] 套件升级（同名、更高版本号的 SPK）后，数据目录与配置保留。
- [ ] 卸载后二进制和进程清除，并记录数据目录的去留选项。

通过标准：开机自启、升级、卸载均符合预期。

### P3 目录权限与文件系统行为 **【否决】**

在“控制面板 → 共享文件夹”中给套件用户授予 `video` 和 `usbshare1-2` 的读写权限后，由 PoC 服务在两个测试根目录内执行：

- [ ] 创建目录、写入文件、读取、删除。
- [ ] `O_CREAT|O_EXCL` 创建同名文件被拒绝。
- [ ] 普通 `rename` 到已存在的目标名时的行为（覆盖 / 报错），记录结果。
- [ ] 设置文件修改时间（`utimes`）是否生效。
- [ ] `copy_file_range` / `sendfile` 跨卷是否可用，不可用时回退到读写循环。

通过标准：USB 目标目录可写，`O_EXCL` 有效。任一写操作被拒且无法通过授权解决，则判定路线不可行。

### P4 文件归属与 Transmission 可访问性

- [ ] 记录服务复制出的文件属主和 ACL（`ls -l`、`synoacltool -get`；NTFS 盘记录挂载属主）。
- [ ] 以 `sc-transmission` 身份能读取这些文件（`sudo -u sc-transmission head -c 1M <file>`）。
- [ ] 以 `sc-transmission` 身份能重命名和删除这些文件（以后在 UI 中删除任务并删除数据时需要）。

通过标准：读必须成功；写失败时记录，并评估能否靠 ACL 继承或组权限解决。

### P5 前端可达路径

- [ ] 新增独立的测试 nginx 配置（9097 端口），复用同一份静态页面和 RPC，并增加 `location /transmission/helper/`。**不修改** 9091 的受管配置：安装器卸载时会逐字节比对该文件。
- [ ] 在浏览器 9097 页面的开发者工具中，同源 `fetch('/transmission/helper/v1/health')` 返回 200。
- [ ] 停止套件后，该路径返回 502/504，且 `/transmission/web/` 和 `/transmission/rpc` 完全不受影响。
- [ ] 备选：DSM 自带反向代理能否达到同样效果（仅记录，不作为主路径）。

通过标准：同源可达，Helper 停止不影响现有 UI 和 RPC。

### P6 用户认证（复用 Transmission 凭据）

- [ ] 前端携带 RPC Basic 认证请求 Helper，Helper 用这组凭据调用 Transmission `session-get` 验证（处理 409 会话 ID）：正确返回 200，错误返回 401。
- [ ] Helper 不落盘、不记录用户凭据（检查日志与数据目录）。

通过标准：无需第二套账号即可完成授权。

### P7 服务自用的 RPC 凭据

- [ ] 首次配置写入 RPC 地址（`127.0.0.1:9093`）和账号，配置文件权限为 600、属主为套件用户。
- [ ] 不依赖浏览器在线，Helper 能独立调用 `torrent-get`、`torrent-stop`、`torrent-set-location`、`torrent-start`、`torrent-verify`。
- [ ] 只允许上述白名单方法，其他方法直接拒绝。

通过标准：关闭网页后 Helper 仍能完成切换。

### P8 端到端迁移（仅测试种子）**【否决】**

准备：用合成文件生成测试种子，添加到 Transmission，下载目录设为 `/volume1/video/_trhelper_poc/src`，校验后进入做种状态。

流程：
1. 预检：源文件齐全；目标不存在同名项；目标剩余空间足够。
2. 复制到 `/volumeUSB1/usbshare1-2/_trhelper_poc/dst/<name>.partial`，记录字节进度。
3. 比对大小和 SHA-256，然后去掉 `.partial` 后缀，并保留原修改时间。
4. `torrent-stop` → `torrent-set-location {move:false}` → 读回 `downloadDir` → `torrent-start`。
5. 确认状态回到做种、`error == 0`；可选执行一次 `torrent-verify`，结果应为 100%。
6. 删除源文件。

验证与度量：
- [ ] 单文件和多文件两种种子都跑通。
- [ ] **复制期间 Transmission 的 RPC 响应**：每秒调用一次 `session-get`，记录最大和 P95 延迟。
- [ ] **对照组**：同一测试种子用原生 `move:true` 迁移一次，记录同样的延迟（预期出现长时间无响应）。
- [ ] 复制吞吐量，以及种子停止做种的时长（第 4 步）。
- [ ] 复制期间 Web UI 正常可用，其他任务正常做种。

通过标准：复制期间 RPC 最大延迟在秒级（建议阈值 < 2 s），对照组明显阻塞；停机时长在秒级；迁移后种子正常做种。

### P9 中断与恢复

- [ ] 复制中途停止套件：源文件完好，目标只留下 `.partial`，种子仍在源目录正常做种，没有发出任何 RPC 写入。
- [ ] 重启后 Helper 能识别未完成的作业（重新开始或续传均可，记录行为），不重复执行已完成的步骤。
- [ ] 第 4 步中途中断（例如已停止种子但尚未改目录）：重启后能根据记录与读回结果判断当前处于哪一步，并安全收尾。

通过标准：任何中断点都不会丢失数据，也不会让种子指向不完整的数据。

### P10 资源占用

- [ ] 空闲时的内存和 CPU。
- [ ] 复制期间的 CPU、IO 等待（`top` / 资源监控），以及 DSM 本身的响应情况。

通过标准：空闲内存 < 30 MB，复制不影响 DSM 正常使用。

### P11 清理

- [ ] 删除测试种子和测试目录。
- [ ] 删除 9097 测试 nginx 配置并重载，卸载 PoC 套件，删除 `~/.trh-netrc`。
- [ ] 复查现有任务数量和设置未变化（运行只读的 `npm run accept:nas`）。

## 判定

- P3、P8 任一否决项失败：路线不可行，回到 A+C 止损方案。
- P4、P5、P6 失败：记录替代方案，评估后再决定是否继续。
- 全部通过：编写正式 openspec 提案（范围：迁移能力 + 套件打包 + Web UI 适配），不扩展其他能力。

## 结果记录

| 项 | 结果 | 关键数据 / 备注 |
| --- | --- | --- |
| P0 | 完成 | DSM 7.4.1-90080，x86_64；USB 盘为 `fuseblk.ntfs`（ntfs-3g，FUSE），挂载参数 `user_id=0,group_id=0,default_permissions,allow_other`；Transmission 以 `sc-transmission`（`ps` 输出截断为 `sc-tran+`）运行，程序在 `/volume1/@appstore/transmission/bin/`，配置在 `/volume1/@appdata/transmission`；`transmission-create` 可用 |
| P1 | 通过 | 未签名、`noarch` 的 SPK 在 DSM 7.4.1 可以手动安装；套件以 `trhelper-poc`（uid 101503，组 `synopkgs`）运行，不是 root；`config.json` 权限 600。首次启动因没有目录权限失败，符合预期，授权后启动正常 |
| P2 | 部分通过 | 0001→0002 手动升级：`config.json` 未改动（时间戳不变），目录授权保留，服务自动以新版本启动。开机自启与 `kill -9` 待测 |
| P3 | 通过（有一项需处理） | btrfs 与 USB（`fuseblk`/ntfs-3g）均可读写、改名目录，`O_EXCL` 都会拒绝同名；两者的 `rename` 都会静默覆盖已有目标；跨盘 `copy_file_range` 返回 EXDEV，改用读写循环；USB 上的文件显示为 uid 1024、gid 100、0777。**USB 上 `utimes` 返回 EPERM**（套件用户不是文件属主），0.0.1-0002 起不再保留修改时间也不会失败，只记警告：Transmission 重启后会对这些文件的分块按需补校验 |
| P4 | 通过 | 套件复制到 USB 的文件显示为 `admin`（uid 1024）/`users`、0777；Transmission 从新位置把 A 完整校验通过（可读）；以 `sc-transmission` 身份在目标目录新建、改名、删除文件和目录，以及以写入方式打开 Helper 复制的文件，均成功 |
| P5 | 通过 | 独立测试入口 9097（未改动 9091 受管配置）：从局域网访问网页 200、`/transmission/helper/v1/health` 200、无凭据访问 helper 与 RPC 均 401、其他路径 404；带凭据经 9097 调用 helper 返回 200，说明 nginx 原样转发了 Authorization；停止套件后 helper 路径立即返回 502，9097 与 9091 的网页和 RPC 不受影响 |
| P6 | 通过 | NAS 上通过 netrc 带 Transmission 账号调用 Helper，全部接口正常；本地测试覆盖了错误密码和无凭据时返回 401、表单 POST 返回 415 |
| P7 | 通过 | `config.json` 为 `-rw------- trhelper-poc`；整个 P8/P9 过程中，Helper 用自己保存的凭据独立完成了停止、改目录、启动、校验等操作 |
| P8 | 通过 | **旁路**：A（5 GiB 单文件）btrfs→USB ntfs-3g，开启校验：复制 46 s + 读回 SHA-256 28 s（约 72 MB/s）；迁移期间 RPC 82 次采样，**最大 280 ms**、P95 44 ms、中位 0.4 ms，无超过 2 s；停止做种 7 s（含校验约 5 s）；迁移后 100%、全部校验通过、继续做种；修改时间未能保留（预期内，仅警告）。**原生对照**：B（5 GiB）`move:true` 到同一 USB 盘，`set-location` 请求 55.1 s 才返回，期间 `session-get` **最长等待 54.1 s**（12 次采样中 1 次超过 2 s，即整段阻塞）。注意：NAS 有 26 GB 文件缓存，校验和读回可能命中缓存 |
| P9 | 通过（复制阶段） | Show（3×1 GiB，限速 10 MB/s，删除源文件）复制中途在套件中心停止：目标只剩 `Show.Test.trhelper-partial`（e01 约 680 MB），源文件完好，种子仍在源目录做种，没有发出任何 RPC 写入。重新启动后：作业记录了“interrupted by shutdown”，接着“丢弃暂存、重新复制”，按限速复制 309 s 后发布、切换、恢复做种并删除源文件；停止做种 2.0 s；期间 378 次 RPC 采样最大 109 ms。改目录阶段的中断只有单元测试覆盖，未做实机验证 |
| P10 | 通过 | 复制过程中进程内存峰值 14 MB（VmHWM），9 个线程；复制加校验 3 GiB 共耗 CPU 8 s |
| P11 | 部分完成 | 已删除三个测试种子及数据（Transmission 内其他任务未动）、两个 `_trhelper_poc` 目录、`~/.trh-netrc`、临时 SSH 授权与本机密钥。待用户：删除 9097 测试 nginx 配置、卸载套件并检查共享文件夹权限残留、运行只读 `accept:nas` |

## 本地预验证（2026-12-16）

在本机完成，未连接 NAS：

| 内容 | 结果 |
| --- | --- |
| Go 单元测试（`helper/`，`-race`，连续 20 轮） | 通过。覆盖：路径越界与符号链接逃逸、目标同名拒绝、源目录在授权根之外拒绝、校验失败回滚到源目录、复制中途重启后丢弃暂存并重新复制、认证复用 Transmission、表单 POST 被拒、文件系统探测 |
| 真实 daemon（lab Transmission 4.1.5 容器，ext4 → tmpfs 跨文件系统） | 单文件 2 GiB 种子：复制 2.3 s，校验 100%，做种恢复，源文件已清理，停机约 3 s；多文件种子不校验、保留源：正常完成。RPC 兼容，未发出 `move:true` |
| `probe/fs`（本机） | ext4 与 tmpfs 均可写，`O_EXCL` 有效，`rename` 会静默覆盖已存在的目标（所以发布前必须先检查目标是否存在），跨设备 `copy_file_range` 返回 EXDEV（复制改用读写循环） |
| SPK 脚本（模拟 DSM 环境变量） | `postinst` 生成的配置文件权限为 600，含引号和反斜杠的密码能正确转义；`start`/`status`/`stop` 正常 |
| 未能在本地验证 | 原生 `move:true` 的阻塞对照：本机 NVMe → tmpfs 移动 510 MiB 只需 0.18 s，体现不出阻塞，必须在 NAS 的 USB 盘上实测（P8） |

## NAS 执行步骤

SPK 文件：`packaging/spk/dist/trhelper-poc-0.0.1-0001-amd64.spk`（由 `packaging/spk/build.sh` 生成）。下文的 `<用户>` 指 Transmission RPC 用户名。

### 准备（P0、P1）

1. 在 File Station 中新建 `video/_trhelper_poc/src` 和 `usbshare1-2/_trhelper_poc`。
2. SSH 登录 NAS，记录环境：
   ```sh
   grep -E 'productversion|buildnumber' /etc.defaults/VERSION; uname -m
   ps -o user,pid,args -C transmission-daemon; mount | grep -i volumeUSB1
   ls /var/packages/transmission/target/bin/
   ```
3. 在“套件中心 → 手动安装”中选择 SPK，向导中填写 RPC 账号；两个测试目录保留默认值。
4. 如果安装后启动失败（多半是还没有目录权限）：在“控制面板 → 共享文件夹”中，分别编辑 `video` 和 `usbshare1-2` 的权限，在下拉框“系统内部用户”里找到 `trhelper-poc`，勾选读写，然后在套件中心启动该套件。
5. 检查：
   ```sh
   ps -o user,pid,args | grep [t]rhelper
   curl -s http://127.0.0.1:9095/transmission/helper/v1/health
   sudo tail -n 20 /var/packages/trhelper-poc/var/trhelper.log
   ```
6. 准备 curl 凭据文件，避免密码出现在命令行，P11 时删除：
   ```sh
   umask 077; printf 'machine 127.0.0.1 login <用户> password <密码>\n' > ~/.trh-netrc
   H=http://127.0.0.1:9095/transmission/helper/v1; C="curl -s --netrc-file $HOME/.trh-netrc"
   ```

### 权限与文件系统（P3、P7）

```sh
$C -H 'Content-Type: application/json' -X POST $H/probe/fs
sudo ls -l /var/packages/trhelper-poc/var/config.json   # 预期 -rw------- trhelper-poc
```

### 测试种子（P8 准备）

```sh
cd /volume1/video/_trhelper_poc/src
head -c 10G /dev/urandom > A.Test.mkv
head -c 10G /dev/urandom > B.Test.mkv
mkdir Show.Test; for i in 1 2 3; do head -c 1G /dev/urandom > Show.Test/e0$i.mkv; done
T=/var/packages/transmission/target/bin/transmission-create
for n in A.Test.mkv B.Test.mkv Show.Test; do $T -o ../$n.torrent $n; done
```

在 Web UI 中添加这三个 `.torrent`，保存目录填 `/volume1/video/_trhelper_poc/src`，校验后进入做种，再从详情页记下三个哈希。

### 端到端迁移与对照（P8、P4）

```sh
# 旁路服务迁移 A（开启校验，保留源文件）
$C -H 'Content-Type: application/json' -X POST $H/jobs \
  -d '{"hash":"<A的哈希>","target":"/volumeUSB1/usbshare1-2/_trhelper_poc/dst","verify":true}'
watch -n 2 "$C $H/jobs/<作业id> | head -45"     # 完成后记录 rpc_latency、downtime_ms、copy 起止时间

# 对照组：先启动 15 分钟的延迟采样，再在 Web UI 中对 B 执行“更改目录 + 移动文件”，
# 目标为 /volumeUSB1/usbshare1-2/_trhelper_poc/native
$C -H 'Content-Type: application/json' -X POST $H/probe/latency -d '{"seconds":900}'
$C $H/probe/latency/<采样id>                     # 移动结束后查看 max_ms 与 over_2s
```

文件归属与 Transmission 可读写性（P4）：

```sh
F=/volumeUSB1/usbshare1-2/_trhelper_poc/dst/A.Test.mkv
ls -l $F; sudo synoacltool -get $F
sudo -u sc-transmission head -c 1048576 $F | wc -c
sudo -u sc-transmission sh -c "touch $(dirname $F)/w && rm $(dirname $F)/w" && echo writable
```

### 多文件、清理源文件与中断（P8、P9）

```sh
$C -H 'Content-Type: application/json' -X POST $H/jobs \
  -d '{"hash":"<Show的哈希>","target":"/volumeUSB1/usbshare1-2/_trhelper_poc/dst","delete_source":true}'
```

在复制阶段，到套件中心停止 `trhelper-poc`。检查：目标目录只剩 `Show.Test.trhelper-partial`，种子仍在源目录正常做种。然后启动套件，作业会丢弃暂存、重新复制并完成，源文件随后被删除。

### 前端可达（P5、P6）

新建 `/etc/nginx/conf.d/http.trhelper-poc-test.conf`：

```nginx
server {
    listen 9097;
    server_name _;
    access_log off;
    location /transmission/web/ { alias /usr/local/share/transmission-web-ui-login/web/; index index.html; }
    location = /transmission/rpc {
        proxy_pass http://127.0.0.1:9093;
        proxy_set_header Authorization $http_authorization;
        proxy_set_header X-Transmission-Session-Id $http_x_transmission_session_id;
        proxy_hide_header WWW-Authenticate;
        proxy_read_timeout 60s;
    }
    location /transmission/helper/ {
        proxy_pass http://127.0.0.1:9095;
        proxy_set_header Authorization $http_authorization;
        proxy_read_timeout 60s;
    }
    location / { return 404; }
}
```

```sh
sudo nginx -t && sudo nginx -s reload
```

在浏览器中打开 `http://<NAS>:9097/transmission/web/`，登录后在控制台执行 `fetch('/transmission/helper/v1/health').then(r => r.json()).then(console.log)`。然后在套件中心停止套件，确认该请求返回 502，而页面和任务列表仍然正常。

### 资源与清理（P10、P11）

```sh
grep VmRSS /proc/$(pidof trhelper)/status
```

在 Web UI 中删除三个测试任务（同时删除数据），删除两个 `_trhelper_poc` 目录、测试 nginx 配置（之后 `sudo nginx -s reload`）以及 `~/.trh-netrc`，在套件中心卸载套件。最后在本机运行只读验收 `npm run accept:nas`，确认任务数量和设置没有变化。
