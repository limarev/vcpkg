---
name: vcpkg-route-url-order-audit
description: Audit upstream vcpkg portfile.cmake URLS fallback ordering against this repository's routes.txt and generate packages.txt for lists whose first URL is unrouted but a later URL is routed.
---

# Audit vcpkg URL fallback ordering

Read the repository `AGENTS.md` and `vcpkg-upstream-tag.txt` first. Use a clean external checkout of `microsoft/vcpkg` at that exact tag; never copy or clone the upstream tree into this repository.

Run the bundled parser from the repository root:

```sh
python3 .agents/skills/vcpkg-route-url-order-audit/scripts/audit_url_order.py \
    --upstream /path/to/clean/upstream-vcpkg \
    --routes routes.txt \
    --output packages.txt
```

The parser examines every `ports/*/portfile.cmake` and treats each `URLS` argument of `vcpkg_download_distfile()` independently. A port is written once when a single `URLS` list satisfies both conditions:

1. At least one URL starts with an origin from `routes.txt`.
2. The first URL does not start with an origin from `routes.txt`.

Skip a list when none of its URLs is routed or its first URL is routed. Do not combine separate `URLS` lists in the same portfile. Write one line per qualifying port, sorted by port name, in this exact space-delimited format:

```text
<port-name> <first-matched-url-from-the-qualifying-URLS-list>
```

When a port contains more than one qualifying list, keep the first qualifying list in source order. Within that list, write the first routed URL.

The parser fails instead of guessing when unresolved CMake expressions could change whether a list qualifies. Inspect those cases and improve the parser or resolve them from the portfile before delivering the result.

Verify that the external checkout is clean and exactly matches the pinned tag. Report the upstream tag and commit, the number of portfiles and URL lists scanned, the number of packages written, and the output path.
