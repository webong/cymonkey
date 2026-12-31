#!/bin/sh
# Install the checksum-pinned host library for source and container builds.
set -eu

if [ "$#" -ne 1 ]; then
    echo "usage: sh scripts/install-ext-pledge-library.sh DESTINATION_DIRECTORY" >&2
    exit 2
fi
destination=$1
version=0.10.0
case "$(uname -s):$(uname -m)" in
    Linux:x86_64)
        platform=linux-x86_64
        digest=0166bc35cab7eae41ce2a6f6404bff8c85403fa188e75229521d1fca8417f8e3 ;;
    Linux:aarch64|Linux:arm64)
        platform=linux-aarch64
        digest=282b88146f0d83bde48891842d52a1a4a8d7af89b4e925d4698e4f168430349a ;;
    Darwin:x86_64|Darwin:arm64)
        platform=macos-universal
        digest=b91c7a7d484efa98dc41ebe2af956fb70faf8c30b84b6c21fa99b116fa3c9798 ;;
    *) echo "download the matching Ext pledge host release for this platform" >&2; exit 2 ;;
esac
case "$platform" in
    linux-*) library=libext_pledge_host.so; member=libext_pledge_host.so.2 ;;
    macos-*) library=libext_pledge_host.dylib; member=libext_pledge_host.2.dylib ;;
esac
archive_name=ext-pledge-$version-$platform
temporary=$(mktemp -d)
trap 'rm -f "$temporary/archive.tar.gz" "$temporary/$library"; rmdir "$temporary"' EXIT
url="https://github.com/webong/ext/releases/download/ext-pledge-v$version/$archive_name.tar.gz"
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
