#!/bin/sh
# Build dist/filepigeon.app: the filepigeon binary with the menu bar app,
# and filepigeon-fm, which serves Apple's on-device model. The filepigeon
# binary in the bundle is also the full CLI. Set FILEPIGEON_SIGN to a
# code signing identity to sign with it. Without it, the app is signed ad hoc.
set -eu
cd "$(dirname "$0")/.."

app=dist/filepigeon.app
rm -rf "$app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"

# Match LSMinimumSystemVersion in Info.plist.
export MACOSX_DEPLOYMENT_TARGET=13.0
export CGO_CFLAGS="-mmacosx-version-min=13.0" CGO_LDFLAGS="-mmacosx-version-min=13.0"

version=$(git describe --tags --match 'v[0-9]*' --dirty 2>/dev/null || echo v0.0.0)
version=${version#v}
# CFBundleShortVersionString takes only numbers and periods.
short_version=${version%%-*}

go build -tags desktop -trimpath -ldflags "-X main.version=$version" -o "$app/Contents/MacOS/filepigeon" ./cmd/filepigeon
sh desktop/fm/build.sh "$app/Contents/MacOS/filepigeon-fm" >/dev/null
sed -e "s/@BUILD@/$(git rev-list --count HEAD)/" -e "s/@VERSION@/$short_version/" desktop/Info.plist >"$app/Contents/Info.plist"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir "$work/icon.iconset"
for size in 16 32 128 256 512; do
	sips -s format png -z "$size" "$size" desktop/icon.svg --out "$work/icon.iconset/icon_${size}x${size}.png" >/dev/null
	double=$((size * 2))
	sips -s format png -z "$double" "$double" desktop/icon.svg --out "$work/icon.iconset/icon_${size}x${size}@2x.png" >/dev/null
done
iconutil -c icns "$work/icon.iconset" -o "$app/Contents/Resources/icon.icns"

codesign --force --sign "${FILEPIGEON_SIGN:--}" "$app/Contents/MacOS/filepigeon-fm"
codesign --force --sign "${FILEPIGEON_SIGN:--}" "$app"
echo "$app"
