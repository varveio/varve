#!/usr/bin/env python3
"""Convert the record of a Varve 0.4 release candidate for Varve 0.5.

Reads a Varve SQLite record of schema versions 6..12 (PRAGMA user_version = 0)
and writes a new one at the 0.5 baseline schema (PRAGMA user_version = 3,
goose_db_version = 1). v0.4.0-rc.1 and v0.4.0-rc.2 wrote version 6, and later
development builds 7..12. It converts no record of 0.3.0 or earlier.

The source database is opened read-only and never modified. All legacy rows are
preflighted before creating the destination database; oversized strings or
invalid encodings are reported clearly and never truncated.

Needs Python 3.9 or later with SQLite 3.37 or later, and no other package. It
reads the new schema from internal/sqlite/migrations/ in the same source tree.
"""

import sys

# Before anything an older Python cannot run, so it says why it stopped.
if sys.version_info < (3, 9):
    sys.exit(
        "error: this script needs Python 3.9 or later; this is Python %d.%d"
        % sys.version_info[:2]
    )

import argparse
from datetime import datetime, timedelta
import errno
import json
import math
import os
from pathlib import Path
import re
import shutil
import sqlite3
import stat
import tempfile
from typing import Any, Callable, Iterable, Optional, Union
from urllib.parse import quote


SQLITE_SIDECAR_SUFFIXES = ("-wal", "-shm", "-journal")


VARVE_APPLICATION_ID = 1448236593  # 0x56525631 ('VRV1')
V05_USER_VERSION = 3
V05_SCHEMA_VERSION = 1
MIN_LEGACY_SCHEMA_VERSION = 6
MAX_LEGACY_SCHEMA_VERSION = 12
# The new schema has STRICT tables.
MIN_SQLITE_VERSION = (3, 37, 0)
# SQLite's UNIX_SHM_DMS and WIN_SHM_DMS: an open connection locks this byte.
SHM_OPEN_LOCK_BYTE = 128

MAX_KEY_BYTES = 128
MAX_TAG_VALUE_BYTES = 2048
MAX_DESCRIPTION_BYTES = 4096
MAX_ATTR_STRING_BYTES = 2048
MAX_ATTR_MEMBER_BYTES = 1024
MAX_STORAGE_CLASS_BYTES = 256
# White_Space of Unicode, in a class of re; str.isspace also takes U+001C to U+001F.
WHITE_SPACE = r"\t-\r \x85\xa0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000"
MAX_SAFE_INTEGER = 9007199254740991  # 2^53 - 1
MAX_PREFLIGHT_ERRORS = 25
# Begins the answer for a time or digest that is none.
REFUSED = "\0refused: "
# What a store report shows is current through 48 hours before its time; in microseconds.
REPORT_LAG = 48 * 60 * 60 * 1_000_000

GOOSE_VERSION_TABLE_SQL = (
    "CREATE TABLE goose_db_version (\n"
    "\t\tid INTEGER PRIMARY KEY AUTOINCREMENT,\n"
    "\t\tversion_id INTEGER NOT NULL,\n"
    "\t\tis_applied INTEGER NOT NULL,\n"
    "\t\ttstamp TIMESTAMP DEFAULT (datetime('now'))\n"
    "\t)"
)

# The name of each protocol by the provider code an older record stores; any
# other is stored as it is.
PROTOCOL_OF_PROVIDER = {"azblob": "azure_blob"}

# The settings a Bucket had before they were split into options and pricing, by
# provider: the old name, whether it became an option or a pricing setting, and
# its new name.
OLD_BUCKET_SETTINGS = {
    "s3": [
        ("region", "options", "region"),
        ("endpoint_url", "options", "endpoint_url"),
        ("use_path_style", "options", "path_style"),
        ("aws_profile", "options", "profile"),
    ],
    "gcs": [
        ("region", "pricing", "location"),
        ("location_type", "pricing", "location_type"),
        ("dual_regions", "pricing", "data_locations"),
    ],
    "azblob": [
        ("region", "pricing", "region"),
        ("account_kind", "pricing", "account_kind"),
        ("redundancy", "pricing", "redundancy"),
    ],
}


class MigrationError(Exception):
    """Actionable failure that stops migration cleanly."""


def violations(errors: list[str], total: int) -> str:
    """List the first errors of total, and how many more there are."""
    details = "\n".join(f"  - {err}" for err in errors)
    if total > len(errors):
        details += f"\n  ... and {total - len(errors)} more violation(s)"
    return details


class RowWriter:
    """Inserts rows, and names each that the new schema refuses.

    The new schema is what checks them: its CHECKs, unique indexes, foreign keys
    and the triggers that refuse. All refused rows of one table are reported
    together. A later table is not written then: its rows would be refused for
    want of those.
    """

    def __init__(self, dst: sqlite3.Connection) -> None:
        self.dst = dst
        self.table = ""
        self.errors: list[str] = []
        self.total = 0

    def write(
        self, table: str, sql: str, rows: Iterable[Any], name: Callable[[Any], str]
    ) -> None:
        if table != self.table:
            self.finish()
            self.table = table
        written: Any = None

        def each() -> Any:
            nonlocal written
            for written in rows:
                yield written

        remaining = each()
        while True:
            try:
                self.dst.executemany(sql, remaining)
                return
            except sqlite3.IntegrityError as exc:
                # The generator goes on after the refused row.
                self.total += 1
                if len(self.errors) < MAX_PREFLIGHT_ERRORS:
                    reasons = [
                        value.removeprefix(REFUSED)
                        for value in dict.fromkeys(written)
                        if isinstance(value, str) and value.startswith(REFUSED)
                    ]
                    self.errors.append(
                        ": ".join([table, name(written), str(exc), *reasons])
                    )

    def finish(self) -> None:
        if self.total:
            raise MigrationError(
                f"the new schema refuses {self.total} row(s) of this record "
                "(no output database was created):\n"
                + violations(self.errors, self.total)
            )


def default_schema_path() -> Path:
    return (
        Path(__file__).resolve().parent.parent
        / "internal"
        / "sqlite"
        / "migrations"
        / "00001_schema.sql"
    )


def strip_sql_comments(sql: str) -> str:
    """Remove leading full-line SQL comments for statement classification."""
    lines = []
    for line in sql.splitlines():
        stripped = line.strip()
        if not stripped or stripped.startswith("--"):
            continue
        lines.append(line)
    return "\n".join(lines).strip()


def parse_goose_schema(schema_path: Path) -> dict[str, list[str]]:
    """Parse 00001_schema.sql into pragmas, tables, indexes, and triggers."""
    text = schema_path.read_text(encoding="utf-8")
    statements: list[str] = []
    in_block = False
    buf: list[str] = []

    def flush_normal(lines: list[str]) -> None:
        chunk = "\n".join(lines)
        current: list[str] = []
        for raw_line in chunk.splitlines():
            line = raw_line.strip()
            if not line or line.startswith("--"):
                continue
            current.append(raw_line)
            if sqlite3.complete_statement("\n".join(current)):
                stmt = "\n".join(current).strip()
                if stmt:
                    statements.append(stmt)
                current = []
        trailing = strip_sql_comments("\n".join(current))
        if trailing:
            statements.append(trailing)

    for raw_line in text.splitlines():
        stripped = raw_line.strip()
        if stripped == "-- +goose Down":
            break
        if stripped == "-- +goose Up":
            continue
        if stripped == "-- +goose StatementBegin":
            if buf:
                flush_normal(buf)
                buf = []
            in_block = True
            continue
        if stripped == "-- +goose StatementEnd":
            stmt = "\n".join(buf).strip()
            if stmt:
                statements.append(stmt)
            buf = []
            in_block = False
            continue
        buf.append(raw_line)

    if buf:
        if in_block:
            raise MigrationError(
                f"{schema_path}: unterminated -- +goose StatementBegin block"
            )
        flush_normal(buf)

    parsed: dict[str, list[str]] = {
        "pragmas": [],
        "tables": [],
        "indexes": [],
        "triggers": [],
    }
    for stmt in statements:
        head = strip_sql_comments(stmt)
        if not head:
            continue
        upper = re.sub(r"\s+", " ", head).upper()
        if upper.startswith("PRAGMA "):
            parsed["pragmas"].append(stmt)
        elif upper.startswith("CREATE TABLE "):
            parsed["tables"].append(stmt)
        elif upper.startswith("CREATE INDEX ") or upper.startswith(
            "CREATE UNIQUE INDEX "
        ):
            parsed["indexes"].append(stmt)
        elif upper.startswith("CREATE TRIGGER "):
            parsed["triggers"].append(stmt)
        else:
            raise MigrationError(
                f"{schema_path}: unexpected SQL statement: {head[:80]!r}"
            )

    if not parsed["tables"]:
        raise MigrationError(f"{schema_path}: no CREATE TABLE statements found")
    return parsed


def canonical_number(val: Union[int, float]) -> tuple[str, float]:
    """Match Go storage.canonicalNumber (encoding/json float64 formatting).

    Rejects non-finite values and integer-valued numbers outside the
    JavaScript safe integer range (+-(2^53 - 1)), normalizes -0 to 0, and
    returns (canonical_text, float64_value).
    """
    if isinstance(val, int):
        if abs(val) > MAX_SAFE_INTEGER:
            raise ValueError(
                f"integer {val} exceeds safe integer range (+/-{MAX_SAFE_INTEGER})"
            )
        if val == 0:
            return "0", 0.0
        return str(val), float(val)

    num = float(val)
    if not math.isfinite(num):
        raise ValueError("attribute number must be finite")
    if num == 0.0:
        return "0", 0.0
    if math.trunc(num) == num and abs(num) > MAX_SAFE_INTEGER:
        raise ValueError(
            f"integer {num!r} exceeds safe integer range (+/-{MAX_SAFE_INTEGER})"
        )

    sign = "-" if num < 0 else ""
    a = abs(num)
    # Python 3 repr(float) produces the shortest round-trip decimal digits,
    # matching Go strconv.FormatFloat(..., -1, 64).
    s = repr(a)
    if "e" in s or "E" in s:
        mant, exp_s = s.lower().split("e")
        exp = int(exp_s)
    else:
        mant = s
        exp = 0
    if "." in mant:
        int_part, frac_part = mant.split(".")
        digits = int_part + frac_part
        exp -= len(frac_part)
    else:
        digits = mant

    digits = digits.lstrip("0")
    stripped = digits.rstrip("0")
    exp += len(digits) - len(stripped)
    digits = stripped
    exp10 = exp + len(digits) - 1

    # Go encoding/json uses 'e' when abs < 1e-6 or abs >= 1e21, else 'f'.
    if a < 1e-6 or a >= 1e21:
        coeff = digits if len(digits) == 1 else f"{digits[0]}.{digits[1:]}"
        exp_sign = "+" if exp10 >= 0 else "-"
        return f"{sign}{coeff}e{exp_sign}{abs(exp10)}", num

    if exp >= 0:
        return f"{sign}{digits}" + ("0" * exp), num

    split = len(digits) + exp
    if split > 0:
        return f"{sign}{digits[:split]}.{digits[split:]}", num
    return f"{sign}0." + ("0" * (-split)) + digits, num


def decode_attribute_json(value_json: str) -> list[tuple[str, str, Optional[float]]]:
    """Decode legacy value_json into Option C (kind, value, numeric_value) tuples."""
    try:
        decoded = json.loads(value_json)
    except json.JSONDecodeError as exc:
        raise ValueError(f"invalid JSON: {exc}") from exc

    if isinstance(decoded, bool):
        return [("b", "true" if decoded else "false", None)]

    if isinstance(decoded, str):
        if "\x00" in decoded:
            raise ValueError("scalar string contains NUL byte")
        byte_len = len(decoded.encode("utf-8"))
        if byte_len > MAX_ATTR_STRING_BYTES:
            raise ValueError(
                f"scalar string is {byte_len} bytes (max {MAX_ATTR_STRING_BYTES})"
            )
        return [("s", decoded, None)]

    if isinstance(decoded, (int, float)):
        text, num = canonical_number(decoded)
        return [("n", text, num)]

    if isinstance(decoded, list):
        if not decoded:
            raise ValueError("empty string-set array")
        members: set[str] = set()
        for elem in decoded:
            if not isinstance(elem, str):
                raise ValueError(
                    f"string-set member must be string, got {type(elem).__name__}"
                )
            if elem == "":
                raise ValueError("string-set member must not be empty")
            if "\x00" in elem:
                raise ValueError("string-set member contains NUL byte")
            byte_len = len(elem.encode("utf-8"))
            if byte_len > MAX_ATTR_MEMBER_BYTES:
                raise ValueError(
                    f"string-set member is {byte_len} bytes (max {MAX_ATTR_MEMBER_BYTES})"
                )
            members.add(elem)
        return [("m", m, None) for m in sorted(members)]

    raise ValueError(f"unsupported attribute JSON type: {type(decoded).__name__}")


def instant(text: Optional[str]) -> Optional[int]:
    """The microseconds since the Unix epoch of a UTC RFC 3339 timestamp.

    Older records hold nanoseconds; Varve cuts an instant to the microsecond.
    """
    if text is None:
        return None
    match = re.fullmatch(r"(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.(\d{1,9}))?Z", text)
    if match is None:
        raise ValueError(f"unexpected timestamp format: {text!r}")
    seconds = instant_of(match[1]) - datetime(1970, 1, 1)
    return seconds // timedelta(microseconds=1) + int((match[2] or "").ljust(6, "0")[:6])


def instant_of(text: str) -> datetime:
    """The second that text names, which a day or year that is none refuses."""
    try:
        return datetime.strptime(text, "%Y-%m-%dT%H:%M:%S")
    except ValueError as exc:
        raise ValueError(f"unexpected timestamp format: {text!r}: {exc}") from exc


def digest(text: Optional[str]) -> Optional[bytes]:
    """The 32 bytes of a SHA-256 in hexadecimal digits."""
    if text is None:
        return None
    if re.fullmatch(r"[0-9a-f]{64}", text) is None:
        raise ValueError(f"unexpected SHA-256 format: {text!r}")
    return bytes.fromhex(text)


def bucket_settings(
    provider: str, text: str
) -> tuple[str, str, Optional[str], int]:
    """The protocol, options, pricing settings and anonymous of a Bucket.

    An older record holds the last three in one object, and one from before
    00008 has no options or pricing in it but a setting for each.
    """
    settings = {k: v for k, v in json.loads(text).items() if v is not None}
    anonymous = settings.pop("anonymous", False)
    split: dict[str, dict[str, Any]] = {
        "options": settings.pop("options", {}),
        "pricing": settings.pop("pricing", {}),
    }
    for old, group, name in OLD_BUCKET_SETTINGS.get(provider, []):
        if old in settings:
            value = settings.pop(old)
            if old == "use_path_style":
                value = "true" if value else "false"
            split[group].setdefault(name, value)
    # One that this script does not know is kept, and Varve reports it.
    split["options"].update(settings)

    def encoded(value: dict[str, Any]) -> str:
        return json.dumps(value, separators=(",", ":"), ensure_ascii=False)

    return (
        PROTOCOL_OF_PROVIDER.get(provider, provider),
        encoded(split["options"]),
        encoded(split["pricing"]) if split["pricing"] else None,
        int(anonymous),
    )


def register_encodings(src: sqlite3.Connection) -> list[str]:
    """Give src's queries the functions of this script that turn an old value into
    the new one, and return what clean_text and clean_tags refuse.

    SQLite reports only that a function failed, not why. A time or digest that
    is none does not fail: its answer is a text, which no column of either type
    takes, so RowWriter names its table and row and gives the reason in it.
    """
    refused: list[str] = []

    def reporting(convert: Any) -> Any:
        def converted(text: Any) -> Any:
            try:
                return convert(text)
            except (TypeError, ValueError) as exc:
                refused.append(str(exc))
                raise

        return converted

    def answering(convert: Any) -> Any:
        def converted(text: Any) -> Any:
            try:
                return convert(text)
            except (TypeError, ValueError) as exc:
                return f"{REFUSED}{exc}"

        return converted

    src.create_function("instant", 1, answering(instant), deterministic=True)
    src.create_function("digest", 1, answering(digest), deterministic=True)
    src.create_function("clean_text", 1, reporting(clean_text), deterministic=True)
    src.create_function("clean_tags", 1, reporting(clean_tags), deterministic=True)
    return refused


def build_observation_details(
    permission_denied_count: Optional[int],
    nested_mount_count: Optional[int],
    symlink_count: Optional[int],
    over_budget_count: Optional[int],
    io_error_count: Optional[int],
    unread_entries_only: Optional[int],
    subtree_unsized_files: Optional[int],
    subtree_unmeasured_entries: Optional[int],
    from_report: int,
) -> Optional[str]:
    """Build compact observation_details JSON omitting default values, or None."""
    details: dict[str, Any] = {}
    if permission_denied_count:
        details["permission_denied_count"] = permission_denied_count
    if nested_mount_count:
        details["nested_mount_count"] = nested_mount_count
    if symlink_count:
        details["symlink_count"] = symlink_count
    if over_budget_count:
        details["over_budget_count"] = over_budget_count
    if io_error_count:
        details["io_error_count"] = io_error_count
    if unread_entries_only is not None and unread_entries_only > 0:
        details["unread_entries_only_count"] = unread_entries_only
    if subtree_unsized_files:
        details["subtree_unsized_file_count"] = subtree_unsized_files
    if subtree_unmeasured_entries:
        details["subtree_unmeasured_entry_count"] = subtree_unmeasured_entries
    if from_report:
        details["from_report"] = True
    if not details:
        return None
    return json.dumps(details, separators=(",", ":"))


def table_columns(con: sqlite3.Connection, table: str) -> set[str]:
    return {row[1] for row in con.execute(f"PRAGMA table_info({table})")}


def open_source_readonly(source_path: Path) -> sqlite3.Connection:
    uri = f"file:{quote(str(source_path.resolve()))}?mode=ro"
    try:
        con = sqlite3.connect(uri, uri=True, isolation_level=None)
    except sqlite3.Error as exc:
        raise MigrationError(f"cannot open source database {source_path}: {exc}") from exc
    return con


def check_not_open(source_path: Path) -> None:
    """Refuse a record that a Varve process still has open.

    What that process writes after the copy would be in the old record alone.
    In WAL mode each connection holds a shared lock on one byte of the -shm
    file, so an exclusive lock on it fails. Call this before opening the
    source: on Unix, closing the file drops this process's locks on it.
    """
    shm_path = source_path.resolve().with_name(source_path.resolve().name + "-shm")
    try:
        fd = os.open(shm_path, os.O_RDWR)
    except OSError:
        return  # No process has it open, or this one cannot tell.
    try:
        if os.name == "nt":
            import msvcrt

            os.lseek(fd, SHM_OPEN_LOCK_BYTE, os.SEEK_SET)
            msvcrt.locking(fd, msvcrt.LK_NBLCK, 1)
            msvcrt.locking(fd, msvcrt.LK_UNLCK, 1)
        else:
            import fcntl

            fcntl.lockf(
                fd, fcntl.LOCK_EX | fcntl.LOCK_NB, 1, SHM_OPEN_LOCK_BYTE
            )
    except OSError as exc:
        if exc.errno in (errno.EACCES, errno.EAGAIN, errno.EDEADLK):
            raise MigrationError(
                f"{source_path}: another process has this record open. Stop each "
                "varve ui and varve serve, let other commands finish, and run "
                "this script again"
            ) from exc
    finally:
        os.close(fd)


def check_dest_absent(dest_path: Path) -> None:
    """Refuse to run if destination or any SQLite sidecar already exists."""
    if os.path.lexists(dest_path):
        raise MigrationError(
            f"destination already exists (refusing to clobber): {dest_path}"
        )
    for suffix in SQLITE_SIDECAR_SUFFIXES:
        sidecar = Path(f"{dest_path}{suffix}")
        if os.path.lexists(sidecar):
            raise MigrationError(
                f"destination sidecar already exists (refusing to proceed): {sidecar}"
            )


def clean_text(value: Optional[str]) -> Optional[str]:
    """Return a description or tag value as Varve 0.5 stores it.

    It has no outer white space, and each CRLF is a line break.
    """
    if value is None:
        return None
    return re.sub(
        rf"\A[{WHITE_SPACE}]+|[{WHITE_SPACE}]+\Z", "", value.replace("\r\n", "\n")
    )


def clean_tags(tags: str) -> str:
    """Return a JSON object of tags with each value as clean_text."""
    return json.dumps(
        {key: clean_text(value) for key, value in json.loads(tags).items()},
        ensure_ascii=False,
        separators=(",", ":"),
    )


def refused_metadata(
    src: sqlite3.Connection, storage_labels: dict[int, str]
) -> list[str]:
    """Name each description, tag and credential name that Varve 0.5 refuses.

    The rules are those of api/v1/spec/api/tags-and-descriptions.md and of the
    contract's AWSProfile. The keys of path_tags are measured elsewhere.
    A problem says where a value is and does not repeat it. Text is checked as
    the conversion stores it (clean_text).
    """
    problems: list[str] = []

    # Each of these is a JSON object, which the checks below read.
    for table, name, column in (
        ("machines", "name", "tags"),
        ("cloud_accounts", "slug", "tags"),
        ("cloud_accounts", "slug", "settings"),
        ("bucket_bindings", "bucket_name", "settings"),
    ):
        for label, text in src.execute(f"SELECT {name}, {column} FROM {table}"):
            try:
                valid = isinstance(json.loads(text), dict)
            except (TypeError, ValueError):
                valid = False
            if not valid:
                problems.append(f"{table}: {label}: {column} is not a JSON object")
    if problems:
        return problems

    def check_text(where: str, value: Optional[str], limit: int) -> None:
        if value is None:
            return
        text = clean_text(value)
        control = re.search(r"[\x00-\x08\x0b-\x1f\x7f-\x9f]", text)
        if not text:
            problems.append(f"{where} is empty or only white space")
        elif control:
            problems.append(f"{where} holds U+{ord(control[0]):04X}")
        elif len(text.encode("utf-8")) > limit:
            problems.append(f"{where} is over {limit} UTF-8 bytes")

    def check_tag(where: str, key: str, value: str) -> None:
        if not re.fullmatch(r"[a-z0-9][a-z0-9._-]*", key):
            problems.append(f"{where} key={key!r}: not a tag key of Varve 0.5")
        check_text(f"{where} key={key!r}: value", value, MAX_TAG_VALUE_BYTES)

    def check_credential(where: str, settings: dict[str, Any]) -> None:
        for name in ("aws_profile", "profile", "token_env"):
            value = settings.get(name)
            if value is not None and not re.fullmatch(
                rf"[^{WHITE_SPACE}\x00-\x1f\x7f-\x9f\ufeff]{{1,128}}", value
            ):
                problems.append(
                    f"{where} {name} is not 1 to 128 characters without white "
                    "space or a control character"
                )

    for table, name in (("machines", "name"), ("cloud_accounts", "slug")):
        for label, description, tags in src.execute(
            f"SELECT {name}, description, tags FROM {table}"
        ):
            where = f"{table}: {label}"
            check_text(f"{where}: description", description, MAX_DESCRIPTION_BYTES)
            for key, value in json.loads(tags).items():
                check_tag(where, key, value)
                if len(key) > MAX_KEY_BYTES:
                    problems.append(f"{where} key={key!r}: key is over {MAX_KEY_BYTES} bytes")
    for slug, settings in src.execute("SELECT slug, settings FROM cloud_accounts"):
        check_credential(f"cloud_accounts: {slug}:", json.loads(settings))
    for spk, text in src.execute("SELECT storage_pk, settings FROM bucket_bindings"):
        settings = json.loads(text)
        check_credential(
            f"bucket_bindings: storage={storage_labels.get(spk, spk)}:",
            {**settings, **(settings.get("options") or {})},
        )
    for spk, path, description in src.execute(
        "SELECT storage_pk, path, description FROM paths"
    ):
        where = f"paths: storage={storage_labels.get(spk, spk)} path={path!r}"
        check_text(f"{where}: description", description, MAX_DESCRIPTION_BYTES)
    for spk, path, key, value in src.execute(
        "SELECT storage_pk, path, key, value FROM path_tags"
    ):
        where = f"path_tags: storage={storage_labels.get(spk, spk)} path={path!r}"
        if key:
            check_tag(where, key, value)
    return problems


def preflight_source(src: sqlite3.Connection, source_path: Path) -> int:
    """Validate source format and every legacy row before touching destination.

    Returns the detected legacy schema version.
    """
    app_id = src.execute("PRAGMA application_id").fetchone()[0]
    if app_id != VARVE_APPLICATION_ID:
        raise MigrationError(
            f"{source_path}: not a Varve record "
            f"(PRAGMA application_id = {app_id}, expected {VARVE_APPLICATION_ID})"
        )

    user_version = src.execute("PRAGMA user_version").fetchone()[0]
    if user_version == V05_USER_VERSION:
        raise MigrationError(
            f"{source_path}: already in this release's format (PRAGMA user_version = {user_version})"
        )
    if user_version != 0:
        raise MigrationError(
            f"{source_path}: unsupported PRAGMA user_version = {user_version} (expected 0)"
        )

    has_goose = src.execute(
        "SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'goose_db_version'"
    ).fetchone()
    if not has_goose:
        raise MigrationError(
            f"{source_path}: missing goose_db_version table; not a valid Varve record"
        )

    schema_version = src.execute(
        "SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version WHERE is_applied = 1"
    ).fetchone()[0]
    if schema_version < MIN_LEGACY_SCHEMA_VERSION:
        raise MigrationError(
            f"{source_path}: Varve 0.3.0 or earlier wrote this record (schema "
            f"version {schema_version}), and it cannot be converted. Create a new "
            "record: see https://varve.io/docs/guide/upgrade-a-record"
        )
    if schema_version > MAX_LEGACY_SCHEMA_VERSION:
        raise MigrationError(
            f"{source_path}: unsupported schema version {schema_version} "
            f"(supported: {MIN_LEGACY_SCHEMA_VERSION}..{MAX_LEGACY_SCHEMA_VERSION})"
        )

    path_cols = table_columns(src, "paths")
    if "registration_pk" not in path_cols:
        raise MigrationError(
            f"{source_path}: paths table has no registration_pk column; not a Varve record"
        )

    storage_labels: dict[int, str] = {}
    for spk, slug, locator in src.execute(
        "SELECT storage_pk, slug, declared_locator FROM storage_resources"
    ):
        storage_labels[spk] = slug or locator or f"storage_pk={spk}"

    errors: list[str] = []
    total_errors = 0

    def add_error(msg: str) -> None:
        nonlocal total_errors
        total_errors += 1
        if len(errors) < MAX_PREFLIGHT_ERRORS:
            errors.append(msg)

    # Verify inventory_handles can resolve inventory_pk via storage_resources.inventory_id.
    for (spk,) in src.execute(
        """
        SELECT h.storage_pk
        FROM inventory_handles h
        LEFT JOIN storage_resources sr ON sr.storage_pk = h.storage_pk
        LEFT JOIN inventories i ON i.storage_pk = sr.storage_pk AND i.id = sr.inventory_id
        WHERE i.inventory_pk IS NULL
        """
    ):
        add_error(
            f"inventory_handles: storage {storage_labels.get(spk, spk)} "
            f"(storage_pk={spk}) has no matching inventories row for storage_resources.inventory_id"
        )

    # An inventory in use is completed, at the manifest it is in use at.
    for (spk,) in src.execute(
        """
        SELECT h.storage_pk
        FROM inventory_handles h
        JOIN storage_resources sr ON sr.storage_pk = h.storage_pk
        JOIN inventories i ON i.storage_pk = sr.storage_pk AND i.id = sr.inventory_id
        WHERE i.status <> 'completed' OR i.manifest_sha256 IS NOT h.manifest_sha256
        """
    ):
        add_error(
            f"inventory_handles: storage {storage_labels.get(spk, spk)} "
            f"(storage_pk={spk}) has an inventory in use that is not completed "
            "or is at another manifest"
        )

    # The new schema keeps the root of each storage registered.
    for (spk,) in src.execute(
        """
        SELECT storage_pk FROM storage_resources AS s
        WHERE NOT EXISTS (SELECT 1 FROM paths WHERE storage_pk = s.storage_pk AND path = '')
        """
    ):
        add_error(
            f"storage_resources: storage {storage_labels.get(spk, spk)} "
            f"(storage_pk={spk}) has no registration of its root"
        )

    # No path holds a NUL byte.
    for spk, path in src.execute(
        "SELECT storage_pk, path FROM paths WHERE instr(CAST(path AS BLOB), x'00') > 0"
    ):
        add_error(
            f"paths: storage={storage_labels.get(spk, spk)} path={path!r}: contains NUL byte"
        )

    # Check path_tags keys (<= 128 B); refused_metadata checks the values.
    for spk, path, key in src.execute(
        "SELECT storage_pk, path, key FROM path_tags"
    ):
        key_bytes = len(key.encode("utf-8"))
        if key_bytes == 0 or key_bytes > MAX_KEY_BYTES:
            add_error(
                f"path_tags: storage={storage_labels.get(spk, spk)} path={path!r} "
                f"key={key!r}: key is {key_bytes} UTF-8 bytes (max {MAX_KEY_BYTES})"
            )

    # Check path_attributes keys and value_json decoding / limits.
    for spk, path, key, value_json in src.execute(
        "SELECT storage_pk, path, key, value_json FROM path_attributes"
    ):
        key_bytes = len(key.encode("utf-8"))
        if key_bytes == 0 or key_bytes > MAX_KEY_BYTES:
            add_error(
                f"path_attributes: storage={storage_labels.get(spk, spk)} path={path!r} "
                f"key={key!r}: key is {key_bytes} UTF-8 bytes (max {MAX_KEY_BYTES})"
            )
        if "\x00" in key:
            add_error(
                f"path_attributes: storage={storage_labels.get(spk, spk)} path={path!r} "
                f"key={key!r}: contains NUL byte"
            )
        try:
            decode_attribute_json(value_json)
        except ValueError as exc:
            add_error(
                f"path_attributes: storage={storage_labels.get(spk, spk)} path={path!r} "
                f"key={key!r}: {exc}"
            )

    # Check path_own_classes storage_class length (<= 256 B, no NUL).
    for spk, path, storage_class in src.execute(
        "SELECT storage_pk, path, storage_class FROM path_own_classes"
    ):
        sc_bytes = len(storage_class.encode("utf-8"))
        if "\x00" in storage_class:
            add_error(
                f"path_own_classes: storage={storage_labels.get(spk, spk)} path={path!r} "
                f"storage_class={storage_class!r}: contains NUL byte"
            )
        elif sc_bytes > MAX_STORAGE_CLASS_BYTES:
            add_error(
                f"path_own_classes: storage={storage_labels.get(spk, spk)} path={path!r} "
                f"storage_class={storage_class!r}: {sc_bytes} UTF-8 bytes (max {MAX_STORAGE_CLASS_BYTES})"
            )

    for problem in refused_metadata(src, storage_labels):
        add_error(problem)

    if total_errors > 0:
        header = (
            f"preflight failed with {total_errors} violation(s) "
            f"(no output database was created):"
        )
        raise MigrationError(f"{header}\n{violations(errors, total_errors)}")

    return schema_version


def migrate_database(
    source_path: Path,
    dest_path: Path,
    schema_path: Path,
) -> dict[str, Any]:
    """Run preflight, migrate all tables into a fresh record, and verify it."""
    if sqlite3.sqlite_version_info < MIN_SQLITE_VERSION:
        raise MigrationError(
            "this script needs SQLite 3.37 or later; this Python "
            f"({sys.executable}) has SQLite {sqlite3.sqlite_version}. "
            "Run it with a newer one, such as with uv: "
            "uv run --no-project --python 3.12 python SCRIPT SOURCE DEST"
        )
    if not source_path.is_file():
        raise MigrationError(f"source database does not exist: {source_path}")
    if not schema_path.is_file():
        raise MigrationError(
            f"schema SQL file does not exist: {schema_path}. Run the script "
            "from the whole source tree of the Varve release you installed"
        )

    resolved_src = source_path.resolve()
    resolved_dst = dest_path.resolve()
    if resolved_src == resolved_dst:
        raise MigrationError("destination path must differ from source path")
    check_dest_absent(dest_path)
    check_not_open(source_path)

    ddl = parse_goose_schema(schema_path)
    src = open_source_readonly(source_path)
    try:
        # Hold one consistent read snapshot across preflight and every table copy.
        src.execute("BEGIN")
        legacy_schema_version = preflight_source(src, source_path)

        dest_path.parent.mkdir(parents=True, exist_ok=True)
        stage_dir = Path(
            tempfile.mkdtemp(prefix=".varve-migrate-", dir=dest_path.parent)
        )
        dst: sqlite3.Connection | None = None
        try:
            os.chmod(stage_dir, 0o700)
            staging_path = stage_dir / dest_path.name
            fd = os.open(staging_path, os.O_CREAT | os.O_EXCL | os.O_RDWR, 0o600)
            os.close(fd)
            os.chmod(staging_path, 0o600)

            dst = sqlite3.connect(str(staging_path), isolation_level=None)
            if sqlite3.sqlite_version_info < (3, 43, 0):
                # The new schema's CHECK constraints call it.
                dst.create_function(
                    "octet_length", 1, octet_length, deterministic=True
                )
            # Taken only while the file has no table, as in a record varve creates.
            dst.execute("PRAGMA auto_vacuum = INCREMENTAL")
            dst.execute("PRAGMA journal_mode = DELETE")
            dst.execute("PRAGMA foreign_keys = ON")
            for pragma in ddl["pragmas"]:
                dst.execute(pragma)

            dst.execute("BEGIN IMMEDIATE")
            for stmt in ddl["tables"]:
                dst.execute(stmt)
            dst.execute(GOOSE_VERSION_TABLE_SQL)
            # The unique indexes and the triggers that refuse check the rows as
            # they are written; a foreign key needs one of the indexes. The other
            # indexes and the triggers that write come after the rows, so that
            # migration never bumps registration_generation or promotes automatic
            # rows.
            unique = [s for s in ddl["indexes"] if re.search(r"^\s*CREATE\s+UNIQUE\s", s, re.M)]
            refusing = [s for s in ddl["triggers"] if "RAISE(" in s]
            for stmt in unique + refusing:
                dst.execute(stmt)

            refused = register_encodings(src)
            try:
                counts = copy_all_tables(src, dst)
            except sqlite3.OperationalError as exc:
                if refused:
                    raise MigrationError(f"{source_path}: {refused[0]}") from exc
                raise

            # Initialize goose_db_version matching Goose's applied v1 state.
            dst.executemany(
                "INSERT INTO goose_db_version (version_id, is_applied) VALUES (?, ?)",
                [(0, 1), (V05_SCHEMA_VERSION, 1)],
            )

            for stmt in ddl["indexes"] + ddl["triggers"]:
                if stmt not in unique and stmt not in refusing:
                    dst.execute(stmt)

            dst.execute("COMMIT")

            # Post-migration integrity verification.
            fk_errors = dst.execute("PRAGMA foreign_key_check").fetchall()
            if fk_errors:
                raise MigrationError(
                    f"destination failed PRAGMA foreign_key_check: {fk_errors[:5]!r}"
                )

            integrity = dst.execute("PRAGMA integrity_check").fetchall()
            if integrity != [("ok",)]:
                raise MigrationError(
                    f"destination failed PRAGMA integrity_check: {integrity[:5]!r}"
                )

            dst_app_id = dst.execute("PRAGMA application_id").fetchone()[0]
            dst_user_ver = dst.execute("PRAGMA user_version").fetchone()[0]
            if dst_app_id != VARVE_APPLICATION_ID or dst_user_ver != V05_USER_VERSION:
                raise MigrationError(
                    f"unexpected destination header: application_id={dst_app_id}, "
                    f"user_version={dst_user_ver}"
                )

            dst.close()
            dst = None

            check_dest_absent(dest_path)
            try:
                os.link(staging_path, dest_path)
            except FileExistsError as exc:
                raise MigrationError(
                    f"destination already exists (refusing to clobber): {dest_path}"
                ) from exc
            os.unlink(staging_path)

            # Windows keeps access in ACLs, and reports other mode bits.
            mode = stat.S_IMODE(os.stat(dest_path).st_mode)
            if os.name != "nt" and mode != 0o600:
                raise MigrationError(
                    f"unexpected destination permissions: {oct(mode)} (expected 0o600)"
                )
        finally:
            if dst is not None:
                try:
                    if dst.in_transaction:
                        dst.execute("ROLLBACK")
                except sqlite3.Error:
                    pass
                dst.close()
            shutil.rmtree(stage_dir, ignore_errors=True)

        return {
            "legacy_schema_version": legacy_schema_version,
            "source_bytes": source_path.stat().st_size,
            "dest_bytes": dest_path.stat().st_size,
            "counts": counts,
        }
    finally:
        try:
            if src.in_transaction:
                src.execute("ROLLBACK")
        except sqlite3.Error:
            pass
        src.close()


def copy_all_tables(
    src: sqlite3.Connection, dst: sqlite3.Connection
) -> dict[str, int]:
    """Copy every domain table losslessly in topological FK order."""
    counts: dict[str, int] = {}
    writer = RowWriter(dst)
    labels = {
        spk: slug or locator
        for spk, slug, locator in src.execute(
            "SELECT storage_pk, slug, declared_locator FROM storage_resources"
        )
    }
    path_key_map: dict[tuple[int, str], int] = {}

    def slug_of(row: Any) -> str:
        return str(row[2])

    def path_of(row: Any) -> str:
        # Seeks the row's path_pk, for the one row that is refused.
        for (spk, path), path_pk in path_key_map.items():
            if path_pk == row[0]:
                return f"storage={labels.get(spk, spk)} path={path!r}"
        return f"path_pk={row[0]}"

    def key_of(row: Any) -> str:
        return f"{path_of(row)} key={row[1]!r}"

    # 1. machines
    rows = src.execute(
        """
        SELECT
          machine_pk, machine_id, name, clean_text(description), clean_tags(tags),
          instant(created_at), instant(updated_at)
        FROM machines
        ORDER BY machine_pk
        """
    ).fetchall()
    writer.write(
        "machines",
        """
        INSERT INTO machines (
          machine_pk, machine_id, slug, description, tags, created_at, updated_at
        ) VALUES (?, ?, ?, ?, ?, ?, ?)
        """,
        rows,
        slug_of,
    )
    counts["machines"] = len(rows)

    # 2. record_machine
    rows = src.execute(
        "SELECT singleton, machine_pk FROM record_machine"
    ).fetchall()
    writer.write(
        "record_machine",
        "INSERT INTO record_machine (singleton, machine_pk) VALUES (?, ?)",
        rows,
        lambda row: f"machine_pk={row[1]}",
    )
    counts["record_machine"] = len(rows)

    # 3. cloud_accounts
    rows = src.execute(
        """
        SELECT
          cloud_account_pk, cloud_account_id, slug, name, provider,
          provider_account_id, clean_text(description), clean_tags(tags), settings,
          instant(created_at), instant(updated_at)
        FROM cloud_accounts
        ORDER BY cloud_account_pk
        """
    ).fetchall()
    writer.write(
        "cloud_accounts",
        """
        INSERT INTO cloud_accounts (
          cloud_account_pk, cloud_account_id, slug, name, provider,
          provider_account_id, description, tags, account_settings, created_at, updated_at
        ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
        """,
        rows,
        slug_of,
    )
    counts["cloud_accounts"] = len(rows)

    # 4. storages, one row of storage_resources and its row of bucket_bindings
    # (storage_resources.inventory_id is dropped). Records before 00012 have no
    # attributes of a storage.
    attributes_expr = (
        "s.attributes"
        if "attributes" in table_columns(src, "storage_resources")
        else "'{}'"
    )
    rows = src.execute(
        f"""
        SELECT
          storage_pk, storage_id, nullif(slug, ''),
          nullif(declared_locator, current_locator),
          current_locator, instant(created_at), instant(updated_at), machine_pk,
          live_listing, marker_expected, boot_volume_group, volume_id_kind,
          volume_id_value, inventory_retention, registration_generation,
          {attributes_expr}
        FROM storage_resources AS s
        WHERE resource_kind = 'filesystem'
        ORDER BY storage_pk
        """
    ).fetchall()
    writer.write(
        "storages",
        """
        INSERT INTO storages (
          storage_pk, storage_id, slug, kind, display_mount_uri,
          filesystem_uri, created_at, updated_at, machine_pk,
          live_listing, marker_required, boot_volume_group, registered_volume_id_kind,
          registered_volume_id_value, inventory_retention, registration_generation,
          attributes
        ) VALUES (
          ?, ?, ?, 'machine_filesystem', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
        )
        """,
        rows,
        lambda row: str(row[2] or row[4]),
    )
    counts["filesystems"] = len(rows)

    # A record from before 00007 has no reader: the server read each Bucket.
    reader_expr = (
        "b.reader" if "reader" in table_columns(src, "bucket_bindings") else "'server'"
    )
    rows = src.execute(
        f"""
        SELECT
          s.storage_pk, s.storage_id, s.slug, instant(s.created_at),
          instant(s.updated_at), s.live_listing, s.inventory_retention,
          s.registration_generation, b.namespace, b.bucket_name,
          b.cloud_account_pk, {reader_expr}, {attributes_expr}, b.provider,
          b.settings
        FROM storage_resources AS s
        JOIN bucket_bindings AS b ON b.storage_pk = s.storage_pk
        ORDER BY s.storage_pk
        """
    ).fetchall()
    writer.write(
        "storages",
        """
        INSERT INTO storages (
          kind, storage_pk, storage_id, slug, created_at, updated_at, live_listing,
          inventory_retention, registration_generation, bucket_namespace, bucket_name,
          cloud_account_pk, reader, attributes, protocol, options,
          pricing_settings, anonymous
        ) VALUES ('bucket', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
        """,
        [
            row[:-2] + bucket_settings(provider=row[-2], text=row[-1])
            for row in rows
        ],
        slug_of,
    )
    counts["buckets"] = len(rows)

    # 5. inventories (id -> inventory_id; drops 7 dead progress_*/dataset_bytes cols)
    inv_cols = table_columns(src, "inventories")
    origin_expr = (
        "i.origin"
        if "origin" in inv_cols
        else "CASE i.ownership WHEN 'external' THEN 'imported' ELSE 'server' END"
    )
    commit_key_expr = "i.commit_key" if "commit_key" in inv_cols else "NULL"
    committed_manifest_expr = (
        "i.committed_manifest_sha256"
        if "committed_manifest_sha256" in inv_cols
        else "CASE i.ownership WHEN 'external' THEN i.manifest_sha256 END"
    )
    imported_from_expr = "i.imported_from" if "imported_from" in inv_cols else "NULL"
    report_format_expr = "i.report_format" if "report_format" in inv_cols else "NULL"
    hns_expr = (
        "i.hierarchical_namespace"
        if "hierarchical_namespace" in inv_cols
        else "NULL"
    )

    rows = src.execute(
        f"""
        SELECT
          i.inventory_pk, i.id, i.storage_pk, i.interruption_reason, i.status,
          CASE i.engine_phase WHEN 'starting' THEN 'starting' END,
          i.scope_prefix, i.auth_mode, i.attempt,
          instant(coalesce(i.requested_at, i.imported_at)), i.ownership,
          i.location, i.snapshot, i.storage_match, instant(i.attempt_started_at), instant(i.settled_at),
          instant(i.cancel_requested_at), i.listing_error, i.coverage,
          i.object_count, i.total_bytes, i.allocated_bytes, i.unsized_files,
          i.unmeasured_entries, instant(i.observed_from), instant(i.observed_through), i.unread_entries_only,
          digest(i.manifest_sha256), i.volume_id_kind, i.volume_id_value,
          i.use_error, i.use_error_details,
          {origin_expr},
          digest({commit_key_expr}),
          digest({committed_manifest_expr}),
          {imported_from_expr},
          {report_format_expr},
          {hns_expr},
          instant(h.published_at),
          h.filesystem_total_bytes, h.filesystem_free_bytes,
          h.filesystem_available_bytes, instant(h.filesystem_measured_at)
        FROM inventories AS i
        JOIN storage_resources AS s ON s.storage_pk = i.storage_pk
        LEFT JOIN inventory_handles AS h
          ON h.storage_pk = i.storage_pk AND s.inventory_id = i.id
        ORDER BY i.inventory_pk
        """
    ).fetchall()
    writer.write(
        "inventories",
        """
        INSERT INTO inventories (
          inventory_pk, inventory_id, storage_pk, interruption_reason, status,
          stage, scope_prefix, auth_mode, attempt, created_at,
          ownership, location, snapshot, storage_match,
          attempt_started_at, finished_at, cancel_requested_at,
          listing_error, coverage, file_count, size_bytes,
          allocated_bytes, unsized_files, unmeasured_entries, observed_from,
          observed_at, unread_entries_only, manifest_sha256, volume_id_kind,
          volume_id_value, use_error, use_error_details, origin,
          commit_key, committed_manifest_sha256, imported_from, report_format,
          hierarchical_namespace, published_at, filesystem_total_bytes,
          filesystem_free_bytes, filesystem_available_bytes, filesystem_measured_at
        ) VALUES (
          ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
          ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
        )
        """,
        rows,
        lambda row: f"storage={labels.get(row[2], row[2])} inventory_pk={row[0]}",
    )
    counts["inventories"] = len(rows)

    # 6. inventory_selections (resolves inventory_pk via storage_resources.inventory_id)
    ih_cols = table_columns(src, "inventory_handles")
    lineage_expr = (
        "h.observation_lineage_sha256"
        if "observation_lineage_sha256" in ih_cols
        else "h.manifest_sha256"
    )
    rows = src.execute(
        f"""
        SELECT
          h.storage_pk,
          i.inventory_pk,
          digest(h.manifest_sha256),
          instant(h.attached_at),
          digest(h.figures_manifest_sha256),
          h.figures_registration_generation,
          digest(h.profiles_manifest_sha256),
          digest({lineage_expr})
        FROM inventory_handles h
        JOIN storage_resources sr ON sr.storage_pk = h.storage_pk
        JOIN inventories i ON i.storage_pk = sr.storage_pk AND i.id = sr.inventory_id
        ORDER BY h.storage_pk
        """
    ).fetchall()
    writer.write(
        "inventory_selections",
        """
        INSERT INTO inventory_selections (
          storage_pk, inventory_pk, manifest_sha256, put_in_use_at,
          figures_manifest_sha256, figures_registration_generation,
          profiles_manifest_sha256, observation_lineage_sha256
        ) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
        """,
        rows,
        lambda row: f"storage={labels.get(row[0], row[0])}",
    )
    counts["inventory_selections"] = len(rows)

    # 7. paths (path_pk = registration_pk, 23..25 obs cols -> 16 v0.5 cols)
    path_cols = table_columns(src, "paths")
    has_from_report = "observation_from_report" in path_cols
    has_observed_from = "observed_from" in path_cols
    from_report_expr = "observation_from_report" if has_from_report else "0"
    observed_from_expr = "observed_from" if has_observed_from else "NULL"

    max_path_pk = 0
    path_batch: list[tuple[Any, ...]] = []
    path_insert_sql = """
        INSERT INTO paths (
          path_pk, storage_pk, path, description, registration_method,
          registered_at, updated_at, refresh_generation, varve_home,
          own_file_count, own_size_bytes, own_unsized_files,
          own_last_modified_at, own_newest_files,
          observed_kind, observation_coverage,
          entry_size_bytes, entry_allocated_bytes, entry_last_modified_at,
          subtree_file_count, subtree_size_bytes, subtree_allocated_bytes,
          subtree_last_modified_at,
          observed_from, observed_at, current_through_at,
          observation_source, observation_inventory_id,
          observation_version_stamp_sha256, observation_details
        ) VALUES (
          ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
          ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
        )
    """

    path_cursor = src.execute(
        f"""
        SELECT
          registration_pk, storage_pk, path, clean_text(description), registration_method,
          instant(registered_at), instant(updated_at), refresh_generation, varve_home,
          own_file_count, own_size_bytes, own_unsized_files,
          instant(own_last_modified_at), own_newest_files,
          kind, coverage,
          entry_size_bytes, entry_allocated_bytes, instant(entry_last_modified_at),
          subtree_file_count, subtree_size_bytes, subtree_allocated_bytes,
          instant(subtree_last_modified_at),
          instant({observed_from_expr}), instant(observed_at), {from_report_expr},
          observation_source,
          coalesce(observation_inventory_id, version_inventory_id),
          digest(coalesce(observation_run, version_manifest_sha256)),
          permission_denied_count, nested_mount_count, symlink_count,
          over_budget_count, io_error_count, unread_entries_only,
          subtree_unsized_files, subtree_unmeasured_entries
        FROM paths
        ORDER BY registration_pk
        """
    )

    path_count = 0
    for row in path_cursor:
        (
            reg_pk, storage_pk, path, description, reg_method,
            registered_at, updated_at, refresh_gen, varve_home,
            own_files, own_size, own_unsized, own_last_mod, own_newest,
            kind, coverage,
            entry_size, entry_alloc, entry_mod,
            sub_files, sub_size, sub_alloc, sub_mod,
            obs_from, obs_at, from_report,
            obs_source, obs_inv_id, obs_stamp,
            perm_denied, nested_mount, symlink_cnt, over_budget, io_err,
            unread_only, sub_unsized, sub_unmeasured,
        ) = row

        path_key_map[(storage_pk, path)] = reg_pk
        if reg_pk > max_path_pk:
            max_path_pk = reg_pk

        if obs_at is None:
            evidence_started_at = None
            current_through = None
            obs_details = None
        else:
            current_through = obs_at
            if from_report and isinstance(obs_at, int):
                current_through = obs_at - REPORT_LAG
            if has_observed_from:
                evidence_started_at = obs_from
            else:
                evidence_started_at = current_through
            obs_details = build_observation_details(
                perm_denied,
                nested_mount,
                symlink_cnt,
                over_budget,
                io_err,
                unread_only,
                sub_unsized,
                sub_unmeasured,
                from_report,
            )

        path_batch.append(
            (
                reg_pk, storage_pk, path, description, reg_method,
                registered_at, updated_at, refresh_gen, varve_home,
                own_files, own_size, own_unsized, own_last_mod, own_newest,
                kind, coverage,
                entry_size, entry_alloc, entry_mod,
                sub_files, sub_size, sub_alloc, sub_mod,
                evidence_started_at, obs_at, current_through,
                obs_source, obs_inv_id, obs_stamp, obs_details,
            )
        )
        path_count += 1
        if len(path_batch) >= 5000:
            writer.write("paths", path_insert_sql, path_batch, path_of)
            path_batch.clear()

    if path_batch:
        writer.write("paths", path_insert_sql, path_batch, path_of)
        path_batch.clear()
    counts["paths"] = path_count

    # Preserve sqlite_sequence high-water mark for paths: MAX(old_seq, max_pk).
    old_seq_row = src.execute(
        "SELECT seq FROM sqlite_sequence WHERE name = 'paths'"
    ).fetchone()
    old_seq = old_seq_row[0] if old_seq_row else 0
    high_water = max(old_seq, max_path_pk)
    if high_water > 0:
        cur = dst.execute(
            "UPDATE sqlite_sequence SET seq = ? WHERE name = 'paths'",
            (high_water,),
        )
        if cur.rowcount == 0:
            dst.execute(
                "INSERT INTO sqlite_sequence (name, seq) VALUES ('paths', ?)",
                (high_water,),
            )

    # 8. path_tags (re-keyed to path_pk, inserted in PK order for WITHOUT ROWID)
    tag_rows: list[tuple[int, str, str]] = []
    for spk, path, key, value in src.execute(
        "SELECT storage_pk, path, key, value FROM path_tags"
    ):
        tag_rows.append((path_key_map[(spk, path)], key, clean_text(value)))
    tag_rows.sort()
    writer.write(
        "path_tags",
        "INSERT INTO path_tags (path_pk, key, value) VALUES (?, ?, ?)",
        tag_rows,
        key_of,
    )
    counts["path_tags"] = len(tag_rows)
    tag_rows.clear()

    # 9. path_attributes (re-keyed to path_pk, decoded into Option C rows)
    attr_rows: list[tuple[int, str, str, str, float | None]] = []
    for spk, path, key, value_json in src.execute(
        "SELECT storage_pk, path, key, value_json FROM path_attributes"
    ):
        path_pk = path_key_map[(spk, path)]
        for kind, value, num in decode_attribute_json(value_json):
            attr_rows.append((path_pk, key, kind, value, num))
    # Sort by PK (path_pk, key, value) for tight WITHOUT ROWID B-tree packing.
    attr_rows.sort(key=lambda r: (r[0], r[1], r[3]))
    writer.write(
        "path_attributes",
        """
        INSERT INTO path_attributes (path_pk, key, kind, value, numeric_value)
        VALUES (?, ?, ?, ?, ?)
        """,
        attr_rows,
        key_of,
    )
    counts["path_attributes"] = len(attr_rows)
    attr_rows.clear()

    # 10. path_storage_class_totals (re-keyed to path_pk)
    class_rows: list[tuple[Any, ...]] = []
    for (
        spk, path, storage_class, obj_cnt, size_bytes,
        unsized, billable, at_min, min_bytes,
    ) in src.execute(
        """
        SELECT
          storage_pk, path, storage_class, object_count, size_bytes,
          unsized_objects, billable_bytes, objects_at_minimum, minimum_bytes
        FROM path_own_classes
        """
    ):
        class_rows.append(
            (
                path_key_map[(spk, path)],
                storage_class,
                obj_cnt,
                size_bytes,
                unsized,
                billable,
                at_min,
                min_bytes,
            )
        )
    class_rows.sort(key=lambda r: (r[0], r[1]))
    writer.write(
        "path_storage_class_totals",
        """
        INSERT INTO path_storage_class_totals (
          path_pk, storage_class, file_count, size_bytes,
          unsized_files, billable_bytes, files_at_minimum, class_minimum_bytes
        ) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
        """,
        class_rows,
        lambda row: f"{path_of(row)} storage_class={row[1]!r}",
    )
    counts["path_storage_class_totals"] = len(class_rows)
    class_rows.clear()

    # 11. path_profiles (re-keyed to path_pk, streamed in batches to cap memory)
    profile_insert_sql = """
        INSERT INTO path_profiles (
          path_pk, profile_version, producer, profile, patterns
        ) VALUES (?, ?, ?, ?, ?)
    """
    profile_batch: list[tuple[Any, ...]] = []
    profile_count = 0
    for spk, path, prof_ver, producer, profile, patterns in src.execute(
        """
        SELECT p.storage_pk, p.path, p.profile_version, p.producer, p.profile, p.patterns
        FROM path_profiles AS p
        JOIN storage_resources AS s
          ON s.storage_pk = p.storage_pk AND s.inventory_id = p.inventory_id
        """
    ):
        profile_batch.append(
            (path_key_map[(spk, path)], prof_ver, producer, profile, patterns)
        )
        profile_count += 1
        if len(profile_batch) >= 1000:
            writer.write("path_profiles", profile_insert_sql, profile_batch, path_of)
            profile_batch.clear()
    if profile_batch:
        writer.write("path_profiles", profile_insert_sql, profile_batch, path_of)
        profile_batch.clear()
    counts["path_profiles"] = profile_count

    # 12. path_pattern_rules (re-keyed to path_pk)
    rules_insert_sql = """
        INSERT INTO path_pattern_rules (path_pk, rules_format, rules)
        VALUES (?, ?, ?)
    """
    rules_batch: list[tuple[Any, ...]] = []
    rules_count = 0
    for spk, path, rules_format, rules in src.execute(
        "SELECT storage_pk, path, rules_format, rules FROM path_pattern_rules"
    ):
        rules_batch.append((path_key_map[(spk, path)], rules_format, rules))
        rules_count += 1
        if len(rules_batch) >= 1000:
            writer.write("path_pattern_rules", rules_insert_sql, rules_batch, path_of)
            rules_batch.clear()
    if rules_batch:
        writer.write("path_pattern_rules", rules_insert_sql, rules_batch, path_of)
        rules_batch.clear()
    counts["path_pattern_rules"] = rules_count
    writer.finish()

    return counts


def octet_length(value: Any) -> Optional[int]:
    """Do what SQLite's octet_length does, which SQLite has from 3.43."""
    if value is None:
        return None
    return len(value if isinstance(value, bytes) else str(value).encode("utf-8"))


def format_mib(num_bytes: int) -> str:
    return f"{num_bytes / (1024 * 1024):.1f} MiB ({num_bytes:,} bytes)"


def build_arg_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        description=(
            "Convert the record of a Varve 0.4 release candidate (schema 6..12) "
            "into a new Varve 0.5 record. The source is only read."
        )
    )
    parser.add_argument("source", type=Path, help="The varve.db of the 0.4 release candidate")
    parser.add_argument("dest", type=Path, help="The varve.db to write; it must not exist")
    parser.add_argument(
        "--schema",
        type=Path,
        default=default_schema_path(),
        help="The new schema, 00001_schema.sql (default: %(default)s)",
    )
    return parser


def main(argv: Optional[list[str]] = None) -> int:
    parser = build_arg_parser()
    args = parser.parse_args(argv)

    try:
        result = migrate_database(
            source_path=args.source,
            dest_path=args.dest,
            schema_path=args.schema,
        )
    except MigrationError as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 1
    except sqlite3.Error as exc:
        print(f"error: {args.source}: SQLite stopped: {exc}", file=sys.stderr)
        return 1

    src_bytes = result["source_bytes"]
    dst_bytes = result["dest_bytes"]
    delta_pct = ((dst_bytes - src_bytes) / src_bytes * 100.0) if src_bytes else 0.0

    print(
        f"Converted a record of schema {result['legacy_schema_version']} "
        f"to record format {V05_USER_VERSION}"
    )
    print(f"  source: {args.source}  {format_mib(src_bytes)}")
    print(f"  dest:   {args.dest}  {format_mib(dst_bytes)} ({delta_pct:+.1f}%)")
    print("  rows:")
    for table, count in result["counts"].items():
        print(f"    {table:20s} {count:,}")
    print("  checks: foreign_key_check=ok, integrity_check=ok")
    home = args.source.resolve().parent.parent
    beside = [name for name in ("inventories", "serve-token") if (home / name).exists()]
    if beside and args.dest.resolve().parent.parent != home:
        print(
            "This converted the database alone. Also copy "
            f"{' and '.join(beside)} from {home} to the home you put it in."
        )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
