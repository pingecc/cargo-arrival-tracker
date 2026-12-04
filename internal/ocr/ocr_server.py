#!/usr/bin/env python3
"""OCR 常驻子进程：stdin 逐行读图片 base64 → stdout 输出识别结果。
协议：一行 base64 进，一行文本出；错误输出 ERROR:xxx。
依赖：pip install ddddocr
"""
import sys, base64

import ddddocr

ocr = ddddocr.DdddOcr(show_ad=False)

for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    try:
        img = base64.b64decode(line)
        sys.stdout.write(ocr.classification(img).strip() + "\n")
    except Exception as e:  # noqa: BLE001
        sys.stdout.write("ERROR:" + str(e) + "\n")
    sys.stdout.flush()