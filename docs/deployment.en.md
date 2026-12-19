# Installation, upgrade, and rollback

[简体中文](deployment.md) | **English**

Back to [README](../README.en.md).

Releases are complete prebuilt static resources. The target host only needs an existing Transmission; it does not need Node.js, npm, Python, a compiler, or an external CDN. Only development and validation environments use those tools and Docker.

## Deployment methods compared

| Deployment method                                                | How the Web UI is served                                                                                  | In-page login                                         | Helper service support (background cross-volume relocation)                            | Notes                                                                                                                                                                             |
| ---------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------- | ----------------------------------------------------- | -------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **DSM integrated installer (login entry mode, template v2)**     | DSM system nginx (9091) serves static resources and proxies RPC (9093) and `/transmission/helper/` (9095) | Yes                                                   | **Yes** (requires DSM 7.0+ on x86_64 and manual installation of the `twui-helper` SPK) | The only managed mode that provides the same-origin `/transmission/helper/` route; rerunning the installer upgrades an old v1 entry to v2 automatically, with rollback on failure |
| **DSM SynoCommunity, XDG integration only (`--login-page off`)** | The Transmission daemon serves static resources directly                                                  | The browser shows a Basic authentication prompt first | **No**                                                                                 | No login entry nginx; the frontend's helper probe gets 404 and native moves are kept (including D12 protection)                                                                   |
| **Docker / Container Manager**                                   | Transmission in the container serves static resources                                                     | Depends on your own reverse proxy                     | **No**                                                                                 | The login proxy is not configured automatically, and the `twui-helper` package is not supported                                                                                   |
| **Ordinary Linux service / custom reverse proxy**                | The daemon or your own reverse proxy                                                                      | Depends on the proxy configuration                    | **No**                                                                                 | `twui-helper` is packaged only for Synology DSM 7                                                                                                                                 |

## Offline installation

Place `install.sh`, `transmission-web-ui-<version>.tar.gz`, and the outer `.sha256` for the same version on the target host, and verify the download digest first. The version shown is only an example:

```sh
sha256sum -c transmission-web-ui-2.0.0.tar.gz.sha256
sh install.sh --prefix /absolute/persistent/path/transmission-web-ui --archive transmission-web-ui-2.0.0.tar.gz
```

The installer also checks every file against its internal SHA256SUMS, and rejects abnormal paths, links, and unverified files. `--prefix` takes precedence over the `TWUI_PREFIX` environment variable. You must specify a dedicated absolute path; the root directory and system root directories are not accepted. The installer first checks the capabilities of the system tools and never asks you to install an additional development runtime. Automated runs need no stdin or interactive confirmation.

Directory structure:

```text
transmission-web-ui/
  .twui-managed
  releases/
    2.0.0/
      web/
      VERSION
      SHA256SUMS
  current -> releases/2.0.0/web
  previous -> releases/<previous-version>/web
```

The installer does not modify Transmission's startup scripts or restart the service automatically. For an ordinary Linux service, set `TRANSMISSION_WEB_HOME=/absolute/persistent/path/transmission-web-ui/current` through the persistent environment mechanism it supports, restart it, and open the original `/transmission/web/`. The systemd environment file path, service name, and service user depend on the distribution and service configuration and cannot be hard-coded. After changing the Web root for the first time, confirm that the service is actually using it; in testing, later version switches did not require a daemon restart.

## Docker and DSM

For an existing container, add a read-only mount of the managed parent directory (for example, host prefix → `/web-ui`) and set `TRANSMISSION_WEB_HOME=/web-ui/current`. Keep the existing configuration volume, download volumes, ports, user, and networks. Do not bind `current` on its own, because such a mount may stay bound to the old directory after the symlink is switched.

This project's `lab/` images are for local validation; they are not Transmission images that users must switch to in order to install the UI. Your existing image must honor `TRANSMISSION_WEB_HOME` and allow the service user to read the whole parent directory.

DSM 7.1 uses the Docker package interface; newer DSM versions use Container Manager. Installing the UI does not require adding Compose. For the packaged version, the service account, ACLs, and integration method depend on the package source and version. `synocommunity.sh` is provided for SynoCommunity 4.1.4-32 / 4.1.5-33: after checking the real process and permissions, it integrates through the XDG lookup directory, without modifying the vendor's startup scripts or writing to environment files that do not exist. The local Synology NAS is already deployed; the installation record is for a DS923+ with DSM 7.4.1 and SynoCommunity Transmission 4.1.4-32. For the specific preflight checks, see the [Synology guide](synology.md) (Chinese).

## Upgrade and rollback

```sh
sh install.sh --prefix /absolute/persistent/path/transmission-web-ui --archive transmission-web-ui-2.1.0.tar.gz
sh install.sh --prefix /absolute/persistent/path/transmission-web-ui --rollback 2.0.0
```

`current` is switched atomically only after the new version is fully prepared, and existing versions are kept. A damaged archive, missing permissions, or an installation lock causes a nonzero exit without changing the active version. An installed version is never overwritten in place; activate it with `--rollback VERSION`. Refresh the page after switching to load the new entry. An old page that is still open may hold lazy-loading URLs from the old version, so refresh it before continuing. Old version directories are kept for explicit rollback.

If SynoCommunity XDG integration is bound, first run the adapter's detach, restart the package, and confirm that the original UI is back. The installer refuses a direct uninstall while a binding record exists.

Uninstalling removes only managed releases and links, and refuses to proceed if it finds release entries that do not belong to the installer. It does not change downloaded data, the daemon configuration, or the official UI. Before uninstalling, restore the service's Web root to its original configuration and restart it, then run:

```sh
sh install.sh --prefix /absolute/persistent/path/transmission-web-ui --uninstall
```

## Same-origin reverse proxy

The frontend uses hash routing and relative resource paths, so no server-side SPA fallback is needed. The default runtime configuration is `rpcUrl: ../rpc`:

| External Web UI path     | Corresponding external RPC path |
| ------------------------ | ------------------------------- |
| `/transmission/web/`     | `/transmission/rpc`             |
| `/nas/transmission/web/` | `/nas/transmission/rpc`         |
| `/ui/`                   | `/rpc`                          |

The proxy must forward both static resources and POST RPC requests, and preserve `X-Transmission-Session-Id` in requests and responses, as well as Authorization and Content-Type where needed. Do not cache RPC POST or 409 responses. A 409 is part of the session handshake and should be forwarded unchanged with its session header. When you use the UI's own login, RPC can be protected at the same-origin proxy; credentials are kept only in the current page's memory.

### Custom login page on the original DSM port

HTML served directly by Transmission is also protected by Basic authentication, so replacing the static files alone cannot remove the browser's authentication prompt that appears before the page loads. `release/login-nginx.conf` serves public static pages, forwards only the exact path `/transmission/rpc` to Transmission, which still has password authentication enabled, and hides the `WWW-Authenticate` response header so that a wrong password is reported inside the page. 401 and 409 responses and the session header are left unchanged; RPC is not cached, and requests with side effects are not retried.

Starting with `2.0.0-installer.5`, the single-file installer includes this entry. On DSM with a verified SynoCommunity 4.1.4-32 / 4.1.5-33 package, original port 9091, and password authentication enabled, the default `--login-page auto` uses the system nginx to take over 9091 and moves RPC to 9093; no additional nginx is installed. `--login-page on` explicitly requires support, and `off` keeps the browser's original authentication on devices where the entry has not been configured. An entry from the earlier standalone fix is migrated automatically, and upgrades also update `/usr/local/share/transmission-web-ui-login/web`, so the standalone script does not need to be run again. The RPC password and access restrictions are kept. Old release packages without a login page are rejected before any switch.

Starting with `2.2.1`, the login entry nginx template is upgraded to **v2**. In addition to the existing static resource and `/transmission/rpc` routes, it adds `location /transmission/helper/`, forwarded to `127.0.0.1:9095`. The installer embeds both managed templates, v1 and v2. First-time installation writes v2 directly. When the new installer is rerun on an instance that uses the old v1 template, a single transaction backs up v1, writes v2, runs `nginx -t`, and reloads, then verifies that the page returns 200, RPC returns 401, and `/transmission/helper/v1/health` returns 200 or 502 (not 404). If any step fails, v1 is restored automatically and nginx is reloaded. `--restore` likewise works with v1/v2 backups and older 2.1.x backups. Note that **the same-origin helper route is available only in login entry deployments**. Without the `twui-helper` SPK, the route returns 502 and the frontend shows "not installed", with no effect on the page or RPC; see [Synology background relocation](helper.en.md).

Before running, the installer checks the original service's authentication, the alternate port, management markers, and the nginx configuration. A snapshot of the login resources is included in the same installer backup. Failure recovery and `--restore <this backup directory>` handle both the Web resources and the login entry: a first-time integration is restored to the original authenticated entry on 9091, while an upgrade of an existing entry restores the old login resources and keeps the 9091/9093 layout. The original standalone fix script is only for old fix packages that have not been migrated to the integrated installer. After a forced kill or power failure, you must manually run the restore command given by the integrated installer. Whether the configuration survives a DSM upgrade has not been verified.

Docker mode still supports the original static resource installation, but this version does not automatically migrate the ports of arbitrary containers or create an nginx proxy; an explicit `--login-page on` is rejected with an explanation. A custom login entry for a container can be deployed separately following the configuration principles above. The DSM integration is not claimed to be automatic configuration for every platform.

`npm run test:login-entry` uses a separate local nginx and real Transmission 4.1.4 to verify the public page, rejection of anonymous access and wrong passwords, and the correct password with the 409 session handshake, and completes an actual page login in Chromium. The containers are used only for local testing, and the NAS does not need Docker. This test is not equivalent to acceptance of the DSM installation script on a real device.

The runtime configuration `app-config.json` can be changed to another same-origin RPC path. It must not contain a username or password in the URL, and cross-origin RPC is not accepted. Avoid long-term strong caching of the configuration file and the index page; static resources with content hashes can be cached long term. When HTTPS is terminated at the proxy, the UI and RPC that the browser accesses must remain same-origin.

The local `proxy` profile verified both the `/ui/` and `/nas/transmission/web/` paths and the 409 session header on port 19098. The Python test proxy is used only for experiments. It is not deployed with releases and does not replace your own DSM/Nginx proxy configuration.
