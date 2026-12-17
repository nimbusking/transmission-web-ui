"""Write a plain square PNG icon (no third-party modules)."""
import struct, sys, zlib

def png(size, path):
    bg, fg = (32, 96, 160), (240, 240, 240)
    rows = []
    for y in range(size):
        row = bytearray([0])
        for x in range(size):
            # simple arrow-like mark: a horizontal bar with a head
            cx, cy = x / size, y / size
            bar = 0.2 < cx < 0.65 and 0.44 < cy < 0.56
            head = 0.6 <= cx < 0.82 and abs(cy - 0.5) < (0.82 - cx)
            row += bytes(fg if bar or head else bg)
        rows.append(bytes(row))
    raw = zlib.compress(b"".join(rows), 9)
    def chunk(tag, data):
        c = tag + data
        return struct.pack(">I", len(data)) + c + struct.pack(">I", zlib.crc32(c) & 0xFFFFFFFF)
    ihdr = struct.pack(">IIBBBBB", size, size, 8, 2, 0, 0, 0)
    with open(path, "wb") as f:
        f.write(b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", ihdr) + chunk(b"IDAT", raw) + chunk(b"IEND", b""))

png(int(sys.argv[1]), sys.argv[2])
