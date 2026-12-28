#!/usr/bin/env python3
"""Lists MKV files that are cut off: shorter than their own header says.
Reads the first bytes of each file and changes nothing.

    python3 find-cut-off.py /path/to/movies [/path/to/tv ...]
"""
import os
import sys


def number(data, at, keep_marker):
    """An EBML number: its value, None for "unknown", and where it ends."""
    first = data[at]
    length = 9 - first.bit_length()
    if first == 0 or at + length > len(data):
        raise ValueError
    value = int.from_bytes(data[at:at + length], "big")
    if not keep_marker:
        value &= (1 << 7 * length) - 1
        if value == (1 << 7 * length) - 1:
            value = None
    return value, at + length


def full_size(path):
    """The size an MKV should have, None when it does not say."""
    with open(path, "rb") as f:
        data = f.read(4096)
    at = 0
    for want in (0x1A45DFA3, 0x18538067):  # the EBML header, then the segment
        ident, at = number(data, at, True)
        while want == 0x18538067 and ident == 0xEC:  # padding
            size, at = number(data, at, False)
            ident, at = number(data, at + size, True)
        if ident != want:
            raise ValueError
        size, at = number(data, at, False)
        if size is None:
            return None
        at += size if want == 0x1A45DFA3 else 0
    return at + size


def main(folders):
    checked = cut = unknown = 0
    for folder in folders:
        if not os.path.isdir(folder):
            sys.exit(f"{folder} is not a folder")
        for where, _, names in os.walk(folder):
            for name in sorted(names):
                if not name.lower().endswith(".mkv"):
                    continue
                path = os.path.join(where, name)
                try:
                    has, should = os.path.getsize(path), full_size(path)
                except (OSError, ValueError, IndexError, TypeError) as err:
                    unknown += 1
                    print(f"NOT READABLE  {path} {err}".rstrip())
                    continue
                checked += 1
                if should is None:
                    unknown += 1
                elif has < should:
                    cut += 1
                    print(f"CUT OFF  {has / 1e9:.1f} of {should / 1e9:.1f} GB  {path}")
    print(f"{checked} MKV files checked, {cut} cut off, {unknown} not known")


if __name__ == "__main__":
    if len(sys.argv) < 2:
        sys.exit(__doc__)
    main(sys.argv[1:])
