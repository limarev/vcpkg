#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 4 ]]; then
    echo "usage: $0 <upstream-vcpkg> <packages.txt> <package> <output.patch>" >&2
    exit 2
fi

upstream_dir="$1"
packages_file="$2"
package_name="$3"
output_patch="$4"
portfile="$upstream_dir/ports/$package_name/portfile.cmake"

[[ -f "$packages_file" ]] || { echo "packages file not found: $packages_file" >&2; exit 1; }
[[ -f "$portfile" ]] || { echo "upstream portfile not found: $portfile" >&2; exit 1; }
[[ ! -e "$output_patch" ]] || { echo "refusing to overwrite: $output_patch" >&2; exit 1; }

matched_url="$({
    awk -v package="$package_name" '
        NF != 2 { invalid = 1 }
        $1 == package { count++; url = $2 }
        END {
            if (invalid || count != 1) exit 1
            print url
        }
    ' "$packages_file"
})" || { echo "expected one valid row for package: $package_name" >&2; exit 1; }

work_dir="$(mktemp -d "${TMPDIR:-/tmp}/vcpkg-url-patch.XXXXXX")"
trap 'rm -rf -- "$work_dir"' EXIT
mkdir -p "$work_dir/a" "$work_dir/b" "$(dirname "$output_patch")"
cp "$portfile" "$work_dir/a/portfile.cmake"

awk -v matched_url="$matched_url" '
    {
        lines[NR] = $0
        if ($0 ~ /^[[:space:]]*URLS([[:space:]]|$)/) last_urls_line = NR
        if (index($0, matched_url)) {
            matched_count++
            target_line = last_urls_line
        }
    }
    END {
        if (matched_count != 1 || target_line == 0) {
            print "expected one matched URL after a URLS line" > "/dev/stderr"
            exit 1
        }
        match(lines[target_line], /^[[:space:]]*/)
        indent = substr(lines[target_line], 1, RLENGTH)
        lines[target_line] = indent "URLS \"" matched_url "\""
        for (line_number = 1; line_number <= NR; line_number++) print lines[line_number]
    }
' "$portfile" > "$work_dir/b/portfile.cmake"

set +e
git -C "$work_dir" diff --no-index --unified=1 -- a/portfile.cmake b/portfile.cmake > "$work_dir/full.patch"
diff_status=$?
set -e
[[ $diff_status -eq 1 ]] || { echo "git diff --no-index failed: $diff_status" >&2; exit 1; }

sed -E \
    -e '/^diff --git /d' \
    -e '/^index /d' \
    -e 's|^--- a/a/|--- a/|' \
    -e 's|^\+\+\+ b/b/|+++ b/|' \
    -e 's/^(@@ -[0-9]+(,[0-9]+)? \+[0-9]+(,[0-9]+)? @@).*/\1/' \
    "$work_dir/full.patch" > "$output_patch"

echo "created $output_patch for $package_name"
