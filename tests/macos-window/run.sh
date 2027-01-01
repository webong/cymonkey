#!/bin/sh
# Checks Cymonkey's selected-window viewer on a disposable two-window app,
# through the installed Ext window_darwin package. See README.md.
set -eu

if [ "$(uname -s)" != Darwin ] || [ "$#" -ne 2 ]; then
  echo "Usage on macOS: sh $0 /absolute/path/to/window_darwin.zip reviewed-sha256" >&2
  exit 2
fi
archive="$1"
archive_digest="$2"
case "$archive" in
  /*) ;;
  *) echo "Use an absolute path to the archive." >&2; exit 2 ;;
esac

fixture_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_dir=$(CDPATH= cd -- "$fixture_dir/../.." && pwd)
run_dir=$(mktemp -d /private/tmp/cymy-viewer-smoke.XXXXXXXX)
export CYMONKEY_VIEWER_SMOKE_DIR="$run_dir"
export EXT_HOME="$run_dir/ext"
fixture_app="$run_dir/Cymonkey Viewer Fixture.app"
bundle="$fixture_app/Contents"
echo "Fixture and any diagnostic capture: $run_dir"
mkdir -p "$bundle/MacOS"
cp "$fixture_dir/Info.plist" "$bundle/Info.plist"
/usr/bin/swiftc -module-cache-path "$run_dir/swift-cache" -parse-as-library \
  "$fixture_dir/ViewerFixture.swift" -o "$bundle/MacOS/ViewerFixture"

cd "$repo_dir"
ext=${EXT:-ext}
sign_identity=${CYMONKEY_FIXTURE_SIGN_IDENTITY:--}
timestamp=--timestamp
[ "$sign_identity" != - ] || timestamp=--timestamp=none
/usr/bin/codesign --force --options runtime --sign "$sign_identity" "$timestamp" "$fixture_app"
/usr/bin/codesign --verify --strict "$fixture_app"
reviewed_archive="$run_dir/window_darwin.zip"
cp "$archive" "$reviewed_archive"
"$ext" package install "$reviewed_archive" --sha256 "$archive_digest"
provider="$run_dir/window_darwin-provider"
/usr/bin/unzip -p "$reviewed_archive" provider > "$provider"
/usr/bin/codesign --verify --strict "$provider"
signature=$(/usr/bin/codesign --display --verbose=4 "$provider" 2>&1)
if ! printf '%s\n' "$signature" | /usr/bin/grep -q '^CodeDirectory .*runtime'; then
  echo "The packaged Ext adapter requires a hardened-runtime signature." >&2
  exit 2
fi
"$ext" package trust window_darwin
"$ext" package verify window_darwin
printf 'Verified window_darwin archive SHA-256 %s\n' "$archive_digest"
exec go test -mod=readonly -count=1 -v -run '^TestPackagedMacOSWindow$' ./src
