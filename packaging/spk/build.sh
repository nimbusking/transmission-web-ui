#!/bin/sh
# Build the twui-helper DSM 7 x86_64 SPK package and its .sha256 digest.
# Usage: sh packaging/spk/build.sh
set -eu

HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
PKG="twui-helper"
VERSION="1.0.0-0003"
ARCH="x86_64"
OUT="$HERE/dist"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

# Verify helper source version matches SPK version (without build suffix).
EXPECTED_VERSION="${VERSION%-*}"
HELPER_VERSION="$(sed -n 's/^[[:space:]]*version[[:space:]]*=[[:space:]]*"\([^"]*\)".*/\1/p' "$ROOT/helper/config.go" | head -n 1)"
if [ "$HELPER_VERSION" != "$EXPECTED_VERSION" ]; then
    echo "ERROR: helper version ($HELPER_VERSION) does not match SPK base version ($EXPECTED_VERSION)" >&2
    exit 1
fi

# Run static checks and unit tests before building.
(cd "$ROOT/helper" && go vet ./... && go test -count=1 ./... >/dev/null)

mkdir -p "$WORK/pkg/bin" "$WORK/spk" "$OUT"

# Build static linux/amd64 binary with standard library only.
(cd "$ROOT/helper" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags "-s -w" -o "$WORK/pkg/bin/$PKG" .)
chmod 755 "$WORK/pkg/bin/$PKG"

# Reproducible package.tgz (gzip -n omits timestamps and filenames).
tar -C "$WORK/pkg" --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner -cf - bin \
    | gzip -n -9 > "$WORK/spk/package.tgz"

# Generate INFO with package.tgz MD5 checksum.
sed "s/@VERSION@/$VERSION/" "$HERE/INFO.in" > "$WORK/spk/INFO"
echo "checksum=\"$(md5sum "$WORK/spk/package.tgz" | cut -d' ' -f1)\"" >> "$WORK/spk/INFO"

cp -R "$HERE/scripts" "$HERE/conf" "$HERE/WIZARD_UIFILES" "$WORK/spk/"
chmod 755 "$WORK/spk/scripts/"*
chmod 644 "$WORK/spk/INFO" "$WORK/spk/package.tgz" \
    "$WORK/spk/conf/"* "$WORK/spk/WIZARD_UIFILES/"*

python3 "$HERE/make-icon.py" 64 "$WORK/spk/PACKAGE_ICON.PNG"
python3 "$HERE/make-icon.py" 256 "$WORK/spk/PACKAGE_ICON_256.PNG"
chmod 644 "$WORK/spk/PACKAGE_ICON.PNG" "$WORK/spk/PACKAGE_ICON_256.PNG"

SPK_NAME="$PKG-$VERSION-$ARCH.spk"
SPK="$OUT/$SPK_NAME"
SHA_FILE="$SPK.sha256"

tar -C "$WORK/spk" --sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner -cf "$SPK" \
    INFO package.tgz scripts conf WIZARD_UIFILES PACKAGE_ICON.PNG PACKAGE_ICON_256.PNG

(cd "$OUT" && sha256sum "$SPK_NAME" > "$SPK_NAME.sha256")
SHA="$(cut -d' ' -f1 "$SHA_FILE")"

printf 'SPK:    %s\n' "$SPK"
printf 'SHA256: %s\n' "$SHA"
