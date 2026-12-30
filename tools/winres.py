#!/usr/bin/env python3
"""Validate the Windows application manifest, in the file and inside a built exe.

A manifest that Windows cannot parse does not merely get ignored: the loader refuses
to start the program with "The application has failed to start because its
side-by-side configuration is incorrect". The build succeeds, the tests pass, and
the release is a brick. That is worth an automated gate.

Two modes:

    python3 tools/winres.py assets/windows/slipnet-desktop.manifest   # just the file
    python3 tools/winres.py build/slipnet-desktop-windows-amd64.exe   # the embedded copy

The PE mode reads the .rsrc resource directory itself (no external dependencies)
and reports what is actually embedded, including the icon entries.

Exit status: 0 fine, 1 a real defect, 2 the tool could not read the input.
"""

import struct
import sys
import xml.etree.ElementTree as ET

ASm_V1 = "urn:schemas-microsoft-com:asm.v1"
RT_ICON = 3
RT_GROUP_ICON = 14
RT_MANIFEST = 24

TYPE_NAMES = {RT_ICON: "RT_ICON", RT_GROUP_ICON: "RT_GROUP_ICON", RT_MANIFEST: "RT_MANIFEST"}


def local(tag):
    """ElementTree expands {namespace}tag; the checks below care about the name."""
    return tag.rsplit("}", 1)[-1]


def check_manifest(xml_bytes, where, problems):
    """Verify the manifest is well-formed and that the UAC section matches the
    schema Microsoft documents for it."""
    try:
        root = ET.fromstring(xml_bytes.decode("utf-8-sig"))
    except Exception as exc:  # noqa: BLE001 - any parse failure is fatal for SxS
        problems.append("%s: manifest is not valid XML: %s" % (where, exc))
        return None
    if local(root.tag) != "assembly":
        problems.append("%s: root element is %r, want assembly" % (where, root.tag))
        return root
    if root.get("manifestVersion") != "1.0":
        problems.append("%s: manifestVersion=%r, want 1.0" % (where, root.get("manifestVersion")))

    ident = [c for c in root if local(c.tag) == "assemblyIdentity"]
    if not ident:
        problems.append("%s: assemblyIdentity is required" % where)
    else:
        a = ident[0]
        if a.get("type") != "win32":
            problems.append("%s: assemblyIdentity type=%r, want win32" % (where, a.get("type")))
        if not a.get("name") or not a.get("version"):
            problems.append("%s: assemblyIdentity needs name and version" % where)

    trust = [c for c in root if local(c.tag) == "trustInfo"]
    if not trust:
        problems.append("%s: no trustInfo section" % where)
    else:
        # schema: trustInfo/security/requestedPrivileges/requestedExecutionLevel
        sec = [c for c in trust[0] if local(c.tag) == "security"]
        if not sec:
            problems.append("%s: trustInfo has no security child" % where)
        else:
            extra = [local(c.tag) for c in sec[0] if local(c.tag) != "requestedPrivileges"]
            if extra:
                problems.append(
                    "%s: security holds unexpected %s; requestedPrivileges must be a direct "
                    "child (an extra wrapper makes the whole manifest invalid to Windows)"
                    % (where, ", ".join(sorted(set(extra)))))
            priv = [c for c in sec[0] if local(c.tag) == "requestedPrivileges"]
            if not priv:
                problems.append("%s: no requestedPrivileges under security" % where)
            else:
                lvl = [c for c in priv[0] if local(c.tag) == "requestedExecutionLevel"]
                if not lvl:
                    problems.append("%s: no requestedExecutionLevel" % where)
                elif lvl[0].get("level") not in ("asInvoker", "requireAdministrator", "highestAvailable"):
                    problems.append("%s: requestedExecutionLevel level=%r" % (where, lvl[0].get("level")))
    return root


def walk_rsrc(data, offset, level, path, out):
    """Recursively read a PE resource directory tree."""
    if offset + 16 > len(data):
        raise ValueError("resource directory outside the section")
    named, ident = struct.unpack_from("<HH", data, offset + 12)
    for i in range(named + ident):
        entry = offset + 16 + i * 8
        name, sub = struct.unpack_from("<II", data, entry)
        label = ("#%d" % (name & 0xFFFFFFFF)) if not (name & 0x80000000) else "<named>"
        if sub & 0x80000000:
            walk_rsrc(data, sub & 0x7FFFFFFF, level + 1, path + [label], out)
            continue
        # IMAGE_RESOURCE_DATA_ENTRY is OffsetToData (an RVA) at +0, Size at +4,
        # CodePage at +8. Reading from +4 yields (Size, CodePage): the size looks
        # right and the blob comes from CodePage bytes into the section, which
        # reads as corrupt UTF-8.
        rva, size = struct.unpack_from("<II", data, sub & 0x7FFFFFFF)
        out.append((path + [label], size, rva))


def read_pe_resources(path):
    """Return [(trail, size, blob)] for every leaf resource, plus the icon count."""
    blob = open(path, "rb").read()
    if blob[:2] != b"MZ":
        raise ValueError("not a PE file")
    off = struct.unpack_from("<I", blob, 0x3C)[0]
    if blob[off:off + 4] != b"PE\0\0":
        raise ValueError("missing PE signature")
    # IMAGE_FILE_HEADER starts at off+4: Machine, NumberOfSections, then four
    # dwords, then SizeOfOptionalHeader. Getting this wrong silently yields a
    # nonsense section count and no .rsrc is ever found.
    machine, nsec = struct.unpack_from("<HH", blob, off + 4)
    sizeofopt = struct.unpack_from("<H", blob, off + 4 + 16)[0]
    sect = off + 24 + sizeofopt
    rsrc = None
    for i in range(nsec):
        base = sect + i * 40
        name = blob[base:base + 8].rstrip(b"\0")
        vsize, vaddr, rawsize, rawptr = struct.unpack_from("<IIII", blob, base + 8)
        if name == b".rsrc":
            rsrc = (rawptr, rawsize or vsize, vaddr)
            break
    if rsrc is None:
        return None
    rawptr, rawsize, vaddr = rsrc
    data = blob[rawptr:rawptr + rawsize]
    leaves = []
    walk_rsrc(data, 0, 0, [], leaves)
    out = []
    for trail, size, rva in leaves:
        # directory offsets are relative to the section; data entries are RVAs
        pos = rva - vaddr if rva >= vaddr else rva
        out.append((trail, size, data[pos:pos + size]))
    return out


def main():
    if len(sys.argv) != 2 or sys.argv[1] in ("-h", "--help"):
        print(__doc__)
        return 2
    target = sys.argv[1]
    problems = []

    if target.lower().endswith(".manifest") or target.lower().endswith(".xml"):
        raw = open(target, "rb").read()
        check_manifest(raw, target, problems)
        if raw[:3] == b"\xef\xbb\xbf":
            problems.append("%s: a UTF-8 BOM breaks the SxS parser" % target)
        for line in problems:
            print("FAIL " + line)
        if problems:
            return 1
        print("OK   %s: %d bytes, schema and UAC section as documented" % (target, len(raw)))
        return 0

    try:
        resources = read_pe_resources(target)
    except Exception as exc:  # noqa: BLE001
        print("could not parse %s: %s" % (target, exc))
        return 2
    if resources is None:
        print("FAIL %s: no .rsrc section, so the exe has no icon and no manifest" % target)
        return 1

    manifests, icons, groups = [], 0, 0
    for trail, size, blob in resources:
        kind = trail[0] if trail else "?"
        if kind == "#%d" % RT_MANIFEST:
            manifests.append((trail, size, blob))
        elif kind == "#%d" % RT_ICON:
            icons += 1
        elif kind == "#%d" % RT_GROUP_ICON:
            groups += 1
        print("  resource %s = %d bytes" % ("/".join(trail), size))

    if not manifests:
        problems.append("%s: no RT_MANIFEST resource embedded" % target)
    elif len(manifests) > 1:
        problems.append("%s: %d manifests embedded; Windows expects exactly one at ID 1" % (
            target, len(manifests)))
    else:
        trail, size, blob = manifests[0]
        if len(trail) > 1 and trail[1] != "#1":
            problems.append("%s: manifest id is %s; the application manifest must be 1" % (
                target, trail[1]))
        print("  manifest bytes (%d): %s" % (size, blob[:60].decode("utf-8", "replace").strip()))
        check_manifest(blob, target, problems)

    if groups == 0:
        problems.append("%s: no RT_GROUP_ICON, so Explorer shows the generic icon" % target)
    print("  icon entries: %d, icon groups: %d" % (icons, groups))

    for line in problems:
        print("FAIL " + line)
    if problems:
        return 1
    print("OK   %s: one manifest at the expected id, %d icon bitmaps" % (target, icons))
    return 0


if __name__ == "__main__":
    sys.exit(main())
