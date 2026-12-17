"""Isolated Docker NAS replica simulation for SynoCommunity package and UI upgrade/rollback."""
import base64
import datetime
import hashlib
import io
import json
import os
import pty
import pwd
import re
import select
import shutil
import subprocess
import sys
import tarfile
import time
import traceback
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

RPC_USER = 'lab'
RPC_PASSWORD = 'lab-only-password'
SERVICE_USER = 'sc-transmission'
SERVICE_UID = 12345
SERVICE_GID = 12345

SC_PREVIOUS = os.environ.get('TWUI_SC_PREVIOUS') or '4.1.4-32'
SC_CURRENT = os.environ.get('TWUI_SC_CURRENT') or '4.1.5-33'
SC_PREVIOUS_DAEMON = SC_PREVIOUS.split('-', 1)[0]
SC_CURRENT_DAEMON = SC_CURRENT.split('-', 1)[0]
# First Web UI release whose installer accepts SC_CURRENT (4.1.5-33 support shipped in 2.1.8).
CURRENT_SUPPORTED_SINCE = os.environ.get('TWUI_SC_CURRENT_SUPPORTED_SINCE') or '2.1.8'


def version_tuple(value: str) -> tuple[int, ...]:
    return tuple(int(part) for part in re.match(r'(\d+)\.(\d+)\.(\d+)', value).groups())

PKG_ROOT = Path('/var/packages/transmission')
APPSTORE_LINK = Path('/volume1/@appstore/transmission')
APPSTORE_PREV = Path(f'/opt/appstore-{SC_PREVIOUS_DAEMON}')
APPSTORE_CURR = Path(f'/opt/appstore-{SC_CURRENT_DAEMON}')
APPDATA_DIR = Path('/volume1/@appdata/transmission')
APPHOME_DIR = Path('/volume1/@apphome/transmission')
DOWNLOAD_DIR = Path('/volume1/downloads')
PREFIX_DIR = APPDATA_DIR / 'transmission-web-ui'
BACKUPS_DIR = APPDATA_DIR / '.twui-backups-transmission-web-ui'
XDG_LINK = APPHOME_DIR / '.local/share/transmission/public_html'
XDG_REG = PREFIX_DIR / '.synocommunity-xdg'
LOGIN_ROOT = Path('/usr/local/share/transmission-web-ui-login')
LOGIN_WEB = LOGIN_ROOT / 'web'
SETTINGS_PATH = APPDATA_DIR / 'settings.json'
PID_FILE = APPDATA_DIR / 'transmission.pid'
LOG_FILE = APPDATA_DIR / 'transmission.log'
INFO_PATH = PKG_ROOT / 'INFO'
SYNOPKG_ACTIONS = Path('/tmp/synopkg-actions')
RESULT_PATH = Path('/tmp/nas-simulation-result.json')

BASELINE_VERSION_ENV = (os.environ.get('TWUI_BASELINE_VERSION') or '').strip()
CANDIDATE_VERSION_ENV = (os.environ.get('TWUI_CANDIDATE_VERSION') or '').strip()
BASELINE_INSTALLER = (
    os.environ.get('TWUI_BASELINE_INSTALLER')
    or f'/repo/artifacts/baseline-{BASELINE_VERSION_ENV or "2.1.7"}/install-transmission-web-ui.sh'
)
CANDIDATE_INSTALLER = (
    os.environ.get('TWUI_TEST_INSTALLER')
    or f'/repo/artifacts/nas-{CANDIDATE_VERSION_ENV or "2.1.8"}/install-transmission-web-ui.sh'
)

FORBIDDEN_ENV_KEYS = ('HOME', 'XDG_DATA_HOME', 'TRANSMISSION_WEB_HOME', 'CLUTCH_HOME')


def sanitize(text: str) -> str:
    return text.replace(RPC_PASSWORD, '[test password]')


def log(msg: str) -> None:
    print(sanitize(msg), flush=True)


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open('rb') as f:
        for chunk in iter(lambda: f.read(65536), b''):
            h.update(chunk)
    return h.hexdigest()


def bencode(value) -> bytes:
    if isinstance(value, bytes):
        return f'{len(value)}:'.encode('ascii') + value
    if isinstance(value, str):
        raw = value.encode('utf-8')
        return f'{len(raw)}:'.encode('ascii') + raw
    if isinstance(value, int):
        return f'i{value}e'.encode('ascii')
    if isinstance(value, list):
        return b'l' + b''.join(bencode(item) for item in value) + b'e'
    if isinstance(value, dict):
        items = sorted(
            ((k.encode('utf-8') if isinstance(k, str) else k, v) for k, v in value.items()),
            key=lambda kv: kv[0],
        )
        return b'd' + b''.join(bencode(k) + bencode(v) for k, v in items) + b'e'
    raise TypeError(f'Unsupported bencode type: {type(value)!r}')


def make_local_torrent(name: str, payload: bytes) -> tuple[str, str]:
    info = {
        'length': len(payload),
        'name': name,
        'piece length': 16384,
        'pieces': hashlib.sha1(payload).digest(),
        'private': 1,
    }
    info_hash = hashlib.sha1(bencode(info)).hexdigest()
    metainfo = base64.b64encode(
        bencode({'announce': 'http://127.0.0.1:19999/announce', 'info': info})
    ).decode('ascii')
    return info_hash, metainfo


def extract_bundled_archive(installer_path: Path, dest_dir: Path) -> dict[str, Path]:
    lines = installer_path.read_text(encoding='utf-8').splitlines()
    start = None
    end = None
    for idx, line in enumerate(lines):
        if "cat <<'TWUI_RELEASE_BASE64_END'" in line:
            start = idx + 1
        elif start is not None and line.strip() == 'TWUI_RELEASE_BASE64_END':
            end = idx
            break
    if start is None or end is None:
        raise AssertionError(f'Bundled release archive marker not found in {installer_path}')
    archive_bytes = base64.b64decode(''.join(lines[start:end]))
    if dest_dir.exists():
        shutil.rmtree(dest_dir)
    dest_dir.mkdir(parents=True)
    with tarfile.open(fileobj=io.BytesIO(archive_bytes), mode='r:gz') as tf:
        if hasattr(tarfile, 'data_filter'):
            tf.extractall(dest_dir, filter='data')
        else:
            tf.extractall(dest_dir)
    web_root = dest_dir / 'web'
    assert (web_root / 'index.html').is_file(), f'web/index.html missing in {installer_path}'
    version_file = dest_dir / 'VERSION'
    version = version_file.read_text(encoding='utf-8').strip() if version_file.is_file() else ''
    return {'root': dest_dir, 'web': web_root, 'version': version}


def http_request(
    url: str,
    method: str = 'GET',
    body: bytes | None = None,
    headers: dict[str, str] | None = None,
    timeout: float = 10.0,
) -> tuple[int, dict[str, str], bytes]:
    req = urllib.request.Request(url, data=body, headers=headers or {}, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            return resp.status, {k.lower(): v for k, v in resp.headers.items()}, resp.read()
    except urllib.error.HTTPError as err:
        return err.code, {k.lower(): v for k, v in err.headers.items()}, err.read()


def auth_header(user: str = RPC_USER, password: str = RPC_PASSWORD) -> str:
    token = base64.b64encode(f'{user}:{password}'.encode('utf-8')).decode('ascii')
    return f'Basic {token}'


def rpc_call(port: int, method: str, arguments: dict | None = None, use_auth: bool = True) -> dict:
    url = f'http://127.0.0.1:{port}/transmission/rpc'
    payload = json.dumps(
        {'method': method, **({'arguments': arguments} if arguments is not None else {})}
    ).encode('utf-8')
    headers = {'Content-Type': 'application/json'}
    if use_auth:
        headers['Authorization'] = auth_header()
    status, resp_headers, raw = http_request(url, method='POST', body=payload, headers=headers)
    if status == 409:
        session_id = resp_headers.get('x-transmission-session-id')
        assert session_id, f'HTTP 409 without X-Transmission-Session-Id on port {port}'
        headers['X-Transmission-Session-Id'] = session_id
        status, resp_headers, raw = http_request(url, method='POST', body=payload, headers=headers)
    assert status == 200, f'RPC {method} on port {port} returned HTTP {status}: {raw[:300]!r}'
    parsed = json.loads(raw.decode('utf-8'))
    assert parsed.get('result') == 'success', f'RPC {method} failed: {parsed!r}'
    return parsed.get('arguments', {})


def daemon_pid() -> str:
    return PID_FILE.read_text(encoding='utf-8').strip()


def proc_start_epoch(pid: str) -> str:
    stat_text = Path(f'/proc/{pid}/stat').read_text(encoding='utf-8')
    after_comm = stat_text.rsplit(') ', 1)[1]
    return after_comm.split()[19]


def proc_env_keys(pid: str) -> set[str]:
    raw = subprocess.check_output(
        ['sudo', '-u', SERVICE_USER, 'cat', f'/proc/{pid}/environ'],
        stderr=subprocess.DEVNULL,
    )
    keys = set()
    for entry in raw.split(b'\0'):
        if b'=' in entry:
            keys.add(entry.split(b'=', 1)[0].decode('utf-8', errors='replace'))
    return keys


def proc_exe(pid: str) -> str:
    return subprocess.check_output(
        ['sudo', '-u', SERVICE_USER, 'readlink', f'/proc/{pid}/exe'],
        stderr=subprocess.DEVNULL,
    ).decode('utf-8', errors='replace').strip()


def proc_cmdline(pid: str) -> list[str]:
    raw = Path(f'/proc/{pid}/cmdline').read_bytes()
    return [arg.decode('utf-8', errors='replace') for arg in raw.split(b'\0') if arg]


def read_settings() -> dict:
    return json.loads(SETTINGS_PATH.read_text(encoding='utf-8'))


def set_info_version(version: str) -> None:
    lines = INFO_PATH.read_text(encoding='utf-8').splitlines()
    assert any(line.startswith('version=') for line in lines), 'version line missing in INFO'
    updated = [f'version="{version}"' if line.startswith('version=') else line for line in lines]
    INFO_PATH.write_text('\n'.join(updated) + '\n', encoding='utf-8')


def wait_daemon_ready(expected_port: int, previous_pid: str | None = None, timeout: float = 30.0) -> str:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if PID_FILE.exists():
            pid_text = PID_FILE.read_text(encoding='utf-8').strip()
            if pid_text.isdigit() and pid_text != previous_pid and Path(f'/proc/{pid_text}').exists():
                try:
                    status, _, _ = http_request(
                        f'http://127.0.0.1:{expected_port}/transmission/rpc',
                        method='POST',
                        body=b'{"method":"session-get"}',
                        headers={'Content-Type': 'application/json'},
                        timeout=1.5,
                    )
                    if status in (200, 401, 405, 409):
                        return pid_text
                except (urllib.error.URLError, OSError):
                    pass
        time.sleep(0.1)
    raise AssertionError(f'Transmission daemon did not become ready on port {expected_port}')


def run_installer(installer_path: str, *args: str, expect_success: bool = True) -> tuple[int, str]:
    pid, fd = pty.fork()
    if pid == 0:
        os.execvp('sh', ['sh', installer_path, *args])
    output = b''
    pending = b''
    deadline = time.monotonic() + 180
    prompts = [
        ('Transmission用户名：'.encode('utf-8'), f'{RPC_USER}\n'.encode('utf-8')),
        ('Transmission密码（不回显）：'.encode('utf-8'), f'{RPC_PASSWORD}\n'.encode('utf-8')),
    ]
    status = None
    while time.monotonic() < deadline:
        if select.select([fd], [], [], 0.2)[0]:
            try:
                chunk = os.read(fd, 65536)
            except OSError:
                break
            if not chunk:
                break
            output += chunk
            pending += chunk
            for prompt_bytes, answer_bytes in prompts:
                pos = pending.find(prompt_bytes)
                if pos != -1:
                    os.write(fd, answer_bytes)
                    pending = pending[pos + len(prompt_bytes):]
        ended, wait_status = os.waitpid(pid, os.WNOHANG)
        if ended:
            status = wait_status
            # Drain any remaining buffered pty output.
            while select.select([fd], [], [], 0.05)[0]:
                try:
                    chunk = os.read(fd, 65536)
                except OSError:
                    break
                if not chunk:
                    break
                output += chunk
            break
    else:
        os.kill(pid, 9)
        os.close(fd)
        raise AssertionError('installer timed out: ' + sanitize(output.decode('utf-8', errors='replace')))
    if status is None:
        _, status = os.waitpid(pid, 0)
    os.close(fd)
    exit_code = os.waitstatus_to_exitcode(status)
    text = sanitize(output.decode('utf-8', errors='replace'))
    log(text)
    assert (exit_code == 0) == expect_success, (
        f'Installer {installer_path} {args} exit={exit_code} (expect_success={expect_success}):\n{text}'
    )
    return exit_code, text


def verify_all_web_assets(port: int, web_dir: Path) -> int:
    files = sorted(p for p in web_dir.rglob('*') if p.is_file())
    assert files, f'No web assets found in {web_dir}'
    for file_path in files:
        rel = file_path.relative_to(web_dir).as_posix()
        encoded_rel = urllib.parse.quote(rel, safe='/~._-')
        url = f'http://127.0.0.1:{port}/transmission/web/{encoded_rel}'
        status, _, body = http_request(url, method='GET')
        assert status == 200, f'Asset {rel} returned HTTP {status}'
        expected_hash = sha256_file(file_path)
        actual_hash = sha256_bytes(body)
        assert actual_hash == expected_hash, (
            f'Asset {rel} sha256 mismatch: expected {expected_hash}, got {actual_hash}'
        )
    return len(files)


def get_torrent_hashes(port: int) -> set[str]:
    result = rpc_call(port, 'torrent-get', {'fields': ['id', 'hashString', 'name', 'downloadDir']})
    return {t['hashString'] for t in result.get('torrents', [])}


def main() -> int:
    for var in ('TRANSMISSION_WEB_HOME', 'CLUTCH_HOME', 'XDG_DATA_HOME'):
        os.environ.pop(var, None)

    baseline_path = Path(BASELINE_INSTALLER)
    candidate_path = Path(CANDIDATE_INSTALLER)
    assert baseline_path.is_file(), f'Baseline installer missing: {baseline_path}'
    assert candidate_path.is_file(), f'Candidate installer missing: {candidate_path}'

    baseline_archive = extract_bundled_archive(baseline_path, Path('/tmp/twui-archive-baseline'))
    candidate_archive = extract_bundled_archive(candidate_path, Path('/tmp/twui-archive-candidate'))
    baseline_version = BASELINE_VERSION_ENV or baseline_archive['version'] or '2.1.7'
    candidate_version = CANDIDATE_VERSION_ENV or candidate_archive['version'] or '2.1.8'
    baseline_index_bytes = (baseline_archive['web'] / 'index.html').read_bytes()
    candidate_index_bytes = (candidate_archive['web'] / 'index.html').read_bytes()

    result = {
        'ok': False,
        'at': datetime.datetime.now(datetime.timezone.utc).isoformat().replace('+00:00', 'Z'),
        'scope': (
            f'Docker NAS replica simulation (--network none): SynoCommunity {SC_PREVIOUS} -> {SC_CURRENT} '
            f'real binary upgrade, baseline {baseline_version} block reproduction, candidate {candidate_version} hot update, '
            f'restore to {baseline_version}, and re-upgrade to {candidate_version}'
        ),
        'packageVersions': {
            'previous': SC_PREVIOUS,
            'current': SC_CURRENT,
            'previousDaemon': SC_PREVIOUS_DAEMON,
            'currentDaemon': SC_CURRENT_DAEMON,
        },
        'installers': {
            'baseline': {
                'path': str(baseline_path),
                'sha256': sha256_file(baseline_path),
                'version': baseline_version,
            },
            'candidate': {
                'path': str(candidate_path),
                'sha256': sha256_file(candidate_path),
                'version': candidate_version,
            },
        },
        'paths': {
            'daemonBinary': '/volume1/@appstore/transmission/bin/transmission-daemon',
            'packageVar': str(APPDATA_DIR),
            'packageTarget': str(APPSTORE_LINK),
            'serviceHome': str(APPHOME_DIR),
            'prefix': str(PREFIX_DIR),
            'xdgLink': str(XDG_LINK),
            'xdgRegistration': str(XDG_REG),
            'loginRoot': str(LOGIN_ROOT),
            'loginWebLink': str(LOGIN_WEB),
            'downloadDir': str(DOWNLOAD_DIR),
            'backupsDir': str(BACKUPS_DIR),
        },
        'pids': {},
        'synopkgActions': [],
        'torrents': [],
        'steps': [],
    }

    current_step: dict | None = None

    def begin_step(step_id: str, name: str) -> dict:
        nonlocal current_step
        entry = {'id': step_id, 'name': name, 'passed': False, 'details': {}}
        result['steps'].append(entry)
        current_step = entry
        log(f'=== Step {step_id}: {name} ===')
        return entry

    def finish_step(details: dict) -> None:
        assert current_step is not None
        current_step['details'] = details
        current_step['passed'] = True

    try:
        # ------------------------------------------------------------------
        # Step a: Build NAS replica environment & start previous daemon
        # ------------------------------------------------------------------
        begin_step('a', f'setup_nas_replica_{SC_PREVIOUS_DAEMON}')

        try:
            pwd.getpwnam(SERVICE_USER)
        except KeyError:
            with Path('/etc/passwd').open('a', encoding='utf-8') as f:
                f.write(
                    f'{SERVICE_USER}:x:{SERVICE_UID}:{SERVICE_GID}:Transmission NAS replica:{APPHOME_DIR}:/bin/bash\n'
                )
            with Path('/etc/group').open('a', encoding='utf-8') as f:
                f.write(f'{SERVICE_USER}:x:{SERVICE_GID}:\n')
            with Path('/etc/shadow').open('a', encoding='utf-8') as f:
                f.write(f'{SERVICE_USER}:!:20000:0:99999:7:::\n')

        assert pwd.getpwnam(SERVICE_USER).pw_dir == str(APPHOME_DIR)

        for d in (
            APPSTORE_LINK.parent,
            APPDATA_DIR,
            APPHOME_DIR,
            DOWNLOAD_DIR,
            PKG_ROOT / 'scripts',
            Path('/etc.defaults'),
            Path('/etc/nginx/conf.d'),
        ):
            d.mkdir(parents=True, exist_ok=True)

        if APPSTORE_LINK.is_symlink() or APPSTORE_LINK.exists():
            APPSTORE_LINK.unlink()
        APPSTORE_LINK.symlink_to(APPSTORE_PREV)

        for d in (APPDATA_DIR, APPHOME_DIR, DOWNLOAD_DIR):
            os.chown(d, SERVICE_UID, SERVICE_GID)
            d.chmod(0o755)

        pkg_var_link = PKG_ROOT / 'var'
        if pkg_var_link.is_symlink() or pkg_var_link.exists():
            pkg_var_link.unlink()
        pkg_var_link.symlink_to(APPDATA_DIR)

        pkg_target_link = PKG_ROOT / 'target'
        if pkg_target_link.is_symlink() or pkg_target_link.exists():
            pkg_target_link.unlink()
        pkg_target_link.symlink_to(APPSTORE_LINK)

        assert os.path.realpath(pkg_var_link) == str(APPDATA_DIR)
        assert os.readlink(pkg_target_link) == str(APPSTORE_LINK)
        assert os.path.realpath(pkg_target_link) == str(APPSTORE_PREV)

        # Vendor fallback UI: mirror across previous, current, and /usr/local (compiled CMAKE_INSTALL_PREFIX).
        vendor_html = b'vendor-ui-preserved\n'
        for web_dir in (
            APPSTORE_PREV / 'share/transmission/public_html',
            APPSTORE_CURR / 'share/transmission/public_html',
            Path('/usr/local/share/transmission/public_html'),
        ):
            web_dir.mkdir(parents=True, exist_ok=True)
            (web_dir / 'index.html').write_bytes(vendor_html)

        INFO_PATH.write_text(
            f'package="transmission"\nmaintainer="SynoCommunity"\nversion="{SC_PREVIOUS}"\n',
            encoding='utf-8',
        )
        Path('/etc.defaults/VERSION').write_text('DSM simulation only\n', encoding='utf-8')

        upstream_dir = Path('/repo/.lab/synocommunity-upstream')
        upstream_sss = upstream_dir / 'start-stop-status'
        upstream_setup = upstream_dir / 'service-setup.sh'
        assert upstream_sss.is_file(), f'Missing upstream script: {upstream_sss}'
        assert upstream_setup.is_file(), f'Missing upstream script: {upstream_setup}'

        shutil.copyfile(upstream_sss, PKG_ROOT / 'scripts/start-stop-status')
        (PKG_ROOT / 'scripts/start-stop-status').chmod(0o755)
        service_setup_header = (
            '# Generated variable subset corresponding to spksrc.service.mk; no custom hooks.\n'
            'USER=transmission\n'
            'EFF_USER=sc-transmission\n'
            'LOG_FILE="${SYNOPKG_PKGVAR}/${SYNOPKG_PKGNAME}.log"\n'
            'PID_FILE="${SYNOPKG_PKGVAR}/${SYNOPKG_PKGNAME}.pid"\n'
        )
        (PKG_ROOT / 'scripts/service-setup').write_text(
            service_setup_header + upstream_setup.read_text(encoding='utf-8'),
            encoding='utf-8',
        )

        initial_settings = {
            'dht-enabled': False,
            'download-dir': str(DOWNLOAD_DIR),
            'lpd-enabled': False,
            'pex-enabled': False,
            'port-forwarding-enabled': False,
            'rpc-authentication-required': True,
            'rpc-bind-address': '0.0.0.0',
            'rpc-enabled': True,
            'rpc-host-whitelist': '',
            'rpc-host-whitelist-enabled': True,
            'rpc-password': RPC_PASSWORD,
            'rpc-port': 9091,
            'rpc-url': '/transmission/',
            'rpc-username': RPC_USER,
            'rpc-whitelist-enabled': False,
        }
        SETTINGS_PATH.write_text(json.dumps(initial_settings, indent=4) + '\n', encoding='utf-8')
        os.chown(SETTINGS_PATH, SERVICE_UID, SERVICE_GID)
        SETTINGS_PATH.chmod(0o600)

        Path('/etc/nginx/nginx.conf').write_text(
            'user www-data;\nevents {}\nhttp { include /etc/nginx/mime.types; include conf.d/http.*.conf; }\n',
            encoding='utf-8',
        )
        subprocess.run(['nginx'], check=True)

        fake_synopkg = Path('/usr/local/bin/synopkg')
        fake_synopkg.write_text(
            '''#!/bin/sh
set -eu
action=$1
printf '%s\\n' "$action" >> /tmp/synopkg-actions
if [ "$action" = restart ]; then
  "$0" stop transmission
  exec "$0" start transmission
fi
exec sudo -u sc-transmission env -i \\
  PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \\
  SYNOPKG_PKGNAME=transmission \\
  SYNOPKG_DSM_VERSION_MAJOR=7 \\
  SYNOPKG_PKGDEST=/volume1/@appstore/transmission \\
  SYNOPKG_PKGVAR=/volume1/@appdata/transmission \\
  SYNOPKG_PKGTMP=/tmp \\
  /bin/bash /var/packages/transmission/scripts/start-stop-status "$action"
''',
            encoding='utf-8',
        )
        fake_synopkg.chmod(0o755)
        SYNOPKG_ACTIONS.write_text('', encoding='utf-8')

        subprocess.run(['synopkg', 'start', 'transmission'], check=True)
        pid_prev = wait_daemon_ready(9091)
        subprocess.run(['synopkg', 'status', 'transmission'], check=True)

        env_keys_prev = proc_env_keys(pid_prev)
        for forbidden in FORBIDDEN_ENV_KEYS:
            assert forbidden not in env_keys_prev, (
                f'Forbidden env var {forbidden} found in daemon /proc/{pid_prev}/environ: {sorted(env_keys_prev)}'
            )
        cmdline_prev = proc_cmdline(pid_prev)
        expected_cmdline = [
            '/volume1/@appstore/transmission/bin/transmission-daemon',
            '--config-dir',
            '/volume1/@appdata/transmission',
            '--pid-file',
            '/volume1/@appdata/transmission/transmission.pid',
            '--logfile',
            '/volume1/@appdata/transmission/transmission.log',
        ]
        assert cmdline_prev == expected_cmdline, f'Unexpected cmdline: {cmdline_prev!r}'
        exe_prev = proc_exe(pid_prev)
        expected_prev_exe = f'/opt/appstore-{SC_PREVIOUS_DAEMON}/bin/transmission-daemon'
        assert exe_prev == expected_prev_exe, f'Unexpected exe: {exe_prev} (expected {expected_prev_exe})'

        result['pids']['initialPrevious'] = pid_prev
        finish_step(
            {
                'pid': pid_prev,
                'exe': exe_prev,
                'cmdline': cmdline_prev,
                'envKeys': sorted(env_keys_prev),
                'forbiddenEnvAbsent': list(FORBIDDEN_ENV_KEYS),
            }
        )

        # ------------------------------------------------------------------
        # Step b: Seed 3 local small torrents & verify previous daemon RPC
        # ------------------------------------------------------------------
        begin_step('b', f'seed_torrents_and_verify_{SC_PREVIOUS_DAEMON}_rpc')

        session_prev = rpc_call(9091, 'session-get')
        version_prev = session_prev.get('version', '')
        assert version_prev.startswith(SC_PREVIOUS_DAEMON), (
            f'Expected {SC_PREVIOUS_DAEMON} daemon, got: {version_prev!r}'
        )

        expected_hashes: set[str] = set()
        for idx in (1, 2, 3):
            fname = f'nas-sim-fixture-{idx}.bin'
            payload = f'NAS simulation local fixture #{idx}\n'.encode('utf-8') * (idx * 32)
            fpath = DOWNLOAD_DIR / fname
            fpath.write_bytes(payload)
            os.chown(fpath, SERVICE_UID, SERVICE_GID)
            info_hash, metainfo = make_local_torrent(fname, payload)
            added = rpc_call(
                9091,
                'torrent-add',
                {'metainfo': metainfo, 'download-dir': str(DOWNLOAD_DIR), 'paused': True},
            )
            added_obj = added.get('torrent-added') or added.get('torrent-duplicate')
            assert added_obj and added_obj.get('hashString') == info_hash, (
                f'Unexpected torrent-add result: {added!r}'
            )
            expected_hashes.add(info_hash)

        seeded_hashes = get_torrent_hashes(9091)
        assert seeded_hashes == expected_hashes and len(seeded_hashes) == 3, (
            f'Seeded hashes mismatch: {seeded_hashes!r} != {expected_hashes!r}'
        )
        result['torrents'] = sorted(expected_hashes)
        finish_step(
            {
                'daemonVersion': version_prev,
                'rpcVersion': session_prev.get('rpc-version'),
                'torrentCount': len(seeded_hashes),
                'hashes': sorted(seeded_hashes),
            }
        )

        # ------------------------------------------------------------------
        # Step c: Baseline installer on previous SynoCommunity package
        # ------------------------------------------------------------------
        begin_step('c', f'install_baseline_{baseline_version}_on_{SC_PREVIOUS_DAEMON}')

        run_installer(str(baseline_path), '--mode', 'package', '--check', expect_success=True)
        run_installer(str(baseline_path), '--mode', 'package', '--yes', expect_success=True)

        pid_after_baseline = daemon_pid()
        result['pids']['afterBaseline'] = pid_after_baseline

        settings_baseline = read_settings()
        assert settings_baseline['rpc-port'] == 9093, f"Expected rpc-port 9093, got {settings_baseline['rpc-port']}"
        assert XDG_LINK.is_symlink() and os.readlink(XDG_LINK) == str(PREFIX_DIR / 'current'), (
            f'Unexpected XDG link target: {os.readlink(XDG_LINK) if XDG_LINK.is_symlink() else None}'
        )
        assert os.readlink(PREFIX_DIR / 'current') == f'releases/{baseline_version}/web', (
            f"Unexpected current link: {os.readlink(PREFIX_DIR / 'current')}"
        )
        xdg_lines_baseline = XDG_REG.read_text(encoding='utf-8').splitlines()
        assert len(xdg_lines_baseline) >= 4, f'Unexpected .synocommunity-xdg: {xdg_lines_baseline!r}'
        assert xdg_lines_baseline[0] == 'twui-synocommunity-xdg-v1'
        assert xdg_lines_baseline[1] == str(XDG_LINK)
        assert xdg_lines_baseline[2] == str(PREFIX_DIR / 'current')
        assert xdg_lines_baseline[3] == SC_PREVIOUS, (
            f'Expected line 4 = {SC_PREVIOUS}, got {xdg_lines_baseline[3]!r}'
        )

        assert LOGIN_WEB.is_symlink(), f'Expected {LOGIN_WEB} to be a symlink'
        login_web_baseline = os.readlink(LOGIN_WEB)

        web_status, _, web_body = http_request('http://127.0.0.1:9091/transmission/web/')
        assert web_status == 200, f'Expected HTTP 200 on 9091 web, got {web_status}'
        assert web_body == baseline_index_bytes, f'9091 index.html does not match {baseline_version} archive'

        unauth_status, _, _ = http_request(
            'http://127.0.0.1:9091/transmission/rpc',
            method='POST',
            body=b'{"method":"session-get"}',
            headers={'Content-Type': 'application/json'},
        )
        assert unauth_status == 401, f'Expected HTTP 401 for unauthenticated 9091 RPC, got {unauth_status}'

        session_9091_baseline = rpc_call(9091, 'session-get')
        assert session_9091_baseline.get('version', '').startswith(SC_PREVIOUS_DAEMON)
        assert get_torrent_hashes(9091) == expected_hashes

        finish_step(
            {
                'pid': pid_after_baseline,
                'rpcPort': settings_baseline['rpc-port'],
                'xdgLinkTarget': os.readlink(XDG_LINK),
                'currentTarget': os.readlink(PREFIX_DIR / 'current'),
                'xdgRegistrationLines': xdg_lines_baseline,
                'loginWebTarget': login_web_baseline,
                'web9091IndexSha256': sha256_bytes(web_body),
                'unauthRpc9091Status': unauth_status,
            }
        )

        # ------------------------------------------------------------------
        # Step d: Simulate SynoCommunity package upgrade previous -> current
        # ------------------------------------------------------------------
        begin_step('d', f'upgrade_package_{SC_PREVIOUS_DAEMON}_to_{SC_CURRENT_DAEMON}')

        pre_upgrade_pid = daemon_pid()
        set_info_version(SC_CURRENT)
        subprocess.run(['synopkg', 'stop', 'transmission'], check=True)
        APPSTORE_LINK.unlink()
        APPSTORE_LINK.symlink_to(APPSTORE_CURR)
        subprocess.run(['synopkg', 'start', 'transmission'], check=True)
        pid_curr = wait_daemon_ready(9093, previous_pid=pre_upgrade_pid)
        result['pids']['afterUpgradeCurrent'] = pid_curr

        exe_curr = proc_exe(pid_curr)
        expected_curr_exe = f'/opt/appstore-{SC_CURRENT_DAEMON}/bin/transmission-daemon'
        assert exe_curr == expected_curr_exe, (
            f'Unexpected {SC_CURRENT_DAEMON} exe: {exe_curr} (expected {expected_curr_exe})'
        )
        env_keys_curr = proc_env_keys(pid_curr)
        for forbidden in FORBIDDEN_ENV_KEYS:
            assert forbidden not in env_keys_curr, (
                f'Forbidden env var {forbidden} after {SC_CURRENT_DAEMON} start'
            )

        session_9091_curr = rpc_call(9091, 'session-get')
        session_9093_curr = rpc_call(9093, 'session-get')
        for label, sess in (('9091', session_9091_curr), ('9093', session_9093_curr)):
            assert sess.get('version', '').startswith(SC_CURRENT_DAEMON), (
                f'{label} expected {SC_CURRENT_DAEMON}, got {sess.get("version")!r}'
            )
            assert sess.get('rpc-version') == 19, f'{label} expected rpc-version 19, got {sess.get("rpc-version")!r}'

        assert get_torrent_hashes(9091) == expected_hashes
        assert get_torrent_hashes(9093) == expected_hashes

        settings_curr = read_settings()
        assert settings_curr['rpc-port'] == 9093
        assert os.readlink(XDG_LINK) == str(PREFIX_DIR / 'current')
        assert os.readlink(LOGIN_WEB) == login_web_baseline

        web_status_curr, _, web_body_curr = http_request('http://127.0.0.1:9091/transmission/web/')
        assert web_status_curr == 200
        assert web_body_curr == baseline_index_bytes, (
            f'9091 page should still serve {baseline_version} after package upgrade'
        )

        finish_step(
            {
                'pid': pid_curr,
                'exe': exe_curr,
                'versionVia9091': session_9091_curr['version'],
                'versionVia9093': session_9093_curr['version'],
                'rpcVersion': session_9091_curr['rpc-version'],
                'torrentsPreserved': len(expected_hashes),
                'rpcPort': settings_curr['rpc-port'],
            }
        )

        # ------------------------------------------------------------------
        # Step e: Reproduce baseline installer block on current package
        # ------------------------------------------------------------------
        # SC_CURRENT support landed in CURRENT_SUPPORTED_SINCE. An older baseline
        # must reproduce the block; a newer one must accept the package as-is.
        baseline_blocks = version_tuple(baseline_version) < version_tuple(CURRENT_SUPPORTED_SINCE)
        if baseline_blocks:
            begin_step('e', f'reproduce_baseline_{baseline_version}_block_on_{SC_CURRENT_DAEMON}')
            block_code, block_output = run_installer(
                str(baseline_path), '--mode', 'package', '--check', expect_success=False
            )
            assert SC_PREVIOUS in block_output, f'Expected "{SC_PREVIOUS}" in baseline block output:\n{block_output}'
            finish_step(
                {
                    'exitCode': block_code,
                    'containsPreviousPackageVersion': True,
                    'previousPackageVersion': SC_PREVIOUS,
                }
            )
        else:
            begin_step('e', f'baseline_{baseline_version}_accepts_{SC_CURRENT_DAEMON}')
            check_code, _ = run_installer(str(baseline_path), '--mode', 'package', '--check', expect_success=True)
            finish_step(
                {
                    'exitCode': check_code,
                    'baselineSupportsCurrentPackage': True,
                    'currentSupportedSince': CURRENT_SUPPORTED_SINCE,
                }
            )

        # ------------------------------------------------------------------
        # Step f: Candidate hot update on current package
        # ------------------------------------------------------------------
        begin_step('f', f'hot_update_candidate_{candidate_version}_on_{SC_CURRENT_DAEMON}')

        settings_before_candidate = read_settings()
        xdg_before_candidate = XDG_REG.read_text(encoding='utf-8').splitlines()
        login_web_before_candidate = os.readlink(LOGIN_WEB)

        run_installer(str(candidate_path), '--mode', 'package', '--check', expect_success=True)

        pid_before_candidate = daemon_pid()
        epoch_before_candidate = proc_start_epoch(pid_before_candidate)
        actions_before_candidate = SYNOPKG_ACTIONS.read_text(encoding='utf-8')

        run_installer(str(candidate_path), '--mode', 'package', '--yes', expect_success=True)

        pid_after_candidate = daemon_pid()
        epoch_after_candidate = proc_start_epoch(pid_after_candidate)
        actions_after_candidate = SYNOPKG_ACTIONS.read_text(encoding='utf-8')
        result['pids']['afterCandidate'] = pid_after_candidate

        assert pid_after_candidate == pid_before_candidate, (
            f'Daemon restarted: {pid_before_candidate} -> {pid_after_candidate}'
        )
        assert epoch_after_candidate == epoch_before_candidate, 'Daemon process start epoch changed'
        assert actions_after_candidate == actions_before_candidate, (
            f'synopkg was invoked during hot update: {actions_after_candidate[len(actions_before_candidate):]!r}'
        )

        assert os.readlink(PREFIX_DIR / 'current') == f'releases/{candidate_version}/web'
        assert os.readlink(PREFIX_DIR / 'previous') == f'releases/{baseline_version}/web'

        xdg_after_candidate = XDG_REG.read_text(encoding='utf-8').splitlines()
        assert xdg_after_candidate[:3] == xdg_before_candidate[:3], (
            f'.synocommunity-xdg first 3 lines changed: {xdg_before_candidate[:3]!r} -> {xdg_after_candidate[:3]!r}'
        )

        web_status_candidate, _, web_body_candidate = http_request('http://127.0.0.1:9091/transmission/web/')
        assert web_status_candidate == 200
        assert web_body_candidate == candidate_index_bytes, (
            f'9091 index.html does not match {candidate_version} archive'
        )
        verified_asset_count = verify_all_web_assets(9091, candidate_archive['web'])

        login_web_after_candidate = os.readlink(LOGIN_WEB)
        assert LOGIN_WEB.is_symlink() and login_web_after_candidate != login_web_before_candidate, (
            f'Login web symlink did not switch: still {login_web_after_candidate}'
        )
        assert (LOGIN_WEB / 'index.html').read_bytes() == candidate_index_bytes

        session_candidate = rpc_call(9091, 'session-get')
        assert session_candidate.get('version', '').startswith(SC_CURRENT_DAEMON)
        assert session_candidate.get('rpc-version') == 19
        assert get_torrent_hashes(9091) == expected_hashes

        settings_after_candidate = read_settings()
        for key in (
            'rpc-port',
            'rpc-authentication-required',
            'rpc-username',
            'rpc-password',
            'rpc-bind-address',
            'rpc-host-whitelist-enabled',
            'rpc-whitelist-enabled',
            'rpc-url',
            'download-dir',
            'dht-enabled',
            'pex-enabled',
            'lpd-enabled',
            'port-forwarding-enabled',
        ):
            assert settings_after_candidate.get(key) == settings_before_candidate.get(key), (
                f'Setting {key} changed during {candidate_version} upgrade'
            )
        assert settings_after_candidate['rpc-port'] == 9093
        assert settings_after_candidate['rpc-authentication-required'] is True
        assert settings_after_candidate['rpc-bind-address'] == '0.0.0.0'
        assert settings_after_candidate['rpc-host-whitelist-enabled'] is True
        assert settings_after_candidate['rpc-whitelist-enabled'] is False

        finish_step(
            {
                'pid': pid_after_candidate,
                'hotUpdateNoRestart': True,
                'currentTarget': os.readlink(PREFIX_DIR / 'current'),
                'previousTarget': os.readlink(PREFIX_DIR / 'previous'),
                'xdgRegistrationLines': xdg_after_candidate,
                'loginWebTarget': login_web_after_candidate,
                'verifiedWebAssetCount': verified_asset_count,
                'web9091IndexSha256': sha256_bytes(web_body_candidate),
                'daemonVersion': session_candidate['version'],
                'rpcVersion': session_candidate['rpc-version'],
                'torrentsPreserved': len(expected_hashes),
            }
        )

        # ------------------------------------------------------------------
        # Step g: Rollback to baseline via --restore, then re-upgrade to candidate
        # ------------------------------------------------------------------
        begin_step('g', f'rollback_to_{baseline_version}_and_reupgrade_{candidate_version}')

        latest_backup = BACKUPS_DIR / (BACKUPS_DIR / 'latest').read_text(encoding='utf-8').strip()
        assert latest_backup.is_dir(), f'Latest backup directory missing: {latest_backup}'
        actions_before_restore = SYNOPKG_ACTIONS.read_text(encoding='utf-8')

        run_installer(str(candidate_path), '--restore', str(latest_backup), '--yes', expect_success=True)

        pid_after_restore = daemon_pid()
        result['pids']['afterRestoreBaseline'] = pid_after_restore
        assert pid_after_restore == pid_before_candidate, 'Daemon restarted during --restore'
        assert proc_start_epoch(pid_after_restore) == epoch_before_candidate
        assert SYNOPKG_ACTIONS.read_text(encoding='utf-8') == actions_before_restore
        assert os.readlink(PREFIX_DIR / 'current') == f'releases/{baseline_version}/web'

        web_status_restored, _, web_body_restored = http_request('http://127.0.0.1:9091/transmission/web/')
        assert web_status_restored == 200
        assert web_body_restored == baseline_index_bytes, f'9091 page did not restore to {baseline_version}'
        assert get_torrent_hashes(9091) == expected_hashes

        run_installer(str(candidate_path), '--mode', 'package', '--yes', expect_success=True)

        pid_after_reupgrade = daemon_pid()
        result['pids']['afterReupgradeCandidate'] = pid_after_reupgrade
        assert pid_after_reupgrade == pid_before_candidate, (
            f'Daemon restarted during {candidate_version} re-upgrade'
        )
        assert proc_start_epoch(pid_after_reupgrade) == epoch_before_candidate
        assert SYNOPKG_ACTIONS.read_text(encoding='utf-8') == actions_before_restore
        assert os.readlink(PREFIX_DIR / 'current') == f'releases/{candidate_version}/web'
        assert os.readlink(PREFIX_DIR / 'previous') == f'releases/{baseline_version}/web'

        web_status_reupgraded, _, web_body_reupgraded = http_request(
            'http://127.0.0.1:9091/transmission/web/'
        )
        assert web_status_reupgraded == 200
        assert web_body_reupgraded == candidate_index_bytes, (
            f'9091 page did not return to {candidate_version}'
        )
        assert rpc_call(9091, 'session-get').get('version', '').startswith(SC_CURRENT_DAEMON)
        assert get_torrent_hashes(9091) == expected_hashes

        finish_step(
            {
                'restoredFrom': str(latest_backup),
                'pidAfterRestore': pid_after_restore,
                'pidAfterReupgrade': pid_after_reupgrade,
                'hotRestoreAndReupgrade': True,
                'currentTarget': os.readlink(PREFIX_DIR / 'current'),
                'previousTarget': os.readlink(PREFIX_DIR / 'previous'),
                'loginWebTarget': os.readlink(LOGIN_WEB),
                'torrentsPreserved': len(expected_hashes),
            }
        )

        result['ok'] = True
        return 0
    except Exception as exc:
        err_msg = sanitize(f'{type(exc).__name__}: {exc}')
        if current_step is not None and not current_step['passed']:
            current_step['error'] = err_msg
        result['error'] = err_msg
        log(sanitize(traceback.format_exc()))
        return 1
    finally:
        if SYNOPKG_ACTIONS.is_file():
            result['synopkgActions'] = [
                line for line in SYNOPKG_ACTIONS.read_text(encoding='utf-8').splitlines() if line
            ]
        pretty = sanitize(json.dumps(result, ensure_ascii=False, indent=2) + '\n')
        assert RPC_PASSWORD not in pretty, 'Test password leaked into result JSON'
        RESULT_PATH.write_text(pretty, encoding='utf-8')
        compact = sanitize(json.dumps(result, ensure_ascii=False))
        assert RPC_PASSWORD not in compact, 'Test password leaked into compact result JSON'
        print(compact, flush=True)


if __name__ == '__main__':
    sys.exit(main())
