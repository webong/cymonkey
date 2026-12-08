#!/bin/sh
set -eu

mode=viewer
if [ "${1:-}" = "--accessibility" ]; then
  mode=accessibility
  shift
fi
if [ "$#" -ne 1 ] || [ "$(uname -s)" != Darwin ]; then
  echo "Usage on macOS: sh $0 [--accessibility] /absolute/path/to/signed/cymonkey-macos-helper" >&2
  exit 2
fi
case "$1" in
  /*) helper="$1" ;;
  *) echo "Use an absolute path to the signed helper." >&2; exit 2 ;;
esac
/usr/bin/codesign --verify --strict "$helper"
signature=$(/usr/bin/codesign --display --verbose=4 "$helper" 2>&1)
if ! printf '%s\n' "$signature" | /usr/bin/grep -q '^Authority=' ||
   ! printf '%s\n' "$signature" | /usr/bin/grep -q '^CodeDirectory .*runtime'; then
  echo "This smoke test requires an owner-signed hardened-runtime helper." >&2
  exit 2
fi

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_dir=$(CDPATH= cd -- "$script_dir/../../.." && pwd)
fixture_dir="$script_dir/viewer-smoke"
run_dir=$(mktemp -d /private/tmp/cymy-viewer-smoke.XXXXXXXX)
bundle="$run_dir/Cymonkey Viewer Fixture.app/Contents"
echo "Fixture and any diagnostic capture: $run_dir"
mkdir -p "$bundle/MacOS"
cp "$fixture_dir/Info.plist" "$bundle/Info.plist"
cp "$fixture_dir/$mode-policy.json" "$run_dir/fixture-policy.json"
/usr/bin/swiftc -parse-as-library "$fixture_dir/ViewerFixture.swift" -o "$bundle/MacOS/ViewerFixture"
cd "$repo_dir"
go run "$fixture_dir/viewer_smoke.go" "$helper" "$run_dir" "$mode"
