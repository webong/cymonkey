#!/bin/sh
set -eu

mode=viewer
case "${1:-}" in
  --accessibility) mode=accessibility; shift ;;
  --ext-window) mode=ext-window; shift ;;
esac
usage() {
  echo "Usage on macOS: sh $0 [--accessibility] /absolute/path/to/signed/cymonkey-macos-helper" >&2
  echo "             sh $0 --ext-window /absolute/path/to/window_darwin.zip reviewed-sha256" >&2
  exit 2
}
[ "$(uname -s)" = Darwin ] && [ "$#" -ge 1 ] || usage
case "$1" in
  /*) ;;
  *) echo "Use an absolute path to the signed helper or archive." >&2; exit 2 ;;
esac

if [ "$mode" = ext-window ]; then
  [ "$#" -eq 2 ] || usage
  archive="$1"
  archive_digest="$2"
else
  [ "$#" -eq 1 ] || usage
  helper="$1"
  /usr/bin/codesign --verify --strict "$helper"
  signature=$(/usr/bin/codesign --display --verbose=4 "$helper" 2>&1)
  if ! printf '%s\n' "$signature" | /usr/bin/grep -q '^Authority=' ||
     ! printf '%s\n' "$signature" | /usr/bin/grep -q '^CodeDirectory .*runtime'; then
    echo "This smoke test requires an owner-signed hardened-runtime helper." >&2
    exit 2
  fi
fi

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_dir=$(CDPATH= cd -- "$script_dir/../../.." && pwd)
fixture_dir="$script_dir/viewer-smoke"
run_dir=$(mktemp -d /private/tmp/cymy-viewer-smoke.XXXXXXXX)
export CYMONKEY_VIEWER_SMOKE_DIR="$run_dir"
fixture_app="$run_dir/Cymonkey Viewer Fixture.app"
bundle="$fixture_app/Contents"
echo "Fixture and any diagnostic capture: $run_dir"
mkdir -p "$bundle/MacOS"
cp "$fixture_dir/Info.plist" "$bundle/Info.plist"
/usr/bin/swiftc -module-cache-path "$run_dir/swift-cache" -parse-as-library   "$fixture_dir/ViewerFixture.swift" -o "$bundle/MacOS/ViewerFixture"

cd "$repo_dir"
if [ "$mode" = ext-window ]; then
  ext=${EXT:-ext}
  export EXT_HOME="$run_dir/ext"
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
fi

cp "$fixture_dir/$mode-policy.json" "$run_dir/fixture-policy.json"
export CYMONKEY_VIEWER_SMOKE_HELPER="$helper"
export CYMONKEY_VIEWER_SMOKE_MODE="$mode"
exec go test -mod=readonly -count=1 -v -run '^TestSignedCooperativeViewer$' "$fixture_dir"
