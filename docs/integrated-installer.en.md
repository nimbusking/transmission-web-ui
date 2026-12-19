# Integrated installer

[简体中文](integrated-installer.md) | **English**

Back to [README](../README.en.md).

## Login entry integration (2.0.0-installer.5) and template v2 (2.2.1)

The released single-file offline script embeds the DSM login entry configuration and its transaction handling, so no separate login fix package is needed. By default, `--login-page auto` configures the system nginx entry for SynoCommunity 4.1.4-32 / 4.1.5-33 installations with authentication enabled and original port 9091, and moves RPC to 9093; the existing username and password are kept. An existing standalone entry is detected automatically and migrated to a switchable versioned directory. Upgrades update the login resources at the same time, so old copies do not linger.

Starting with `2.2.1`, the login entry nginx template is upgraded to **v2**, which adds the same-origin route `location /transmission/helper/` (proxied to `127.0.0.1:9095`) for the optional `twui-helper` background relocation package. The installer embeds both the v1 and v2 templates for byte-for-byte identification:

- **Creating a login entry for the first time**: writes the v2 template directly.
- **Upgrading an existing managed v1 entry**: in a single transaction, backs up v1 → writes v2 → runs `nginx -t` → reloads → verifies that the page returns 200, anonymous RPC returns 401 (without `WWW-Authenticate`), and `/transmission/helper/v1/health` returns 200 or 502 (404 is rejected). If any step fails, it automatically rolls back to v1 and verifies again.
- **Upgrading an existing managed v2 entry**: leaves the nginx configuration unchanged; a UI-only upgrade still neither restarts Transmission nor reloads nginx.
- **Configuration modified externally (matches neither v1 nor v2)**: refuses to overwrite it automatically and leaves it as is.
- **Restore (`--restore`)**: automatically identifies the template version recorded in the backup (2.1.x backups without a template marker are treated as v1) and restores the nginx configuration to exactly the version from before the transaction.
- **Scope**: the `/transmission/helper/` route is **available only in login entry deployments**. The integrated installer manages only the nginx route and static Web resources; it does not install or uninstall the `twui-helper` SPK (see [Synology background relocation](helper.en.md)).

First-time installation and upgrades of an existing entry both go through the same confirmation, backup, and restore transaction. `--check` only checks the configuration and support conditions; it does not change ports or reload nginx. The actual installation checks that the new resources include the login page, and verifies that anonymous HTML is readable, anonymous RPC still returns 401 without a browser challenge header, the helper health path returns 200 or 502, and authenticated RPC and all static resources are consistent. `--restore` also restores the corresponding login entry and does not overwrite other download settings. Custom ports, externally modified configurations, and existing incomplete directories are never overwritten automatically. Docker mode does not configure a login proxy automatically yet; `--login-page on` is explicitly rejected there.

Local integration test: after building `lab/Dockerfile.login-installer-test`, run `tests/install/login-integrated.py` in a container without network access. It uses real Transmission and nginx with simulated DSM package start/stop interfaces, and cannot replace acceptance of persistence across DSM upgrades and restarts.

## Fix for starting from a DSM administrator's home directory (2026-11-16)

When started from an administrator's personal directory, the old preview `2.0.0-nas-preview.20261116.3` switched to `sc-transmission` but inherited a working directory that the service account could not access. The device log showed `find: cannot get current directory: Permission denied`, after which integration failed and restoration began. The fix changes to `/` before integration and before the service-account resource checks, without widening permissions on the administrator's home directory or the Web resources. Progress output was added before and after package restarts, covering both installation and restore. This does not mean that the restore result of the old failed transaction has been verified.

`npm run test:installer:cwd` switches to an unprivileged account in a local container that has no network access and cleans up after itself. The negative control with the fix removed must report the working directory permission error, the check with the fix must pass, and Web files that really are unreadable must still be rejected. It requires the local lab image `twui-lab/synocommunity:4.1.4-32`. The system `find` in this test words its error differently from DSM, but the same working directory permission condition is reproduced.

The user ran `2.0.0-installer.4` on a DS923+ with DSM 7.4.1 and SynoCommunity 4.1.4-32, and confirmed that the full backup, package restart, and page and RPC verification passed. A separate check over ordinary SSH then confirmed that `current` pointed to that version and that the digests of all release files matched. Manual browser acceptance, an actual restore, and persistence across NAS restarts and package upgrades were still to be verified. Old `nas-preview` release attachments are not updated by local fixes and should no longer be used.

## Installation

The user entry point is the release attachment `install-transmission-web-ui.sh`. Download this single file to the NAS and run:

```sh
sudo sh install-transmission-web-ui.sh
```

The official attachment embeds the prebuilt static package from the same release. There is no need to find a separate archive or the three helper scripts, and the NAS needs no Node.js, Python, npm, or Compose. The script prompts for environment selection, authentication, and confirmation of any required restart. Do not mistake the small development entry point in the source repository for the release attachment that carries the offline package; the latter is generated by `scripts/release.mjs`. A public Release attachment can be downloaded from GitHub only after it has actually been uploaded; generating it locally does not publish it.

The script:

- detects the package or container, the real original Web directory, the page, and the RPC handshake;
- checks tools, disk space, archive paths and types, and full digests;
- backs up all old Web resources and the integration information;
- installs into a separate directory, then integrates and restarts if necessary after confirmation;
- checks each new static resource and read-only RPC.

Ordinary errors or interruptions restore the original integration and verify it again. All backups are kept persistently in directories readable only by root. They may contain container credentials, so do not upload them publicly.

## Supported environments

SynoCommunity Transmission 4.1.4-32 / 4.1.5-33 and standalone Docker containers on the local machine are supported.

- **Packages** are integrated through the XDG path of the actual process, without changing the vendor's scripts. An existing old UI in the XDG location is moved unchanged to a retained location in the same directory, and a full copy of its contents is also saved.
- **Docker** integration uses the Engine's structured configuration to preserve fields such as the image ID, environment, volumes (including anonymous volumes), ports, and networks. The old container is stopped and kept. If verification of the new container fails, the new container is removed (its volumes are not deleted) and the old one is restored. Upgrading an existing managed Docker installation only switches resources and does not recreate the container again.

Before doing anything automatically, the script rejects environments it cannot handle safely, including:

- unknown package versions, an existing environment variable that forces the Web root, or an old directory that cannot be verified;
- remote Docker, or containers managed by Compose/Swarm;
- auto-remove containers, random host ports, static container IPs, or sharing another container's network;
- conflicting mounts, or configuration, default download, incomplete, or existing torrent directories outside persistent mounts;
- unknown changes in the container's writable layer.

Only the mounted root directory and Transmission's temporary session files are allowed to be recreated; other custom files inside the image are not ignored. A rejection is explained clearly and happens before any switch; the script does not guess configuration or delete the original environment. These limits do not mean that the daemon and UI in question are incompatible.

## Restore

To restore, use the same script with the backup path printed at the end of installation:

```sh
sudo sh install-transmission-web-ui.sh --restore /backup/directory/printed/by/the/installer
```

State records in the backup directory are used to handle interruptions. If restoration is not complete after a failure, the script prints this command explicitly; it never presents "files copied" as "restore succeeded". If the original container has been replaced externally, the backup is damaged, the original container has been deleted, or the old resources have been modified externally, the script leaves everything in place and does not delete unrelated containers. `SIGKILL` or a power failure prevents exit handling from running; the next restore detects and clears the installation lock left by the dead process. Do not delete the original container or backup before acceptance; the script does not clean them up automatically.

Restore covers only the Web integration. It does not restore torrents or daemon settings, and does not undo RPC changes the user has already made. Browser labels and preferences are not static files, so this script neither migrates nor clears them. The first service restart may briefly stop transfers, and the script warns about this first. `--yes` means accepting that warning; it does not skip safety checks. Authentication uses hidden input and a temporary private curl configuration, so passwords never appear in command arguments or logs.

## Advanced options

Advanced mode still accepts `--archive` (with a same-named `.sha256` file or `--sha256`), `--url`, `--version`, `--prefix`, `--endpoint`, and `--container`. The development entry point, which has no embedded package, by default downloads the GitHub Release attachment with the fixed name `transmission-web-ui.tar.gz` and its `.sha256`; if the download fails, it exits before any switch. `--check` only performs a read-only preflight of the original environment, with no installation or restart.

## Building the deliverable

Builds use an explicit frozen Web directory, so that changes to `dist` from parallel development do not affect them:

```sh
node scripts/release.mjs --version 2.0.0-installer.3 \
  --web-dir .lab/shared-compatibility-verified-release/web \
  --output-dir artifacts/installer-2.0.0-installer.3
```

This command does not build the UI. It outputs the versioned package, a generic download alias, digests, the single-file script carrying the offline package, and that script's digest. The package records both the UI version and the installer delivery version. The delivery version uses its own suffix and never overwrites an existing installation that has the same name but different contents. Reintegrating an installed version requires matching digests; a version whose stored files are damaged cannot be used for rollback.

ACLs on real DSM, the actual behavior of `synopkg`, and persistence across device restarts and upgrades still need to be checked on first use. Local tests use only disposable containers, real 4.1.4, and pinned upstream service scripts; a simulated `synopkg` interface is not equivalent to validation on real DSM.

## Upgrading a managed Synology package

When the XDG link and registration record are consistent and no login entry needs to be created for the first time, an upgrade only switches static resources. It does not stop or start Transmission, and does not reload nginx. Failure rollback and manual restore of such new transactions also keep the service running. First-time integration, first-time creation of a login entry, or restoring an older integration transaction may still require a restart; the confirmation prompt describes exactly what will happen.
