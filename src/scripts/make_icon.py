"""生成产品图标（产物进仓库 assets/ → 由它们派生 favicon、Windows 资源段）。

# 设计（2026-12-16 定稿：「回春发芽」）

灵感来自品牌语 —— **「部署翻车？妙手回春」**：
「回春」画成**一株从白色花盆里长出来的嫩芽**，翻车之后重新活过来；花盆稳稳托住它，
对应核心能力「部署托底」。配色沿用 `DESIGN.md` 的体系：

  - **墨黑圆角方底**（#0b0d0f）：纯色平铺，无渐变、无投影、无发光；
  - **两片叶**：后叶深绿（#2ba078）、前叶亮绿（#7ae2b4）+ 中绿叶脉/嫩茎（--ok #52c295）——
    绿色在界面里就是「成功 / 健康」的语义色，同一个值；
  - **白色花盆**（盆沿 #f3f4f5、盆身 #cfd5d7，中间一道底色暗缝）：把黑白纯色带回来压住画面，
    也让图标在任务栏 / favicon 的 16–32px 下仍然一眼是个「活的芽」。

小尺寸补偿（16 / 24px 实测）：嫩茎设像素下限（不然缩到 16px 只剩半像素）、
叶脉与盆口暗缝只在大尺寸出现，免得细线糊掉。

用法：`python make_icon.py <输出目录>` → `deployfix.png`（256）/ `deployfix.ico`（16–256 多尺寸）/
`deployfix-512.png`（512，商店/文档用）。
"""
from __future__ import annotations

import math
import sys
from pathlib import Path

from PIL import Image, ImageDraw

BASE = 256
DRAW = 1024                            # 矢量绘制画布（1024 超采样）
TILE = (11, 13, 15, 255)               # #0b0d0f
TILE_LINE = (36, 40, 42, 255)          # #24282a（大尺寸的极淡内描边）
INK = (243, 244, 245, 255)             # #f3f4f5 盆沿
POT = (207, 213, 215, 255)             # #cfd5d7 盆身
GREEN = (82, 194, 149, 255)            # #52c295（--ok）
GREEN_BACK = (43, 160, 120, 255)       # #2ba078 左后叶
GREEN_FRONT = (122, 226, 180, 255)     # #7ae2b4 右前叶

# ── 造型几何（按画布边长归一化，改比例只动这里）────────────────────────────
TILE_RADIUS = 0.225
TILE_LINE_WIDTH = 0.014

LEAF_BACK = ((0.492, 0.470), (0.205, 0.300), 0.118)
LEAF_FRONT = ((0.500, 0.455), (0.800, 0.215), 0.132)
STEM_CTRL = ((0.5, 0.625), (0.470, 0.505), (0.506, 0.395))
STEM_WIDTH = 0.056

POT_RIM = (0.312, 0.606, 0.688, 0.672)
POT_RIM_RADIUS = 0.033
POT_BODY = (0.360, 0.650, 0.640, 0.802)
POT_BODY_RADIUS = 0.028
POT_GAP_Y = (0.672, 0.680)

ICO_SIZES = (16, 24, 32, 48, 64, 128, 256)
DETAIL_MIN_SIZE = 48                   # 叶脉 / 盆口暗缝只在 >= 此尺寸出现


def _rounded_mask(size: int, radius: int) -> Image.Image:
    mask = Image.new("L", (size, size), 0)
    ImageDraw.Draw(mask).rounded_rectangle((0, 0, size - 1, size - 1), radius=radius, fill=255)
    return mask


def _cubic(p0, p1, p2, p3, steps: int = 28) -> list[tuple[float, float]]:
    pts = []
    for i in range(steps + 1):
        t = i / steps
        u = 1 - t
        pts.append((u**3 * p0[0] + 3 * u * u * t * p1[0] + 3 * u * t * t * p2[0] + t**3 * p3[0],
                    u**3 * p0[1] + 3 * u * u * t * p1[1] + 3 * u * t * t * p2[1] + t**3 * p3[1]))
    return pts


def _qbez(p0, c, p1, steps: int = 26) -> list[tuple[float, float]]:
    pts = []
    for i in range(steps + 1):
        t = i / steps
        u = 1 - t
        pts.append((u * u * p0[0] + 2 * u * t * c[0] + t * t * p1[0],
                    u * u * p0[1] + 2 * u * t * c[1] + t * t * p1[1]))
    return pts


def _stroke(draw: ImageDraw.ImageDraw, pts: list[tuple[float, float]],
            width: float, fill: tuple[int, ...]) -> None:
    """圆头粗线（逐段矩形 + 顶点圆点，端头与拐角都是圆的）。"""
    for (x1, y1), (x2, y2) in zip(pts, pts[1:]):
        dx, dy = x2 - x1, y2 - y1
        length = math.hypot(dx, dy) or 1.0
        nx, ny = -dy / length * width / 2, dx / length * width / 2
        draw.polygon([(x1 + nx, y1 + ny), (x2 + nx, y2 + ny),
                      (x2 - nx, y2 - ny), (x1 - nx, y1 - ny)], fill=fill)
    r = width / 2
    for x, y in pts:
        draw.ellipse((x - r, y - r, x + r, y + r), fill=fill)


def _leaf_poly(base: tuple[float, float], tip: tuple[float, float],
               width: float) -> list[tuple[float, float]]:
    """一片叶子：两条三次贝塞尔围成（基部圆、中段宽、叶尖收尖）。"""
    bx, by = base
    tx, ty = tip
    dx, dy = tx - bx, ty - by
    length = math.hypot(dx, dy) or 1.0
    nx, ny = -dy / length, dx / length

    def pt(side: float, along: float, grow: float) -> tuple[float, float]:
        return (bx + dx * along + nx * side * width * grow,
                by + dy * along + ny * side * width * grow)

    left = _cubic(base, pt(1, 0.22, 1.0), pt(1, 0.58, 1.05), tip)
    right = _cubic(base, pt(-1, 0.22, 1.0), pt(-1, 0.58, 1.05), tip)
    return left + right[::-1]


def make_icon(*, detail: bool = True, min_stem_px: float = 0.0) -> Image.Image:
    """画 1024×1024 的母版（RGBA）。detail=False 时省掉叶脉/盆口暗缝；min_stem_px 给嫩茎设线宽下限。"""
    s = float(DRAW)
    icon = Image.new("RGBA", (DRAW, DRAW), (0, 0, 0, 0))
    icon.paste(Image.new("RGBA", (DRAW, DRAW), TILE), (0, 0),
               _rounded_mask(DRAW, int(round(s * TILE_RADIUS))))
    if detail:
        ring = Image.new("RGBA", (DRAW, DRAW), (0, 0, 0, 0))
        ImageDraw.Draw(ring).rounded_rectangle(
            (0, 0, DRAW - 1, DRAW - 1), radius=int(round(s * TILE_RADIUS)),
            outline=TILE_LINE, width=max(2, int(round(s * TILE_LINE_WIDTH))))
        icon.alpha_composite(ring)

    layer = Image.new("RGBA", (DRAW, DRAW), (0, 0, 0, 0))
    d = ImageDraw.Draw(layer)

    # 左后叶（深绿）
    b, t, w = LEAF_BACK
    d.polygon(_leaf_poly((b[0] * s, b[1] * s), (t[0] * s, t[1] * s), w * s), fill=GREEN_BACK)
    # 嫩茎（微 S 弯，从盆里钻出来）
    ctrl = STEM_CTRL
    stem = _qbez((ctrl[0][0] * s, ctrl[0][1] * s), (ctrl[1][0] * s, ctrl[1][1] * s),
                 (ctrl[2][0] * s, ctrl[2][1] * s), 26)
    _stroke(d, stem, max(STEM_WIDTH * s, min_stem_px), GREEN)
    # 右前叶（亮绿）
    b, t, w = LEAF_FRONT
    d.polygon(_leaf_poly((b[0] * s, b[1] * s), (t[0] * s, t[1] * s), w * s), fill=GREEN_FRONT)

    if detail:
        # 叶脉：用底色抠出细线，只在大尺寸出现
        _stroke(d, _qbez((0.535 * s, 0.440 * s), (0.63 * s, 0.36 * s), (0.735 * s, 0.262 * s), 14),
                0.014 * s, TILE)
        _stroke(d, _qbez((0.465 * s, 0.445 * s), (0.40 * s, 0.39 * s), (0.295 * s, 0.330 * s), 14),
                0.012 * s, TILE)

    # 花盆：盆身 → 盆沿 → 暗缝（压在嫩茎根部前面，像从盆里长出来）
    d.rounded_rectangle((POT_BODY[0] * s, POT_BODY[1] * s, POT_BODY[2] * s, POT_BODY[3] * s),
                        radius=POT_BODY_RADIUS * s, fill=POT)
    d.rounded_rectangle((POT_RIM[0] * s, POT_RIM[1] * s, POT_RIM[2] * s, POT_RIM[3] * s),
                        radius=POT_RIM_RADIUS * s, fill=INK)
    if detail:
        d.rectangle((POT_RIM[0] * s + 0.06 * s, POT_GAP_Y[0] * s,
                     POT_RIM[2] * s - 0.06 * s, POT_GAP_Y[1] * s), fill=TILE)

    icon.alpha_composite(layer)
    return icon


def _render(size: int) -> Image.Image:
    """从 1024 母版缩到目标尺寸：小尺寸省细节、加粗嫩茎（16px 实测半像素会消失）。"""
    if size < DETAIL_MIN_SIZE:
        return make_icon(detail=False, min_stem_px=1.55 * DRAW / size) \
            .resize((size, size), Image.LANCZOS)
    return make_icon().resize((size, size), Image.LANCZOS)


def main(argv: list[str]) -> int:
    out_dir = Path(argv[1]) if len(argv) > 1 else Path("assets")
    out_dir.mkdir(parents=True, exist_ok=True)

    big = make_icon()
    icon512 = big.resize((512, 512), Image.LANCZOS)
    icon256 = big.resize((BASE, BASE), Image.LANCZOS)
    png = out_dir / "deployfix.png"
    icon256.save(png, "PNG", optimize=True)

    # 每个 ICO 尺寸单独缩（从 1024 直接 LANCZOS），避免内嵌图二次缩放糊掉。
    ico = out_dir / "deployfix.ico"
    frames = [_render(n) for n in ICO_SIZES]
    frames[-1].save(ico, format="ICO",
                    append_images=frames[:-1],
                    sizes=[(n, n) for n in ICO_SIZES])

    png512 = out_dir / "deployfix-512.png"
    icon512.save(png512, "PNG", optimize=True)
    for path in (png, ico, png512):
        print(f"  ok    {path}（{path.stat().st_size / 1024:.1f} KB）")
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))
