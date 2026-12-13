"""Isolated Docker NAS replica simulation for SynoCommunity 4.1.4-32 -> 4.1.5-33 and 2.1.7 -> 2.1.8."""
import base64
import datetime
import hashlib
import io
import json
import os
import pty
import pwd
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

PKG_ROOT = Path('/var/packages/transmission')
APPSTORE_LINK = Path('/volume1/@appstore/transmission')
APPSTORE_414 = Path('/opt/appstore-4.1.4')
APPSTORE_415 = Path('/opt/appstore-4.1.5')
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

BASELINE_INSTALLER = os.environ.get(
    'TWUI_BASELINE_INSTALLER',
    '/repo/artifacts/baseline-2.1.7/install-transmission-web-ui.sh',
)
CANDIDATE_INSTALLER = os.environ.get(
    'TWUI_TEST_INSTALLER',
    '/repo/artifacts/nas-2.1.8/install-transmission-web-ui.sh',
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
    baseline_index_bytes = (baseline_archive['web'] / 'index.html').read_bytes()
    candidate_index_bytes = (candidate_archive['web'] / 'index.html').read_bytes()

    result = {
        'ok': False,
        'at': datetime.datetime.now(datetime.timezone.utc).isoformat().replace('+00:00', 'Z'),
        'scope': (
            'Docker NAS replica simulation (--network none): SynoCommunity 4.1.4-32 -> 4.1.5-33 '
            'real binary upgrade, baseline 2.1.7 block reproduction, candidate 2.1.8 hot update, '
            'restore to 2.1.7, and re-upgrade to 2.1.8'
        ),
        'installers': {
            'baseline': {
                'path': str(baseline_path),
                'sha256': sha256_file(baseline_path),
                'version': baseline_archive['version'],
            },
            'candidate': {
                'path': str(candidate_path),
                'sha256': sha256_file(candidate_path),
                'version': candidate_archive['version'],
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
        # Step a: Build NAS replica environment & start 4.1.4 daemon
        # ------------------------------------------------------------------
        begin_step('a', 'setup_nas_replica_414')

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
        APPSTORE_LINK.symlink_to(APPSTORE_414)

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
        assert os.path.realpath(pkg_target_link) == str(APPSTORE_414)

        # Vendor fallback UI: mirror across 4.1.4, 4.1.5, and /usr/local (compiled CMAKE_INSTALL_PREFIX).
        vendor_html = b'vendor-ui-preserved\n'
        for web_dir in (
            APPSTORE_414 / 'share/transmission/public_html',
            APPSTORE_415 / 'share/transmission/public_html',
            Path('/usr/local/share/transmission/public_html'),
        ):
            web_dir.mkdir(parents=True, exist_ok=True)
            (web_dir / 'index.html').write_bytes(vendor_html)

        INFO_PATH.write_text(
            'package="transmission"\nmaintainer="SynoCommunity"\nversion="4.1.4-32"\n',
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
        pid_414 = wait_daemon_ready(9091)
        subprocess.run(['synopkg', 'status', 'transmission'], check=True)

        env_keys_414 = proc_env_keys(pid_414)
        for forbidden in FORBIDDEN_ENV_KEYS:
            assert forbidden not in env_keys_414, (
                f'Forbidden env var {forbidden} found in daemon /proc/{pid_414}/environ: {sorted(env_keys_414)}'
            )
        cmdline_414 = proc_cmdline(pid_414)
        expected_cmdline = [
            '/volume1/@appstore/transmission/bin/transmission-daemon',
            '--config-dir',
            '/volume1/@appdata/transmission',
            '--pid-file',
            '/volume1/@appdata/transmission/transmission.pid',
            '--logfile',
            '/volume1/@appdata/transmission/transmission.log',
        ]
        assert cmdline_414 == expected_cmdline, f'Unexpected cmdline: {cmdline_414!r}'
        exe_414 = proc_exe(pid_414)
        assert exe_414 == '/opt/appstore-4.1.4/bin/transmission-daemon', f'Unexpected exe: {exe_414}'

        result['pids']['initial414'] = pid_414
        finish_step(
            {
                'pid': pid_414,
                'exe': exe_414,
                'cmdline': cmdline_414,
                'envKeys': sorted(env_keys_414),
                'forbiddenEnvAbsent': list(FORBIDDEN_ENV_KEYS),
            }
        )

        # ------------------------------------------------------------------
        # Step b: Seed 3 local small torrents & verify 4.1.4 RPC
        # ------------------------------------------------------------------
        begin_step('b', 'seed_torrents_and_verify_414_rpc')

        session_414 = rpc_call(9091, 'session-get')
        version_414 = session_414.get('version', '')
        assert version_414.startswith('4.1.4'), f'Expected 4.1.4 daemon, got: {version_414!r}'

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
                'daemonVersion': version_414,
                'rpcVersion': session_414.get('rpc-version'),
                'torrentCount': len(seeded_hashes),
                'hashes': sorted(seeded_hashes),
            }
        )

        # ------------------------------------------------------------------
        # Step c: Baseline 2.1.7 installer on 4.1.4-32
        # ------------------------------------------------------------------
        begin_step('c', 'install_baseline_217_on_414')

        run_installer(str(baseline_path), '--mode', 'package', '--check', expect_success=True)
        run_installer(str(baseline_path), '--mode', 'package', '--yes', expect_success=True)

        pid_after_217 = daemon_pid()
        result['pids']['afterBaseline217'] = pid_after_217

        settings_217 = read_settings()
        assert settings_217['rpc-port'] == 9093, f"Expected rpc-port 9093, got {settings_217['rpc-port']}"
        assert XDG_LINK.is_symlink() and os.readlink(XDG_LINK) == str(PREFIX_DIR / 'current'), (
            f'Unexpected XDG link target: {os.readlink(XDG_LINK) if XDG_LINK.is_symlink() else None}'
        )
        assert os.readlink(PREFIX_DIR / 'current') == 'releases/2.1.7/web', (
            f"Unexpected current link: {os.readlink(PREFIX_DIR / 'current')}"
        )
        xdg_lines_217 = XDG_REG.read_text(encoding='utf-8').splitlines()
        assert len(xdg_lines_217) >= 4, f'Unexpected .synocommunity-xdg: {xdg_lines_217!r}'
        assert xdg_lines_217[0] == 'twui-synocommunity-xdg-v1'
        assert xdg_lines_217[1] == str(XDG_LINK)
        assert xdg_lines_217[2] == str(PREFIX_DIR / 'current')
        assert xdg_lines_217[3] == '4.1.4-32', f'Expected line 4 = 4.1.4-32, got {xdg_lines_217[3]!r}'

        assert LOGIN_WEB.is_symlink(), f'Expected {LOGIN_WEB} to be a symlink'
        login_web_217 = os.readlink(LOGIN_WEB)

        web_status, _, web_body = http_request('http://127.0.0.1:9091/transmission/web/')
        assert web_status == 200, f'Expected HTTP 200 on 9091 web, got {web_status}'
        assert web_body == baseline_index_bytes, '9091 index.html does not match 2.1.7 archive'

        unauth_status, _, _ = http_request(
            'http://127.0.0.1:9091/transmission/rpc',
            method='POST',
            body=b'{"method":"session-get"}',
            headers={'Content-Type': 'application/json'},
        )
        assert unauth_status == 401, f'Expected HTTP 401 for unauthenticated 9091 RPC, got {unauth_status}'

        session_9091_217 = rpc_call(9091, 'session-get')
        assert session_9091_217.get('version', '').startswith('4.1.4')
        assert get_torrent_hashes(9091) == expected_hashes

        finish_step(
            {
                'pid': pid_after_217,
                'rpcPort': settings_217['rpc-port'],
                'xdgLinkTarget': os.readlink(XDG_LINK),
                'currentTarget': os.readlink(PREFIX_DIR / 'current'),
                'xdgRegistrationLines': xdg_lines_217,
                'loginWebTarget': login_web_217,
                'web9091IndexSha256': sha256_bytes(web_body),
                'unauthRpc9091Status': unauth_status,
            }
        )

        # ------------------------------------------------------------------
        # Step d: Simulate SynoCommunity package upgrade 4.1.4-32 -> 4.1.5-33
        # ------------------------------------------------------------------
        begin_step('d', 'upgrade_package_414_to_415')

        pre_upgrade_pid = daemon_pid()
        set_info_version('4.1.5-33')
        subprocess.run(['synopkg', 'stop', 'transmission'], check=True)
        APPSTORE_LINK.unlink()
        APPSTORE_LINK.symlink_to(APPSTORE_415)
        subprocess.run(['synopkg', 'start', 'transmission'], check=True)
        pid_415 = wait_daemon_ready(9093, previous_pid=pre_upgrade_pid)
        result['pids']['afterUpgrade415'] = pid_415

        exe_415 = proc_exe(pid_415)
        assert exe_415 == '/opt/appstore-4.1.5/bin/transmission-daemon', f'Unexpected 4.1.5 exe: {exe_415}'
        env_keys_415 = proc_env_keys(pid_415)
        for forbidden in FORBIDDEN_ENV_KEYS:
            assert forbidden not in env_keys_415, f'Forbidden env var {forbidden} after 4.1.5 start'

        session_9091_415 = rpc_call(9091, 'session-get')
        session_9093_415 = rpc_call(9093, 'session-get')
        for label, sess in (('9091', session_9091_415), ('9093', session_9093_415)):
            assert sess.get('version', '').startswith('4.1.5'), f'{label} expected 4.1.5, got {sess.get("version")!r}'
            assert sess.get('rpc-version') == 19, f'{label} expected rpc-version 19, got {sess.get("rpc-version")!r}'

        assert get_torrent_hashes(9091) == expected_hashes
        assert get_torrent_hashes(9093) == expected_hashes

        settings_415 = read_settings()
        assert settings_415['rpc-port'] == 9093
        assert os.readlink(XDG_LINK) == str(PREFIX_DIR / 'current')
        assert os.readlink(LOGIN_WEB) == login_web_217

        web_status_415, _, web_body_415 = http_request('http://127.0.0.1:9091/transmission/web/')
        assert web_status_415 == 200
        assert web_body_415 == baseline_index_bytes, '9091 page should still serve 2.1.7 after package upgrade'

        finish_step(
            {
                'pid': pid_415,
                'exe': exe_415,
                'versionVia9091': session_9091_415['version'],
                'versionVia9093': session_9093_415['version'],
                'rpcVersion': session_9091_415['rpc-version'],
                'torrentsPreserved': len(expected_hashes),
                'rpcPort': settings_415['rpc-port'],
            }
        )

        # ------------------------------------------------------------------
        # Step e: Reproduce 2.1.7 block on 4.1.5-33
        # ------------------------------------------------------------------
        begin_step('e', 'reproduce_baseline_217_block_on_415')

        block_code, block_output = run_installer(
            str(baseline_path), '--mode', 'package', '--check', expect_success=False
        )
        assert '4.1.4-32' in block_output, f'Expected "4.1.4-32" in baseline block output:\n{block_output}'

        finish_step(
            {
                'exitCode': block_code,
                'contains41432': True,
            }
        )

        # ------------------------------------------------------------------
        # Step f: Candidate 2.1.8 hot update on 4.1.5-33
        # ------------------------------------------------------------------
        begin_step('f', 'hot_update_candidate_218_on_415')

        settings_before_218 = read_settings()
        xdg_before_218 = XDG_REG.read_text(encoding='utf-8').splitlines()
        login_web_before_218 = os.readlink(LOGIN_WEB)

        run_installer(str(candidate_path), '--mode', 'package', '--check', expect_success=True)

        pid_before_218 = daemon_pid()
        epoch_before_218 = proc_start_epoch(pid_before_218)
        actions_before_218 = SYNOPKG_ACTIONS.read_text(encoding='utf-8')

        run_installer(str(candidate_path), '--mode', 'package', '--yes', expect_success=True)

        pid_after_218 = daemon_pid()
        epoch_after_218 = proc_start_epoch(pid_after_218)
        actions_after_218 = SYNOPKG_ACTIONS.read_text(encoding='utf-8')
        result['pids']['afterCandidate218'] = pid_after_218

        assert pid_after_218 == pid_before_218, f'Daemon restarted: {pid_before_218} -> {pid_after_218}'
        assert epoch_after_218 == epoch_before_218, 'Daemon process start epoch changed'
        assert actions_after_218 == actions_before_218, (
            f'synopkg was invoked during hot update: {actions_after_218[len(actions_before_218):]!r}'
        )

        assert os.readlink(PREFIX_DIR / 'current') == 'releases/2.1.8/web'
        assert os.readlink(PREFIX_DIR / 'previous') == 'releases/2.1.7/web'

        xdg_after_218 = XDG_REG.read_text(encoding='utf-8').splitlines()
        assert xdg_after_218[:3] == xdg_before_218[:3], (
            f'.synocommunity-xdg first 3 lines changed: {xdg_before_218[:3]!r} -> {xdg_after_218[:3]!r}'
        )

        web_status_218, _, web_body_218 = http_request('http://127.0.0.1:9091/transmission/web/')
        assert web_status_218 == 200
        assert web_body_218 == candidate_index_bytes, '9091 index.html does not match 2.1.8 archive'
        verified_asset_count = verify_all_web_assets(9091, candidate_archive['web'])

        login_web_after_218 = os.readlink(LOGIN_WEB)
        assert LOGIN_WEB.is_symlink() and login_web_after_218 != login_web_before_218, (
            f'Login web symlink did not switch: still {login_web_after_218}'
        )
        assert (LOGIN_WEB / 'index.html').read_bytes() == candidate_index_bytes

        session_218 = rpc_call(9091, 'session-get')
        assert session_218.get('version', '').startswith('4.1.5')
        assert session_218.get('rpc-version') == 19
        assert get_torrent_hashes(9091) == expected_hashes

        settings_after_218 = read_settings()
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
            assert settings_after_218.get(key) == settings_before_218.get(key), (
                f'Setting {key} changed during 2.1.8 upgrade'
            )
        assert settings_after_218['rpc-port'] == 9093
        assert settings_after_218['rpc-authentication-required'] is True
        assert settings_after_218['rpc-bind-address'] == '0.0.0.0'
        assert settings_after_218['rpc-host-whitelist-enabled'] is True
        assert settings_after_218['rpc-whitelist-enabled'] is False

        finish_step(
            {
                'pid': pid_after_218,
                'hotUpdateNoRestart': True,
                'currentTarget': os.readlink(PREFIX_DIR / 'current'),
                'previousTarget': os.readlink(PREFIX_DIR / 'previous'),
                'xdgRegistrationLines': xdg_after_218,
                'loginWebTarget': login_web_after_218,
                'verifiedWebAssetCount': verified_asset_count,
                'web9091IndexSha256': sha256_bytes(web_body_218),
                'daemonVersion': session_218['version'],
                'rpcVersion': session_218['rpc-version'],
                'torrentsPreserved': len(expected_hashes),
            }
        )

        # ------------------------------------------------------------------
        # Step g: Rollback to 2.1.7 via --restore, then re-upgrade to 2.1.8
        # ------------------------------------------------------------------
        begin_step('g', 'rollback_to_217_and_reupgrade_218')

        latest_backup = BACKUPS_DIR / (BACKUPS_DIR / 'latest').read_text(encoding='utf-8').strip()
        assert latest_backup.is_dir(), f'Latest backup directory missing: {latest_backup}'
        actions_before_restore = SYNOPKG_ACTIONS.read_text(encoding='utf-8')

        run_installer(str(candidate_path), '--restore', str(latest_backup), '--yes', expect_success=True)

        pid_after_restore = daemon_pid()
        result['pids']['afterRestore217'] = pid_after_restore
        assert pid_after_restore == pid_before_218, 'Daemon restarted during --restore'
        assert proc_start_epoch(pid_after_restore) == epoch_before_218
        assert SYNOPKG_ACTIONS.read_text(encoding='utf-8') == actions_before_restore
        assert os.readlink(PREFIX_DIR / 'current') == 'releases/2.1.7/web'

        web_status_restored, _, web_body_restored = http_request('http://127.0.0.1:9091/transmission/web/')
        assert web_status_restored == 200
        assert web_body_restored == baseline_index_bytes, '9091 page did not restore to 2.1.7'
        assert get_torrent_hashes(9091) == expected_hashes

        run_installer(str(candidate_path), '--mode', 'package', '--yes', expect_success=True)

        pid_after_reupgrade = daemon_pid()
        result['pids']['afterReupgrade218'] = pid_after_reupgrade
        assert pid_after_reupgrade == pid_before_218, 'Daemon restarted during 2.1.8 re-upgrade'
        assert proc_start_epoch(pid_after_reupgrade) == epoch_before_218
        assert SYNOPKG_ACTIONS.read_text(encoding='utf-8') == actions_before_restore
        assert os.readlink(PREFIX_DIR / 'current') == 'releases/2.1.8/web'
        assert os.readlink(PREFIX_DIR / 'previous') == 'releases/2.1.7/web'

        web_status_reupgraded, _, web_body_reupgraded = http_request(
            'http://127.0.0.1:9091/transmission/web/'
        )
        assert web_status_reupgraded == 200
        assert web_body_reupgraded == candidate_index_bytes, '9091 page did not return to 2.1.8'
        assert rpc_call(9091, 'session-get').get('version', '').startswith('4.1.5')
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
