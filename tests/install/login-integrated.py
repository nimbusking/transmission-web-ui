"""Isolated Linux simulation: actual installer, nginx and Transmission; no NAS mutations."""
import json
import os
import pty
import select
import shutil
import subprocess
import time
import urllib.error
import urllib.request
from pathlib import Path

os.environ.pop('TRANSMISSION_WEB_HOME', None)
subprocess.run(['sh', '/repo/lab/synocommunity-setup.sh'], check=True)
info_path = Path('/var/packages/transmission/INFO')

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
installer = os.environ.get('TWUI_TEST_INSTALLER', '/repo/artifacts/installer-2.0.0-installer.5/install-transmission-web-ui.sh')
backups = Path('/var/packages/transmission/var/.twui-backups-transmission-web-ui')

def run(*args, success=True):
    pid, fd = pty.fork()
    if pid == 0:
        os.execvp('sh', ['sh', installer, *args])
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

run('--mode', 'package', '--check')
run('--mode', 'package', '--check', '--login-page', 'off')
assert port() == 9091
assert not Path('/usr/local/share/transmission-web-ui-login').exists()
candidate_installer = installer
installer = os.environ.get('TWUI_TEST_BASELINE_INSTALLER', installer)
run('--mode', 'package', '--yes')
installer = candidate_installer
assert port() == 9093
first = backups / (backups / 'latest').read_text().strip()
root = Path('/usr/local/share/transmission-web-ui-login')
assert (root / 'web').is_symlink()
first_web = os.readlink(root / 'web')
config = Path('/etc/nginx/conf.d/http.transmission-web-ui-login.conf')
original_config = config.read_text()
config.write_text(original_config + '\n# externally changed\n')
run('--mode', 'package', '--check', success=False)
assert os.readlink(root / 'web') == first_web
config.write_text(original_config)
target_package_version = os.environ.get('TWUI_SC_CURRENT') or '4.1.5-33'
if read_package_version() != target_package_version:
    pre_upgrade_pid = daemon_pid()
    set_package_version(target_package_version)
    subprocess.run(['synopkg', 'stop', 'transmission'], check=True)
    subprocess.run(['synopkg', 'start', 'transmission'], check=True)
    wait_daemon_ready(port(), previous_pid=pre_upgrade_pid)
upgrade_pid = daemon_pid()
upgrade_actions = Path('/tmp/synopkg-actions').read_text()
run('--mode', 'package', '--yes')
assert daemon_pid() == upgrade_pid, 'UI upgrade restarted Transmission'
assert Path('/tmp/synopkg-actions').read_text() == upgrade_actions
second = backups / (backups / 'latest').read_text().strip()
assert os.readlink(root / 'web') != first_web
run('--restore', str(second), '--yes')
assert daemon_pid() == upgrade_pid, 'UI restore restarted Transmission'
assert Path('/tmp/synopkg-actions').read_text() == upgrade_actions
assert port() == 9093
assert (root / 'web/index.html').read_bytes() == (second / 'login-old-web/index.html').read_bytes()
run('--restore', str(first), '--yes')
assert port() == 9091
assert not Path('/etc/nginx/conf.d/http.transmission-web-ui-login.conf').exists()
assert not root.exists()
# Fail nginx activation once; the outer installer must roll back both layers.
Path('/tmp/fail-login-reload').touch()
Path('/usr/local/bin/nginx').write_text('''#!/bin/sh
if [ "$1" = -s ] && [ -f /tmp/fail-login-reload ]; then rm /tmp/fail-login-reload; exit 1; fi
exec /usr/sbin/nginx "$@"
''')
Path('/usr/local/bin/nginx').chmod(0o755)
run('--mode', 'package', '--yes', success=False)
assert port() == 9091
assert not Path('/etc/nginx/conf.d/http.transmission-web-ui-login.conf').exists()
assert not (backups / 'pending').exists()
# Convert the managed link into the legacy standalone repair's real web directory.
run('--mode', 'package', '--yes')
# Standalone repairs copy the raw template, not the generated installer's helper.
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
assert (root / 'web/index.html').read_bytes() == (legacy / 'login-old-web/index.html').read_bytes()
print('PASS: fresh install, managed upgrade, upgrade rollback, first-install rollback, injected activation failure, legacy migration and recovery; authenticated RPC and resources verified')

# Direct daemon Web serving also supports managed upgrades without a login proxy.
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
