#!/usr/bin/env python3
"""Render DeployFix Guard marketplace avatar and preview assets."""
from __future__ import annotations

import pathlib

from PIL import Image, ImageDraw, ImageFont


HERE = pathlib.Path(__file__).resolve().parents[1]
ASSETS = HERE / "assets"

INK = "#152238"
MUTED = "#607089"
PAPER = "#F4F7FB"
WHITE = "#FFFFFF"
NAVY = "#16324F"
BLUE = "#2576B9"
CYAN = "#31B8C9"
GREEN = "#2C9B72"
AMBER = "#D79A35"
LINE = "#D9E2EC"


def _font(size: int, bold: bool = False) -> ImageFont.FreeTypeFont | ImageFont.ImageFont:
    names = ("msyhbd.ttc", "msyh.ttc") if bold else ("msyh.ttc", "msyhbd.ttc")
    for name in names:
        path = pathlib.Path("C:/Windows/Fonts") / name
        if path.is_file():
            return ImageFont.truetype(str(path), size)
    return ImageFont.load_default()


def _text(draw: ImageDraw.ImageDraw, xy: tuple[int, int], value: str,
          size: int, color: str, bold: bool = False) -> None:
    draw.text(xy, value, font=_font(size, bold), fill=color)


def _rounded(draw: ImageDraw.ImageDraw, box: tuple[int, int, int, int],
             radius: int, fill: str, outline: str | None = None,
             width: int = 1) -> None:
    draw.rounded_rectangle(box, radius=radius, fill=fill, outline=outline, width=width)


def _shield(draw: ImageDraw.ImageDraw, x: int, y: int, scale: float,
            fill: str = WHITE) -> None:
    points = [
        (x, y + int(10 * scale)),
        (x + int(32 * scale), y),
        (x + int(64 * scale), y + int(10 * scale)),
        (x + int(59 * scale), y + int(45 * scale)),
        (x + int(32 * scale), y + int(70 * scale)),
        (x + int(5 * scale), y + int(45 * scale)),
    ]
    draw.polygon(points, fill=fill)
    check = [
        (x + int(17 * scale), y + int(34 * scale)),
        (x + int(28 * scale), y + int(45 * scale)),
        (x + int(49 * scale), y + int(21 * scale)),
    ]
    draw.line(check, fill=NAVY, width=max(3, int(6 * scale)), joint="curve")


def render_avatar(path: pathlib.Path) -> None:
    image = Image.new("RGB", (512, 512), NAVY)
    draw = ImageDraw.Draw(image)
    for offset in range(0, 512, 32):
        color = "#1B3D5F" if offset % 64 == 0 else "#193754"
        draw.line((offset, 0, offset - 512, 512), fill=color, width=1)
    _shield(draw, 171, 157, 2.65, WHITE)
    _text(draw, (206, 438), "DF", 30, "#B8D4E7", True)
    path.parent.mkdir(parents=True, exist_ok=True)
    image.save(path, "PNG", optimize=True)


def _status(draw: ImageDraw.ImageDraw, x: int, y: int, color: str, label: str) -> None:
    draw.ellipse((x, y + 5, x + 14, y + 19), fill=color)
    _text(draw, (x + 25, y), label, 20, INK, True)


def render_preview(path: pathlib.Path) -> None:
    width, height = 1440, 900
    image = Image.new("RGB", (width, height), PAPER)
    draw = ImageDraw.Draw(image)
    draw.rectangle((0, 0, width, 12), fill=CYAN)
    draw.rectangle((0, 12, width, 108), fill=NAVY)
    _shield(draw, 58, 29, 0.66, WHITE)
    _text(draw, (145, 31), "DeployFix Guard", 34, WHITE, True)
    _text(draw, (146, 73), "Deployment verification with evidence and approval", 18, "#C8D9E8")
    _text(draw, (1190, 44), "OPENJIUWEN", 16, "#8FD3DF", True)

    _rounded(draw, (56, 146, 508, 746), 12, WHITE, LINE)
    _text(draw, (88, 176), "Deployment flow", 26, INK, True)
    stages = [
        ("01", "Inspect", "Project shape and prerequisites", GREEN),
        ("02", "Plan", "Dependencies and runtime order", BLUE),
        ("03", "Approve", "Exact action, explicit response", AMBER),
        ("04", "Verify", "Port, HTTP, process, container", CYAN),
        ("05", "Regress", "Evidence and remaining risks", GREEN),
    ]
    y = 238
    for number, title, detail, color in stages:
        draw.line((113, y + 34, 113, y + 111), fill=LINE, width=3)
        draw.ellipse((91, y + 12, 135, y + 56), fill=color)
        _text(draw, (103, y + 22), number, 15, WHITE, True)
        _text(draw, (158, y + 8), title, 22, INK, True)
        _text(draw, (158, y + 42), detail, 17, MUTED)
        y += 99

    _rounded(draw, (542, 146, 1384, 352), 12, WHITE, LINE)
    _text(draw, (574, 174), "Project verification", 26, INK, True)
    _text(draw, (574, 214), "failing-compose", 22, NAVY, True)
    draw.rounded_rectangle((1138, 189, 1348, 230), radius=8, fill="#E7F5EF")
    _text(draw, (1160, 196), "EVIDENCE REQUIRED", 15, GREEN, True)
    draw.line((574, 249, 1350, 249), fill=LINE, width=2)
    _status(draw, 574, 273, GREEN, "Read-only inspection")
    _status(draw, 895, 273, AMBER, "Write approval")
    _status(draw, 1140, 273, CYAN, "Live probe")
    _text(draw, (574, 303), "Build success does not equal service health", 18, MUTED)
    _text(draw, (574, 326), "SKILL_RESULT and project_verdict are reported separately.", 17, MUTED)

    _rounded(draw, (542, 386, 948, 746), 12, WHITE, LINE)
    _text(draw, (574, 414), "Observed state", 25, INK, True)
    rows = [
        ("Container", "running", GREEN),
        ("Exit code", "0", GREEN),
        ("Copy input", "present", GREEN),
        ("HTTP endpoint", "not set", MUTED),
        ("Verdict", "container OK", AMBER),
    ]
    y = 470
    for name, value, color in rows:
        _text(draw, (574, y), name, 19, MUTED)
        draw.ellipse((782, y + 6, 794, y + 18), fill=color)
        _text(draw, (808, y), value, 18, INK, True)
        draw.line((574, y + 38, 916, y + 38), fill="#EDF1F5", width=1)
        y += 51

    _rounded(draw, (982, 386, 1384, 746), 12, NAVY)
    _text(draw, (1014, 414), "Safety boundary", 25, WHITE, True)
    safety = [
        ("Default", "read-only tools"),
        ("Write gate", "explicit environment"),
        ("Approval", "literal operator yes"),
        ("Tier 3", "always refused"),
        ("Sandbox down", "no host fallback"),
    ]
    y = 472
    for label, detail in safety:
        _text(draw, (1014, y), label, 17, "#8FD3DF", True)
        _text(draw, (1014, y + 24), detail, 19, WHITE)
        y += 51

    _text(draw, (56, 802), "14 MCP tools", 24, NAVY, True)
    _text(draw, (56, 838), "Evidence first. Explicit approval. Honest verdicts.", 20, MUTED)
    draw.rounded_rectangle((1060, 802, 1384, 858), radius=8, fill="#E7F5EF")
    _text(draw, (1080, 814), "APPROVAL-AWARE DEPLOYMENT", 15, GREEN, True)
    image.save(path, "PNG", optimize=True)


def render(directory: pathlib.Path = ASSETS) -> None:
    directory.mkdir(parents=True, exist_ok=True)
    render_avatar(directory / "avatar.png")
    render_preview(directory / "preview.png")


if __name__ == "__main__":
    render()
    print("ASSETS=RENDERED")
