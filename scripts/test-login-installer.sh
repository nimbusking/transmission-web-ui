#!/bin/sh
# Run the isolated login-integrated installer test inside Docker.
# Optional environment variables (installer paths must use container paths rooted at /repo/):
#   TWUI_TEST_INSTALLER               Candidate installer path (default: derived from package.json version under /repo/artifacts/)
#   TWUI_TEST_ARCHIVE                 Optional archive path passed to candidate installer via --archive
#   TWUI_TEST_BASELINE_INSTALLER      Optional baseline installer path for upgrade testing
#   TWUI_TEST_INITIAL_PACKAGE_VERSION Optional initial /var/packages/transmission/INFO version (e.g. 4.1.4-32)
#   TWUI_SC_CURRENT                   Target SynoCommunity package version (default: 4.1.5-33)
set -eu
repo=$(CDPATH='' cd -- "$(dirname "$0")/.." && pwd)
cd "$repo"

to_host_path() {
  case "$1" in
    /repo/*) printf '%s/%s\n' "$repo" "${1#/repo/}" ;;
    *) printf 'Error: expected container path under /repo/, got: %s\n' "$1" >&2; exit 1 ;;
  esac
}

sc_curr=${TWUI_SC_CURRENT:-4.1.5-33}
sc_curr_daemon=${sc_curr%%-*}

if [ -n "${TWUI_TEST_INSTALLER:-}" ]; then
  installer=$TWUI_TEST_INSTALLER
else
  pkg_version=$(node -p "JSON.parse(require('node:fs').readFileSync('package.json','utf8')).version")
  if [ -f "$repo/artifacts/regression/${pkg_version}/package/install-transmission-web-ui.sh" ]; then
    installer="/repo/artifacts/regression/${pkg_version}/package/install-transmission-web-ui.sh"
  else
    installer="/repo/artifacts/nas-${pkg_version}/install-transmission-web-ui.sh"
  fi
fi
test -f "$(to_host_path "$installer")"

set -- \
  -e "TWUI_TEST_INSTALLER=$installer" \
  -e "TWUI_SC_CURRENT=$sc_curr" \
  -e "TWUI_SC_PACKAGE_VERSION=$sc_curr"
if [ -n "${TWUI_TEST_ARCHIVE:-}" ]; then
  test -f "$(to_host_path "$TWUI_TEST_ARCHIVE")"
  set -- "$@" -e "TWUI_TEST_ARCHIVE=$TWUI_TEST_ARCHIVE"
fi
if [ -n "${TWUI_TEST_BASELINE_INSTALLER:-}" ]; then
  test -f "$(to_host_path "$TWUI_TEST_BASELINE_INSTALLER")"
  set -- "$@" -e "TWUI_TEST_BASELINE_INSTALLER=$TWUI_TEST_BASELINE_INSTALLER"
fi
if [ -n "${TWUI_TEST_INITIAL_PACKAGE_VERSION:-}" ]; then
  set -- "$@" -e "TWUI_TEST_INITIAL_PACKAGE_VERSION=$TWUI_TEST_INITIAL_PACKAGE_VERSION"
fi

if docker image inspect "twui-lab/transmission:${sc_curr_daemon}" >/dev/null 2>&1; then
  docker build -f lab/Dockerfile.synocommunity \
    --build-arg "TRANSMISSION_IMAGE=twui-lab/transmission:${sc_curr_daemon}" \
    -t "twui-lab/synocommunity:${sc_curr}" .
  docker build -f lab/Dockerfile.installer-test \
    --build-arg "SYNO_IMAGE=twui-lab/synocommunity:${sc_curr}" \
    -t twui-lab/installer-test:local .
fi
docker build -f lab/Dockerfile.login-installer-test -t twui-lab/login-installer-test:local .
docker run --rm --init --network none --entrypoint python3 \
  "$@" \
  -v "$repo:/repo:ro,z" twui-lab/login-installer-test:local /repo/tests/install/login-integrated.py
