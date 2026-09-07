---
name: vcpkg-minimal-git-patch
description: Create maximally small textual patch files for this repository's vcpkg customizations. Use when asked to create a patch, especially a minimal or no-index patch; omit redundant Git metadata while preserving compatibility with vcpkg and the exact pinned upstream source.
---

# Create a minimal vcpkg patch

Read `AGENTS.md`, `vcpkg-upstream-tag.txt`, and the `vcpkg-local-development` skill first. If a more specific repository skill applies, follow its semantic editing and validation procedure, then use this skill's minimal output format when the user requests minimal output.

Patch the source tree that will actually consume the patch. For an upstream port customization, compare against a clean external `microsoft/vcpkg` checkout at the exact pinned tag; never generate the patch from similar files copied into this repository or vendor the upstream tree.

## Minimal format

For each text file, retain only the unified-diff file headers, hunk headers, the minimum context accepted by the consumer, changed lines, and any required no-newline marker:

```diff
--- a/portfile.cmake
+++ b/portfile.cmake
@@ -2,3 +2,3 @@
 set(PREVIOUS value)
-set(OLD value)
+set(NEW value)
 set(NEXT value)
```

Omit all redundant extended Git headers, including `diff --git` and `index` lines. Also omit timestamps and optional text after the closing `@@` in a hunk header. Keep the `a/` and `b/` path components because vcpkg applies port patches with one leading component stripped. Use paths relative to the root against which the patch is applied.

For patches consumed by vcpkg, use `--unified=1`. The pinned vcpkg patch helper invokes `git apply` without `--unidiff-zero`, and Git normally rejects zero-context patches in that mode. Do not produce a zero-context port patch merely to save lines. If the user explicitly needs a zero-context patch for a different consumer, confirm that consumer applies it with `git apply --unidiff-zero`; otherwise retain one context line.

A hunk header has the form `@@ -old-start,old-count +new-start,new-count @@`. Omit a count only when it is exactly `1`; retain `,0` for an empty side. Derive positions from the complete old and new files, not from the displayed patch. Do not hand-edit line numbers by intuition.

For a deterministic starting diff, place the complete old and new trees under sibling `a/` and `b/` directories in a unique disposable work directory and run:

```sh
git diff --no-index --unified=1 -- a/<relative-path> b/<relative-path>
```

Exit status `1` means differences were found and is expected. Normalize the output by removing only its `diff --git` and `index` lines and any optional hunk-heading text. Do not remove `---`, `+++`, `@@`, context or changed lines, or `\ No newline at end of file` markers. Never overwrite an existing patch unless the user explicitly requested that exact update.

This compact format is for textual content changes. If the requested change needs binary data, executable-bit or mode changes, renames, copies, or other Git-specific metadata, explain that those semantics cannot be represented by this minimal format and retain the required extended headers instead.

## Validate

From the exact clean source root the patch targets, run:

```sh
git apply --check /absolute/path/to/patch.patch
git apply --numstat /absolute/path/to/patch.patch
```

Do not add `--unidiff-zero` when validating a vcpkg port patch: the check must match vcpkg's application mode. Verify that the patch changes only the requested files and lines. Validation against the pinned upstream revision is mandatory. For port customizations, also follow the bundle generation and affected-port testing required by the `vcpkg-local-development` skill. Report the target upstream tag and commit, patch path, changed files, and validation results.
