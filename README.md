# Transmission Web UI

![Vue](https://img.shields.io/badge/Vue-3.5-42b883?style=for-the-badge&logo=vuedotjs&logoColor=white)
![TypeScript](https://img.shields.io/badge/TypeScript-5.9-3178c6?style=for-the-badge&logo=typescript&logoColor=white)
![Vite](https://img.shields.io/badge/Vite-7-646cff?style=for-the-badge&logo=vite&logoColor=white)
![Naive UI](https://img.shields.io/badge/Naive_UI-2-18a058?style=for-the-badge)
![Pinia](https://img.shields.io/badge/Pinia-3-ffd859?style=for-the-badge)
![Transmission](https://img.shields.io/badge/Transmission-3.00_%7C_4.0.x_%7C_4.1.4_%7C_4.1.5-e32f2f?style=for-the-badge&logo=transmission&logoColor=white)
![Synology](https://img.shields.io/badge/Synology-DSM-444444?style=for-the-badge&logo=synology&logoColor=white)
![License](https://img.shields.io/badge/License-MIT-blue?style=for-the-badge)

**简体中文** | [English](README.en.md)

面向 NAS、Docker 和 Linux 的现代化 Transmission Web 管理界面。以 Vue 3 + TypeScript 重构，提供任务管理、文件选择、Tracker 编辑、目录匹配、多语言和多种主题；通过 Transmission RPC 管理现有服务。

发布包是完整的 HTML / JavaScript / CSS 静态资源，运行时不需要 Node.js、npm、Python、数据库或外部 CDN。保留现有 Transmission 服务、下载任务与数据，群晖可使用单文件离线安装器完成接入。

2.2.1 新增可选的群晖后台迁移套件 `twui-helper`：跨存储卷或向 USB 盘更改保存目录时，文件复制在后台进行，Transmission 和网页不再卡住，见[群晖后台迁移套件](#helper-install)。

2.1.0 增加浏览器本地诊断、手动日志导出和有限范围的离线故障重放；采集范围、保存位置和操作步骤见[诊断与重放说明](docs/diagnostics.md)。无需部署日志服务器。 遇到问题可使用[用户自查检查表](docs/diagnostics-self-check.md)，按步骤排查并整理反馈。

[下载发行版](https://github.com/nimbusking/transmission-web-ui/releases) · [反馈问题](https://github.com/nimbusking/transmission-web-ui/issues) · [项目博客](https://nimbusk.cc)

## 目录

- [功能概览](#features)
- [界面预览](#screenshots)
- [支持版本与环境](#compatibility)
- [安装与升级手册](#installation)
  - [群晖后台迁移套件 twui-helper（可选）](#helper-install)
- [使用手册](#usage)
- [前端架构](#architecture)
- [本地开发与构建](#development)
- [常见问题](#faq)
- [更新里程碑](#milestones)
- [文档索引与许可证](#docs)

<a id="features"></a>

## 功能概览

“起始版本”指首个包含该功能的公开发行版；未单独发布的版本并入下一个公开版本，见[更新里程碑](#milestones)。

| 功能                          | 说明                                                                                                                                     | 起始版本 |
| ----------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------- | -------- |
| 任务管理                      | 添加种子文件、URL、磁力链接；启动、暂停、移除、重新校验、移动目录及队列操作                                                              | 2.0.0    |
| 列表与检索                    | 状态、目录和标签筛选；名称多关键词搜索；排序、分页、虚拟表格及列显隐/顺序/宽度设置                                                       | 2.0.0    |
| 任务详情                      | 概览、文件、Tracker、Peer；分块完成情况画布及实时任务状态                                                                                | 2.0.0    |
| 文件管理                      | 文件搜索、排序、分页；设置下载/跳过与优先级，按文件路径筛选                                                                              | 2.0.0    |
| Tracker 管理                  | 编辑、添加、删除及批量替换；按 Transmission 版本适配分组能力                                                                             | 2.0.0    |
| 目录匹配                      | 对暂停且元数据完整的任务匹配已有数据目录，定位并校验，支持日志与中断后核对继续                                                           | 2.0.0    |
| 参数与数据                    | Transmission 服务端设置、目录字典、用户标签、分类导入导出及旧版配置迁移                                                                  | 2.0.0    |
| 外观与语言                    | Workbench / Console / Studio / Focus 四种布局；Modern / Metro / Material / Cupertino 四种皮肤；明暗模式、中英文及历史语言包回退          | 2.0.0    |
| 连接与状态                    | 自动/手动刷新、连接过期提示、全局上下行速度和默认下载目录所在文件系统可用空间                                                            | 2.0.0    |
| 部署管理                      | 静态离线包、群晖一体化安装、Docker 接入、备份、版本切换与恢复                                                                            | 2.0.0    |
| 页面内登录                    | 群晖登录入口模式下在页面内输入 Transmission 账号密码，原 RPC 移至 9093                                                                   | 2.0.0    |
| 登录刷新恢复                  | 已登录时刷新直接恢复工作台，后台重新认证，不再回到登录页                                                                                 | 2.1.3    |
| 本地诊断与离线重放            | 浏览器本地记录、手动导出日志与故障片段、有限范围离线重放，不需要日志服务器                                                               | 2.1.3    |
| 状态分类                      | 错误与警告分开显示，暂停独立成类（2.1.6 起六个分类互斥，2.1.7 起校验中的任务统一归入“正在校验”）                                         | 2.1.3    |
| 免重启升级                    | 已接入的群晖环境升级或回退界面时不重启 Transmission                                                                                      | 2.1.3    |
| 下载队列计数                  | “正在下载”入口同时显示总数、下载中、排队三组数字                                                                                         | 2.1.6    |
| 可搜索目录选择                | 添加、更改目录、设置中的目录框可从默认目录、目录字典和已有任务目录中搜索选择，也可手动输入                                               | 2.2.1    |
| 后台跨卷迁移（可选 DSM 套件） | 配合 `twui-helper` 在后台跨存储卷或向 USB 盘复制并切换任务，迁移期间 Transmission 不阻塞；迁移面板显示进度，异常记录待确认，历史分页归档 | 2.2.1    |

<a id="screenshots"></a>

## 界面预览

以下截图来自本地 `19081` 演示环境（UI 2.1.3，Transmission 4.1.4），使用简体中文界面与演示任务，桌面视口为 1440 × 960。图片保存在 [`docs/screenshots/`](docs/screenshots/)，实际任务、路径与可用设置以所连接的服务为准。

### 登录页

在页面内输入 Transmission RPC 账号密码，连接当前服务器；右上角可选择界面语言，左下角可切换明暗模式。部署方式决定是否会先出现浏览器 Basic 认证框，详见[打开与登录](#usage)。

![登录页：账号密码输入、语言选择与明暗切换](docs/screenshots/login.png)

### 主页与任务详情

经典工作台将状态筛选、操作工具栏、任务列表与详情面板集中在同一页面。可搜索任务名称、查看进度与状态，并在下方切换概览、文件、Tracker 和 Peer；底部状态栏展示全局传输速度、可用空间与连接信息。

![主页：任务列表、侧栏筛选与任务详情](docs/screenshots/home.png)

### 设置页

设置按基本设置、网络传输、带宽限制、时段限制、目录字典、额外设置和用户标签分组，并提供配置导入与导出。服务端参数修改后需点击“保存服务端参数”，界面偏好则即时保存。

![设置页：基本设置及配置导入导出入口](docs/screenshots/settings.png)

### 布局选择

提供 Workbench（经典工作台）、Console（紧凑控制台）、Studio（侧栏工作室）和 Focus（专注列表）四种布局。布局决定导航、工具栏与任务区的组织方式，切换时保留当前列设置、勾选与筛选。

![布局选择：四种工作区布局预览](docs/screenshots/layouts.png)

### 主题样式

Modern、Metro、Material 和 Cupertino 四种皮肤分别提供不同的控件、边框、圆角与层次风格。皮肤可与布局自由组合，明暗模式独立设置，也可选择跟随系统。

![主题选择：Modern、Metro、Material 与 Cupertino](docs/screenshots/themes.png)

### 深色模式

使用左下角太阳／月亮按钮切换明暗模式。下图展示经典工作台与 Modern 皮肤的深色效果，保留相同的列表、筛选和详情结构。

![深色模式：经典工作台与 Modern 皮肤](docs/screenshots/dark-mode.png)

<a id="compatibility"></a>

## 支持版本与环境

**支持 Transmission 3.00、4.0.x、4.1.4、4.1.5。** 已有真实 daemon 回归记录覆盖 3.00、4.0.0、4.0.6、4.1.4、4.1.5；界面按服务端版本和返回字段展示可用功能。

| 环境                                               | 安装方式                                                              |
| -------------------------------------------------- | --------------------------------------------------------------------- |
| SynoCommunity Transmission **4.1.4-32 / 4.1.5-33** | 一体化安装器自动检测、备份、接入与验证；本机群晖已部署                |
| 独立 Docker 容器                                   | 一体化安装器，或手动挂载静态资源并设置环境变量                        |
| Docker Compose / Container Manager 项目            | 在原项目中添加卷与环境变量，保留原编排配置                            |
| Linux / 其他 Transmission 部署                     | 独立安装器安装资源，通过服务支持的配置入口设置 Web 根目录             |
| 浏览器                                             | 支持 ES2022 的现代浏览器；项目提供 Chromium、Firefox、WebKit 测试入口 |

Transmission 3.00 使用旧版 Tracker 编辑方式；4.x 支持 `trackerList` 分组。UI 的版本兼容范围与自动安装器的环境支持范围不同：其他套件版本可按手动部署方式核对服务配置，不能直接套用 SynoCommunity 4.1.4-32 / 4.1.5-33 的接入脚本。

<a id="installation"></a>

## 安装与升级手册

### 1. 群晖一体化安装（推荐）

前提：NAS 已安装并启动 Transmission，能够访问原 Web 页面；准备管理员 SSH 访问权限和现有 RPC 账号密码。

1. 在 [Releases](https://github.com/nimbusking/transmission-web-ui/releases) 选择发行版，下载附件 **`install-transmission-web-ui.sh`** 及对应 `.sha256` 文件。
2. 将文件上传到 NAS，通过 SSH 进入文件所在目录，校验并执行：

   ```sh
   sha256sum -c install-transmission-web-ui.sh.sha256
   sudo sh install-transmission-web-ui.sh --check
   sudo sh install-transmission-web-ui.sh
   ```

3. 按提示选择套件或容器、输入认证信息，并确认必要的服务重启。安装器完成环境检测、旧资源备份、离线资源安装和页面/RPC 验证。
4. 保存输出的安装目录、访问地址和**备份目录**。打开提示地址，登录后检查任务列表和状态栏。

请下载 **Release 附件**：它内嵌完整离线包；源码仓库内同名文件是开发入口，不是离线交付包。首次接入可能重启服务，传输会短暂暂停；已受管理的纯 UI 升级及对应恢复只切换静态资源，不重启 Transmission。无需在 NAS 安装开发运行时，也无需替换现有 Transmission 镜像。

**群晖登录页与旁路服务：** 从 `2.0.0-installer.5` 起，支持的 SynoCommunity 4.1.4-32 / 4.1.5-33 环境在原端口为 9091 且启用认证时，默认 `--login-page auto` 使用 DSM 系统 nginx 提供网页登录入口，原 RPC 调整至 9093，保留账号密码。2.2.1 起登录入口模板升级为 v2（增加 `/transmission/helper/` 同源路由），旧版 v1 入口重新运行安装器即可自动升级、失败自动回滚。已有入口的升级与恢复由同一安装器管理。Docker 不自动配置该登录代理。参数和恢复机制见[一体化安装器](docs/integrated-installer.md)。

**可选 DSM 后台迁移套件（SPK）：** 从 2.2.1 起，GitHub Release 额外附带 `twui-helper-1.0.0-0002-x86_64.spk`。它不由一体化安装器安装，安装步骤见下一节。

<a id="helper-install"></a>

### 2. 群晖后台迁移套件 twui-helper（可选，2.2.1 起）

**为什么需要它：** Transmission 原生的“更改目录 + 移动文件”跨存储卷或移到 USB 盘时，会在 Transmission 内部一次复制完所有数据。复制期间整个 Transmission 停止响应，网页无法使用，大文件可能持续几分钟。`twui-helper` 是一个独立的 DSM 套件：网页只负责发起迁移和显示进度，复制、校验、切换目录和删除源文件都由套件在后台完成。在 DS923+ 上实测，向 USB NTFS 盘迁移 1 GiB 期间，Transmission 最长响应 39 ms；同样的 5 GiB 迁移如果用原生移动，Transmission 会卡住 54 秒。

**适用范围：**

- Synology DSM 7.0 及以上，**仅 x86_64**（已在 DS923+ / DSM 7.4.1 上验证）。
- 必须使用上一节一体化安装器配置的**群晖登录入口**，且登录入口为 2.2.1 起的 v2 模板。Docker、仅 XDG 接入、非群晖 Linux 不支持。
- 不安装也不影响使用：网页显示“未安装”，更改目录继续使用 Transmission 原生移动。

**安装步骤：**

1. **升级一体化安装器到 2.2.1 或以上**（按上一节执行）。旧版 v1 登录入口会在同一次安装中自动升级为 v2，失败自动回滚；已经是 v2 时不需要重启 Transmission。
2. 在 [Releases](https://github.com/nimbusking/transmission-web-ui/releases) 下载 `twui-helper-1.0.0-0002-x86_64.spk` 和 `.sha256` 文件，校验：

   ```sh
   sha256sum -c twui-helper-1.0.0-0002-x86_64.spk.sha256
   ```

3. 打开 DSM **套件中心 → 手动安装**，上传 `.spk`。这是未签名的第三方套件，DSM 会提示风险，核对 SHA256 后继续。
4. 按向导填写：

   | 字段              | 说明                                                                                                                    |
   | ----------------- | ----------------------------------------------------------------------------------------------------------------------- |
   | RPC 地址          | 保持默认 `http://127.0.0.1:9093/transmission/rpc`（登录入口模式下 Transmission RPC 的本机地址）                         |
   | RPC 用户名 / 密码 | 与登录 Web UI 时使用的账号密码相同；密码只保存在权限为 600 的套件私有配置中                                             |
   | 授权根目录        | **必填**，允许迁移读写的顶层目录，绝对路径，英文逗号分隔，例如 `/volume1/video,/volumeUSB1/usbshare1-2`；子目录自动包含 |

5. **授予共享文件夹权限**（必做）：套件以系统内部用户 `twui-helper` 运行，默认没有任何共享文件夹权限。对每个作为源或目标的共享文件夹（包括 USB 盘对应的 `usbshare*`），在 **控制面板 → 共享文件夹 → 编辑 → 权限**，把左上角下拉框切到 **“系统内部用户”**，给 `twui-helper` 勾选 **可读写** 并保存。同时确认 Transmission 服务用户（通常是 `sc-transmission`）对目标文件夹也有读写权限。
6. 打开 Web UI 的 **设置 → 额外设置 → 后台迁移**，确认服务状态为就绪、每个授权根目录显示“正常”。显示“权限不足”说明第 5 步未完成；显示“目录不存在”说明路径写错或 USB 盘未挂载。

**常用维护：**

- **新增授权根目录**：先按第 5 步授权共享文件夹，再通过 SSH 更新列表并重启套件。`wizard_roots` 会整体替换原列表，需要连同原有目录一起写：

  ```sh
  sudo -u twui-helper env wizard_roots='/volume1/video,/volumeUSB1/usbshare1-2,/volume1/music' \
    /var/packages/twui-helper/target/bin/twui-helper \
    -upgrade-config /var/packages/twui-helper/var/config.json
  sudo synopkg restart twui-helper
  ```

- **升级套件**：在套件中心手动安装更高构建号的 SPK，向导字段全部留空即保留原配置、运行设置、迁移记录和共享文件夹权限。
- **卸载套件**：先确认迁移面板中没有进行中的作业，再在套件中心卸载。卸载只删除套件自己的配置和记录，不会改动共享文件夹里的任何文件。
- **运行设置**（网页中修改）：启用开关、复制限速（MiB/s，0 为不限速，对进行中的作业即时生效）、默认是否删除源文件。

授权规则、预检原因代码、作业阶段、异常处理、日志位置和排障见[群晖旁路服务与后台迁移](docs/helper.md)；架构、与 Transmission 和 Web UI 的交互及技术实现见 [twui-helper 技术说明](helper/README.md)。

### 3. Docker / Compose 手动接入

先按下一节将静态包安装到宿主机独立持久化目录，再将以下内容合并到**已有 Transmission 服务**配置中（示例不是完整 Compose 文件）：

```yaml
services:
  transmission:
    volumes:
      - /your/persistent/path/transmission-web-ui:/web-ui:ro
    environment:
      TRANSMISSION_WEB_HOME: /web-ui/current
```

将 `/your/persistent/path/transmission-web-ui` 替换为实际安装目录。保留原镜像、配置卷、下载卷、端口、网络和运行用户，使用原部署工具应用配置。镜像须支持 `TRANSMISSION_WEB_HOME`，服务账户须能读取资源。

挂载整个受管理父目录，不要只挂载 `current`，以便升级时软链接切换能够在容器内生效。Container Manager / Docker 图形界面可添加相同的卷映射与环境变量；Compose/Swarm 管理的容器通过原编排配置更新，不交给一体化安装器自动重建。

### 4. Linux / 通用离线安装

下载同一发行版的 `install.sh`、`transmission-web-ui-<version>.tar.gz` 和 `.sha256`，下面以 UI 版本 2.0.0 为例；使用时按附件实际版本替换：

```sh
sha256sum -c transmission-web-ui-2.0.0.tar.gz.sha256
sh install.sh \
  --prefix /your/persistent/path/transmission-web-ui \
  --archive transmission-web-ui-2.0.0.tar.gz
```

在现有服务支持的持久化配置入口设置：

```text
TRANSMISSION_WEB_HOME=/your/persistent/path/transmission-web-ui/current
```

以原服务管理方式重启 Transmission，访问 `http://<主机>:<Web端口>/transmission/web/`。独立 `install.sh` 只管理资源，不自动改服务配置或重启。SynoCommunity 套件优先使用上一节一体化安装，其 XDG 接入细节见[群晖部署](docs/synology.md)。

### 5. 升级、回退与恢复

- **一体化安装升级：** 下载新发行版单文件安装器并再次执行，保留安装输出的备份目录；已管理的登录资源同步更新。
- **一体化恢复：** 使用安装器输出的具体备份路径执行：

  ```sh
  sudo sh install-transmission-web-ui.sh --restore /实际备份目录
  ```

- **手动安装升级：** 用相同 `--prefix` 安装新版本归档；完整准备后切换 `current`，旧版本保留。
- **手动版本回退：** 指定已安装版本，例如：

  ```sh
  sh install.sh --prefix /your/persistent/path/transmission-web-ui --rollback 2.0.0
  ```

升级或回退后刷新浏览器页面。静态资源恢复不撤销已经执行的任务操作或服务端参数修改；浏览器偏好与标签请通过界面导出备份。卸载前先恢复原 Web 接入；具体操作见[部署说明](docs/deployment.md)。

### 6. 反向代理与运行配置

UI 和 RPC 必须同源。默认 `app-config.json` 使用 `rpcUrl: "../rpc"`，例如页面 `/transmission/web/` 对应 `/transmission/rpc`；带前缀 `/nas/transmission/web/` 对应 `/nas/transmission/rpc`。

代理同时转发静态资源和 RPC POST，保留 `X-Transmission-Session-Id` 请求/响应头以及认证头，不缓存 RPC 或 409 响应。前端采用 hash 路由，无须额外 SPA 路由回退。HTTPS 应让 UI 和 RPC 共用协议、主机和端口。

```json
{
  "rpcUrl": "../rpc",
  "defaultLocale": "auto",
  "refreshIntervalMs": 5000
}
```

`app-config.json` 位于 Web 根目录；刷新间隔允许 2000–300000 毫秒。RPC 地址不接受跨源地址或内嵌用户名/密码。完整代理及登录配置见[部署说明](docs/deployment.md)。

<a id="usage"></a>

## 使用手册

### 1. 打开与登录

打开安装输出的地址或原 `/transmission/web/`，使用 Transmission RPC 账号密码连接。直接由 daemon 提供页面时，浏览器可能先显示 Basic 认证框；配置群晖集成登录入口后可在页面内登录。连接完成后，状态栏显示连接状态、速度、版本及空间信息。

### 2. 添加下载任务

点击工具栏“添加”，选择 `.torrent` 文件或输入 URL / magnet 链接，设置服务端下载目录及是否立即开始，确认后查看每项结果。目录是 **NAS/Transmission 服务端路径**，不是浏览器所在电脑的路径。容器中应填写容器内部下载路径。重复种子自动忽略，不显示重复提醒；其余种子继续正常添加。

### 3. 搜索、筛选与批量操作

- 左侧导航按状态、目录、用户标签筛选；顶部搜索只匹配任务名称，空格分隔的多个关键词必须全部命中，顺序不限。
- 点击任务行打开详情；**批量操作需勾选复选框**，仅打开详情不等于勾选任务。
- 通过工具栏执行启动、暂停、移除、校验和队列操作；更多高级操作可从右键菜单进入。
- 右键未勾选行作用于该行；右键已勾选行作用于当前明确勾选集合。筛选、翻页后重新核对勾选范围。
- “更多”中的全部启动/全部暂停作用于当前连接的全部任务，确认框会列出目标，不受当前分页或筛选限制。
- 移除时核对是否同时删除本地数据；重新校验须确认，提交请求后等待实际校验完成。

### 4. 查看详情与管理文件

详情包含概览、文件、Tracker、Peer。概览显示任务属性和分块完成情况，鼠标悬停分块可查看范围、大小和完成率。详情右上角可收起面板。

文件页支持搜索、排序和独立分页；勾选文件后通过底部操作区设置下载、跳过或优先级。模板/路径正则用于筛选文件，先检查结果再执行操作。文件页中的“下载”表示让 Transmission 下载选中文件，不是把 NAS 文件传输到浏览器。

Tracker 页可编辑地址；4.x 可维护分组，3.00 使用适配的旧版操作。批量替换 Tracker 时先预览目标和结果，再确认提交。

### 5. 移动目录与匹配已有数据

选中一个或多个任务，点击“更改目录”。和添加任务时一样，点击“保存目录”可从默认下载目录、目录字典和已有任务目录中选择。输入关键词可筛选，也可直接填写新的服务端路径。只有勾选“将文件移动到新目录”并确认后才会搬移文件。

未安装 `twui-helper` 时，跨存储卷或移到 USB 盘的移动由 Transmission 自己完成，期间整个 Transmission 无响应，建议一次只移动少量任务。2.2.1 起网页对这种原生移动做了保护：逐项提交，一旦某项结果未知就停止发送剩余项，并区分“已确认 / 结果未知 / 未发送”。群晖用户可安装[后台迁移套件](#helper-install)，见下文“后台迁移”。

如需重新关联已有文件，可使用目录匹配。

1. 暂停任务并等待元数据完整，准备候选服务端目录。
2. 在目录匹配中从下拉框追加候选目录，或每行粘贴一个路径。核对顺序后启动匹配。
3. 匹配使用 `move=false` 定位已有数据并校验，不搬运文件；部分匹配项等待人工选择。
4. 按结果决定继续、保留或恢复原目录并校验，可导出日志。
5. 页面刷新后先核对 daemon 状态，再“核对并继续”。取消只停止后续命令，已提交校验仍可能运行。

### 6. 设置、标签与配置备份

“设置”按基本设置、网络传输、带宽限制、时段限制、目录字典、额外设置、用户标签组织；只显示当前服务支持的参数。

- 语言、刷新间隔、每页条数等界面偏好即时保存。
- 服务端参数修改后点击**“保存服务端参数”**；关闭对话框不会提交草稿。时段限制采用 Transmission 所在设备时区。
- 默认保存目录和未完成文件目录都支持下拉选择和手动输入。目录字典支持从下拉框追加路径和多行粘贴。脚本路径只建议服务端已配置的脚本文件。
- 用户标签支持名称、说明、颜色以及任务关联，删除标签不删除任务。
- 底部“导入与导出”可分别选择界面偏好、目录字典、标签与关联、Transmission 参数。导出的是已保存内容。
- 导入先预览；服务端参数默认不选中，选择后还需核对差异并确认。旧版配置迁移详见[迁移说明](docs/migration.md)。

偏好和标签保存在浏览器 IndexedDB，并按 RPC 地址隔离。更换浏览器、域名、端口或入口时，先从旧入口导出，再在新入口导入。

### 7. 外观、刷新与状态栏

布局、皮肤、明暗模式分别控制界面结构、视觉风格和颜色模式。列设置可调整显隐、宽度与顺序；窄屏使用响应式任务视图。

自动刷新默认 5 秒，可在界面调整或关闭，关闭后用手动刷新更新。底部速度来自服务端全局统计，不受列表筛选影响；空间是默认下载目录所在文件系统的剩余空间，不是全部磁盘之和。连接异常时保留上次数据并标记过期，恢复连接后再确认任务状态。

### 8. 后台迁移（群晖 twui-helper）

安装并授权[后台迁移套件](#helper-install)后：

1. 勾选任务，点击“更改目录”，选择目标目录并勾选“将文件移动到新目录”。
2. 弹窗自动做只读预检，把任务分成三组：**后台迁移**（跨文件系统，由套件在后台完成）、**同盘移动**（同一文件系统，Transmission 瞬间改名）、**不支持**（显示原因，默认跳过；可手动改用原生移动，界面会警告期间 Transmission 无响应）。
3. 按需勾选“切换后完整校验”“完成后删除源文件”，确认后自动打开迁移面板。关闭网页不影响后台迁移继续进行。

套件的处理流程：复制到目标目录下的临时文件（`.twui-partial`），读回全部数据核对 SHA-256，发布为正式文件，让 Transmission 指向新目录（不再移动文件），最后删除源文件。新文件继承目标目录的群晖 ACL。迁移中的任务会被锁定，不能删除、重命名、校验或再次更改目录。

**迁移面板**从工具栏“后台迁移”按钮或状态栏徽标打开：

- **进行中**：进度、速度、预计剩余时间；排队、预检、复制阶段可以取消。
- **需要处理**：失败、待核对或源文件有残留的作业，显示原因和需要手动处理的路径；处理后点“知道了”。
- **最近完成**：24 小时内结束的批次，每批折叠成一行。**历史记录**每页 20 批，可继续加载；“清除已完成”删除已结束的记录，未确认的异常保留。
- 服务端最多保留 30 天、200 条已结束的作业，未确认的异常不自动删除。状态栏徽标只在有作业进行中、有异常待处理或一批刚完成时显示，空闲时隐藏，也不会轮询服务。

外接 NTFS 盘不支持保留文件修改时间，作业仍显示“已完成”并附说明，数据已经过 SHA-256 核对，无需处理。

<a id="architecture"></a>

## 前端架构

```mermaid
flowchart TD
  UI[Vue 组件 / Naive UI] --> Store[Pinia 应用状态与操作协调]
  Store --> Domain[领域模型 / 筛选排序 / 版本适配]
  Store --> RPC[RPC 客户端 / 会话握手 / 取消与错误处理]
  Store --> Local[IndexedDB / 配置迁移 / 跨页通知]
  RPC --> Daemon[同源 Transmission RPC]
  Config[运行配置 / 路由 / 国际化 / 主题] --> UI
```

| 技术 / 目录                | 职责                                                 |
| -------------------------- | ---------------------------------------------------- |
| Vue 3.5 + TypeScript 5.9   | Composition API、组件交互与静态类型                  |
| Naive UI 2 + Lucide        | 表单、弹窗、虚拟表格和图标                           |
| Pinia 3 · `src/stores/`    | 任务实体、连接、详情选择、批量勾选和命令协调         |
| `src/domain/`              | 纯领域逻辑、归一化、筛选排序、版本能力与主题模型     |
| `src/services/`            | RPC、IndexedDB、分类配置交换、批处理和目录匹配状态机 |
| Vue Router 4 + Vue I18n 11 | hash 路由、语言加载与英文回退                        |
| idb 8 + Zod 4              | 本地事务存储及运行配置校验                           |
| Vite 7 · `public/`         | 相对资源路径、按需加载、运行配置与静态构建           |
| `release/` · `scripts/`    | 安装器、归档、完整性校验与验证工具                   |
| `tests/` · `lab/`          | 单元测试、浏览器测试、真实 daemon 隔离实验环境       |

组件负责交互和草稿，store 协调用例，领域层处理纯数据，服务层访问 RPC 与本地存储。详情选择与批量勾选分离；写操作捕获任务 hash 和连接代次，避免重连后操作错误任务。刷新共享请求链，详情按需读取；网络失败保留缓存并提示状态，不盲目重复写请求。

更多模块职责、同步周期、数据身份及扩展规则见[架构详解](docs/architecture.md)和[主题设计](docs/theme-design.md)。

<a id="development"></a>

## 本地开发与构建

开发需要 **Node.js >= 22.12**；Docker 仅用于实验服务和集成验证。

```sh
npm ci
npm run lab:up
npm run dev
```

打开 Vite 输出的地址。开发代理默认指向 `http://127.0.0.1:19091`，也可以指定已有测试服务：

```sh
TR_RPC_TARGET=http://127.0.0.1:9091 npm run dev
```

| 命令                                     | 用途                                                  |
| ---------------------------------------- | ----------------------------------------------------- |
| `npm run build`                          | 类型检查及生产构建，输出 `dist/`                      |
| `npm run check`                          | lint、类型、单元测试、构建、体积检查                  |
| `npm run format:check`                   | 代码格式检查                                          |
| `npm run spec:validate`                  | OpenSpec 规范校验（需可用的 `openspec` CLI）          |
| `npm run test:e2e:docker -- --workers=3` | Docker 浏览器测试，前置条件见验证文档                 |
| `npm run test:rpc`                       | 真实服务 RPC 验证                                     |
| `npm run release`                        | 构建静态包、摘要和单文件离线安装器，输出 `artifacts/` |
| `npm run lab:down`                       | 停止实验环境，保留数据卷                              |

后续自行打包 NAS 离线安装器：

```sh
npm ci
npm run package:nas -- --version 2.1.3-status.2
```

在 Linux / WSL 开发电脑运行，需要 Node.js >=22.12、GNU tar 和 POSIX sh。脚本执行单元测试、安装器回归测试、生产构建、打包与 SHA256 校验，默认输出到 `artifacts/nas-<版本>/`；可用 `--output-dir <目录>` 指定输出目录（相对仓库根目录）。目录必须为空或不存在。上传其中的 `install-transmission-web-ui.sh` 及 `.sha256` 到 NAS，按上文安装步骤执行。归档版本用于安装与回退，不修改 `package.json` 中的界面版本；每次部署请指定新版本，避免安装器拒绝同版本覆盖。

新旧 UI 对照仅用于开发，需额外提供历史 Web 资源路径 `TWUI_LEGACY_WEB_ROOT` 后运行 `npm run compare:up`，见[本地对照说明](docs/local-comparison.md)。测试步骤与证据见[验证文档](docs/validation.md)。不要并发构建和测试同一 `dist/`。生成本地发行文件不会自动上传 GitHub Release。

<a id="faq"></a>

## 常见问题

| 问题                                     | 处理方式                                                                                                                |
| ---------------------------------------- | ----------------------------------------------------------------------------------------------------------------------- |
| 升级后仍是旧页面 / 资源加载失败          | 刷新页面并检查代理缓存；确认服务指向 `current`，容器挂载的是父目录                                                      |
| 页面可打开但 RPC 连接失败                | 检查同源 RPC 地址、认证、代理 POST 和会话头；409 是正常握手的一部分                                                     |
| 浏览器先弹账号密码框                     | daemon 直接保护 HTML 时属于正常 Basic 认证；页面内登录需配置集成入口或同源代理                                          |
| 操作按钮不可用                           | 检查连接、忙碌状态与复选框勾选；任务行高亮只代表详情选择                                                                |
| 设置关闭后没有生效                       | 服务端草稿需要点击“保存服务端参数”，界面偏好才是即时保存                                                                |
| 换域名后标签/偏好不见                    | 浏览器存储按来源和 RPC 地址隔离，从原入口导出再导入                                                                     |
| 下载目录无效 / 权限不足                  | 使用 daemon 可访问的路径，核对服务账户权限和容器卷映射                                                                  |
| 安装器拒绝当前环境                       | 查看输出原因；编排容器用原项目配置接入，其他环境参考手动部署                                                            |
| 更改目录后 Transmission 卡住、网页打不开 | 跨卷或移到 USB 盘的原生移动会阻塞 Transmission，等复制完成即可恢复；群晖用户安装[后台迁移套件](#helper-install)避免卡顿 |
| 后台迁移显示“未安装”或“离线”             | 确认 SPK 已安装并运行，登录入口为 v2（重新运行 2.2.1 安装器）；Docker 和非群晖环境不支持                                |
| 授权根目录显示“权限不足”                 | 在共享文件夹权限的“系统内部用户”中给 `twui-helper` 勾选可读写                                                           |
| 迁移面板有“需要处理”的记录               | 按显示的路径在 File Station 检查和清理，确认后点“知道了”                                                                |

<a id="milestones"></a>

## 更新里程碑

只列公开发行版。未单独发布的版本（2.1.0–2.1.2、2.1.9、2.2.0）并入其后的公开版本；2.1.4 版本号未使用。

### 2.2.1（待发布）— 群晖后台迁移

**新功能**

- 可选 DSM 套件 `twui-helper` 1.0.0（SPK 构建 `1.0.0-0002`，x86_64，API v1）：跨存储卷或向 USB 盘迁移时在后台复制、读回 SHA-256 校验、切换目录、删除源文件，Transmission 不阻塞；套件重启后自动续接未完成的作业。安装见[群晖后台迁移套件](#helper-install)。
- 更改目录弹窗：预检后分为后台迁移、同盘移动、不支持三组；可选“切换后完整校验”“完成后删除源文件”。
- 迁移面板：进行中 / 需要处理 / 最近完成 / 历史记录，支持取消、确认异常、清除已完成；保留 30 天 / 200 条；入口按需显示，空闲时不轮询。
- 迁移中的任务禁止删除、更改目录、重命名、校验和目录匹配。
- 未安装套件时的原生移动保护：逐项提交，结果未知即停止派发，区分已确认 / 结果未知 / 未发送。
- 可搜索目录选择（原 2.1.9）：添加任务、更改目录、设置中的目录框可从默认目录、目录字典和已有任务目录中搜索选择；目录匹配可从下拉框追加候选目录。
- 一体化安装器登录入口模板升级为 v2，增加 `/transmission/helper/` 同源路由；v1 自动升级，失败自动回滚。

**NAS 验收后修复（相对未公开的 2.2.0 验收构建）**

- 迁往外接 USB NTFS 盘时 Transmission 卡顿约 7 秒：改为每写入 32 MiB 刷盘并释放缓存，实测最长响应降到 39 ms。
- 迁移后的文件丢失群晖 ACL（变成 Linux 权限模式）：不再修改目标文件权限，继承目标目录 ACL。
- NTFS 盘无法保留修改时间时显示本地化说明，作业仍为“已完成”。

**验证**：完整回归 28/28 通过；DS923+ 实机验收（安装器 v1→v2、SPK 安装与升级、授权、双向迁移、取消、套件中途停止后续接、`accept:nas` 17/17）。详见[2.2.1 发行说明](docs/release-2.2.1.md)和[NAS 验收记录](docs/validation-evidence/2.2.1/nas-acceptance.md)。

### 2.1.8（2026-12-13）— 支持 Transmission 4.1.5

- 一体化安装器支持 SynoCommunity Transmission 4.1.5-33（同时保留 4.1.4-32）；套件从 4.1.4-32 升级到 4.1.5-33 后，已接入的界面继续免重启更新。
- 4.1.5 没有 RPC 变化，界面代码无改动。
- 验证：五个 Transmission 版本真实 daemon 回归、群晖复刻模拟、DS923+ 实机验收；新增统一回归入口和 NAS 只读验收脚本。

### 2.1.7（2026-11-30）— 校验状态优先

- 修复暂停的错误任务重新校验时仍归入“错误任务”：等待校验或正在校验的任务统一归入“正在校验”，侧栏计数与列表同步。
- 校验期间任务行仍显示原有错误或 Tracker 警告，校验结束后按最新状态重新归类。

### 2.1.6（2026-11-21）— 下载队列与状态分类

- “正在下载”入口显示总数、下载中、排队三组图标和数字，点击查看下载中和排队的任务。
- 数据统计区分累计和当前会话，各项使用独立图标。
- 修复侧栏任务重复归类：已暂停、错误、警告、校验、下载、做种六类互斥，带错误或警告的种子暂停后只归入“已暂停”。
- 修正“活跃任务”计数：只统计正在下载或做种且有实际速率的任务。

### 2.1.5（2026-11-18）— 重复种子静默忽略

- 添加任务时遇到重复种子直接忽略，不弹提醒，其余种子继续添加。
- README 新增中英文界面预览截图。

### 2.1.3（2026-11-17）— 本地诊断与登录恢复

- 本地诊断（原 2.1.0）：浏览器本地记录、手动导出日志与故障片段、有限范围离线重放，不需要日志服务器，见[诊断与重放说明](docs/diagnostics.md)。
- 登录刷新恢复（原 2.1.1–2.1.3）：登录后刷新不再回到首页或闪现登录页，已有会话时直接恢复工作台，后台重新认证；认证明确失效才返回登录页。
- 任务状态统一：错误与警告分开，暂停独立显示，统一图标和进度条颜色。
- 群晖已接入环境的纯 UI 升级与恢复不再重启 Transmission。
- 新增一键 NAS 打包脚本（`npm run package:nas`），自动测试、构建并生成离线安装器与校验文件。

### 2.0.0（2026-11-16）— 全新重构

- 以 Vue 3 + TypeScript + Naive UI + Pinia 重写，发布为不依赖运行时的静态资源包。
- 任务管理、列表检索、任务详情、文件管理、Tracker 管理、目录匹配、服务端设置、目录字典、用户标签、配置导入导出与旧版配置迁移。
- 四种布局、四种皮肤、明暗模式、中英文界面。
- 群晖一体化安装器（SynoCommunity 4.1.4-32，XDG 接入与登录入口）、Docker 接入、独立离线安装、备份与恢复。
- 兼容 Transmission 3.00、4.0.x、4.1.4。

<a id="docs"></a>

## 文档索引与许可证

以下深入文档目前以中文维护；英文 README 同样包含安装和使用手册。

- [安装、升级、卸载与反向代理](docs/deployment.md)
- [一体化安装器参数与恢复](docs/integrated-installer.md)
- [群晖套件与容器接入](docs/synology.md)
- [群晖旁路服务与后台迁移（twui-helper）](docs/helper.md) · [twui-helper 技术说明](helper/README.md)
- 发行说明：[2.2.1](docs/release-2.2.1.md) · [2.1.3](docs/release-2.1.3.md) · [2.1.2](docs/release-2.1.2.md) · [2.1.1](docs/release-2.1.1.md) · [2.1.0](docs/release-2.1.0.md)；完整版本历史见[更新里程碑](#milestones)
- [本地诊断与重放](docs/diagnostics.md) · [用户自查检查表](docs/diagnostics-self-check.md)
- [配置迁移与存储语义](docs/migration.md)
- [架构详解](docs/architecture.md) · [主题设计](docs/theme-design.md)
- [测试与复现](docs/validation.md) · [验证证据](docs/validation-evidence/README.md)
- [开发进度](docs/implementation-progress.md) · [需求追踪](docs/traceability.md)
- [OpenSpec 设计](openspec/changes/rebuild-transmission-web-ui/design.md) · [任务](openspec/changes/rebuild-transmission-web-ui/tasks.md)

本项目采用 [MIT License](LICENSE)。本发行版不包含旧实现；历史源码可通过 Git 历史查看。
