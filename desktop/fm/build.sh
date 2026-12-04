#!/bin/sh
# Build filepigeon-fm, the helper that serves Apple's on-device model.
# Usage: desktop/fm/build.sh [output path], default dist/filepigeon-fm.
set -eu
cd "$(dirname "$0")/../.."

out=${1:-dist/filepigeon-fm}
mkdir -p "$(dirname "$out")"
# Foundation Models is on Apple silicon only, and tokenCount(for:) needs 26.4.
xcrun swiftc -O -swift-version 6 -target arm64-apple-macos26.4 desktop/fm/*.swift -o "$out"
echo "$out"
