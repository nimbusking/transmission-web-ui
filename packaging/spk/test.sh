#!/usr/bin/env bash
# End-to-end tests for the twui-helper DSM 7 SPK package and lifecycle scripts.
# Runs on a developer/CI Linux machine by simulating DSM 7 SYNOPKG_* env vars
# inside a temporary directory, using the real built binary.
set -uo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
PKG="twui-helper"
VERSION="1.0.0-0003"
ARCH="x86_64"
SPK="$HERE/dist/$PKG-$VERSION-$ARCH.spk"
SHA_FILE="$SPK.sha256"

TMP_ROOT="$(mktemp -d)"
DENIED_ROOT=""
BG_PIDS=()

cleanup() {
    local pid
    for pid in "${BG_PIDS[@]:-}"; do
        if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
            kill -TERM "$pid" 2>/dev/null || true
            wait "$pid" 2>/dev/null || true
        fi
    done
    # Stop helper if still running in test PKGVAR.
    if [ -f "$TMP_ROOT/pkgvar/twui-helper.pid" ]; then
        pid="$(cat "$TMP_ROOT/pkgvar/twui-helper.pid" 2>/dev/null || true)"
        if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
            kill -TERM "$pid" 2>/dev/null || true
            sleep 1
            kill -0 "$pid" 2>/dev/null && kill -KILL "$pid" 2>/dev/null || true
        fi
    fi
    if [ -n "$DENIED_ROOT" ] && [ -d "$DENIED_ROOT" ]; then
        chmod 700 "$DENIED_ROOT" 2>/dev/null || true
    fi
    rm -rf "$TMP_ROOT"
}
trap cleanup EXIT

PASSED=0
FAILED=0
TOTAL=0

run_test() {
    local name="$1"
    shift
    TOTAL=$((TOTAL + 1))
    if "$@"; then
        PASSED=$((PASSED + 1))
        printf '[PASS] %s\n' "$name"
    else
        FAILED=$((FAILED + 1))
        printf '[FAIL] %s\n' "$name" >&2
    fi
}

pick_free_port() {
    python3 -c '
import socket
s = socket.socket()
s.bind(("127.0.0.1", 0))
print(s.getsockname()[1])
s.close()
'
}

# 1. Reproducible build & artifact integrity (Scenario: 发布物完整性)
test_reproducible_build() {
    local mods sha1 sha2
    mods="$(cd "$ROOT/helper" && go list -m all)"
    if [ "$mods" != "twui-helper" ]; then
        echo "unexpected Go modules: $mods" >&2
        return 1
    fi

    sh "$HERE/build.sh" >/dev/null || return 1
    [ -f "$SPK" ] && [ -f "$SHA_FILE" ] || return 1
    sha1="$(cut -d' ' -f1 "$SHA_FILE")"

    # Verify .sha256 has filename only (no path) and passes sha256sum -c.
    local sha_line
    sha_line="$(cat "$SHA_FILE")"
    if [ "$sha_line" != "$sha1  $PKG-$VERSION-$ARCH.spk" ]; then
        echo "unexpected .sha256 format: $sha_line" >&2
        return 1
    fi
    (cd "$HERE/dist" && sha256sum -c "$PKG-$VERSION-$ARCH.spk.sha256" >/dev/null) || return 1

    # Wait 1s so any accidental timestamp leak would change the digest.
    sleep 1
    sh "$HERE/build.sh" >/dev/null || return 1
    sha2="$(cut -d' ' -f1 "$SHA_FILE")"
    if [ "$sha1" != "$sha2" ]; then
        echo "build is not reproducible: $sha1 != $sha2" >&2
        return 1
    fi
}

# 2. SPK structure, INFO metadata, privilege, uifiles, static x86-64 ELF (Scenario: 手动安装)
UNPACK="$TMP_ROOT/unpack"
PKGDEST="$TMP_ROOT/pkgdest"
PKGVAR="$TMP_ROOT/pkgvar"

test_spk_structure() {
    mkdir -p "$UNPACK" "$PKGDEST"
    tar -C "$UNPACK" -xf "$SPK" || return 1

    for item in INFO package.tgz scripts conf WIZARD_UIFILES PACKAGE_ICON.PNG PACKAGE_ICON_256.PNG \
        WIZARD_UIFILES/install_uifile WIZARD_UIFILES/upgrade_uifile WIZARD_UIFILES/uninstall_uifile \
        conf/privilege; do
        if [ ! -e "$UNPACK/$item" ]; then
            echo "missing in SPK: $item" >&2
            return 1
        fi
    done

    # Check INFO fields and MD5 checksum of package.tgz.
    local actual_md5
    actual_md5="$(md5sum "$UNPACK/package.tgz" | cut -d' ' -f1)"
    python3 - "$UNPACK/INFO" "$actual_md5" "$PKG" "$VERSION" "$ARCH" <<'PY' || return 1
import re, sys
info_path, actual_md5, pkg, ver, arch = sys.argv[1:]
kv = {}
with open(info_path, "r", encoding="utf-8") as f:
    for line in f:
        line = line.strip()
        if not line:
            continue
        m = re.match(r'^([a-zA-Z0-9_]+)="(.*)"$', line)
        assert m, f"bad INFO line: {line}"
        kv[m.group(1)] = m.group(2)

assert kv.get("package") == pkg, kv
assert kv.get("version") == ver, kv
assert kv.get("arch") == arch, kv
assert kv.get("os_min_ver") == "7.0-40000", kv
assert kv.get("displayname") == "Transmission Web UI Helper", kv
assert kv.get("maintainer") == "nimbusking", kv
assert kv.get("thirdparty") == "yes", kv
assert kv.get("ctl_stop") == "yes", kv
assert kv.get("silent_upgrade") == "no", kv
assert kv.get("description"), "empty description"
assert kv.get("description_chs"), "empty description_chs"
assert kv.get("checksum") == actual_md5, (kv.get("checksum"), actual_md5)
PY

    # Check conf/privilege and all three WIZARD_UIFILES JSON validity & key fields.
    python3 - "$UNPACK" <<'PY' || return 1
import json, os, sys
base = sys.argv[1]

with open(os.path.join(base, "conf/privilege"), "r", encoding="utf-8") as f:
    priv = json.load(f)
assert priv["defaults"]["run-as"] == "package", priv

with open(os.path.join(base, "WIZARD_UIFILES/install_uifile"), "r", encoding="utf-8") as f:
    inst = json.load(f)
assert isinstance(inst, list) and len(inst) >= 1
inst_text = json.dumps(inst, ensure_ascii=False)
assert "twui-helper" in inst_text and "系统内部用户" in inst_text
subitems = {}
for step in inst:
    for it in step.get("items", []):
        for sub in it.get("subitems", []):
            subitems[sub["key"]] = sub
for k in ("wizard_rpc_url", "wizard_rpc_user", "wizard_rpc_pass", "wizard_roots"):
    assert k in subitems, f"missing {k} in install_uifile"
roots_item = subitems["wizard_roots"]
assert roots_item.get("defaultValue") == "", roots_item
val = roots_item.get("validator", {})
assert val.get("allowBlank") is False, val
assert val.get("regex", {}).get("expr"), val

with open(os.path.join(base, "WIZARD_UIFILES/upgrade_uifile"), "r", encoding="utf-8") as f:
    upg = json.load(f)
assert isinstance(upg, list) and len(upg) >= 1
upg_text = json.dumps(upg, ensure_ascii=False)
assert "留空" in upg_text
upg_keys = {sub["key"] for step in upg for it in step.get("items", []) for sub in it.get("subitems", [])}
assert {"wizard_rpc_url", "wizard_rpc_user", "wizard_rpc_pass", "wizard_roots"} <= upg_keys, upg_keys

with open(os.path.join(base, "WIZARD_UIFILES/uninstall_uifile"), "r", encoding="utf-8") as f:
    uninst = json.load(f)
assert isinstance(uninst, list) and len(uninst) >= 1
uninst_text = json.dumps(uninst, ensure_ascii=False)
assert ".twui-partial" in uninst_text and "File Station" in uninst_text
PY

    # Check scripts POSIX sh syntax.
    for s in "$UNPACK/scripts/"*; do
        sh -n "$s" || return 1
    done

    # Unpack package.tgz and verify bin/twui-helper is static x86-64 ELF.
    tar -C "$PKGDEST" -xzf "$UNPACK/package.tgz" || return 1
    [ -x "$PKGDEST/bin/twui-helper" ] || return 1
    local fdesc
    fdesc="$(file "$PKGDEST/bin/twui-helper")"
    case "$fdesc" in
        *"ELF 64-bit"*"x86-64"*"statically linked"*) ;;
        *)
            echo "unexpected binary file type: $fdesc" >&2
            return 1
            ;;
    esac
}

# 3. First install: mode 600, special-char password, roots parsing (Scenario: 首次安装)
SPECIAL_PASS='p@ss"\$`中文 空格 !'
test_first_install() {
    mkdir -p "$PKGVAR"
    local temp_log="$TMP_ROOT/install.log"
    SYNOPKG_PKGDEST="$PKGDEST" \
    SYNOPKG_PKGVAR="$PKGVAR" \
    SYNOPKG_TEMP_LOGFILE="$temp_log" \
    wizard_rpc_url="" \
    wizard_rpc_user="tr_admin" \
    wizard_rpc_pass="$SPECIAL_PASS" \
    wizard_roots=" /volume1/video/ ; /volumeUSB1/usbshare1-2 , /volume1/video
/volume2/media " \
        sh "$UNPACK/scripts/postinst" || return 1

    [ -f "$PKGVAR/config.json" ] || return 1
    local perm
    perm="$(stat -c '%a' "$PKGVAR/config.json")"
    if [ "$perm" != "600" ]; then
        echo "expected config.json perm 600, got $perm" >&2
        return 1
    fi

    python3 - "$PKGVAR/config.json" "$SPECIAL_PASS" "$PKGVAR" <<'PY' || return 1
import json, sys
cfg_path, want_pass, want_pkgvar = sys.argv[1:]
with open(cfg_path, "r", encoding="utf-8") as f:
    cfg = json.load(f)
assert cfg["listen"] == "127.0.0.1:9095", cfg
assert cfg["rpc_url"] == "http://127.0.0.1:9093/transmission/rpc", cfg
assert cfg["rpc_user"] == "tr_admin", cfg
assert cfg["rpc_pass"] == want_pass, (cfg["rpc_pass"], want_pass)
assert cfg["roots"] == ["/volume1/video", "/volumeUSB1/usbshare1-2", "/volume2/media"], cfg
assert cfg["data_dir"] == want_pkgvar, cfg
PY
}

# 4. Invalid roots rejected on postinst, Chinese error in TEMP_LOGFILE, no config created
test_invalid_roots_rejected() {
    local bad_var="$TMP_ROOT/pkgvar_bad"
    local temp_log="$TMP_ROOT/bad_install.log"
    mkdir -p "$bad_var"

    if SYNOPKG_PKGDEST="$PKGDEST" \
       SYNOPKG_PKGVAR="$bad_var" \
       SYNOPKG_TEMP_LOGFILE="$temp_log" \
       wizard_rpc_url="http://127.0.0.1:9093/transmission/rpc" \
       wizard_rpc_user="u" \
       wizard_rpc_pass="p" \
       wizard_roots="relative/path" \
       sh "$UNPACK/scripts/postinst" 2>/dev/null; then
        echo "postinst unexpectedly succeeded with relative root" >&2
        return 1
    fi

    [ ! -e "$bad_var/config.json" ] || { echo "config.json should not exist"; return 1; }
    [ -s "$temp_log" ] || { echo "SYNOPKG_TEMP_LOGFILE is empty"; return 1; }
    grep -q "授权根目录" "$temp_log" || { echo "missing Chinese error in TEMP_LOGFILE: $(cat "$temp_log")"; return 1; }
}

# 5. Upgrade with blank wizard fields keeps config.json, settings.json, jobs/ byte-identical (Scenario: 升级)
test_upgrade_blank_preserves_bytes() {
    mkdir -p "$PKGVAR/jobs"
    printf '{"enabled":false,"limit_mbps":42,"delete_source_default":false}\n' > "$PKGVAR/settings.json"
    printf '{"id":"job-1","state":"done"}\n' > "$PKGVAR/jobs/job-1.json"

    local h_cfg_before h_set_before h_job_before
    h_cfg_before="$(sha256sum "$PKGVAR/config.json" | cut -d' ' -f1)"
    h_set_before="$(sha256sum "$PKGVAR/settings.json" | cut -d' ' -f1)"
    h_job_before="$(sha256sum "$PKGVAR/jobs/job-1.json" | cut -d' ' -f1)"

    SYNOPKG_PKGDEST="$PKGDEST" \
    SYNOPKG_PKGVAR="$PKGVAR" \
    SYNOPKG_TEMP_LOGFILE="$TMP_ROOT/upgrade_blank.log" \
    wizard_rpc_url="" \
    wizard_rpc_user="" \
    wizard_rpc_pass="" \
    wizard_roots="" \
        sh "$UNPACK/scripts/postupgrade" || return 1

    [ "$(sha256sum "$PKGVAR/config.json" | cut -d' ' -f1)" = "$h_cfg_before" ] || return 1
    [ "$(sha256sum "$PKGVAR/settings.json" | cut -d' ' -f1)" = "$h_set_before" ] || return 1
    [ "$(sha256sum "$PKGVAR/jobs/job-1.json" | cut -d' ' -f1)" = "$h_job_before" ] || return 1
}

# 6. Upgrade with non-empty fields selectively overrides only those fields (Scenario: 升级)
test_upgrade_selective_override() {
    local h_set_before h_job_before
    h_set_before="$(sha256sum "$PKGVAR/settings.json" | cut -d' ' -f1)"
    h_job_before="$(sha256sum "$PKGVAR/jobs/job-1.json" | cut -d' ' -f1)"

    local new_pass='upd"pass\`中文 2'
    SYNOPKG_PKGDEST="$PKGDEST" \
    SYNOPKG_PKGVAR="$PKGVAR" \
    SYNOPKG_TEMP_LOGFILE="$TMP_ROOT/upgrade_sel.log" \
    wizard_rpc_url="" \
    wizard_rpc_user="" \
    wizard_rpc_pass="$new_pass" \
    wizard_roots="/volume3/new_root" \
        sh "$UNPACK/scripts/postupgrade" || return 1

    [ "$(stat -c '%a' "$PKGVAR/config.json")" = "600" ] || return 1
    python3 - "$PKGVAR/config.json" "$new_pass" <<'PY' || return 1
import json, sys
cfg_path, want_pass = sys.argv[1:]
with open(cfg_path, "r", encoding="utf-8") as f:
    cfg = json.load(f)
assert cfg["rpc_url"] == "http://127.0.0.1:9093/transmission/rpc", cfg
assert cfg["rpc_user"] == "tr_admin", cfg
assert cfg["rpc_pass"] == want_pass, cfg
assert cfg["roots"] == ["/volume3/new_root"], cfg
PY
    [ "$(sha256sum "$PKGVAR/settings.json" | cut -d' ' -f1)" = "$h_set_before" ] || return 1
    [ "$(sha256sum "$PKGVAR/jobs/job-1.json" | cut -d' ' -f1)" = "$h_job_before" ] || return 1
}

# 7. Upgrade lifecycle: preuninst + postuninst with SYNOPKG_PKG_STATUS=UPGRADE preserves private data
test_upgrade_pre_post_uninst_preserves_data() {
    echo "sample log line" > "$PKGVAR/twui-helper.log"

    SYNOPKG_PKGDEST="$PKGDEST" \
    SYNOPKG_PKGVAR="$PKGVAR" \
    SYNOPKG_PKG_STATUS="UPGRADE" \
    TWUI_TEST_ALLOW_PKGVAR_PREFIX="$TMP_ROOT/" \
        sh "$UNPACK/scripts/preuninst" || return 1

    SYNOPKG_PKGDEST="$PKGDEST" \
    SYNOPKG_PKGVAR="$PKGVAR" \
    SYNOPKG_PKG_STATUS="UPGRADE" \
    TWUI_TEST_ALLOW_PKGVAR_PREFIX="$TMP_ROOT/" \
        sh "$UNPACK/scripts/postuninst" || return 1

    [ -f "$PKGVAR/config.json" ] && [ -f "$PKGVAR/settings.json" ] && \
        [ -f "$PKGVAR/jobs/job-1.json" ] && [ -f "$PKGVAR/twui-helper.log" ] || return 1
}

# 8. Start/health/status/unauthorized root/stop (Scenarios: 手动安装, 未授权时启动)
TEST_PORT=""
test_start_stop_and_denied_root() {
    TEST_PORT="$(pick_free_port)"
    local rpc_port
    rpc_port="$(pick_free_port)"

    # Start a minimal mock Transmission RPC server for /status auth verification.
    python3 - "$rpc_port" <<'PY' >/dev/null 2>&1 &
import http.server, json, sys
port = int(sys.argv[1])
class Handler(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        length = int(self.headers.get("Content-Length", "0"))
        _ = self.rfile.read(length)
        if self.headers.get("Authorization") != "Basic dHJfYWRtaW46dGVzdHBhc3M=":
            self.send_response(401)
            self.end_headers()
            return
        body = json.dumps({"result": "success", "arguments": {"version": "4.1.5"}}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *args):
        pass
http.server.HTTPServer(("127.0.0.1", port), Handler).serve_forever()
PY
    local rpc_pid=$!
    BG_PIDS+=("$rpc_pid")

    local ok_root="$TMP_ROOT/root_ok"
    DENIED_ROOT="$TMP_ROOT/root_denied"
    mkdir -p "$ok_root" "$DENIED_ROOT"
    chmod 000 "$DENIED_ROOT"

    # Point config to ephemeral loopback port, mock RPC, and include denied root.
    python3 - "$PKGVAR/config.json" "$TEST_PORT" "$rpc_port" "$ok_root" "$DENIED_ROOT" <<'PY' || return 1
import json, sys
cfg_path, port, rpc_port, ok_root, denied_root = sys.argv[1:]
with open(cfg_path, "r", encoding="utf-8") as f:
    cfg = json.load(f)
cfg["listen"] = f"127.0.0.1:{port}"
cfg["rpc_url"] = f"http://127.0.0.1:{rpc_port}/transmission/rpc"
cfg["rpc_user"] = "tr_admin"
cfg["rpc_pass"] = "testpass"
cfg["roots"] = [ok_root, denied_root]
with open(cfg_path, "w", encoding="utf-8") as f:
    json.dump(cfg, f, indent=2)
PY
    chmod 600 "$PKGVAR/config.json"

    local health_url="http://127.0.0.1:$TEST_PORT/transmission/helper/v1/health"
    local status_url="http://127.0.0.1:$TEST_PORT/transmission/helper/v1/status"

    SYNOPKG_PKGDEST="$PKGDEST" \
    SYNOPKG_PKGVAR="$PKGVAR" \
    TWUI_HEALTH_URL="$health_url" \
        sh "$UNPACK/scripts/start-stop-status" start || return 1

    # Health returns 200 with minimal fields.
    python3 - "$health_url" <<'PY' || return 1
import json, sys, urllib.request
with urllib.request.urlopen(sys.argv[1], timeout=3) as resp:
    assert resp.status == 200, resp.status
    data = json.loads(resp.read().decode())
assert data == {"service": "twui-helper", "version": "1.0.0", "api": 1}, data
PY

    # status returns 0 when running.
    SYNOPKG_PKGDEST="$PKGDEST" SYNOPKG_PKGVAR="$PKGVAR" \
        sh "$UNPACK/scripts/start-stop-status" status || return 1

    # log outputs log path.
    local log_out
    log_out="$(SYNOPKG_PKGDEST="$PKGDEST" SYNOPKG_PKGVAR="$PKGVAR" \
        sh "$UNPACK/scripts/start-stop-status" log)"
    [ "$log_out" = "$PKGVAR/twui-helper.log" ] || return 1

    # When running as non-root, verify /status reports the chmod 000 root as denied.
    if [ "$(id -u)" -ne 0 ]; then
        python3 - "$status_url" "$ok_root" "$DENIED_ROOT" <<'PY' || return 1
import json, sys, urllib.request
url, ok_root, denied_root = sys.argv[1:]
req = urllib.request.Request(url, headers={"Authorization": "Basic dHJfYWRtaW46dGVzdHBhc3M="})
with urllib.request.urlopen(req, timeout=3) as resp:
    assert resp.status == 200, resp.status
    data = json.loads(resp.read().decode())
by_path = {r["path"]: r["status"] for r in data["roots"]}
assert by_path.get(ok_root) == "ok", by_path
assert by_path.get(denied_root) == "denied", by_path
PY
    fi

    # stop succeeds and subsequent status returns 3.
    SYNOPKG_PKGDEST="$PKGDEST" SYNOPKG_PKGVAR="$PKGVAR" \
        sh "$UNPACK/scripts/start-stop-status" stop || return 1

    local st_rc=0
    SYNOPKG_PKGDEST="$PKGDEST" SYNOPKG_PKGVAR="$PKGVAR" \
        sh "$UNPACK/scripts/start-stop-status" status || st_rc=$?
    [ "$st_rc" -eq 3 ] || { echo "expected status 3 after stop, got $st_rc" >&2; return 1; }

    kill -TERM "$rpc_pid" 2>/dev/null || true
    wait "$rpc_pid" 2>/dev/null || true
}

# 9. Startup log rotation when log > 10 MiB and stderr log > 1 MiB
test_log_rotation() {
    local health_url="http://127.0.0.1:$TEST_PORT/transmission/helper/v1/health"
    rm -f "$PKGVAR/twui-helper.log" "$PKGVAR/twui-helper.log.1" \
          "$PKGVAR/twui-helper.stderr.log" "$PKGVAR/twui-helper.stderr.log.1"
    python3 -c '
import sys
with open(sys.argv[1], "wb") as f:
    f.write(b"x" * 10485761)
with open(sys.argv[2], "wb") as f:
    f.write(b"e" * 1048577)
' "$PKGVAR/twui-helper.log" "$PKGVAR/twui-helper.stderr.log"

    SYNOPKG_PKGDEST="$PKGDEST" \
    SYNOPKG_PKGVAR="$PKGVAR" \
    TWUI_HEALTH_URL="$health_url" \
        sh "$UNPACK/scripts/start-stop-status" start || return 1

    [ -f "$PKGVAR/twui-helper.log.1" ] || { echo "rotated .1 log missing" >&2; return 1; }
    local rot_size
    rot_size="$(wc -c < "$PKGVAR/twui-helper.log.1" | tr -d '[:space:]')"
    [ "$rot_size" -eq 10485761 ] || { echo "unexpected .1 size: $rot_size" >&2; return 1; }
    [ -s "$PKGVAR/twui-helper.log" ] || { echo "new log file empty after startup rotation" >&2; return 1; }
    local new_size
    new_size="$(wc -c < "$PKGVAR/twui-helper.log" | tr -d '[:space:]')"
    [ "$new_size" -lt 10485760 ] || { echo "new log unexpectedly large: $new_size" >&2; return 1; }

    [ -f "$PKGVAR/twui-helper.stderr.log.1" ] || { echo "rotated stderr .1 missing" >&2; return 1; }
    local stderr_rot_size
    stderr_rot_size="$(wc -c < "$PKGVAR/twui-helper.stderr.log.1" | tr -d '[:space:]')"
    [ "$stderr_rot_size" -eq 1048577 ] || { echo "unexpected stderr .1 size: $stderr_rot_size" >&2; return 1; }

    SYNOPKG_PKGDEST="$PKGDEST" SYNOPKG_PKGVAR="$PKGVAR" \
        sh "$UNPACK/scripts/start-stop-status" stop || return 1
}

# 10. Runtime log rotation while helper stays running (PID unchanged)
test_runtime_log_rotation() {
    local health_url="http://127.0.0.1:$TEST_PORT/transmission/helper/v1/health"
    rm -f "$PKGVAR/twui-helper.log" "$PKGVAR/twui-helper.log.1"

    SYNOPKG_PKGDEST="$PKGDEST" \
    SYNOPKG_PKGVAR="$PKGVAR" \
    TWUI_HEALTH_URL="$health_url" \
    TWUI_LOG_MAX_BYTES="512" \
        sh "$UNPACK/scripts/start-stop-status" start || return 1

    local pid_before
    pid_before="$(cat "$PKGVAR/twui-helper.pid")"
    [ -n "$pid_before" ] && kill -0 "$pid_before" || { echo "helper not running" >&2; return 1; }

    local i=0
    local rotated=0
    while [ "$i" -lt 40 ]; do
        python3 - "$health_url" <<'PY' || return 1
import sys, urllib.request
opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
with opener.open(sys.argv[1], timeout=3) as resp:
    assert resp.status == 200, resp.status
PY
        if [ -f "$PKGVAR/twui-helper.log.1" ]; then
            rotated=1
            break
        fi
        i=$((i + 1))
    done

    if [ "$rotated" -ne 1 ]; then
        echo "runtime rotation did not produce .1 after $i health requests" >&2
        SYNOPKG_PKGDEST="$PKGDEST" SYNOPKG_PKGVAR="$PKGVAR" sh "$UNPACK/scripts/start-stop-status" stop || true
        return 1
    fi

    [ -s "$PKGVAR/twui-helper.log.1" ] || { echo "runtime .1 is empty" >&2; return 1; }
    [ -s "$PKGVAR/twui-helper.log" ] || { echo "runtime new log is empty" >&2; return 1; }

    # Confirm same process PID is still running and keeps appending to the new log file.
    local pid_after size_before size_after
    pid_after="$(cat "$PKGVAR/twui-helper.pid")"
    [ "$pid_after" = "$pid_before" ] || { echo "PID changed: $pid_before -> $pid_after" >&2; return 1; }
    kill -0 "$pid_after" || { echo "helper PID $pid_after exited" >&2; return 1; }

    size_before="$(wc -c < "$PKGVAR/twui-helper.log" | tr -d '[:space:]')"
    python3 - "$health_url" <<'PY' || return 1
import sys, urllib.request
opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
with opener.open(sys.argv[1], timeout=3) as resp:
    assert resp.status == 200, resp.status
PY
    size_after="$(wc -c < "$PKGVAR/twui-helper.log" | tr -d '[:space:]')"
    [ "$size_after" -gt "$size_before" ] || {
        echo "new log did not grow after rotation: before=$size_before after=$size_after" >&2
        return 1
    }
    grep -q "/transmission/helper/v1/health" "$PKGVAR/twui-helper.log" || {
        echo "new log missing health access line" >&2
        return 1
    }

    SYNOPKG_PKGDEST="$PKGDEST" SYNOPKG_PKGVAR="$PKGVAR" \
        sh "$UNPACK/scripts/start-stop-status" stop || return 1
}

# 11. Port conflict causes start to return 1, log the bind error, and not leak stale stderr
test_port_conflict_start_failure() {
    local health_url="http://127.0.0.1:$TEST_PORT/transmission/helper/v1/health"
    : > "$PKGVAR/twui-helper.log"
    printf 'OLD-PANIC-MARKER\n' > "$PKGVAR/twui-helper.stderr.log"

    # Occupy TEST_PORT with a TCP listener (not serving /health).
    python3 - "$TEST_PORT" <<'PY' >/dev/null 2>&1 &
import socket, sys, time
s = socket.socket()
s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("127.0.0.1", int(sys.argv[1])))
s.listen(1)
time.sleep(30)
PY
    local hog_pid=$!
    BG_PIDS+=("$hog_pid")
    sleep 0.3

    local rc=0
    SYNOPKG_PKGDEST="$PKGDEST" \
    SYNOPKG_PKGVAR="$PKGVAR" \
    TWUI_HEALTH_URL="$health_url" \
        sh "$UNPACK/scripts/start-stop-status" start || rc=$?

    kill -TERM "$hog_pid" 2>/dev/null || true
    wait "$hog_pid" 2>/dev/null || true

    if [ "$rc" -ne 1 ]; then
        echo "expected start to fail with 1 on port conflict, got $rc" >&2
        return 1
    fi
    grep -q "启动失败" "$PKGVAR/twui-helper.log" || {
        echo "missing Chinese failure hint in log: $(cat "$PKGVAR/twui-helper.log")" >&2
        return 1
    }
    grep -q "address already in use" "$PKGVAR/twui-helper.log" || {
        echo "missing bind error in log: $(cat "$PKGVAR/twui-helper.log")" >&2
        return 1
    }
    if grep -q "OLD-PANIC-MARKER" "$PKGVAR/twui-helper.log"; then
        echo "stale stderr leaked into main log: $(cat "$PKGVAR/twui-helper.log")" >&2
        return 1
    fi
    if grep -q "stderr 最近输出" "$PKGVAR/twui-helper.log"; then
        echo "unexpected stderr section when no new stderr was produced: $(cat "$PKGVAR/twui-helper.log")" >&2
        return 1
    fi
}

# 12. Startup failure with new stderr output appends only bytes written during this start
#     (both when appending to an existing stderr file and right after >1 MiB rotation).
test_stderr_failure_only_appends_new_output() {
    local health_url="http://127.0.0.1:$TEST_PORT/transmission/helper/v1/health"

    # Case A: existing stderr file below rotation threshold with stale marker.
    : > "$PKGVAR/twui-helper.log"
    printf 'OLD-PANIC-MARKER\n' > "$PKGVAR/twui-helper.stderr.log"

    local rc=0
    SYNOPKG_PKGDEST="$PKGDEST" \
    SYNOPKG_PKGVAR="$PKGVAR" \
    TWUI_HEALTH_URL="$health_url" \
    TWUI_LOG_MAX_BYTES="0" \
        sh "$UNPACK/scripts/start-stop-status" start || rc=$?

    if [ "$rc" -ne 1 ]; then
        echo "expected start to fail with 1 on invalid -log-max-bytes, got $rc" >&2
        return 1
    fi
    grep -q "stderr 最近输出" "$PKGVAR/twui-helper.log" || {
        echo "missing stderr section in log: $(cat "$PKGVAR/twui-helper.log")" >&2
        return 1
    }
    grep -q "invalid -log-max-bytes 0" "$PKGVAR/twui-helper.log" || {
        echo "missing new stderr error in log: $(cat "$PKGVAR/twui-helper.log")" >&2
        return 1
    }
    if grep -q "OLD-PANIC-MARKER" "$PKGVAR/twui-helper.log"; then
        echo "stale stderr leaked into main log (no rotation): $(cat "$PKGVAR/twui-helper.log")" >&2
        return 1
    fi

    # Case B: stderr file exceeds 1 MiB and is rotated to .1 right before launch (offset must reset to 0).
    : > "$PKGVAR/twui-helper.log"
    rm -f "$PKGVAR/twui-helper.stderr.log.1"
    python3 -c '
import sys
with open(sys.argv[1], "wb") as f:
    f.write(b"OLD-PANIC-MARKER\n" + b"e" * 1048577)
' "$PKGVAR/twui-helper.stderr.log"

    rc=0
    SYNOPKG_PKGDEST="$PKGDEST" \
    SYNOPKG_PKGVAR="$PKGVAR" \
    TWUI_HEALTH_URL="$health_url" \
    TWUI_LOG_MAX_BYTES="0" \
        sh "$UNPACK/scripts/start-stop-status" start || rc=$?

    if [ "$rc" -ne 1 ]; then
        echo "expected start to fail with 1 after stderr rotation, got $rc" >&2
        return 1
    fi
    [ -f "$PKGVAR/twui-helper.stderr.log.1" ] || {
        echo "expected rotated stderr .1 to exist" >&2
        return 1
    }
    grep -q "invalid -log-max-bytes 0" "$PKGVAR/twui-helper.log" || {
        echo "missing new stderr error after rotation: $(cat "$PKGVAR/twui-helper.log")" >&2
        return 1
    }
    if grep -q "OLD-PANIC-MARKER" "$PKGVAR/twui-helper.log"; then
        echo "stale rotated stderr leaked into main log: $(cat "$PKGVAR/twui-helper.log")" >&2
        return 1
    fi
}

# 13. Uninstall deletes private data in PKGVAR and leaves outside sentinels intact (Scenario: 卸载)
test_uninstall_boundary() {
    local shared_dir="$TMP_ROOT/shared_volume"
    mkdir -p "$shared_dir/movie.twui-partial"
    printf 'user media data\n' > "$shared_dir/keep.mkv"
    printf 'partial staging\n' > "$shared_dir/movie.twui-partial/part.bin"

    # Ensure stderr logs exist so uninstall cleanup is actually verified for them.
    printf 'stderr current\n' > "$PKGVAR/twui-helper.stderr.log"
    printf 'stderr backup\n' > "$PKGVAR/twui-helper.stderr.log.1"

    # Guard check: without matching prefix, postuninst must not delete anything.
    SYNOPKG_PKGDEST="$PKGDEST" \
    SYNOPKG_PKGVAR="$PKGVAR" \
    SYNOPKG_PKG_STATUS="UNINSTALL" \
        sh "$UNPACK/scripts/postuninst" || return 1
    [ -f "$PKGVAR/config.json" ] || { echo "prefix guard failed" >&2; return 1; }

    # Actual uninstall with test prefix allowed.
    SYNOPKG_PKGDEST="$PKGDEST" \
    SYNOPKG_PKGVAR="$PKGVAR" \
    SYNOPKG_PKG_STATUS="UNINSTALL" \
    TWUI_TEST_ALLOW_PKGVAR_PREFIX="$TMP_ROOT/" \
        sh "$UNPACK/scripts/postuninst" || return 1

    for gone in config.json settings.json jobs twui-helper.log twui-helper.log.1 \
                twui-helper.stderr.log twui-helper.stderr.log.1 twui-helper.pid; do
        if [ -e "$PKGVAR/$gone" ]; then
            echo "private item still exists after uninstall: $gone" >&2
            return 1
        fi
    done

    # Outside sentinel files (including .twui-partial) MUST remain untouched.
    [ -f "$shared_dir/keep.mkv" ] || return 1
    [ -f "$shared_dir/movie.twui-partial/part.bin" ] || return 1
}

run_test "reproducible build & artifact integrity" test_reproducible_build
run_test "SPK structure, INFO, uifiles & static ELF" test_spk_structure
run_test "first install: perm 600, special password, roots" test_first_install
run_test "invalid roots rejected with Chinese error" test_invalid_roots_rejected
run_test "upgrade blank preserves config, settings & jobs bytes" test_upgrade_blank_preserves_bytes
run_test "upgrade non-blank selectively overrides fields" test_upgrade_selective_override
run_test "upgrade preuninst/postuninst preserves private data" test_upgrade_pre_post_uninst_preserves_data
run_test "start/health/status/denied-root/stop lifecycle" test_start_stop_and_denied_root
run_test "startup log rotation (log > 10 MiB, stderr > 1 MiB)" test_log_rotation
run_test "runtime log rotation without process restart" test_runtime_log_rotation
run_test "port conflict fails start with bind error & no stale stderr" test_port_conflict_start_failure
run_test "stderr failure appends only new stderr (with & without rotation)" test_stderr_failure_only_appends_new_output
run_test "uninstall removes private data, keeps outside sentinels" test_uninstall_boundary

printf '%d/%d passed\n' "$PASSED" "$TOTAL"
[ "$FAILED" -eq 0 ]
