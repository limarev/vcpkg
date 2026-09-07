#!/usr/bin/env python3
"""Find vcpkg ports whose URLS fallback order starts outside configured routes."""

from __future__ import annotations

import argparse
import re
import sys
from pathlib import Path


URLS_END_KEYWORDS = {"ALWAYS_REDOWNLOAD", "FILENAME", "SHA512", "SKIP_SHA512"}
URL_SCHEME_RE = re.compile(r"^[A-Za-z][A-Za-z0-9+.-]*://")


def tokenize_cmake(text: str) -> list[str]:
    """Tokenize enough of CMake syntax to identify commands and their arguments."""
    tokens: list[str] = []
    index = 0
    length = len(text)

    while index < length:
        char = text[index]
        if char.isspace():
            index += 1
            continue

        if char == "#":
            bracket = re.match(r"#\[(=*)\[", text[index:])
            if bracket:
                closing = "]" + bracket.group(1) + "]"
                end = text.find(closing, index + bracket.end())
                index = length if end < 0 else end + len(closing)
            else:
                end = text.find("\n", index + 1)
                index = length if end < 0 else end + 1
            continue

        bracket = re.match(r"\[(=*)\[", text[index:])
        if bracket:
            closing = "]" + bracket.group(1) + "]"
            content_start = index + bracket.end()
            end = text.find(closing, content_start)
            if end < 0:
                raise ValueError("unterminated CMake bracket argument")
            tokens.append(text[content_start:end])
            index = end + len(closing)
            continue

        if char in "()":
            tokens.append(char)
            index += 1
            continue

        if char == '"':
            index += 1
            value: list[str] = []
            while index < length and text[index] != '"':
                if text[index] == "\\" and index + 1 < length:
                    value.append(text[index + 1])
                    index += 2
                else:
                    value.append(text[index])
                    index += 1
            if index >= length:
                raise ValueError("unterminated CMake quoted argument")
            tokens.append("".join(value))
            index += 1
            continue

        start = index
        while index < length and not text[index].isspace() and text[index] not in "()#\"":
            index += 1
        if start == index:
            tokens.append(text[index])
            index += 1
        else:
            tokens.append(text[start:index])

    return tokens


def command_arguments(tokens: list[str], command: str) -> list[list[str]]:
    calls: list[list[str]] = []
    index = 0
    while index + 1 < len(tokens):
        if tokens[index].lower() != command.lower() or tokens[index + 1] != "(":
            index += 1
            continue

        depth = 1
        end = index + 2
        while end < len(tokens) and depth:
            if tokens[end] == "(":
                depth += 1
            elif tokens[end] == ")":
                depth -= 1
            end += 1
        if depth:
            raise ValueError(f"unterminated {command}() call")
        calls.append(tokens[index + 2 : end - 1])
        index = end
    return calls


def extract_url_lists(arguments: list[str]) -> list[list[str]]:
    lists: list[list[str]] = []
    index = 0
    while index < len(arguments):
        if arguments[index] != "URLS":
            index += 1
            continue
        index += 1
        values: list[str] = []
        while index < len(arguments) and arguments[index] not in URLS_END_KEYWORDS:
            values.append(arguments[index])
            index += 1
        lists.append(values)
    return lists


def route_status(value: str, origins: list[str]) -> bool | None:
    if URL_SCHEME_RE.match(value):
        return any(value.startswith(origin) for origin in origins)
    return None


def matched_fallback(values: list[str], origins: list[str], source: Path) -> str | None:
    if not values:
        return None
    statuses = [route_status(value, origins) for value in values]

    if statuses[0] is True:
        return None
    if statuses[0] is False and True in statuses[1:]:
        return values[statuses.index(True, 1)]

    unresolved = [value for value, status in zip(values, statuses) if status is None]
    if len(values) == 1 and unresolved:
        # A one-element list cannot have an unrouted first URL and a routed later URL.
        return None
    if unresolved:
        raise ValueError(
            f"{source}: unresolved URLS values could affect classification: "
            + ", ".join(unresolved)
        )
    return None


def read_origins(path: Path) -> list[str]:
    origins: list[str] = []
    for number, raw_line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        if not raw_line.strip():
            continue
        fields = raw_line.split(" ")
        if len(fields) != 2 or not fields[0] or not fields[1]:
            raise ValueError(f"{path}:{number}: expected '<origin> <proxy-path>'")
        origins.append(fields[0])
    if not origins:
        raise ValueError(f"{path}: no routes found")
    return origins


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--upstream", type=Path, required=True)
    parser.add_argument("--routes", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    return parser.parse_args()


def main() -> int:
    args = parse_args()
    ports_dir = args.upstream / "ports"
    if not ports_dir.is_dir():
        raise ValueError(f"upstream ports directory does not exist: {ports_dir}")

    origins = read_origins(args.routes)
    portfiles = sorted(ports_dir.glob("*/portfile.cmake"))
    packages: dict[str, str] = {}
    url_list_count = 0

    for portfile in portfiles:
        tokens = tokenize_cmake(portfile.read_text(encoding="utf-8", errors="replace"))
        for arguments in command_arguments(tokens, "vcpkg_download_distfile"):
            for values in extract_url_lists(arguments):
                url_list_count += 1
                matched_url = matched_fallback(values, origins, portfile)
                if matched_url is not None:
                    packages.setdefault(portfile.parent.name, matched_url)

    output = "".join(
        f"{package} {packages[package]}\n" for package in sorted(packages)
    )
    args.output.write_text(output, encoding="utf-8")
    print(
        f"Scanned {len(portfiles)} portfiles and {url_list_count} URLS lists; "
        f"wrote {len(packages)} packages to {args.output}"
    )
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (OSError, ValueError) as error:
        print(f"error: {error}", file=sys.stderr)
        raise SystemExit(1)
