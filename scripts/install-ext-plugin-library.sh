#!/bin/sh
# Install the checksum-pinned host library for source and container builds.
set -eu

if [ "$#" -ne 1 ]; then
    echo "usage: sh scripts/install-ext-plugin-library.sh DESTINATION_DIRECTORY" >&2
    exit 2
fi
destination=$1
version=0.5.0
case "$(uname -s):$(uname -m)" in
    Linux:x86_64)
        platform=linux-x86_64
        digest=a8449ed1382e9349c52dfe49d8b3e947221975fa0d0db539865d1e53256e24cd ;;
    Linux:aarch64|Linux:arm64)
        platform=linux-aarch64
        digest=744ade14ce874ac441a80d9070ecba528788996f8fcc11f2eff5f7969ae6e3fa ;;
    Darwin:x86_64|Darwin:arm64)
        platform=macos-universal
        digest=8e10611b6e136548728e547f0b304500f8108d4a8049d39437e4ad0b2c88c769 ;;
    *) echo "download the matching Ext plugin host release for this platform" >&2; exit 2 ;;
esac
case "$platform" in
    linux-*) library=libext_plugin_host.so; member=libext_plugin_host.so.2 ;;
    macos-*) library=libext_plugin_host.dylib; member=libext_plugin_host.2.dylib ;;
esac
archive_name=ext-plugin-$version-$platform
temporary=$(mktemp -d)
trap 'rm -f "$temporary/archive.tar.gz" "$temporary/$library"; rmdir "$temporary"' EXIT
url="https://github.com/webong/ext/releases/download/ext-plugin-v$version/$archive_name.tar.gz"
curl --fail --location --silent --show-error --output "$temporary/archive.tar.gz" "$url"
if command -v sha256sum >/dev/null 2>&1; then
    printf '%s  %s\n' "$digest" "$temporary/archive.tar.gz" | sha256sum -c -
else
    printf '%s  %s\n' "$digest" "$temporary/archive.tar.gz" | shasum -a 256 -c -
fi
tar -xOzf "$temporary/archive.tar.gz" "$archive_name/lib/$member" > "$temporary/$library"
test -s "$temporary/$library"
mkdir -p "$destination"
if [ -e "$destination/$library" ] || [ -L "$destination/$library" ]; then
    if cmp -s "$temporary/$library" "$destination/$library"; then
        exit 0
    fi
    echo "refusing to overwrite $destination/$library" >&2
    exit 1
fi
install -m 755 "$temporary/$library" "$destination/$library"
