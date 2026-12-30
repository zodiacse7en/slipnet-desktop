#!/usr/bin/env python3
"""Derive the platform icon formats from the project's mark.

assets/icon.png is the master artwork (512x512 RGBA, the concentric rings) and this
script never writes to it: it only downscales it into the formats each platform
wants, so redrawing the master and re-running this keeps every asset in step.

  * assets/icon.ico      multi-size icon embedded in slipnet-desktop.exe, so the
                         taskbar, the desktop shortcut and Explorer all show the
                         mark instead of the generic Windows application icon
  * assets/icon-<N>.png  the Freedesktop h sizes named by
                         assets/linux/io.slipnet.desktop.desktop

Needs Pillow:  python3 -m pip install pillow
Run from the repository root:  python3 tools/makeicon.py [output directory]
"""

import io
import os
import struct
import sys

from PIL import Image, ImageEnhance, ImageFilter

SIZES = (16, 24, 32, 48, 64, 128, 256)
MASTER = "assets/icon.png"


def load_master(path):
    """The master centred on a square canvas.

    Padding to a power-of-two square matters: a non-square source would be
    distorted by the resize, and 16 px is where a cropped edge shows worst.
    """
    im = Image.open(path).convert("RGBA")
    side = max(im.size)
    canvas = Image.new("RGBA", (side, side), (0, 0, 0, 0))
    canvas.alpha_composite(im, ((side - im.width) // 2, (side - im.height) // 2))
    return canvas


def render(master, size):
    im = master.resize((size, size), Image.LANCZOS)
    if size <= 32:
        # The rings are only a few pixels apart at tray and taskbar sizes, where
        # Lanczos leaves them blurred into one another. One light unsharp pass
        # re-hardens the edges without changing the design: measured against an
        # unfiltered downscale, it keeps the inner gap open at 16 px.
        im = im.filter(ImageFilter.UnsharpMask(radius=0.6, percent=110, threshold=2))
        im = ImageEnhance.Contrast(im).enhance(1.05)
    return im


def png_bytes(im):
    buf = io.BytesIO()
    im.save(buf, "PNG", optimize=True)
    return buf.getvalue()


def build_ico(images):
    """Write an ICO whose entries are PNG payloads.

    Windows Vista and later accept compressed PNG entries, which keeps a 256 px
    master cheap while preserving true alpha. Directory widths and heights are
    recorded modulo 256, so 256 itself is written as 0.
    """
    out = io.BytesIO()
    out.write(struct.pack("<HHH", 0, 1, len(images)))
    payloads = []
    offset = 6 + 16 * len(images)
    directory = io.BytesIO()
    for size, im in images:
        data = png_bytes(im)
        wh = 0 if size == 256 else size
        directory.write(struct.pack("<BBBBHHII", wh, wh, 0, 0, 1, 32, len(data), offset))
        offset += len(data)
        payloads.append(data)
    out.write(directory.getvalue())
    for data in payloads:
        out.write(data)
    return out.getvalue()


def main():
    root = os.getcwd()
    if not os.path.isfile(os.path.join(root, MASTER)):
        sys.exit("error: %s not found; run this from the repository root" % MASTER)
    out_dir = sys.argv[1] if len(sys.argv) > 1 else os.path.join(root, "assets")
    os.makedirs(out_dir, exist_ok=True)

    master = load_master(os.path.join(root, MASTER))
    images = []
    for size in SIZES:
        im = render(master, size)
        images.append((size, im))
        # Loose PNGs for the .desktop entry and for packagers that cannot read an
        # ICO; icon-256.png is the one the "Icon=" hint resolves to.
        im.save(os.path.join(out_dir, "icon-%d.png" % size), "PNG", optimize=True)

    path = os.path.join(out_dir, "icon.ico")
    with open(path, "wb") as f:
        f.write(build_ico(images))
    print("wrote %s from %s (%d bytes, sizes %s)" % (
        path, MASTER, os.path.getsize(path), "/".join(str(s) for s, _ in images)))


if __name__ == "__main__":
    main()
