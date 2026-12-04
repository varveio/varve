# Measure the fixture's allocated size using filesystem metadata.
# Count the root directory and every entry below it, including directories.

from pathlib import Path
import sys


if sys.platform == "win32":
    import ctypes
    from ctypes import wintypes

    # The scenario captures exactly one LF-terminated line.
    sys.stdout.reconfigure(newline="\n")

    class FileStandardInfo(ctypes.Structure):
        _fields_ = [
            ("allocation_size", ctypes.c_int64),
            ("end_of_file", ctypes.c_int64),
            ("number_of_links", wintypes.DWORD),
            ("delete_pending", ctypes.c_ubyte),
            ("directory", ctypes.c_ubyte),
        ]

    kernel32 = ctypes.WinDLL("kernel32", use_last_error=True)
    create_file = kernel32.CreateFileW
    create_file.argtypes = (
        wintypes.LPCWSTR, wintypes.DWORD, wintypes.DWORD, wintypes.LPVOID,
        wintypes.DWORD, wintypes.DWORD, wintypes.HANDLE,
    )
    create_file.restype = wintypes.HANDLE
    get_file_info = kernel32.GetFileInformationByHandleEx
    get_file_info.argtypes = (
        wintypes.HANDLE, ctypes.c_int, wintypes.LPVOID, wintypes.DWORD,
    )
    get_file_info.restype = wintypes.BOOL
    close_handle = kernel32.CloseHandle
    close_handle.argtypes = (wintypes.HANDLE,)
    close_handle.restype = wintypes.BOOL

    def allocated_bytes(path):
        # Read attributes only, share read/write/delete, and open existing
        # files or directories without following a final reparse point.
        handle = create_file(str(path), 0x80, 7, None, 3, 0x02200000, None)
        if handle == wintypes.HANDLE(-1).value:
            raise ctypes.WinError(ctypes.get_last_error())
        try:
            info = FileStandardInfo()
            if not get_file_info(handle, 1, ctypes.byref(info), ctypes.sizeof(info)):
                raise ctypes.WinError(ctypes.get_last_error())
            return info.allocation_size
        finally:
            close_handle(handle)
else:
    def allocated_bytes(path):
        return 512 * path.stat().st_blocks


root = Path(sys.argv[1])
size = sum(allocated_bytes(path) for path in [root, *root.rglob("*")])
if size < 1024:
    print(f"{size} B")
else:
    units = ("KiB", "MiB", "GiB", "TiB", "PiB", "EiB")
    exponent = (size.bit_length() - 1) // 10
    divisor = 1024**exponent
    tenths = (size * 10 + divisor // 2) // divisor
    if tenths == 10240:
        tenths = 10
        exponent += 1
    print(f"{tenths / 10:.1f} {units[exponent - 1]}")
