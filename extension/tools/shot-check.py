"""截图版面体检：不需要人眼看，用像素统计确认关键区块确实渲染出来了。"""
import sys
from PIL import Image
import numpy as np

path = sys.argv[1]
image = Image.open(path).convert("RGB")
pixels = np.asarray(image)
height, width, _ = pixels.shape
print(f"尺寸 {width}x{height}")

def mean(box):
    left, top, right, bottom = box
    return pixels[top:bottom, left:right].reshape(-1, 3).mean(axis=0)

sidebar = mean((0, 0, 220, height))
content = mean((260, 200, width - 40, height - 40))
print("侧栏均值", sidebar.round(1), "（应偏深）")
print("内容区均值", content.round(1), "（应偏亮）")

# 蓝色主操作：像素里 R<100、B>150 的占比
blue = ((pixels[:, :, 2] > 150) & (pixels[:, :, 0] < 120)).mean() * 100
print(f"蓝色像素占比 {blue:.2f}%（主按钮/高亮）")

# 纯黑/纯白大面积（渲染失败的典型特征）
black = (pixels.sum(axis=2) < 30).mean() * 100
white = (pixels.sum(axis=2) > 750).mean() * 100
print(f"纯黑 {black:.2f}% / 纯白 {white:.2f}%")

# 横向扫描：找内容区里连续同色行（可能整块空白）
rows = pixels[:, 240:width - 40].reshape(height, -1, 3).mean(axis=(1, 2))
empty_rows = int((rows > 250).sum())
print(f"接近纯白的内容行 {empty_rows} 行 / 共 {height}")

ok = sidebar.mean() < 90 and content.mean() > 220 and blue > 0.05 and black < 5 and white < 75
print("结论：", "版面正常" if ok else "需要人工看一眼")