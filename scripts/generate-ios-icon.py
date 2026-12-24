from pathlib import Path
from PIL import Image, ImageDraw

ROOT = Path(__file__).resolve().parent.parent
OUT = ROOT / "ios" / "VapraReceiver" / "Resources" / "Assets.xcassets" / "AppIcon.appiconset" / "AppIcon-1024.png"


def lerp(a, b, t):
    return round(a + (b - a) * t)


im = Image.new("RGB", (1024, 1024))
pix = im.load()
for y in range(1024):
    t = y / 1023
    c0 = (9, 73, 52)
    c1 = (24, 153, 106)
    for x in range(1024):
        # gentle horizontal highlight gives depth without transparency
        k = min(1.0, max(0.0, (x / 1023) * 0.30 + t * 0.70))
        pix[x, y] = (lerp(c0[0], c1[0], k), lerp(c0[1], c1[1], k), lerp(c0[2], c1[2], k))

d = ImageDraw.Draw(im)
# soft inset ring
d.rounded_rectangle((58, 58, 966, 966), radius=210, outline=(215, 246, 232), width=10)
# two opposing file-transfer arrows
d.rounded_rectangle((190, 300, 760, 370), radius=35, fill=(246, 255, 250))
d.polygon([(700, 210), (880, 335), (700, 460)], fill=(246, 255, 250))
d.rounded_rectangle((264, 654, 834, 724), radius=35, fill=(246, 255, 250))
d.polygon([(324, 564), (144, 689), (324, 814)], fill=(246, 255, 250))
# small shared dots suggest LAN peers, not remote or cloud
d.ellipse((466, 100, 558, 192), fill=(173, 245, 208))
d.ellipse((466, 832, 558, 924), fill=(173, 245, 208))
OUT.parent.mkdir(parents=True, exist_ok=True)
im.save(OUT, "PNG", optimize=True)
print(str(OUT))
