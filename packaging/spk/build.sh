#!/bin/sh
# Build the trhelper PoC SPK.  Usage: packaging/spk/build.sh [amd64|arm64]
set -eu
ARCH="${1:-amd64}"
HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
VERSION="0.0.1-0003"
OUT="$HERE/dist"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

(cd "$ROOT/helper" && go test -count=1 ./... >/dev/null)
mkdir -p "$WORK/pkg/bin" "$WORK/spk" "$OUT"
(cd "$ROOT/helper" && CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" \
    go build -trimpath -ldflags "-s -w" -o "$WORK/pkg/bin/trhelper" .)
tar -C "$WORK/pkg" -czf "$WORK/spk/package.tgz" bin

sed "s/@VERSION@/$VERSION/" "$HERE/INFO.in" > "$WORK/spk/INFO"
echo "checksum=\"$(md5sum "$WORK/spk/package.tgz" | cut -d' ' -f1)\"" >> "$WORK/spk/INFO"
cp -R "$HERE/scripts" "$HERE/conf" "$HERE/WIZARD_UIFILES" "$WORK/spk/"
chmod 755 "$WORK/spk/scripts/"*
python3 "$HERE/make-icon.py" 64 "$WORK/spk/PACKAGE_ICON.PNG"
python3 "$HERE/make-icon.py" 256 "$WORK/spk/PACKAGE_ICON_256.PNG"

SPK="$OUT/trhelper-poc-$VERSION-$ARCH.spk"
tar -C "$WORK/spk" --owner=0 --group=0 -cf "$SPK" \
    INFO package.tgz scripts conf WIZARD_UIFILES PACKAGE_ICON.PNG PACKAGE_ICON_256.PNG
sha256sum "$SPK"
