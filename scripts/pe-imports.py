#!/usr/bin/env python3
"""Print the DLLs a Windows program or DLL loads by name.

usage: pe-imports.py FILE...

For each PE file, prints the name of every DLL in its import table and its
delay-load import table, one per line, as the file spells it. The Windows
loader loads the first kind when the program starts and the second on first
use; a DLL a program opens with LoadLibrary is in neither. Exits 1, saying
which file, when a file is not a PE file this reads.

scripts/qemu-build.sh follows these names from the qemu-system-x86_64.exe
and qemu-img.exe it built to MSYS2's DLLs, to copy only those into the
Windows zip's qemu folder, and scripts/e2e/ci-windows.sh reads the unzipped
folder with it, to name a DLL the folder lacks. It reads the files on any
system.
"""
import struct
import sys

IMPORT_DIRECTORY = 1
DELAY_IMPORT_DIRECTORY = 13


class NotPE(Exception):
    pass


def imported_names(data):
    """Return the DLL names in data's import and delay-load tables."""
    if data[:2] != b"MZ" or len(data) < 0x40:
        raise NotPE("no MZ header")
    header = struct.unpack_from("<I", data, 0x3C)[0]
    if data[header:header + 4] != b"PE\0\0":
        raise NotPE("no PE signature")
    sections = struct.unpack_from("<H", data, header + 6)[0]
    optional_size = struct.unpack_from("<H", data, header + 20)[0]
    optional = header + 24
    magic = struct.unpack_from("<H", data, optional)[0]
    if magic == 0x20B:
        directories = optional + 112
    elif magic == 0x10B:
        directories = optional + 96
    else:
        raise NotPE("unknown optional header magic %#x" % magic)
    table = []
    for index in range(sections):
        entry = optional + optional_size + index * 40
        virtual_size, address, raw_size, raw_offset = struct.unpack_from("<IIII", data, entry + 8)
        table.append((address, max(virtual_size, raw_size), raw_offset))

    def offset(rva):
        for address, size, raw_offset in table:
            if address <= rva < address + size:
                return rva - address + raw_offset
        raise NotPE("address %#x is in no section" % rva)

    def string(at):
        end = data.index(b"\0", at)
        return data[at:end].decode("ascii")

    names = []
    # An import descriptor is 20 bytes with the name at 12; a delay-load
    # descriptor 32 bytes with the name at 4. A zero name ends each table.
    for directory, size, name_at in ((IMPORT_DIRECTORY, 20, 12), (DELAY_IMPORT_DIRECTORY, 32, 4)):
        rva = struct.unpack_from("<I", data, directories + directory * 8)[0]
        if rva == 0:
            continue
        at = offset(rva)
        while True:
            name = struct.unpack_from("<I", data, at + name_at)[0]
            if name == 0:
                break
            names.append(string(offset(name)))
            at += size
    return names


def main(paths):
    if not paths:
        print(__doc__.strip().splitlines()[2], file=sys.stderr)
        return 2
    for path in paths:
        with open(path, "rb") as file:
            data = file.read()
        try:
            names = imported_names(data)
        except (NotPE, struct.error, ValueError) as error:
            print("pe-imports.py: %s: not a PE file this reads: %s" % (path, error), file=sys.stderr)
            return 1
        for name in names:
            print(name)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
