#!/bin/sh
# Run the isolated login-integrated installer test inside Docker.
# Optional environment variables (installer paths must use container paths rooted at /repo/):
#   TWUI_TEST_INSTALLER               Candidate installer path (default: /repo/artifacts/nas-2.1.8/install-transmission-web-ui.sh)
#   TWUI_TEST_BASELINE_INSTALLER      Optional baseline installer path for upgrade testing
#   TWUI_TEST_INITIAL_PACKAGE_VERSION Optional initial /var/packages/transmission/INFO version (e.g. 4.1.4-32)
set -eu
repo=$(CDPATH='' cd -- "$(dirname "$0")/.." && pwd)
cd "$repo"

to_host_path() {
  case "$1" in
    /repo/*) printf '%s/%s\n' "$repo" "${1#/repo/}" ;;
    *) printf 'Error: expected container path under /repo/, got: %s\n' "$1" >&2; exit 1 ;;
  esac
}

installer=${TWUI_TEST_INSTALLER:-/repo/artifacts/nas-2.1.8/install-transmission-web-ui.sh}
test -f "$(to_host_path "$installer")"

set -- -e "TWUI_TEST_INSTALLER=$installer"
if [ -n "${TWUI_TEST_BASELINE_INSTALLER:-}" ]; then
  test -f "$(to_host_path "$TWUI_TEST_BASELINE_INSTALLER")"
  set -- "$@" -e "TWUI_TEST_BASELINE_INSTALLER=$TWUI_TEST_BASELINE_INSTALLER"
fi
if [ -n "${TWUI_TEST_INITIAL_PACKAGE_VERSION:-}" ]; then
  set -- "$@" -e "TWUI_TEST_INITIAL_PACKAGE_VERSION=$TWUI_TEST_INITIAL_PACKAGE_VERSION"
fi

docker build -f lab/Dockerfile.login-installer-test -t twui-lab/login-installer-test:local .
docker run --rm --init --network none --entrypoint python3 \
  "$@" \
  -v "$repo:/repo:ro,z" twui-lab/login-installer-test:local /repo/tests/install/login-integrated.py
