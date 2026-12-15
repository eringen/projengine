"""Rebuild the original seven-row display alphabet with fontTools. No runtime dependencies."""
from pathlib import Path
from fontTools.fontBuilder import FontBuilder
from fontTools.pens.ttGlyphPen import TTGlyphPen

# Six bits per row, read left to right.
rows = {
    "A": [30, 51, 51, 63, 51, 51, 51], "B": [62, 51, 51, 62, 51, 51, 62],
    "C": [30, 51, 48, 48, 48, 51, 30], "D": [60, 54, 51, 51, 51, 54, 60],
    "E": [63, 48, 48, 62, 48, 48, 63], "F": [63, 48, 48, 62, 48, 48, 48],
    "G": [30, 51, 48, 55, 51, 51, 31], "H": [51, 51, 51, 63, 51, 51, 51],
    "I": [30, 12, 12, 12, 12, 12, 30], "J": [15, 3, 3, 3, 3, 51, 30],
    "K": [51, 51, 54, 60, 54, 51, 51], "L": [48, 48, 48, 48, 48, 48, 63],
    "M": [51, 63, 63, 63, 51, 51, 51], "N": [51, 59, 59, 63, 55, 55, 51],
    "O": [30, 51, 51, 51, 51, 51, 30], "P": [62, 51, 51, 62, 48, 48, 48],
    "Q": [30, 51, 51, 51, 55, 54, 29], "R": [62, 51, 51, 62, 54, 51, 51],
    "S": [31, 48, 48, 30, 3, 3, 62], "T": [63, 12, 12, 12, 12, 12, 12],
    "U": [51, 51, 51, 51, 51, 51, 30], "V": [51, 51, 51, 51, 51, 30, 12],
    "W": [51, 51, 51, 63, 63, 63, 18], "X": [51, 51, 30, 12, 30, 51, 51],
    "Y": [51, 51, 51, 30, 12, 12, 12], "Z": [63, 3, 6, 12, 24, 48, 63],
    # Distinct 2-pixel glint inside 0 so it never reads as 8 or O at small sizes.
    "0": [30, 51, 55, 59, 51, 51, 30], "1": [12, 28, 12, 12, 12, 12, 63],
    "2": [30, 51, 3, 6, 12, 24, 63], "3": [62, 3, 3, 30, 3, 3, 62],
    "4": [6, 14, 30, 54, 63, 6, 6], "5": [63, 48, 48, 62, 3, 3, 62],
    "6": [30, 48, 48, 62, 51, 51, 30], "7": [63, 3, 6, 12, 24, 24, 24],
    "8": [30, 51, 51, 30, 51, 51, 30], "9": [30, 51, 51, 31, 3, 3, 30],
    # Punctuation used in workspace names, filtered headings, and counts.
    "-": [0, 0, 0, 30, 0, 0, 0],
    "–": [0, 0, 0, 63, 0, 0, 0],
    "—": [0, 0, 0, 63, 0, 0, 0],
    "·": [0, 0, 12, 12, 0, 0, 0],
    ".": [0, 0, 0, 0, 0, 12, 12],
    ",": [0, 0, 0, 0, 12, 12, 24],
    ":": [0, 12, 12, 0, 12, 12, 0],
    "/": [3, 6, 12, 12, 24, 48, 0],
    "&": [28, 54, 28, 59, 54, 54, 29],
    "+": [0, 12, 12, 63, 12, 12, 0],
    "#": [0, 27, 63, 27, 63, 27, 0],
    "!": [12, 12, 12, 12, 12, 0, 12],
    "?": [30, 51, 3, 14, 12, 0, 12],
    "(": [6, 12, 24, 24, 24, 12, 6],
    ")": [24, 12, 6, 6, 6, 12, 24],
    "'": [12, 12, 24, 0, 0, 0, 0],
    '"': [27, 27, 0, 0, 0, 0, 0],
    "“": [27, 27, 54, 0, 0, 0, 0],
    "”": [54, 27, 27, 0, 0, 0, 0],
    "_": [0, 0, 0, 0, 0, 0, 63],
    " ": [],
}

glyph_names = {
    " ": "space", "-": "hyphen", "–": "endash", "—": "emdash",
    "·": "periodcentered", ".": "period", ",": "comma", ":": "colon",
    "/": "slash", "&": "ampersand", "+": "plus", "#": "numbersign",
    "!": "exclam", "?": "question", "(": "parenleft", ")": "parenright",
    "'": "quotesingle", '"': "quotedbl", "“": "quotedblleft",
    "”": "quotedblright", "_": "underscore",
}
narrow = {"·", ".", ",", ":", "!", "'"}
medium = {"-", "(", ")", '"', "“", "”"}

font = FontBuilder(1000, isTTF=True)
names = {c: glyph_names.get(c, c) for c in rows}
font.setupGlyphOrder([".notdef"] + list(names.values()))
# Map both uppercase and lowercase ASCII letters to the bitmap display glyphs.
cmap = {ord(c): names[c] for c in rows}
for c in "ABCDEFGHIJKLMNOPQRSTUVWXYZ":
    cmap[ord(c.lower())] = names[c]
font.setupCharacterMap(cmap)

glyphs, metrics = {".notdef": TTGlyphPen(None).glyph()}, {".notdef": (700, 0)}
for char, bits in rows.items():
    pen = TTGlyphPen(None)
    min_x = 6
    for y, row in enumerate(reversed(bits)):
        for x in range(6):
            if row & (32 >> x):
                if x < min_x:
                    min_x = x
                for i, (a, b) in enumerate(((0, 0), (0, 1), (1, 1), (1, 0))):
                    point = ((x + a) * 100, (y + b) * 100)
                    (pen.lineTo if i else pen.moveTo)(point)
                pen.closePath()
    glyphs[names[char]] = pen.glyph()
    if char == " ":
        width, lsb = 400, 0
    elif char in narrow:
        width, lsb = 400, 100
    elif char in medium:
        width, lsb = 500, 100 if min_x > 0 else 0
    else:
        width, lsb = 700, 100 if char == "I" else 0
    metrics[names[char]] = (width, lsb)

font.setupGlyf(glyphs)
font.setupHorizontalMetrics(metrics)
font.setupHorizontalHeader(ascent=850, descent=-150)
font.setupNameTable({"familyName": "ProjEngine Pixel", "styleName": "Regular",
                     "psName": "ProjEnginePixel", "fullName": "ProjEngine Pixel"})
font.setupOS2(sTypoAscender=850, sTypoDescender=-150, usWinAscent=850, usWinDescent=150)
font.setupPost()
font.font.recalcTimestamp = False
font.font["head"].created = font.font["head"].modified = 3800000000
font.font.flavor = "woff"
font.save(Path(__file__).resolve().parents[2] / "internal/web/assets/pixel.woff")
