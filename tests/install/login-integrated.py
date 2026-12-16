"""Isolated Linux simulation: actual installer, nginx and Transmission; no NAS mutations."""
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, HTTPServer
import hashlib
import json
import os
from pathlib import Path
import pty
import select
import shutil
import subprocess
import tempfile
import threading
import time
import urllib.error
import urllib.request

os.environ.pop('TRANSMISSION_WEB_HOME', None)
subprocess.run(['sh', '/repo/lab/synocommunity-setup.sh'], check=True)
info_path = Path('/var/packages/transmission/INFO')

v1_template_bytes = Path('/repo/release/installer/login-nginx-v1.conf').read_bytes()
v2_template_bytes = Path('/repo/release/login-nginx.conf').read_bytes()
assert v1_template_bytes != v2_template_bytes, 'v1 and v2 templates must differ'


def read_package_version():
    for line in info_path.read_text().splitlines():
        if line.startswith('version='):
            return line.split('=', 1)[1].strip().strip('"')
    raise AssertionError('version line missing in package INFO')


def set_package_version(version):
    lines = info_path.read_text().splitlines()
    assert any(line.startswith('version=') for line in lines), 'version line missing in package INFO'
    updated = [f'version="{version}"' if line.startswith('version=') else line for line in lines]
    info_path.write_text('\n'.join(updated) + '\n')


initial_package_version = os.environ.get('TWUI_TEST_INITIAL_PACKAGE_VERSION')
if initial_package_version:
    set_package_version(initial_package_version)
settings = Path('/var/packages/transmission/var/settings.json')
data = json.loads(settings.read_text())
data.update({'rpc-authentication-required': True, 'rpc-username': 'lab', 'rpc-password': 'lab-only-password'})
settings.write_text(json.dumps(data, indent=4))
Path('/etc.defaults').mkdir(exist_ok=True)
Path('/etc.defaults/VERSION').write_text('DSM simulation only\n')
Path('/usr/local/bin/synopkg').write_text('''#!/bin/sh
printf "%s\n" "$1" >> /tmp/synopkg-actions
if [ "$1" = restart ]; then "$0" stop transmission && exec "$0" start transmission; fi
export SYNOPKG_PKGNAME=transmission SYNOPKG_DSM_VERSION_MAJOR=7
export SYNOPKG_PKGDEST=/var/packages/transmission/target SYNOPKG_PKGVAR=/var/packages/transmission/var SYNOPKG_PKGTMP=/tmp
unset TRANSMISSION_WEB_HOME CLUTCH_HOME XDG_DATA_HOME
exec sudo -E -u sc-transmission env HOME=/var/packages/transmission/var /bin/bash /var/packages/transmission/scripts/start-stop-status "$1"
''')
Path('/usr/local/bin/synopkg').chmod(0o755)
Path('/etc/nginx/nginx.conf').write_text('user www-data;\nevents {}\nhttp { include /etc/nginx/mime.types; include conf.d/http.*.conf; }\n')
subprocess.run(['nginx'], check=True)
subprocess.run(['synopkg', 'start', 'transmission'], check=True)
candidate_installer = os.environ.get('TWUI_TEST_INSTALLER', '/repo/artifacts/installer-2.0.0-installer.5/install-transmission-web-ui.sh')
candidate_archive = os.environ.get('TWUI_TEST_ARCHIVE')
installer = candidate_installer
backups = Path('/var/packages/transmission/var/.twui-backups-transmission-web-ui')
root = Path('/usr/local/share/transmission-web-ui-login')
config = Path('/etc/nginx/conf.d/http.transmission-web-ui-login.conf')


def run(*args, success=True, env=None):
    effective_args = list(args)
    if (
        installer == candidate_installer
        and candidate_archive
        and '--archive' not in effective_args
        and '--restore' not in effective_args
        and '--check' not in effective_args
    ):
        effective_args.extend(['--archive', candidate_archive])
    pid, fd = pty.fork()
    if pid == 0:
        if env is not None:
            os.execvpe('sh', ['sh', installer, *effective_args], env)
        else:
            os.execvp('sh', ['sh', installer, *effective_args])
    output = b''
    pending = b''
    deadline = time.monotonic() + 180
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
            for prompt, answer in [('Transmission用户名：', 'lab\n'), ('Transmission密码（不回显）：', 'lab-only-password\n')]:
                if prompt.encode() in pending:
                    os.write(fd, answer.encode())
                    pending = b''
        ended, status = os.waitpid(pid, os.WNOHANG)
        if ended:
            break
    else:
        os.kill(pid, 9)
        raise AssertionError('installer timed out: ' + output.decode(errors='replace'))
    try:
        _, status = os.waitpid(pid, 0)
    except ChildProcessError:
        pass
    os.close(fd)
    text = output.decode(errors='replace')
    print(text.replace('lab-only-password', '[test password]'))
    assert (os.waitstatus_to_exitcode(status) == 0) == success, text
    return text


def daemon_pid():
    return Path('/var/packages/transmission/var/transmission.pid').read_text().strip()


def port():
    return json.loads(settings.read_text())['rpc-port']


def http_request(url, method='GET', timeout=5):
    req = urllib.request.Request(url, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            return resp.status, resp.read(), dict(resp.headers.items())
    except urllib.error.HTTPError as err:
        return err.code, err.read(), dict(err.headers.items())


def wait_http_status(url, expected_codes, method='GET', timeout=15):
    expected = expected_codes if isinstance(expected_codes, (set, tuple, list)) else (expected_codes,)
    deadline = time.monotonic() + timeout
    last = None
    while time.monotonic() < deadline:
        try:
            code, body, headers = http_request(url, method=method, timeout=2)
            last = code
            if code in expected:
                return code, body, headers
        except (urllib.error.URLError, OSError) as err:
            last = err
        time.sleep(0.2)
    raise AssertionError(f'{method} {url} did not return {expected} within {timeout}s (last={last})')


def assert_web_and_rpc_ok():
    web_code, _, web_headers = wait_http_status('http://127.0.0.1:9091/transmission/web/', 200)
    assert web_code == 200
    assert not any(k.lower() == 'www-authenticate' for k in web_headers)
    rpc_code, _, rpc_headers = wait_http_status('http://127.0.0.1:9091/transmission/rpc', 401, method='POST')
    assert rpc_code == 401
    assert not any(k.lower() == 'www-authenticate' for k in rpc_headers)


@contextmanager
def mock_helper_server():
    class HelperHandler(BaseHTTPRequestHandler):
        def do_GET(self):
            if self.path == '/transmission/helper/v1/health':
                payload = json.dumps({'service': 'twui-helper', 'version': '1.0.0', 'api': 1}).encode('utf-8')
                self.send_response(200)
                self.send_header('Content-Type', 'application/json')
                self.send_header('Content-Length', str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)
            else:
                self.send_response(404)
                self.end_headers()

        def log_message(self, format, *args):
            pass

    server = HTTPServer(('127.0.0.1', 9095), HelperHandler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield server
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=5)


def sha256_file(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def build_legacy_v1_backup(source_tx, dest_tx):
    """Clone a real existing backup and strip v2 fields to mimic a 2.1.x backup."""
    shutil.copytree(source_tx, dest_tx)
    os.chmod(dest_tx, 0o700)
    for obsolete in ('login-template', 'login-nginx-before.conf'):
        p = dest_tx / obsolete
        if p.exists():
            p.unlink()
    login_old_files = sorted(
        p.relative_to(dest_tx).as_posix()
        for p in (dest_tx / 'login-old-web').rglob('*')
        if p.is_file()
    )
    (dest_tx / 'login.sha256').write_text(
        ''.join(f'{sha256_file(dest_tx / rel)}  {rel}\n' for rel in login_old_files)
    )
    excluded = {'status', 'backup.sha256', 'login-progress'}
    top_files = sorted(
        p.name for p in dest_tx.iterdir()
        if p.is_file() and p.name not in excluded
    )
    (dest_tx / 'backup.sha256').write_text(
        ''.join(f'{sha256_file(dest_tx / name)}  ./{name}\n' for name in top_files)
    )


def wait_daemon_ready(expected_port, previous_pid=None, timeout=30):
    deadline = time.monotonic() + timeout
    pid_file = Path('/var/packages/transmission/var/transmission.pid')
    while time.monotonic() < deadline:
        if pid_file.exists():
            pid_text = pid_file.read_text().strip()
            if pid_text.isdigit() and pid_text != previous_pid and Path(f'/proc/{pid_text}').exists():
                try:
                    with urllib.request.urlopen(f'http://127.0.0.1:{expected_port}/transmission/rpc', timeout=1):
                        return pid_text
                except urllib.error.HTTPError as err:
                    if err.code in (401, 405, 409):
                        return pid_text
                except (urllib.error.URLError, OSError):
                    pass
        time.sleep(0.1)
    raise AssertionError(f'Transmission daemon did not become ready on port {expected_port}')


# --- Preflight checks ---
run('--mode', 'package', '--check')
run('--mode', 'package', '--check', '--login-page', 'off')
assert port() == 9091
assert not root.exists()

# --- V08 Scenario 1: Fresh install writes v2, web 200, RPC 401, helper 502 (down) & 200 (up) ---
run('--mode', 'package', '--yes')
assert port() == 9093
assert config.read_bytes() == v2_template_bytes, 'fresh install must write v2 template to login_conf'
assert (root / 'nginx.conf').read_bytes() == v2_template_bytes, 'fresh install must write v2 template to login_root/nginx.conf'
assert_web_and_rpc_ok()
health_down_code, _, _ = wait_http_status('http://127.0.0.1:9091/transmission/helper/v1/health', 502)
assert health_down_code == 502
with mock_helper_server():
    health_up_code, health_body, _ = wait_http_status('http://127.0.0.1:9091/transmission/helper/v1/health', 200)
    assert health_up_code == 200
    health_json = json.loads(health_body.decode('utf-8'))
    assert health_json == {'service': 'twui-helper', 'version': '1.0.0', 'api': 1}, health_json
wait_http_status('http://127.0.0.1:9091/transmission/helper/v1/health', 502)
fresh_v2_tx = backups / (backups / 'latest').read_text().strip()
print('PASS [V08-1]: fresh install wrote v2, verified web 200, RPC 401, helper 502 (no service) and 200 JSON (mock 9095)')

# Restore back to 9091 before setting up existing v1 baseline
run('--restore', str(fresh_v2_tx), '--yes')
assert port() == 9091
assert not config.exists()
assert not root.exists()

# --- Setup existing v1 state (use baseline installer if provided, else install + write v1) ---
baseline_installer = os.environ.get('TWUI_TEST_BASELINE_INSTALLER')
if baseline_installer:
    installer = baseline_installer
    run('--mode', 'package', '--yes')
    installer = candidate_installer
else:
    run('--mode', 'package', '--yes')
    config.write_bytes(v1_template_bytes)
    (root / 'nginx.conf').write_bytes(v1_template_bytes)
    subprocess.run(['nginx', '-t'], check=True)
    subprocess.run(['nginx', '-s', 'reload'], check=True)
if config.read_bytes() != v1_template_bytes:
    config.write_bytes(v1_template_bytes)
    (root / 'nginx.conf').write_bytes(v1_template_bytes)
    subprocess.run(['nginx', '-t'], check=True)
    subprocess.run(['nginx', '-s', 'reload'], check=True)
wait_http_status('http://127.0.0.1:9091/transmission/helper/v1/health', 404)
assert port() == 9093
first = backups / (backups / 'latest').read_text().strip()
assert (root / 'web').is_symlink()
first_web = os.readlink(root / 'web')

# --- V08 Scenario 3: Tampered config rejected with zero byte changes ---
tampered_bytes = v1_template_bytes + b'\n# externally changed\n'
config.write_bytes(tampered_bytes)
(root / 'nginx.conf').write_bytes(tampered_bytes)
run('--mode', 'package', '--check', success=False)
assert config.read_bytes() == tampered_bytes, 'tampered config bytes must remain unchanged after --check'
assert (root / 'nginx.conf').read_bytes() == tampered_bytes, 'tampered root nginx.conf must remain unchanged'
run('--mode', 'package', '--yes', success=False)
assert config.read_bytes() == tampered_bytes, 'tampered config bytes must remain unchanged after install'
assert (root / 'nginx.conf').read_bytes() == tampered_bytes, 'tampered root nginx.conf must remain unchanged after install'
assert os.readlink(root / 'web') == first_web
config.write_bytes(v1_template_bytes)
(root / 'nginx.conf').write_bytes(v1_template_bytes)
print('PASS [V08-3]: tampered config (neither v1 nor v2) rejected without modifying any config bytes')

# --- Optional simulated SynoCommunity package upgrade before UI upgrade ---
target_package_version = os.environ.get('TWUI_SC_CURRENT') or '4.1.5-33'
if read_package_version() != target_package_version:
    pre_upgrade_pid = daemon_pid()
    set_package_version(target_package_version)
    subprocess.run(['synopkg', 'stop', 'transmission'], check=True)
    subprocess.run(['synopkg', 'start', 'transmission'], check=True)
    wait_daemon_ready(port(), previous_pid=pre_upgrade_pid)

# --- V08 Scenario 4: Injected nginx -t failure after writing v2 rolls back to v1 ---
fake_bin = Path(tempfile.mkdtemp(prefix='twui-fake-nginx-'))
fail_flag = Path('/tmp/fail-v2-nginx-test')
fail_flag.touch()
fake_nginx = fake_bin / 'nginx'
fake_nginx.write_text('''#!/bin/sh
if [ "${1-}" = -t ] && [ -f /tmp/fail-v2-nginx-test ] && cmp -s /etc/nginx/conf.d/http.transmission-web-ui-login.conf /repo/release/login-nginx.conf; then
  rm -f /tmp/fail-v2-nginx-test
  echo "injected nginx -t failure after writing v2" >&2
  exit 1
fi
exec /usr/sbin/nginx "$@"
''')
fake_nginx.chmod(0o755)
injected_env = dict(os.environ)
injected_env['PATH'] = f"{fake_bin}:{os.environ.get('PATH', '/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin')}"
try:
    run('--mode', 'package', '--yes', success=False, env=injected_env)
finally:
    shutil.rmtree(fake_bin, ignore_errors=True)
    fail_flag.unlink(missing_ok=True)
assert not fail_flag.exists(), 'fake nginx -t hook must have been triggered on v2'
assert config.read_bytes() == v1_template_bytes, 'config must roll back to v1 after nginx -t failure'
assert (root / 'nginx.conf').read_bytes() == v1_template_bytes, 'login_root/nginx.conf must roll back to v1'
assert not (backups / 'pending').exists(), 'pending marker must be cleared after rollback'
assert_web_and_rpc_ok()
wait_http_status('http://127.0.0.1:9091/transmission/helper/v1/health', 404)
print('PASS [V08-4]: PATH-injected nginx -t failure on v2 rolled back to v1, reloaded nginx, verified web 200 and RPC 401')

# --- V08 Scenario 2: v1 -> v2 managed upgrade ---
upgrade_pid = daemon_pid()
upgrade_actions = Path('/tmp/synopkg-actions').read_text()
run('--mode', 'package', '--yes')
assert daemon_pid() == upgrade_pid, 'UI upgrade restarted Transmission'
assert Path('/tmp/synopkg-actions').read_text() == upgrade_actions
assert config.read_bytes() == v2_template_bytes, 'v1->v2 upgrade must write v2 to login_conf'
assert (root / 'nginx.conf').read_bytes() == v2_template_bytes, 'v1->v2 upgrade must write v2 to login_root/nginx.conf'
assert_web_and_rpc_ok()
wait_http_status('http://127.0.0.1:9091/transmission/helper/v1/health', 502)
second = backups / (backups / 'latest').read_text().strip()
assert (second / 'login-template').read_text().strip() == 'v1'
assert (second / 'login-nginx-before.conf').read_bytes() == v1_template_bytes
assert 'login-nginx-before.conf' in (second / 'login.sha256').read_text()
assert os.readlink(root / 'web') != first_web
print('PASS [V08-2]: v1->v2 upgrade updated both nginx config files to v2, recorded v1 snapshot, kept daemon running')

# --- V08 Scenario 6: Legacy 2.1.x backup (no login-template / login-nginx-before.conf) restores to v1 ---
legacy_v1_tx = backups / '20260101-000000.legacyv1'
build_legacy_v1_backup(second, legacy_v1_tx)
assert not (legacy_v1_tx / 'login-template').exists()
assert not (legacy_v1_tx / 'login-nginx-before.conf').exists()
run('--restore', str(legacy_v1_tx), '--yes')
assert daemon_pid() == upgrade_pid, 'legacy backup restore restarted Transmission'
assert config.read_bytes() == v1_template_bytes, 'restoring legacy backup from v2 must revert config to v1'
assert (root / 'nginx.conf').read_bytes() == v1_template_bytes, 'restoring legacy backup from v2 must revert root nginx.conf to v1'
assert_web_and_rpc_ok()
wait_http_status('http://127.0.0.1:9091/transmission/helper/v1/health', 404)
print('PASS [V08-6]: legacy backup without login-template restored v2->v1 and passed verification')

# Upgrade v1 -> v2 again so Scenario 5 tests --restore on a v1->v2 backup directly
run('--mode', 'package', '--yes')
assert config.read_bytes() == v2_template_bytes
assert (root / 'nginx.conf').read_bytes() == v2_template_bytes
wait_http_status('http://127.0.0.1:9091/transmission/helper/v1/health', 502)
v1_to_v2_tx = backups / (backups / 'latest').read_text().strip()
assert (v1_to_v2_tx / 'login-template').read_text().strip() == 'v1'

# --- V08 Scenario 5: --restore on v1->v2 upgrade backup reverts config to v1 ---
run('--restore', str(v1_to_v2_tx), '--yes')
assert daemon_pid() == upgrade_pid, 'UI restore restarted Transmission'
assert Path('/tmp/synopkg-actions').read_text() == upgrade_actions
assert port() == 9093
assert config.read_bytes() == v1_template_bytes, '--restore of v1->v2 upgrade must revert login_conf to v1'
assert (root / 'nginx.conf').read_bytes() == v1_template_bytes, '--restore of v1->v2 upgrade must revert login_root/nginx.conf to v1'
assert (root / 'web/index.html').read_bytes() == (v1_to_v2_tx / 'login-old-web/index.html').read_bytes()
assert_web_and_rpc_ok()
wait_http_status('http://127.0.0.1:9091/transmission/helper/v1/health', 404)
print('PASS [V08-5]: --restore on v1->v2 upgrade backup reverted config to v1 and passed verification')

# Restore initial creation backup back to 9091
run('--restore', str(first), '--yes')
assert port() == 9091
assert not config.exists()
assert not root.exists()

# --- Existing regression: fail nginx activation reload once; outer installer rolls back both layers ---
Path('/tmp/fail-login-reload').touch()
Path('/usr/local/bin/nginx').write_text('''#!/bin/sh
if [ "$1" = -s ] && [ -f /tmp/fail-login-reload ]; then rm /tmp/fail-login-reload; exit 1; fi
exec /usr/sbin/nginx "$@"
''')
Path('/usr/local/bin/nginx').chmod(0o755)
run('--mode', 'package', '--yes', success=False)
assert port() == 9091
assert not config.exists()
assert not (backups / 'pending').exists()
Path('/usr/local/bin/nginx').unlink(missing_ok=True)

# --- Existing regression: convert managed link into legacy standalone repair real web directory ---
run('--mode', 'package', '--yes')
shutil.copyfile('/repo/release/login-nginx.conf', config)
shutil.copyfile('/repo/release/login-nginx.conf', root / 'nginx.conf')
shutil.copytree(root / 'web', root / 'legacy-fixture')
(root / 'web').unlink()
(root / 'legacy-fixture').rename(root / 'web')
legacy_pid = daemon_pid()
run('--mode', 'package', '--yes')
assert daemon_pid() == legacy_pid, 'legacy web migration restarted Transmission'
legacy = backups / (backups / 'latest').read_text().strip()
assert (root / 'web').is_symlink()
run('--restore', str(legacy), '--yes')
assert daemon_pid() == legacy_pid, 'legacy web restore restarted Transmission'
assert port() == 9093
assert config.read_bytes() == v2_template_bytes
assert (root / 'web/index.html').read_bytes() == (legacy / 'login-old-web/index.html').read_bytes()
print('PASS: fresh install, v1->v2 upgrade, tamper rejection, nginx -t rollback, --restore, legacy backup restore, reload failure rollback, legacy web migration')

# --- Existing regression: direct daemon Web serving without login proxy ---
creations = [p for p in backups.iterdir() if p.is_dir() and (p / 'login-state').exists()
             and (p / 'login-state').read_text().strip() == 'new'
             and (p / 'status').read_text().strip() == 'committed']
run('--restore', str(sorted(creations)[-1]), '--yes')
run('--mode', 'package', '--login-page', 'off', '--yes')
direct_pid = daemon_pid()
direct_actions = Path('/tmp/synopkg-actions').read_text()
run('--mode', 'package', '--login-page', 'off', '--yes')
direct_tx = backups / (backups / 'latest').read_text().strip()
assert daemon_pid() == direct_pid
assert Path('/tmp/synopkg-actions').read_text() == direct_actions
run('--restore', str(direct_tx), '--yes')
assert daemon_pid() == direct_pid
assert Path('/tmp/synopkg-actions').read_text() == direct_actions
print('PASS: direct daemon UI upgrade/restore made zero service calls')
