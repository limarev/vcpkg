#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 1 ]]; then
    echo "usage: $0 <upstream-vcpkg-directory>" >&2
    exit 2
fi

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
upstream_dir="$(cd "$1" && pwd)"
baseline="$(<"$repo_root/vcpkg-upstream-tag.txt")"
vcpkg="$upstream_dir/vcpkg"
bundle_dir="$repo_root/build/test-bundle"
downloader="$bundle_dir/scripts/download.cmake"
test_dir="$(mktemp -d $repo_root/vcpkg-port-test.XXXXXX)"
routes="$test_dir/routes.txt"
container_name=""
proxy_url="https://127.0.0.1:8443"

cleanup() {
    exit_code=$?
    trap - EXIT
    if [[ -n "$container_name" && $exit_code -ne 0 ]] && docker inspect "$container_name" >/dev/null 2>&1; then
        docker logs "$container_name" 2>&1 || true
    fi
    if [[ -n "$container_name" ]]; then
        docker rm -f "$container_name" >/dev/null 2>&1 || true
    fi
    rm -rf "$test_dir"
    exit "$exit_code"
}
trap cleanup EXIT

echo "Checking the bootstrapped vcpkg executable"
test -x "$vcpkg"

cd "$repo_root"
echo "Generating the complete vcpkg bundle"
cmake \
    -DUPSTREAM_DIR="$upstream_dir" \
    -DOVERLAY_PORTS_DIR="$repo_root/ports" \
    -DDST_DIR="$bundle_dir" \
    -DBASELINE="$baseline" \
    -DVCPKG_EXECUTABLE="$vcpkg" \
    -P "$repo_root/filesystem_registry.cmake"

cp "$bundle_dir/scripts/routes.txt" "$routes"
echo 'https://raw.githubusercontent.com repo/extras/github_raw' >>"$routes"

container_name="$("$repo_root/tests/start-proxy.sh" "$routes" "$proxy_url" "$test_dir")"

asset_sources="clear;x-script,cmake -DURL={url} -DSHA512={sha512} -DDST_FILE={dst} -DPROXY_URL=$proxy_url -DPROXY_USERNAME=user -DPROXY_PASSWORD=secret -DTLS_VERIFY=OFF -DPROXY_ROUTES=$routes -P $downloader;x-block-origin"
export X_VCPKG_ASSET_SOURCES="$asset_sources"

# Dynamic-only ports enforce their required linkage while their portfiles run.
"$vcpkg" install \
    argparse \
    boost-build \
    boost-cmake \
    https-client \
    openssl \
    libpq \
    minio-cpp \
    mip-protection-sdk \
    vcpkg-make \
    --triplet=x64-linux \
    --vcpkg-root="$bundle_dir" \
    --downloads-root="$test_dir/downloads" \
    --clean-after-build

echo "The generated bundle and proxy-backed port builds are valid"
