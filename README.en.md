# Transmission Web UI

![Vue](https://img.shields.io/badge/Vue-3.5-42b883?style=for-the-badge&logo=vuedotjs&logoColor=white)
![TypeScript](https://img.shields.io/badge/TypeScript-5.9-3178c6?style=for-the-badge&logo=typescript&logoColor=white)
![Vite](https://img.shields.io/badge/Vite-7-646cff?style=for-the-badge&logo=vite&logoColor=white)
![Naive UI](https://img.shields.io/badge/Naive_UI-2-18a058?style=for-the-badge)
![Pinia](https://img.shields.io/badge/Pinia-3-ffd859?style=for-the-badge)
![Transmission](https://img.shields.io/badge/Transmission-3.00_%7C_4.0.x_%7C_4.1.4_%7C_4.1.5-e32f2f?style=for-the-badge&logo=transmission&logoColor=white)
![Synology](https://img.shields.io/badge/Synology-DSM-444444?style=for-the-badge&logo=synology&logoColor=white)
![License](https://img.shields.io/badge/License-MIT-blue?style=for-the-badge)

[简体中文](README.md) | **English**

A modern Transmission web interface for NAS, Docker, and Linux. Rebuilt with Vue 3 and TypeScript, it provides torrent management, file selection, Tracker editing, existing-data matching, multiple languages, and customizable layouts and themes through your existing Transmission RPC service.

Releases contain complete static HTML, JavaScript, and CSS. Deployment requires no Node.js, npm, Python, database, or external CDN. Keep your Transmission service and download data; use the single-file offline installer for supported Synology deployments.

[Download releases](https://github.com/nimbusking/transmission-web-ui/releases) · [Report an issue](https://github.com/nimbusking/transmission-web-ui/issues) · [Project blog](https://nimbusk.cc)

Version 2.2.1 adds `twui-helper`, an optional Synology DSM package for background relocation: changing a save location across volumes or to a USB drive copies files in the background, so Transmission and the web page no longer freeze. See [Synology background relocation package](#helper-install).

Version 2.1.0 adds local browser diagnostics, manual JSON export, and scoped offline failure replay. See the [collection, storage, and replay guide](docs/diagnostics.md) (Chinese). No logging server is required. A [user troubleshooting checklist](docs/diagnostics-self-check.md) (Chinese) covers self-checks and issue reporting.

## Contents

- [Features](#features)
- [Interface preview](#screenshots)
- [Supported versions and environments](#compatibility)
- [Installation and upgrades](#installation)
  - [Synology background relocation package twui-helper (optional)](#helper-install)
- [User manual](#usage)
- [Frontend architecture](#architecture)
- [Local development and builds](#development)
- [Troubleshooting](#faq)
- [Release milestones](#milestones)
- [Documentation and license](#docs)

<a id="features"></a>

## Features

**Since** is the first public release that includes the feature. Versions that were never published separately are folded into the next public release; see [Release milestones](#milestones).

| Area                                                      | Capabilities                                                                                                                                                                                                                  | Since |
| --------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----- |
| Torrent management                                        | Add torrent files, URLs, and magnet links; start, pause, remove, verify, move, and manage queues                                                                                                                              | 2.0.0 |
| Browsing                                                  | Status, directory, and label filters; multi-keyword name search; sorting, pagination, virtual tables, and configurable columns                                                                                                | 2.0.0 |
| Details                                                   | Overview, files, Trackers, Peers, piece completion canvas, and live task state                                                                                                                                                | 2.0.0 |
| Files                                                     | Search, sort, paginate, filter paths, and set wanted/skipped files and priorities                                                                                                                                             | 2.0.0 |
| Trackers                                                  | Add, edit, remove, and bulk-replace URLs with version-aware group support                                                                                                                                                     | 2.0.0 |
| Existing-data matching                                    | Locate and verify existing files for paused torrents with complete metadata; logs and explicit recovery after interruption                                                                                                    | 2.0.0 |
| Settings and data                                         | Transmission settings, directory dictionary, user labels, selective configuration exchange, and legacy migration                                                                                                              | 2.0.0 |
| Appearance and languages                                  | Workbench / Console / Studio / Focus layouts; Modern / Metro / Material / Cupertino skins; light/dark modes; Chinese, English, and legacy locale fallback                                                                     | 2.0.0 |
| Connection status                                         | Automatic/manual refresh, stale-state indicators, global transfer speeds, and free space on the default download filesystem                                                                                                   | 2.0.0 |
| Deployment                                                | Offline static packages, Synology integration, Docker support, backups, version switching, and restore                                                                                                                        | 2.0.0 |
| In-page login                                             | With the Synology login entry, sign in on the page with Transmission credentials; the original RPC moves to port 9093                                                                                                         | 2.0.0 |
| Login refresh recovery                                    | Reloading a signed-in page restores the workspace directly and re-authenticates in the background                                                                                                                             | 2.1.3 |
| Local diagnostics and offline replay                      | Local browser recording, manual export of logs and failure fragments, scoped offline replay; no logging server needed                                                                                                         | 2.1.3 |
| Status categories                                         | Errors and warnings shown separately, paused as its own category (six mutually exclusive categories since 2.1.6; verifying torrents grouped under Verifying since 2.1.7)                                                      | 2.1.3 |
| Restart-free upgrades                                     | Upgrading or restoring the UI on an attached Synology setup does not restart Transmission                                                                                                                                     | 2.1.3 |
| Download queue counts                                     | The Downloading entry shows total, downloading, and queued counts                                                                                                                                                             | 2.1.6 |
| Searchable directory picker                               | Directory fields in Add, Change location, and Settings search the server default, the directory dictionary, and existing transfer directories; manual entry still works                                                       | 2.2.1 |
| Background cross-volume relocation (optional DSM package) | With `twui-helper`, copy and switch torrents across volumes or to USB drives in the background without blocking Transmission; a relocation panel shows progress, keeps problems until acknowledged, and pages through history | 2.2.1 |

<a id="screenshots"></a>

## Interface preview

These screenshots were captured from the local demo on port `19081` (UI 2.1.3, Transmission 4.1.4), using the Simplified Chinese interface and demo torrents at a 1440 × 960 desktop viewport. Images are stored in [`docs/screenshots/`](docs/screenshots/). Actual torrents, paths, and available settings depend on the connected server.

### Login page

Enter your Transmission RPC credentials to connect to the current server. The top-right selector changes the interface language, and the bottom-left button switches between light and dark modes. Depending on your deployment, a browser Basic authentication dialog may appear first; see [Open and log in](#usage).

![Login page: credentials, language selection, and color mode](docs/screenshots/login.png)

### Home and torrent details

The Workbench layout brings status filters, the action toolbar, torrent list, and detail pane together. Search torrent names, inspect progress and status, and switch between overview, files, Trackers, and Peers below the list. The bottom status bar shows global transfer speeds, free space, and connection information.

![Home: torrent list, sidebar filters, and torrent details](docs/screenshots/home.png)

### Settings

Settings are grouped into basic, network, bandwidth, schedule, directory dictionary, extra settings, and user labels, with configuration import and export available too. Server changes require **Save server parameters**, while UI preferences save immediately.

![Settings: basic options and configuration import/export](docs/screenshots/settings.png)

### Layout selection

Choose from Workbench, Console, Studio, and Focus. Layouts control how navigation, the toolbar, and the torrent area are arranged. Switching layouts preserves your current column settings, checkbox selections, and filters.

![Layout selection: previews of all four workspace layouts](docs/screenshots/layouts.png)

### Visual themes

Modern, Metro, Material, and Cupertino offer distinct controls, borders, corner shapes, and visual depth. Combine any skin with any layout, and set light/dark mode independently or let it follow your system.

![Theme selection: Modern, Metro, Material, and Cupertino](docs/screenshots/themes.png)

### Dark mode

Use the sun/moon button in the bottom-left corner to switch color modes. This screenshot shows Workbench with the Modern skin in dark mode, preserving the same list, filters, and detail structure.

![Dark mode: Workbench layout with the Modern skin](docs/screenshots/dark-mode.png)

<a id="compatibility"></a>

## Supported versions and environments

**Supports Transmission 3.00, 4.0.x, 4.1.4, and 4.1.5.** Real-daemon regression records cover 3.00, 4.0.0, 4.0.6, 4.1.4, and 4.1.5. Available controls adapt to the server version and returned fields.

| Environment                                        | Deployment method                                                                                |
| -------------------------------------------------- | ------------------------------------------------------------------------------------------------ |
| SynoCommunity Transmission **4.1.4-32 / 4.1.5-33** | Integrated detection, backup, installation, and verification; deployed on the local Synology NAS |
| Standalone Docker container                        | Integrated installer or manual resource mount and environment variable                           |
| Docker Compose / Container Manager project         | Add the mount and environment variable to the existing project                                   |
| Linux / other Transmission installations           | Install static resources and configure the service's supported Web root setting                  |
| Browsers                                           | Modern browsers supporting ES2022; Chromium, Firefox, and WebKit test entry points are available |

Transmission 3.00 uses legacy Tracker editing; 4.x supports grouped `trackerList` updates. UI compatibility and automatic installer support are separate: other package revisions require checking their service configuration rather than reusing the SynoCommunity 4.1.4-32 / 4.1.5-33 adapter unchanged.

<a id="installation"></a>

## Installation and upgrades

### 1. Integrated Synology installation (recommended)

Prerequisites: Transmission is installed and running, its original Web UI is reachable, and you have administrator SSH access and the RPC credentials.

1. Choose a [release](https://github.com/nimbusking/transmission-web-ui/releases) and download **`install-transmission-web-ui.sh`** and its `.sha256` file.
2. Upload them to the NAS, connect over SSH, and run these commands from that directory:

   ```sh
   sha256sum -c install-transmission-web-ui.sh.sha256
   sudo sh install-transmission-web-ui.sh --check
   sudo sh install-transmission-web-ui.sh
   ```

3. Follow the prompts for package/container selection, authentication, and any required service restart. The installer checks the environment, backs up existing resources, installs the offline package, and verifies the page and RPC.
4. Keep the printed installation path, access URL, and **backup directory**. Open the URL, log in, and check the torrent list and status bar.

Use the **Release attachment**, which embeds the complete offline package. The same-named file in the source repository is a development entry point. Initial integration may briefly interrupt transfers during a service restart. No development runtime or replacement Transmission image is needed on the NAS.

**Synology login page and helper route:** Starting with `2.0.0-installer.5`, the default `--login-page auto` uses DSM's system nginx for supported SynoCommunity 4.1.4-32 / 4.1.5-33 installations originally using port 9091 with authentication enabled. The browser entry stays on 9091 and RPC moves to 9093; existing credentials are retained. Starting with `2.2.1`, the login entry template upgrades to v2 (adding the same-origin `/transmission/helper/` route); re-running the installer upgrades existing v1 entries automatically and rolls back to v1 on failure. Docker does not receive this login proxy automatically. See the [integrated installer guide](docs/integrated-installer.md) for details (Chinese).

**Optional DSM background relocation package (SPK):** Starting with 2.2.1, GitHub Releases also include `twui-helper-1.0.0-0002-x86_64.spk`. The integrated installer does not install it; see the next section.

<a id="helper-install"></a>

### 2. Synology background relocation package twui-helper (optional, 2.2.1+)

**Why you need it:** When Transmission's own "change location + move files" crosses volumes or targets a USB drive, Transmission copies all the data internally in one go. The whole daemon stops responding and the web page is unusable, possibly for minutes with large files. `twui-helper` is a separate DSM package: the web page only starts relocations and shows progress, and the package copies, verifies, switches the location, and deletes the source in the background. On a DS923+, Transmission's slowest response while relocating 1 GiB to a USB NTFS drive was 39 ms; a native move of 5 GiB to the same drive froze Transmission for 54 seconds.

**Scope:**

- Synology DSM 7.0 or later, **x86_64 only** (verified on DS923+ / DSM 7.4.1).
- Requires the **Synology login entry** set up by the integrated installer above, using the v2 template from 2.2.1 onward. Docker, XDG-only attachment, and non-Synology Linux are not supported.
- Optional: without it, the page shows "not installed" and Change location keeps using Transmission's native move.

**Installation:**

1. **Upgrade the integrated installer to 2.2.1 or later** (previous section). A v1 login entry is upgraded to v2 in the same run and rolled back automatically on failure; an existing v2 entry needs no Transmission restart.
2. Download `twui-helper-1.0.0-0002-x86_64.spk` and its `.sha256` from [Releases](https://github.com/nimbusking/transmission-web-ui/releases) and verify:

   ```sh
   sha256sum -c twui-helper-1.0.0-0002-x86_64.spk.sha256
   ```

3. Open DSM **Package Center → Manual Install** and upload the `.spk`. It is an unsigned third-party package; DSM shows a warning, so confirm after checking the SHA256.
4. Fill in the wizard:

   | Field                   | Notes                                                                                                                                                                          |
   | ----------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
   | RPC URL                 | Keep the default `http://127.0.0.1:9093/transmission/rpc` (Transmission's local RPC address in login-entry mode)                                                               |
   | RPC username / password | The same credentials you use to sign in to the Web UI; the password is stored only in the package's private 600-mode config                                                    |
   | Authorized roots        | **Required.** Top-level directories relocation may read and write: absolute paths, comma-separated, e.g. `/volume1/video,/volumeUSB1/usbshare1-2`; subdirectories are included |

5. **Grant shared folder permissions** (required): the package runs as the internal system user `twui-helper` and has no shared folder access by default. For every source or target shared folder (including `usbshare*` for USB drives), open **Control Panel → Shared Folder → Edit → Permissions**, switch the top-left dropdown to **System internal user**, give `twui-helper` **Read/Write**, and save. Also make sure the Transmission service user (usually `sc-transmission`) can read and write the target folder.
6. In the Web UI, open **Settings → Extra settings → Background relocation** and confirm the service is ready and every authorized root shows OK. "Permission denied" means step 5 is incomplete; "missing" means a typo or an unmounted USB drive.

**Maintenance:**

- **Add an authorized root:** grant the shared folder as in step 5, then update the list over SSH and restart the package. `wizard_roots` replaces the whole list, so include the existing roots:

  ```sh
  sudo -u twui-helper env wizard_roots='/volume1/video,/volumeUSB1/usbshare1-2,/volume1/music' \
    /var/packages/twui-helper/target/bin/twui-helper \
    -upgrade-config /var/packages/twui-helper/var/config.json
  sudo synopkg restart twui-helper
  ```

- **Upgrade:** manually install an SPK with a higher build number in Package Center; leaving every wizard field empty keeps the configuration, runtime settings, relocation records, and shared folder permissions.
- **Uninstall:** make sure the relocation panel shows nothing in progress, then uninstall in Package Center. Uninstalling removes only the package's own config and records; files in shared folders are never touched.
- **Runtime settings** (changed in the web page): enable switch, copy speed limit (MiB/s, 0 = unlimited, applies to running jobs immediately), and whether to delete the source by default.

Authorization rules, preflight reason codes, job phases, problem handling, log locations, and troubleshooting are in the [helper guide](docs/helper.md) (Chinese); architecture, interaction with Transmission and the Web UI, and implementation details are in the [twui-helper technical guide](helper/README.md) (Chinese).

### 3. Manual Docker / Compose integration

Install the static package into a dedicated persistent host directory using the next section. Merge the following into your **existing Transmission service**; this is not a complete Compose file:

```yaml
services:
  transmission:
    volumes:
      - /your/persistent/path/transmission-web-ui:/web-ui:ro
    environment:
      TRANSMISSION_WEB_HOME: /web-ui/current
```

Replace the host path with your installation directory. Preserve your image, configuration/download volumes, ports, networks, and service user, then apply the change through the original deployment tool. The image must honor `TRANSMISSION_WEB_HOME`, and its service user must be able to read the resources.

Mount the managed parent directory, not just `current`, so symlink switches remain visible inside the container. Container Manager / Docker graphical settings can use the same mount and environment variable. Update Compose/Swarm-managed containers through their original orchestration configuration rather than automatic container recreation by the installer.

### 4. Linux / generic offline installation

Download `install.sh`, `transmission-web-ui-<version>.tar.gz`, and its `.sha256` from the same release. This example uses UI version 2.0.0; substitute the actual attachment version:

```sh
sha256sum -c transmission-web-ui-2.0.0.tar.gz.sha256
sh install.sh \
  --prefix /your/persistent/path/transmission-web-ui \
  --archive transmission-web-ui-2.0.0.tar.gz
```

Set the following through your service's supported persistent configuration mechanism:

```text
TRANSMISSION_WEB_HOME=/your/persistent/path/transmission-web-ui/current
```

Restart Transmission using its normal service manager and open `http://<host>:<web-port>/transmission/web/`. The standalone `install.sh` manages resources only; it does not configure or restart the service. For SynoCommunity packages, prefer integrated installation; see [Synology deployment](docs/synology.md) for XDG integration details.

### 5. Upgrade, rollback, and restore

- **Integrated upgrade:** Download and run the new single-file release installer. Keep its backup directory; managed login resources are upgraded together.
- **Integrated restore:** Use the exact backup directory printed by the installer:

  ```sh
  sudo sh install-transmission-web-ui.sh --restore /actual/backup/directory
  ```

- **Manual upgrade:** Install the new archive with the same `--prefix`. The installer switches `current` after preparation and keeps older releases.
- **Manual rollback:** Activate an already installed version, for example:

  ```sh
  sh install.sh --prefix /your/persistent/path/transmission-web-ui --rollback 2.0.0
  ```

Refresh the browser after switching versions. Restoring static resources does not undo torrent operations or server setting changes. Export browser preferences and labels separately through the UI. Restore the original Web integration before uninstalling; see [deployment details](docs/deployment.md).

### 6. Reverse proxy and runtime configuration

UI and RPC must share an origin. The default `app-config.json` uses `rpcUrl: "../rpc"`: `/transmission/web/` resolves to `/transmission/rpc`, while `/nas/transmission/web/` resolves to `/nas/transmission/rpc`.

Proxy static resources and RPC POST requests, preserve request/response `X-Transmission-Session-Id` and authentication headers, and do not cache RPC or 409 responses. Hash routing needs no additional SPA fallback. For HTTPS, both UI and RPC must use the same scheme, host, and port.

```json
{
  "rpcUrl": "../rpc",
  "defaultLocale": "auto",
  "refreshIntervalMs": 5000
}
```

`app-config.json` lives in the Web root. Refresh intervals range from 2000 to 300000 milliseconds. Cross-origin RPC URLs and embedded credentials are rejected. See [deployment details](docs/deployment.md) for proxy and login configuration.

<a id="usage"></a>

## User manual

### 1. Open and log in

Open the installer-provided URL or the original `/transmission/web/` path and connect using your Transmission RPC credentials. A daemon serving HTML directly may first show the browser's Basic authentication dialog; the integrated Synology login entry provides an in-page login instead. Once connected, check connection status, speeds, version, and free space in the status bar.

### 2. Add torrents

Choose Add in the toolbar, select `.torrent` files or enter URL/magnet links, choose the server download directory and whether to start immediately, then review each result. Paths belong to the **NAS/Transmission server**, not the computer running your browser. For containers, use container-internal paths. Duplicate torrents are silently ignored; the remaining torrents continue to be added normally.

### 3. Search, filter, and operate on torrents

- Use the sidebar for status, directory, and user-label filters. Name search matches torrent names only; all space-separated words must match, in any order.
- Click a row to open its details. **Select checkboxes for batch operations**; opening details does not select a batch target.
- Use toolbar actions for start, pause, removal, verification, and queue management; additional actions are available in the context menu.
- Right-clicking an unchecked row targets that row; right-clicking a checked row targets the explicit checked set. Review selection after filtering or changing pages.
- Start all / Pause all in More target all torrents on the current connection, regardless of filters or pagination. Review the target list in the confirmation dialog.
- When removing torrents, check whether local data will also be deleted. Verification requires confirmation; request submission does not mean verification has finished.

### 4. Inspect details and manage files

Details include overview, files, Trackers, and Peers. The overview includes task properties and a piece-completion canvas; hover for piece ranges, sizes, and completion. Use the top-right collapse control to close the detail pane.

The file tab provides search, sorting, and independent pagination. Select files and use the bottom controls to mark them wanted/skipped or set their priority. Templates and path regular expressions filter files; inspect the result before applying actions. Download in this tab tells Transmission to download selected files, rather than transferring NAS files to the browser.

Edit Tracker URLs in the Tracker tab. Transmission 4.x supports groups; 3.00 uses adapted legacy operations. Preview targets and replacements before confirming bulk Tracker changes.

### 5. Move directories or match existing data

Select one or more transfers and choose **Change location**. As in **Add transfer**, click **Download directory** to choose from the server default, the directory dictionary, and existing transfer directories. Type to filter the list or enter a new server path. Files move only if you check **Move files to the new directory** and confirm.

Without `twui-helper`, a move across volumes or to a USB drive is done by Transmission itself and the whole daemon stops responding meanwhile, so move a few torrents at a time. Since 2.2.1 the page protects such native moves: it submits one torrent at a time, stops sending the rest as soon as one result is unknown, and reports each torrent as confirmed, unknown, or not sent. Synology users can install the [background relocation package](#helper-install); see "Background relocation" below.

To associate existing files, use **Find existing data**.

1. Pause torrents, wait for complete metadata, and prepare candidate server paths.
2. Append candidate directories from the dropdown or paste one path per line. Check the order before starting the match.
3. Matching locates data using `move=false` and verifies it; it does not move files. Partial matches wait for a decision.
4. Choose whether to continue, keep a result, or restore the original directory and verify. Export the log when needed.
5. After reloading the page, check daemon state before using the explicit reconcile-and-resume action. Cancellation stops subsequent commands; already submitted verification may continue.

### 6. Settings, labels, and configuration backups

Settings are organized into basic, network, bandwidth, schedule, directory dictionary, extra settings, and user labels. Only parameters available on the connected server are shown.

- UI preferences such as language, refresh interval, and page size save immediately.
- Server edits require **Save server parameters**. Closing the dialog does not submit the draft. Schedules use the Transmission device's timezone.
- Choose or type the default and incomplete download directories. In the directory dictionary, append paths from the dropdown or paste one per line. Script fields suggest only script files already configured on the server.
- User labels have names, descriptions, colors, and torrent associations. Deleting a label does not remove torrents.
- Import/export at the bottom lets you select UI preferences, directories, labels and associations, or Transmission settings. Exports contain saved values.
- Preview imports first. Server settings are unselected by default and require a separate difference review and confirmation. See [migration details](docs/migration.md) for legacy formats.

Preferences and labels live in browser IndexedDB, scoped by RPC address. Export from the old entry before changing browser, domain, port, or entry point, then import at the new entry.

### 7. Appearance, refresh, and the status bar

Layout, skin, and light/dark mode independently control structure, visual styling, and color mode. Column settings control visibility, width, and order. Narrow screens use responsive torrent views.

Automatic refresh defaults to five seconds and can be adjusted or disabled; use manual refresh when disabled. Status-bar speeds are global daemon statistics, independent of list filters. Free space belongs to the default download directory's filesystem, not the sum of all disks. Connection failures keep cached data with a stale indicator; verify task state after reconnecting.

### 8. Background relocation (Synology twui-helper)

After installing and authorizing the [background relocation package](#helper-install):

1. Check torrents, choose **Change location**, pick the target directory, and check **Move files to the new directory**.
2. The dialog runs a read-only preflight and splits torrents into three groups: **Background relocation** (crosses filesystems; done by the package), **Same-volume move** (same filesystem; Transmission renames instantly), and **Unsupported** (reason shown, skipped by default; you can fall back to a native move, with a warning that Transmission will not respond meanwhile).
3. Optionally check **Full verify after switching** and **Delete source when done**, then confirm; the relocation panel opens. Closing the page does not stop background relocation.

How the package works: it copies to a temporary `.twui-partial` file in the target directory, reads the whole copy back to compare SHA-256, publishes it under the real name, points Transmission at the new directory (without moving files), and finally deletes the source. New files inherit the target directory's Synology ACL. Torrents being relocated are locked against remove, rename, verify, and another location change.

Open the **relocation panel** from the toolbar **Background relocation** button or the status bar badge:

- **In progress:** progress, speed, and time remaining; jobs can be cancelled while queued, in preflight, or copying.
- **Needs attention:** failed, needs-review, or leftover-source jobs with the reason and the paths to handle by hand; click **Got it** when done.
- **Recently finished:** batches finished in the last 24 hours, one folded row per batch. **History** shows 20 batches per page with **Load more**; **Clear finished** deletes finished records but keeps unacknowledged problems.
- The service keeps at most 30 days / 200 finished jobs; unacknowledged problems are never pruned. The status bar badge appears only while jobs run, when problems wait, or briefly after a batch finishes; when idle it is hidden and the page does not poll the service.

External NTFS drives cannot keep file modification times. The job still shows as done with a note; data was already checked with SHA-256, so nothing needs doing.

<a id="architecture"></a>

## Frontend architecture

```mermaid
flowchart TD
  UI[Vue components / Naive UI] --> Store[Pinia state and command coordination]
  Store --> Domain[Domain models / filtering / compatibility]
  Store --> RPC[RPC client / handshake / cancellation / errors]
  Store --> Local[IndexedDB / migration / cross-tab notifications]
  RPC --> Daemon[Same-origin Transmission RPC]
  Config[Runtime config / routing / i18n / themes] --> UI
```

| Technology / directory     | Responsibility                                                                               |
| -------------------------- | -------------------------------------------------------------------------------------------- |
| Vue 3.5 + TypeScript 5.9   | Composition API, component interaction, and static typing                                    |
| Naive UI 2 + Lucide        | Forms, dialogs, virtual tables, and icons                                                    |
| Pinia 3 · `src/stores/`    | Torrent entities, connections, detail selection, checked targets, and command coordination   |
| `src/domain/`              | Pure domain logic, normalization, filtering, sorting, version capabilities, and theme models |
| `src/services/`            | RPC, IndexedDB, selective configuration exchange, batches, and matching state machines       |
| Vue Router 4 + Vue I18n 11 | Hash routing, locale loading, and English fallback                                           |
| idb 8 + Zod 4              | Transactional local persistence and runtime configuration validation                         |
| Vite 7 · `public/`         | Relative asset paths, lazy loading, runtime configuration, and static builds                 |
| `release/` · `scripts/`    | Installers, archives, integrity checks, and validation tools                                 |
| `tests/` · `lab/`          | Unit/browser tests and isolated real-daemon environments                                     |

Components own interaction and drafts; the store coordinates use cases; domain logic transforms data; services access RPC and local storage. Detail selection and batch selection remain separate. Writes capture torrent hashes and connection generations to avoid targeting another torrent after reconnection. Refreshes share a request chain and details load on demand. Failed requests preserve cached state and do not blindly replay writes.

See the [architecture reference](docs/architecture.md) and [theme design guide](docs/theme-design.md) for module boundaries, synchronization, identity, and extension rules (Chinese).

<a id="development"></a>

## Local development and builds

Development requires **Node.js >= 22.12**. Docker is used for lab services and integration checks only.

```sh
npm ci
npm run lab:up
npm run dev
```

Open the URL printed by Vite. The development proxy defaults to `http://127.0.0.1:19091`; to use another test daemon:

```sh
TR_RPC_TARGET=http://127.0.0.1:9091 npm run dev
```

| Command                                  | Purpose                                                                           |
| ---------------------------------------- | --------------------------------------------------------------------------------- |
| `npm run build`                          | Type checking and production build into `dist/`                                   |
| `npm run check`                          | Lint, types, unit tests, build, and size checks                                   |
| `npm run format:check`                   | Source formatting checks                                                          |
| `npm run spec:validate`                  | OpenSpec validation; requires an available `openspec` CLI                         |
| `npm run test:e2e:docker -- --workers=3` | Docker browser tests; see validation documentation for prerequisites              |
| `npm run test:rpc`                       | Real-daemon RPC checks                                                            |
| `npm run release`                        | Build static archives, checksums, and the single-file installer into `artifacts/` |
| `npm run lab:down`                       | Stop lab services while retaining volumes                                         |

To build a NAS offline installer locally:

```sh
npm ci
npm run package:nas -- --version 2.1.3-status.2
```

Run on a Linux / WSL development computer with Node.js >=22.12, GNU tar and POSIX sh. The script runs unit tests, installer regression tests, the production build, packaging and SHA256 verification. Output defaults to `artifacts/nas-<version>/`; use `--output-dir <directory>` to override it (relative to the repository root). The directory must be empty or absent. Upload `install-transmission-web-ui.sh` and its `.sha256` to the NAS and follow the installation instructions above. The archive version identifies installation and rollback; it does not change the UI version in `package.json`. Choose a new version for each deployment because the installer rejects overwriting an installed version.

For the development-only [old/new UI comparison environment](docs/local-comparison.md), supply historical Web assets via `TWUI_LEGACY_WEB_ROOT` before running `npm run compare:up`. See [validation documentation](docs/validation.md) for setup and evidence. Do not build and test the same `dist/` concurrently. Generating release files locally does not publish a GitHub Release.

<a id="faq"></a>

## Troubleshooting

| Symptom                                                        | What to check                                                                                                                                                       |
| -------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Old page or failed assets after upgrade                        | Refresh and check proxy caching; verify the service uses `current` and the container mounts its parent                                                              |
| Page loads but RPC fails                                       | Same-origin RPC path, credentials, proxy POST forwarding, and session headers; 409 is part of the handshake                                                         |
| Browser credential prompt appears first                        | Expected when the daemon protects HTML; in-page login needs the integrated entry or a same-origin proxy                                                             |
| Action buttons are disabled                                    | Connection, busy state, and checked boxes; a highlighted detail row is not a batch selection                                                                        |
| Settings were not applied after closing                        | Server drafts require Save server parameters; only UI preferences save immediately                                                                                  |
| Labels/preferences disappear on a new domain                   | Browser storage is scoped by origin and RPC address; export at the old entry and import at the new one                                                              |
| Invalid directory or permission failure                        | Use daemon-accessible paths and check service-user permissions and container volume mappings                                                                        |
| Installer rejects the environment                              | Read its reason; use original orchestration for managed containers or follow manual deployment                                                                      |
| Transmission freezes after Change location, page will not load | A native move across volumes or to USB blocks Transmission until the copy finishes; Synology users can install the [background relocation package](#helper-install) |
| Background relocation shows "not installed" or "offline"       | Check the SPK is installed and running and the login entry is v2 (rerun the 2.2.1 installer); Docker and non-Synology setups are unsupported                        |
| An authorized root shows "permission denied"                   | In the shared folder's permissions, give the internal system user `twui-helper` Read/Write                                                                          |
| The relocation panel lists jobs under "Needs attention"        | Check and clean up the listed paths in File Station, then click **Got it**                                                                                          |

<a id="milestones"></a>

## Release milestones

Public releases only. Versions never published separately (2.1.0–2.1.2, 2.1.9, 2.2.0) are folded into the next public release; version 2.1.4 was skipped.

### 2.2.1 (upcoming): Synology background relocation

**New**

- Optional DSM package `twui-helper` 1.0.0 (SPK build `1.0.0-0002`, x86_64, API v1): relocates across volumes or to USB drives in the background with SHA-256 read-back verification, location switch, and source deletion, without blocking Transmission; unfinished jobs resume after a package restart. See [Synology background relocation package](#helper-install).
- Change location dialog: preflight splits torrents into background relocation, same-volume move, and unsupported; optional full verify after switching and source deletion.
- Relocation panel: in progress / needs attention / recently finished / history, with cancel, acknowledge, and clear finished; 30 days / 200 jobs retention; entry points appear only when needed and nothing polls when idle.
- Torrents being relocated cannot be removed, moved, renamed, verified, or matched.
- Native move protection without the package: one torrent at a time, stop on the first unknown result, report confirmed / unknown / not sent.
- Searchable directory picker (from 2.1.9): directory fields in Add, Change location, and Settings search the server default, the directory dictionary, and existing transfer directories; existing-data matching can append candidates from a dropdown.
- Integrated installer login entry template v2 adds the same-origin `/transmission/helper/` route; v1 upgrades automatically and rolls back on failure.

**Fixed after NAS acceptance (relative to the unpublished 2.2.0 acceptance build)**

- Transmission froze for about 7 seconds when relocating to an external USB NTFS drive: the package now flushes and drops the cache every 32 MiB; the slowest response measured was 39 ms.
- Relocated files lost their Synology ACL (switched to Linux permission mode): target file permissions are no longer changed, so the target directory's ACL is inherited.
- When an NTFS drive cannot keep modification times, a localized note is shown and the job stays done.

**Validation:** full regression 28/28; DS923+ acceptance (installer v1→v2, SPK install and upgrade, authorization, relocation both ways, cancel, resume after stopping the package mid-copy, `accept:nas` 17/17). See the [2.2.1 release notes](docs/release-2.2.1.md) and [NAS acceptance record](docs/validation-evidence/2.2.1/nas-acceptance.md) (Chinese).

### 2.1.8 (2026-12-13): Transmission 4.1.5 support

- The integrated installer supports SynoCommunity Transmission 4.1.5-33 alongside 4.1.4-32; after the package upgrade from 4.1.4-32 to 4.1.5-33, attached setups keep restart-free UI updates.
- Transmission 4.1.5 has no RPC changes; no UI code changed.
- Validation: real-daemon regression on five Transmission versions, Synology replica simulation, DS923+ acceptance; new unified regression entry point and read-only NAS acceptance script.

### 2.1.7 (2026-11-30): verification status first

- Fixed paused torrents with errors staying under Errors while re-verifying: torrents waiting for or running verification now go under Verifying, and sidebar counts match the list.
- During verification the row still shows the previous error or Tracker warning; afterwards the torrent is recategorized by its new state.

### 2.1.6 (2026-11-21): download queue and status categories

- The Downloading entry shows total, downloading, and queued counts with icons; clicking it lists downloading and queued torrents.
- Statistics separate cumulative and current-session values, each with its own icon.
- Fixed torrents appearing in several sidebar categories: paused, error, warning, verifying, downloading, and seeding are mutually exclusive; a paused torrent with an error or warning is listed only under Paused.
- Fixed the active count: only torrents downloading or seeding with an actual transfer rate are counted.

### 2.1.5 (2026-11-18): duplicate torrents ignored silently

- Duplicate torrents are skipped without a prompt when adding; the rest are added normally.
- README gains bilingual interface screenshots.

### 2.1.3 (2026-11-17): local diagnostics and login recovery

- Local diagnostics (from 2.1.0): local browser recording, manual export of logs and failure fragments, scoped offline replay; no logging server. See the [diagnostics guide](docs/diagnostics.md) (Chinese).
- Login refresh recovery (2.1.1–2.1.3): reloading after sign-in no longer returns to the start page or flashes the login form; an existing session restores the workspace directly and re-authenticates in the background.
- Unified torrent status: errors and warnings separated, paused shown on its own, consistent icons and progress colors.
- UI-only upgrades and restores on attached Synology setups no longer restart Transmission.
- One-step NAS packaging script (`npm run package:nas`) tests, builds, and produces the offline installer with checksums.

### 2.0.0 (2026-11-16): full rebuild

- Rewritten with Vue 3, TypeScript, Naive UI, and Pinia, shipped as a static package with no runtime dependencies.
- Torrent management, browsing, details, files, Trackers, existing-data matching, server settings, directory dictionary, user labels, configuration exchange, and legacy migration.
- Four layouts, four skins, light/dark modes, Chinese and English.
- Integrated Synology installer (SynoCommunity 4.1.4-32, XDG attachment and login entry), Docker integration, standalone offline installation, backup, and restore.
- Compatible with Transmission 3.00, 4.0.x, and 4.1.4.

<a id="docs"></a>

## Documentation and license

Detailed references below are currently maintained in Chinese. This English README includes the installation and user manuals directly.

- [Deployment, upgrades, uninstall, and reverse proxy](docs/deployment.md)
- [Integrated installer options and restore](docs/integrated-installer.md)
- [Synology packages and containers](docs/synology.md)
- [Synology helper service and background relocation](docs/helper.md) · [twui-helper technical guide](helper/README.md)
- Release notes: [2.2.1](docs/release-2.2.1.md) · [2.1.3](docs/release-2.1.3.md) · [2.1.2](docs/release-2.1.2.md) · [2.1.1](docs/release-2.1.1.md) · [2.1.0](docs/release-2.1.0.md); full history in [Release milestones](#milestones)
- [Local diagnostics and replay](docs/diagnostics.md) · [User troubleshooting checklist](docs/diagnostics-self-check.md)
- [Migration and storage semantics](docs/migration.md)
- [Architecture](docs/architecture.md) · [Theme design](docs/theme-design.md)
- [Testing and reproduction](docs/validation.md) · [Validation evidence](docs/validation-evidence/README.md)
- [Development progress](docs/implementation-progress.md) · [Traceability](docs/traceability.md)
- [OpenSpec design](openspec/changes/rebuild-transmission-web-ui/design.md) · [Tasks](openspec/changes/rebuild-transmission-web-ui/tasks.md)

Licensed under the [MIT License](LICENSE). This release does not include the original implementation; historical source remains available in Git history.

Managed SynoCommunity UI-only upgrades and their restore transactions switch static resources without restarting Transmission. Initial attachment or login-port configuration can still require a restart.
