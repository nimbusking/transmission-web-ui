#!/bin/sh
# Run the isolated Docker NAS replica simulation (SynoCommunity package & UI upgrade/rollback).
# Optional environment variables (installer paths rooted at /repo/):
#   TWUI_TEST_INSTALLER         Candidate installer path (default: /repo/artifacts/nas-${TWUI_CANDIDATE_VERSION:-2.1.8}/install-transmission-web-ui.sh)
#   TWUI_BASELINE_INSTALLER     Baseline installer path (default: /repo/artifacts/baseline-${TWUI_BASELINE_VERSION:-2.1.7}/install-transmission-web-ui.sh)
#   TWUI_SC_PREVIOUS            Previous SynoCommunity package version (default: 4.1.4-32)
#   TWUI_SC_CURRENT             Current SynoCommunity package version (default: 4.1.5-33)
#   TWUI_BASELINE_VERSION       Baseline UI version override (default: read from baseline installer or 2.1.7)
#   TWUI_CANDIDATE_VERSION      Candidate UI version override (default: read from candidate installer or 2.1.8)
#   TWUI_SIMULATION_EVIDENCE_DIR Output directory for nas-simulation.json (default: docs/validation-evidence/transmission-<current-daemon>)
set -eu
repo=$(CDPATH='' cd -- "$(dirname "$0")/.." && pwd)
cd "$repo"

to_host_path() {
  case "$1" in
    /repo/*) printf '%s/%s\n' "$repo" "${1#/repo/}" ;;
    *) printf 'Error: expected container path under /repo/, got: %s\n' "$1" >&2; exit 1 ;;
  esac
}

sc_prev=${TWUI_SC_PREVIOUS:-4.1.4-32}
sc_curr=${TWUI_SC_CURRENT:-4.1.5-33}
sc_prev_daemon=${sc_prev%%-*}
sc_curr_daemon=${sc_curr%%-*}
baseline_version_default=${TWUI_BASELINE_VERSION:-2.1.7}
candidate_version_default=${TWUI_CANDIDATE_VERSION:-2.1.8}

installer=${TWUI_TEST_INSTALLER:-/repo/artifacts/nas-${candidate_version_default}/install-transmission-web-ui.sh}
baseline=${TWUI_BASELINE_INSTALLER:-/repo/artifacts/baseline-${baseline_version_default}/install-transmission-web-ui.sh}

installer_host=$(to_host_path "$installer")
baseline_host=$(to_host_path "$baseline")
[ -f "$installer_host" ] || { printf 'Error: candidate installer not found: %s\n' "$installer_host" >&2; exit 1; }
[ -f "$baseline_host" ] || { printf 'Error: baseline installer not found: %s\n' "$baseline_host" >&2; exit 1; }

# Ensure pinned upstream SynoCommunity scripts exist and match lab/synocommunity-sources.json.
node --input-type=module -e '
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdirSync, readFileSync } from "node:fs";
const source = JSON.parse(readFileSync("lab/synocommunity-sources.json", "utf8"));
const cache = ".lab/synocommunity-upstream";
mkdirSync(cache, { recursive: true });
for (const file of source.files) {
  const target = `${cache}/${file.name}`;
  let bytes;
  try {
    bytes = readFileSync(target);
  } catch {
    /* Download pinned source when absent. */
  }
  if (!bytes || createHash("sha256").update(bytes).digest("hex") !== file.sha256) {
    execFileSync("curl", [
      "--fail",
      "--location",
      "--max-time",
      "45",
      "--output",
      target,
      `https://raw.githubusercontent.com/SynoCommunity/spksrc/${source.commit}/${file.path}`,
    ]);
    bytes = readFileSync(target);
  }
  const actual = createHash("sha256").update(bytes).digest("hex");
  if (actual !== file.sha256) {
    throw new Error(`SHA256 mismatch for ${file.name}: ${actual} !== ${file.sha256}`);
  }
}
'

for base_image in "twui-lab/transmission:${sc_prev_daemon}" "twui-lab/transmission:${sc_curr_daemon}"; do
  docker image inspect "$base_image" >/dev/null 2>&1 || {
    printf 'Error: required base image missing: %s (build via lab/compose.yaml first)\n' "$base_image" >&2
    exit 1
  }
done

docker build -f lab/Dockerfile.synocommunity \
  --build-arg "TRANSMISSION_IMAGE=twui-lab/transmission:${sc_curr_daemon}" \
  -t "twui-lab/synocommunity:${sc_curr}" .
docker build -f lab/Dockerfile.installer-test \
  --build-arg "SYNO_IMAGE=twui-lab/synocommunity:${sc_curr}" \
  -t twui-lab/installer-test:local .
docker build -f lab/Dockerfile.login-installer-test -t twui-lab/login-installer-test:local .
docker build -f lab/Dockerfile.nas-simulation \
  --build-arg "SC_PREVIOUS_DAEMON=${sc_prev_daemon}" \
  --build-arg "SC_CURRENT_DAEMON=${sc_curr_daemon}" \
  -t twui-lab/nas-simulation:local .

log_file=$(mktemp "${TMPDIR:-/tmp}/twui-nas-simulation.XXXXXXXX")
trap 'rm -f "$log_file"' EXIT

set -- \
  -e "TWUI_TEST_INSTALLER=$installer" \
  -e "TWUI_BASELINE_INSTALLER=$baseline" \
  -e "TWUI_SC_PREVIOUS=$sc_prev" \
  -e "TWUI_SC_CURRENT=$sc_curr"
if [ -n "${TWUI_BASELINE_VERSION:-}" ]; then
  set -- "$@" -e "TWUI_BASELINE_VERSION=$TWUI_BASELINE_VERSION"
fi
if [ -n "${TWUI_CANDIDATE_VERSION:-}" ]; then
  set -- "$@" -e "TWUI_CANDIDATE_VERSION=$TWUI_CANDIDATE_VERSION"
fi

status=0
docker run --rm --init --network none --entrypoint python3 \
  "$@" \
  -v "$repo:/repo:ro,z" \
  twui-lab/nas-simulation:local /repo/tests/install/nas-simulation.py >"$log_file" 2>&1 || status=$?

cat "$log_file"

evidence_dir=${TWUI_SIMULATION_EVIDENCE_DIR:-$repo/docs/validation-evidence/transmission-${sc_curr_daemon}}
evidence_file="$evidence_dir/nas-simulation.json"
mkdir -p "$evidence_dir"

if [ -s "$log_file" ]; then
  if ! node --input-type=module -e '
import { readFileSync, writeFileSync } from "node:fs";
const lines = readFileSync(process.argv[1], "utf8").trimEnd().split(/\r?\n/);
for (let i = lines.length - 1; i >= 0; i--) {
  const line = lines[i].trim();
  if (line.startsWith("{") && line.endsWith("}")) {
    const parsed = JSON.parse(line);
    writeFileSync(process.argv[2], JSON.stringify(parsed, null, 2) + "\n");
    process.exit(0);
  }
}
process.exit(1);
' "$log_file" "$evidence_file"; then
    if [ "$status" = 0 ]; then
      printf 'Error: failed to extract JSON result from nas-simulation output\n' >&2
      exit 1
    fi
  fi
fi

exit "$status"
