#!/usr/bin/env python3
"""Render docs/guide/images/summary-1000genomes.png from real varve patterns ANSI output.

Usage:
    python3 scripts/readme/render-summary.py [--varve ./varve] [--font /path/to/mono.woff2-or-ttf]

Runs `varve patterns s3://1000genomes/1000G_2504_high_coverage/ --anonymous`
inside a real 118-column pseudo-terminal under TERM=xterm-256color and renders
the emitted ANSI output into a 2x rounded dark terminal PNG with Pillow.
"""

from __future__ import annotations

import argparse
import fcntl
import os
import pty
import re
import select
import shutil
import struct
import subprocess
import sys
import termios
from pathlib import Path
from PIL import Image, ImageDraw, ImageFont

ANSI_RE = re.compile(r"\x1b\[([0-9;]*)m")

BG = (22, 22, 22, 255)
COLORS = {
    "plain": (232, 236, 234, 255),
    "bold": (245, 248, 247, 255),
    "dim": (138, 146, 150, 255),
    "cyan": (69, 170, 184, 255),
    "amber": (229, 181, 103, 255),
}

DEFAULT_FONTS = [
    "ui/node_modules/@fontsource-variable/geist-mono/files/geist-mono-latin-wght-normal.woff2",
    "/usr/share/fonts/truetype/dejavu/DejaVuSansMono.ttf",
    "/usr/share/fonts/truetype/liberation/LiberationMono-Regular.ttf",
    "/System/Library/Fonts/SFNSMono.ttf",
    "/System/Library/Fonts/Menlo.ttc",
]


def capture_pty(cmd: list[str], cwd: Path, cols: int) -> str:
    env = os.environ.copy()
    env["TERM"] = "xterm-256color"
    env.pop("NO_COLOR", None)
    master, slave = pty.openpty()
    fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 40, cols, 0, 0))
    proc = subprocess.Popen(
        cmd, cwd=cwd, env=env, stdout=slave, stderr=subprocess.PIPE
    )
    os.close(slave)
    out = bytearray()
    try:
        while True:
            ready, _, _ = select.select([master], [], [], 30)
            if not ready:
                break
            try:
                chunk = os.read(master, 4096)
            except OSError:
                break
            if not chunk:
                break
            out.extend(chunk)
    finally:
        os.close(master)
    _, stderr = proc.communicate()
    if proc.returncode != 0:
        raise RuntimeError(
            f"command failed ({proc.returncode}): {stderr.decode('utf-8', 'replace')}"
        )
    return out.decode("utf-8", "replace").replace("\r\n", "\n")


def parse_ansi(text: str) -> list[list[tuple[str, str]]]:
    lines: list[list[tuple[str, str]]] = []
    for raw_line in text.rstrip("\n").split("\n"):
        spans: list[tuple[str, str]] = []
        pos = 0
        style = "plain"
        for match in ANSI_RE.finditer(raw_line):
            if match.start() > pos:
                spans.append((raw_line[pos : match.start()], style))
            code = match.group(1)
            if code in ("", "0"):
                style = "plain"
            elif code == "1":
                style = "bold"
            elif code == "2":
                style = "dim"
            elif code == "36":
                style = "cyan"
            elif code == "33":
                style = "amber"
            pos = match.end()
        if pos < len(raw_line):
            spans.append((raw_line[pos:], style))
        lines.append(spans)
    return lines


def load_fonts(font_path: Path, size: int) -> tuple[ImageFont.FreeTypeFont, ImageFont.FreeTypeFont]:
    reg = ImageFont.truetype(str(font_path), size)
    bold = ImageFont.truetype(str(font_path), size)
    try:
        reg.set_variation_by_axes([400])
        bold.set_variation_by_axes([600])
    except Exception:
        bold_candidate = font_path.with_name(font_path.stem + "-Bold" + font_path.suffix)
        if bold_candidate.exists():
            bold = ImageFont.truetype(str(bold_candidate), size)
    return reg, bold


def resolve_font(repo: Path, explicit: str | None) -> Path:
    if explicit:
        path = Path(explicit)
        if not path.exists():
            raise FileNotFoundError(f"font not found: {path}")
        return path
    for candidate in DEFAULT_FONTS:
        path = Path(candidate)
        if not path.is_absolute():
            path = repo / path
        if path.exists():
            return path
    raise FileNotFoundError("no monospace font found; pass --font PATH")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--varve", default="varve", help="Path to varve binary")
    parser.add_argument("--font", help="Path to monospace font (.woff2/.ttf/.otf)")
    parser.add_argument(
        "--target",
        default="s3://1000genomes/1000G_2504_high_coverage/",
        help="Public S3 prefix to summarize anonymously",
    )
    parser.add_argument("--width", type=int, default=118, help="Terminal column width")
    parser.add_argument(
        "--out",
        default="docs/guide/images/summary-1000genomes.png",
        help="Output PNG path relative to repo root",
    )
    args = parser.parse_args()

    repo = Path(__file__).resolve().parent.parent.parent
    if not shutil.which(args.varve) and not Path(args.varve).exists():
        print(f"error: varve binary not found: {args.varve}", file=sys.stderr)
        return 1

    ansi_out = capture_pty(
        [args.varve, "patterns", args.target, "--anonymous"], cwd=repo, cols=args.width
    )
    full_ansi = f"\x1b[36m$\x1b[0m varve patterns {args.target} --anonymous\n" + ansi_out
    lines = parse_ansi(full_ansi)

    font_reg, font_bold = load_fonts(resolve_font(repo, args.font), 30)
    char_w = font_reg.getlength("M")
    max_cols = max(sum(len(text) for text, _ in line) for line in lines)
    img_w = 2258
    pad_x = max(48, int((img_w - max_cols * char_w) / 2))
    pad_y = 48
    line_h = int(30 * 1.54)
    img_h = pad_y * 2 + len(lines) * line_h

    img = Image.new("RGBA", (img_w, img_h), (0, 0, 0, 0))
    mask = Image.new("L", (img_w * 2, img_h * 2), 0)
    ImageDraw.Draw(mask).rounded_rectangle(
        [(0, 0), (img_w * 2 - 1, img_h * 2 - 1)], radius=52, fill=255
    )
    mask = mask.resize((img_w, img_h), Image.Resampling.LANCZOS)
    img.paste(Image.new("RGBA", (img_w, img_h), BG), (0, 0), mask)

    draw = ImageDraw.Draw(img)
    y = pad_y
    for line in lines:
        x = float(pad_x)
        for text, style in line:
            font = font_bold if style == "bold" else font_reg
            draw.text((x, y), text, font=font, fill=COLORS[style])
            x += font.getlength(text)
        y += line_h

    out_path = repo / args.out
    out_path.parent.mkdir(parents=True, exist_ok=True)
    img.save(out_path, optimize=True)
    print(f"Wrote {out_path} ({img.size[0]}x{img.size[1]}, {max_cols} cols)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
