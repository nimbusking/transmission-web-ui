#!/bin/sh
# Run the isolated Docker NAS replica simulation (SynoCommunity 4.1.4-32 -> 4.1.5-33, 2.1.7 -> 2.1.8).
# Optional environment variables (container paths rooted at /repo/):
#   TWUI_TEST_INSTALLER      Candidate installer path (default: /repo/artifacts/nas-2.1.8/install-transmission-web-ui.sh)
#   TWUI_BASELINE_INSTALLER  Baseline installer path (default: /repo/artifacts/baseline-2.1.7/install-transmission-web-ui.sh)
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
baseline=${TWUI_BASELINE_INSTALLER:-/repo/artifacts/baseline-2.1.7/install-transmission-web-ui.sh}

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

for base_image in twui-lab/transmission:4.1.4 twui-lab/transmission:4.1.5; do
  docker image inspect "$base_image" >/dev/null 2>&1 || {
    printf 'Error: required base image missing: %s (build via lab/compose.yaml first)\n' "$base_image" >&2
    exit 1
  }
done

docker build -f lab/Dockerfile.synocommunity -t twui-lab/synocommunity:4.1.5-33 .
docker build -f lab/Dockerfile.installer-test -t twui-lab/installer-test:local .
docker build -f lab/Dockerfile.login-installer-test -t twui-lab/login-installer-test:local .
docker build -f lab/Dockerfile.nas-simulation -t twui-lab/nas-simulation:local .

log_file=$(mktemp "${TMPDIR:-/tmp}/twui-nas-simulation.XXXXXXXX")
trap 'rm -f "$log_file"' EXIT

status=0
docker run --rm --init --network none --entrypoint python3 \
  -e "TWUI_TEST_INSTALLER=$installer" \
  -e "TWUI_BASELINE_INSTALLER=$baseline" \
  -v "$repo:/repo:ro,z" \
  twui-lab/nas-simulation:local /repo/tests/install/nas-simulation.py >"$log_file" 2>&1 || status=$?

cat "$log_file"

evidence_dir="$repo/docs/validation-evidence/transmission-4.1.5"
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
