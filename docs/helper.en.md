# Synology background relocation (twui-helper)

[简体中文](helper.md) | **English**

Back to [README](../README.en.md). Available since Web UI 2.2.1. The same package also provides smart upload limits since 1.1.0; see the [smart upload limits guide](upload-policy.md) (Chinese).

When Transmission's own "change location + move files" crosses volumes or targets a USB drive, Transmission copies all the data internally in one go. The whole daemon stops responding and the web page is unusable, possibly for minutes with large files. `twui-helper` is a separate DSM package: the web page only starts relocations and shows progress, and the package copies, verifies, switches the location, and deletes the source in the background. On a DS923+, Transmission's slowest response while relocating 1 GiB to a USB NTFS drive was 39 ms; a native move of 5 GiB to the same drive froze Transmission for 54 seconds.

## Scope

- Synology DSM 7.0 or later, **x86_64 only** (verified on DS923+ / DSM 7.4.1).
- Requires the **Synology login entry** set up by the [integrated installer](../README.en.md#installation), using the v2 template from 2.2.1 onward. Docker, XDG-only attachment, and non-Synology Linux are not supported.
- Optional: without it, the page shows "not installed" and Change location keeps using Transmission's native move.

<a id="install"></a>

## Installation

1. **Upgrade the integrated installer to 2.2.1 or later**. A v1 login entry is upgraded to v2 in the same run and rolled back automatically on failure; an existing v2 entry needs no Transmission restart.
2. Download `twui-helper-1.1.0-0004-x86_64.spk` and its `.sha256` from [Releases](https://github.com/nimbusking/transmission-web-ui/releases) and verify:

   ```sh
   sha256sum -c twui-helper-1.1.0-0004-x86_64.spk.sha256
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

## Maintenance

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

Authorization rules, preflight reason codes, job phases, problem handling, log locations, and troubleshooting are in the [helper guide](helper.md) (Chinese); architecture, interaction with Transmission and the Web UI, and implementation details are in the [twui-helper technical guide](../helper/README.md) (Chinese).

<a id="usage"></a>

## Usage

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

## Troubleshooting

| Symptom                                                  | What to check                                                                                                                                         |
| -------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- |
| Background relocation shows "not installed" or "offline" | Check the SPK is installed and running and the login entry is v2 (rerun the 2.2.1 or later installer); Docker and non-Synology setups are unsupported |
| An authorized root shows "permission denied"             | In the shared folder's permissions, give the internal system user `twui-helper` Read/Write                                                            |
| The relocation panel lists jobs under "Needs attention"  | Check and clean up the listed paths in File Station, then click **Got it**                                                                            |
