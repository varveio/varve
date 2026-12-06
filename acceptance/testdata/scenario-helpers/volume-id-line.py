# Compute the optional Volume ID row from the fixture mount's own metadata.
# Linux uses mount information and device UUID links; macOS uses diskutil;
# Windows asks the mount manager for the volume's GUID path.

import json
import os
from pathlib import Path
import plistlib
import re
import subprocess
import sys


def linux_volume_id(mount):
    output = subprocess.check_output([
        "findmnt", "--first-only", "--json", "--mountpoint", mount,
        "--output", "FSTYPE,FSROOT",
    ])
    filesystem = json.loads(output)["filesystems"][0]
    if filesystem["fsroot"] != "/" or filesystem["fstype"] not in ("ext4", "xfs"):
        return None

    device = os.stat(mount).st_dev
    ids = []
    for link in Path("/dev/disk/by-uuid").glob("*"):
        if not link.is_symlink() or not link.is_block_device():
            continue
        if link.stat().st_rdev != device:
            continue
        if not re.fullmatch(r"[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}", link.name):
            continue
        if link.name != "00000000-0000-0000-0000-000000000000":
            ids.append(link.name.lower())
    if len(ids) == 1:
        return "fs_uuid " + ids[0]
    return None


def macos_volume_id(mount):
    output = subprocess.check_output(["/usr/sbin/diskutil", "info", "-plist", mount])
    info = plistlib.loads(output)
    if info.get("FilesystemType") != "apfs" or info.get("APFSSnapshot"):
        return None

    uuid = info.get("VolumeUUID")
    if uuid and int(uuid.replace("-", ""), 16):
        return "apfs_volume_uuid " + uuid.lower()
    return None


def windows_volume_id(mount):
    import ctypes

    name = ctypes.create_unicode_buffer(64)
    root = mount if mount.endswith("\\") else mount + "\\"
    if not ctypes.windll.kernel32.GetVolumeNameForVolumeMountPointW(root, name, len(name)):
        return None
    match = re.fullmatch(r"\\\\\?\\Volume\{([0-9a-fA-F-]{36})\}\\", name.value)
    if match is None:
        return None
    return "windows_volume_guid " + match.group(1).lower()


mount = sys.argv[1]
volume_id = None
if sys.platform.startswith("linux"):
    volume_id = linux_volume_id(mount)
elif sys.platform == "darwin":
    volume_id = macos_volume_id(mount)
elif sys.platform == "win32":
    volume_id = windows_volume_id(mount)

# The scenario compares LF-terminated rows, which Python on Windows would
# otherwise end with CRLF. Keep the Path row's newline in the capture even
# when there is no Volume ID.
sys.stdout.reconfigure(newline="\n")
print()
if volume_id is not None:
    print(f"Volume ID:            {volume_id}")
