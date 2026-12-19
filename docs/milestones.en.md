# Release milestones

[简体中文](milestones.md) | **English**

Back to [README](../README.en.md).

Public releases only. Versions never published separately (2.1.0–2.1.2, 2.1.9, 2.2.0) are folded into the next public release; version 2.1.4 was skipped.

## 2.3.0 (unreleased): smart upload limits

- The Bandwidth settings add smart upload limits: `twui-helper` keeps adjusting the upload limit on the NAS by hour, time of day, sustained speed, rolling 24 hours, consecutive days, and 30 days. When a budget runs out, seeding continues at the minimum speed.
- Adds runtime logs, an audit log, and an acceptance report; `npm run accept:nas` can check an unattended period with `--audit-hours`.
- `twui-helper` is now 1.1.0 (SPK `1.1.0-0004`); the API stays at v1. See the [2.3.0 release notes](release-2.3.0.md) (Chinese).

## 2.2.2 (2026-12-17): helper log rotation

- `twui-helper` SPK build `1.0.0-0003`: the service rotates its log to `.1` at 10 MiB while running, without restarting the package; crash output is kept separately, and a failed start appends only the output from that start, visible under View Log.
- The Web UI, helper API, and service version are unchanged; devices on `0002` upgrade by manually installing `0003` in Package Center. See the [2.2.2 release notes](release-2.2.2.md) (Chinese).

## 2.2.1 (2026-12-17): Synology background relocation

**New**

- Optional DSM package `twui-helper` 1.0.0 (SPK build `1.0.0-0002`, x86_64, API v1): relocates across volumes or to USB drives in the background with SHA-256 read-back verification, location switch, and source deletion, without blocking Transmission; unfinished jobs resume after a package restart. See [Synology background relocation package](../README.en.md#helper-install).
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

**Validation:** full regression 28/28; DS923+ acceptance (installer v1→v2, SPK install and upgrade, authorization, relocation both ways, cancel, resume after stopping the package mid-copy, `accept:nas` 17/17). See the [2.2.1 release notes](release-2.2.1.md) and [NAS acceptance record](validation-evidence/2.2.1/nas-acceptance.md) (Chinese).

## 2.1.8 (2026-12-13): Transmission 4.1.5 support

- The integrated installer supports SynoCommunity Transmission 4.1.5-33 alongside 4.1.4-32; after the package upgrade from 4.1.4-32 to 4.1.5-33, attached setups keep restart-free UI updates.
- Transmission 4.1.5 has no RPC changes; no UI code changed.
- Validation: real-daemon regression on five Transmission versions, Synology replica simulation, DS923+ acceptance; new unified regression entry point and read-only NAS acceptance script.

## 2.1.7 (2026-11-30): verification status first

- Fixed paused torrents with errors staying under Errors while re-verifying: torrents waiting for or running verification now go under Verifying, and sidebar counts match the list.
- During verification the row still shows the previous error or Tracker warning; afterwards the torrent is recategorized by its new state.

## 2.1.6 (2026-11-21): download queue and status categories

- The Downloading entry shows total, downloading, and queued counts with icons; clicking it lists downloading and queued torrents.
- Statistics separate cumulative and current-session values, each with its own icon.
- Fixed torrents appearing in several sidebar categories: paused, error, warning, verifying, downloading, and seeding are mutually exclusive; a paused torrent with an error or warning is listed only under Paused.
- Fixed the active count: only torrents downloading or seeding with an actual transfer rate are counted.

## 2.1.5 (2026-11-18): duplicate torrents ignored silently

- Duplicate torrents are skipped without a prompt when adding; the rest are added normally.
- README gains bilingual interface screenshots.

## 2.1.3 (2026-11-17): local diagnostics and login recovery

- Local diagnostics (from 2.1.0): local browser recording, manual export of logs and failure fragments, scoped offline replay; no logging server. See the [diagnostics guide](diagnostics.md) (Chinese).
- Login refresh recovery (2.1.1–2.1.3): reloading after sign-in no longer returns to the start page or flashes the login form; an existing session restores the workspace directly and re-authenticates in the background.
- Unified torrent status: errors and warnings separated, paused shown on its own, consistent icons and progress colors.
- UI-only upgrades and restores on attached Synology setups no longer restart Transmission.
- One-step NAS packaging script (`npm run package:nas`) tests, builds, and produces the offline installer with checksums.

## 2.0.0 (2026-11-16): full rebuild

- Rewritten with Vue 3, TypeScript, Naive UI, and Pinia, shipped as a static package with no runtime dependencies.
- Torrent management, browsing, details, files, Trackers, existing-data matching, server settings, directory dictionary, user labels, configuration exchange, and legacy migration.
- Four layouts, four skins, light/dark modes, Chinese and English.
- Integrated Synology installer (SynoCommunity 4.1.4-32, XDG attachment and login entry), Docker integration, standalone offline installation, backup, and restore.
- Compatible with Transmission 3.00, 4.0.x, and 4.1.4.
