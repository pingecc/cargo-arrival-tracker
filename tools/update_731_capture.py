# -*- coding: utf-8 -*-
import json
import sys

sys.stdout.reconfigure(encoding="utf-8")
path = r"E:\关务系统\arrivaltracker\config\airlines.json"
cfg = json.load(open(path, encoding="utf-8"))
for a in cfg["airlines"]:
    if a["code"] == "731":
        a["capture"]["steps"] = [
            {
                "action": "eval",
                "value": (
                    "searchGoodsTrack('{code}{serial}','XMN','YVR');"
                ),
            },
            {"action": "wait_for", "selector": "#tabGrid tr"},
        ]
        print("steps updated:", len(a["capture"]["steps"]))
json.dump(cfg, open(path, "w", encoding="utf-8"), ensure_ascii=False, indent=2)
