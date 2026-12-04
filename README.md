# 航司落地爬取（Go 版）

输入航空运单号（提单号），按 3 位航司代码自动匹配航司追踪网站，抓取并解析**落地时间**。

- 语言/运行时：Go 1.26+（当前用 1.27 构建），**单文件可执行，无 Python 依赖**
- HTTP：标准库 `net/http`（Go 1.22 路由模式）
- 解析：`goquery`（CSS 选择器）+ 规则驱动（`config/airlines.json`）
- 存储：SQLite（`modernc.org/sqlite`，纯 Go，免 CGO）
- Excel：`excelize/v2`（导入 xlsx / 导出带样式 xlsx）
- 浏览器：`go-rod/rod`（CDP 驱动本机 Chrome/Edge，仅国泰 160 与通用 `playwright` 适配器需要）
- 已内置 **13 家真实航司 + 1 家物流平台（共 14 条规则）**，含东航 112、南航 784、加航 014；另有 `888`/`777` 演示航司用于离线自检
- **前端**：内置**清关落地工作台 Web**（原生 HTML/CSS/JS，`go:embed` 打进二进制，无 npm、无构建步骤）；
  另有 **Chrome/Edge 插件**（`extension/`）作为浏览器端补充，两者共用同一个后端

> 原 Python 项目保持不动，本目录是独立实现；规则文件从原项目原样复制。

---

## 1. 快速开始

### 方式一：直接运行源码

```powershell
cd E:\关务系统\arrivaltracker
go run ./cmd/arrival-tracker
```

浏览器打开 <http://127.0.0.1:8771/> 就是**内置工作台**；同网段同事用 `http://<本机IP>:8771/`（默认监听 `0.0.0.0`）。
（**注意不是 Python 版的 8770**，两个版本可同时运行。）
页面已随二进制发布，**不需要 Node/npm，也不需要先构建前端**。

### 方式二：编译成单文件

```powershell
go build -ldflags "-s -w" -o arrival-tracker.exe ./cmd/arrival-tracker
.\arrival-tracker.exe
```

或双击 `start.bat`（自动编译并启动；页面已内置，无任何前端构建步骤）。

### 局域网访问（如 `http://192.168.10.220:8771/`）

后端默认监听 `0.0.0.0`，同网段的同事可以直接访问；如果只想本机使用，把监听地址改回 `127.0.0.1`：

```powershell
$env:APP_HOST = "0.0.0.0"   # 默认值；局域网访问
go run ./cmd/arrival-tracker
# 或：双击 start.bat（脚本会打印本机局域网地址）

# 只允许本机访问：
$env:APP_HOST = "127.0.0.1"
go run ./cmd/arrival-tracker
```

启动日志会列出全部可访问地址，例如：

```text
访问地址：
  http://127.0.0.1:8771/
  http://192.168.10.220:8771/
```

- Windows 防火墙如果拦截，放行 TCP 8771（管理员 PowerShell）：
  ```powershell
  New-NetFirewallRule -DisplayName "arrival-tracker-8771" -Direction Inbound -Protocol TCP -LocalPort 8771 -Action Allow
  ```
- 暴露到局域网时，建议设置 `WORKBENCH_TOKEN`，否则同网段任何人都能改跟踪数据：
  ```powershell
  $env:WORKBENCH_TOKEN = "换成一个足够长的随机串"
  ```
- 页面本身是同源的，不需要改 CORS；`http://<IP>:8771/` 打开就是工作台。

### 离线自检（不依赖外网）

```powershell
$env:AIRLINES_FILE = "config/airlines.demo.json"
.\arrival-tracker.exe
```

- `888-12345678`、`777-87654321`：正常返回航班与落地时间；
- 尾号 `9` 的运单（如 `888-12345679`）：模拟「无轨迹数据」；
- 尾号 `00` 的运单（如 `888-12345600`）：模拟「航司网站 502 故障」。

```powershell
curl.exe -X POST http://127.0.0.1:8771/api/query -H "Content-Type: application/json" -d '{\"awb\":\"888-12345678\"}'
```

---

## 2. 配置（环境变量）

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `APP_HOST` | `0.0.0.0` | 监听地址；默认局域网可访问。只允许本机访问时填 `127.0.0.1` |
| `APP_PORT` | `8771` | 监听端口 |
| `AIRLINES_FILE` | `config/airlines.json` | 航司规则文件（相对路径按项目根目录解析） |
| `DB_PATH` | `data/history.db` | SQLite 历史库路径 |
| `MAX_CONCURRENCY` | `4` | 批量查询并发数 |
| `FETCH_TIMEOUT` | `25` | 单次抓取超时（秒），整体兜底为 3 倍 |
| `PLAYWRIGHT_TIMEOUT` | `30` | 浏览器适配器超时（秒） |
| `HISTORY_LIMIT` | `200` | `/api/history` 的最大返回条数 |
| `BROWSER_HEADLESS` | `0` | 浏览器是否无头（`1`/`true` 开启；国泰建议保持有头） |
| `BROWSER_PATH` | 空 | Chrome/Edge 可执行文件路径（默认自动探测） |
| `PROXY_URL` | 空 | 全局代理覆盖（对所有浏览器适配器生效）；按航司单独配代理请改 `config/airlines.json` 里对应规则的 `request.proxy`（已为 014 加航、160 国泰配置，随项目部署，服务器无需额外设置） |
| `CATHAY_PROFILE_DIR` | `data/browser/cathay` | 国泰浏览器用户目录（保留 Cookie/指纹） |
| `OCR_PYTHON` | 自动 | 东航验证码识别用的 Python 解释器（默认 `python`/`python3`） |
| `OCR_SCRIPT` | 内嵌脚本 | 外置 OCR 脚本路径（默认用二进制内嵌的 ddddocr 胶水脚本） |
| `BASE_DIR` | 自动 | 项目根目录（默认：当前目录含 `config/airlines.json` 则用它，否则用可执行文件目录） |
| `CORS_ORIGINS` | `*` | 允许跨域调用接口的来源（逗号分隔，`*` 表示任意）；插件直接调接口需要它 |
| `TRACKING_ENABLED` | `1` | 是否启动跟踪提单的定时轮询；`0` 只保留手动刷新 |
| `TRACKING_INTERVAL` | `30` | 默认轮询间隔（分钟） |
| `TRACKING_CONCURRENCY` | `2` | 同时查询的提单数（1–8，**只能改环境变量**，需重启） |
| `TRACKING_BATCH_LIMIT` | `20` | 每轮最多领取的到期提单数 |
| `TRACKING_SCAN_SECONDS` | `30` | 调度器扫描「到期提单」的节拍（秒，5–600） |
| `TRACKING_BACKOFF_FACTOR` | `2` | 失败退避倍数（1 表示不退避） |
| `TRACKING_BACKOFF_MAX_MINUTES` | `360` | 退避封顶（分钟，5–1440） |
| `TRACKING_BACKOFF_MAX_FAILURES` | `4` | 参与退避放大的最大失败次数（0 表示不放大） |
| `TRACKING_NOTIFY_MAX_ATTEMPTS` | `3` | 通知最多发送次数（含首次，1–10） |
| `TRACKING_NOTIFY_RETRY_MINUTES` | `1` | 通知重试基础间隔（分钟），第 N 次重试等 N×该值 |
| `TRACKING_NOTIFY_INTERVAL_SECONDS` | `3` | 通知派发节拍（秒，1–300） |
| `TRACKING_NOTIFY_BATCH_LIMIT` | `10` | 每轮最多派发的通知条数 |
| `TRACKING_AUTO_STOP` | `1` | 自动停止后续跟踪：分批票每批都实际落地且已成功通知后停；非分批票拿到结果且实际落地后停（不要求通知） |
| `TRACKING_SKIP_PREFIXES` | 空 | 交给浏览器插件查询的运单前缀（逗号分隔）；后端不轮询这些票，`refresh` 也会跳过，插件查完回传 |
| `AWBHUB_FALLBACK` | `1` | 航司自己的适配器失败、或只返回「已到目的站 74 件」这类没有航班号/落地时间的降级结果时，自动用 **AWBHub 聚合站**再查一次；`0` 关闭 |
| `WORKBENCH_TOKEN` | 空 | 工作台接口 Bearer 令牌；空=内网不鉴权 |
| `CAPTURE_ENABLED` | `1` | 是否启用航司页面截图 |
| `CAPTURE_HEADLESS` | `1` | 截图浏览器默认无头 |
| `CAPTURE_TIMEOUT` | `45` | 单次截图超时（秒） |
| `CAPTURE_DIR` | `data/screenshots` | 截图文件目录 |
| `CAPTURE_MAX_HEIGHT` | `1200` | 截图只保留顶部多少像素（只留航司基本信息，不截详细轨迹）；`0`=保留完整长图 |
| `CAPTURE_EVIDENCE_FALLBACK` | `0` | 截图失败时是否用已取回的数据渲染一张快照；默认关（宁可没图，也不要假图） |
| `CAPTURE_PORTAL_FALLBACK` | `1` | 主站与 AWBHub 都截不到时，是否经 trackandtrace 门户跳到航司页面再截 |
| `CAPTURE_QUEUE_WAIT_SECONDS` | `90` | 截图串行执行，排在后面的票最多等多久（秒） |
| `WECOM_ALLOWED_HOSTS` | `qyapi.weixin.qq.com` | 允许的企微 webhook 主机（防 SSRF） |

## 3. 接口清单

所有接口返回 JSON（导出接口返回 xlsx 字节流）；响应头带 `X-Response-Time: <n>ms`。
出错时返回 `{"detail": "…"}`。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/` | **内置工作台 Web**（原生 HTML/CSS/JS，`go:embed`，无 npm） |
| GET | `/assets/*` | 工作台自带静态资源（无构建、无 hash，短缓存） |
| GET | `/api/health` | 健康检查 + 规则加载状态 |
| GET | `/api/ocr` | 东航验证码识别（ddddocr 子进程）探活与诊断 |
| GET | `/api/airlines` | 规则列表（含 `source_url`、`aliases`） |
| POST | `/api/airlines/reload` | 重载规则（改完 `airlines.json` 无需重启） |
| POST | `/api/query` | 单票查询 |
| POST | `/api/batch` | 批量查询（返回任务号，轮询取结果） |
| GET | `/api/batch/{job_id}` | 批量任务快照 |
| POST | `/api/import` | 上传 Excel/CSV，提取提单号 |
| GET | `/api/history` | 查询历史 |
| POST | `/api/export` | 导出 Excel |
| GET | `/api/workbench/summary` | 工作台总览（在跟/落地/分批/异常、轮询、截图、webhook 状态） |
| GET | `/api/workbench/shipments` | 跟踪列表（搜索/筛选/分页） |
| POST | `/api/workbench/shipments` | 批量新增跟踪 |
| GET/PATCH/DELETE | `/api/workbench/shipments/{awb}` | 详情/修改/删除跟踪 |
| POST | `/api/workbench/shipments/{awb}/refresh` | 立即刷新一条 |
| POST | `/api/workbench/shipments/{awb}/report` | **浏览器插件回传查询结果（记录 + 截图）** |
| GET/PUT | `/api/workbench/plugin-settings` | **插件运行参数（存后端）+ 接管航司名单（只读）** |
| GET/PUT | `/api/workbench/tracking-settings` | **轮询/通知策略（存后端，保存后立即生效）** |
| POST | `/api/workbench/tracking-settings/reset` | 轮询设置恢复为环境变量默认值 |
| POST | `/api/workbench/tracking-settings/apply-interval` | **按当前默认间隔重排全部提单**（历史数据收口） |
| GET | `/api/workbench/capture-settings` | **截图能力、兜底顺序与判定规则（设置页只读展示）** |
| POST | `/api/workbench/shipments/{awb}/notify` | **手动/再次发送企微通知（带最新截图）** |
| POST | `/api/workbench/refresh` | 立即刷新指定/全部启用 |
| POST | `/api/workbench/shipments/{awb}/screenshot` | 手动截取航司页面 |
| POST | `/api/workbench/shipments/{awb}/preview` | 预览企微消息 |
| GET/POST | `/api/workbench/webhooks` | webhook 列表/新增 |
| PATCH/DELETE | `/api/workbench/webhooks/{id}` | 修改/删除 webhook |
| POST | `/api/workbench/webhooks/{id}/test` | 发送测试消息 |
| GET | `/api/workbench/notifications` | 通知记录 |
| GET | `/api/workbench/screenshots/{id}` | 截图字节流 |
| GET | `/demo/track/{code}/{awb}` | 演示航司模拟页面（离线自检用，非业务接口） |

> 未知的 `/api/*` 一律返回 JSON 404（不会回退成 HTML）；未知的其他路径回退到页面，交给前端路由。
>
> `/api/workbench/*` 在设置 `WORKBENCH_TOKEN` 后需要 `Authorization: Bearer <token>`；原有查询接口不受影响。
> 工作台接口、数据口径、企微消息和截图配置详见 [docs/工作台接口.md](docs/工作台接口.md)。

### 3.1 健康检查

```powershell
curl.exe http://127.0.0.1:8771/api/health
```

```json
{"ok":true,"airlines":11,"error":null,"time":"2026-11-17 21:30:00"}
```

### 3.2 单票查询

```powershell
curl.exe -X POST http://127.0.0.1:8771/api/query ^
  -H "Content-Type: application/json" ^
  -d "{\"awb\":\"180-65710223\"}"
```

```json
[{
  "seq": null,
  "raw_input": "180-65710223",
  "awb": "180-65710223",
  "batch_label": null,
  "airline_code": "180",
  "airline_name": "大韩航空货运 Korean Air Cargo",
  "flight_no": "KE8314/KE0077",
  "origin": "HKG",
  "destination": "YYZ",
  "pieces": 41,
  "departure_time": "2026-11-11 17:24",
  "arrival_time": "2026-11-12 09:19",
  "arrival_kind": "实际",
  "status": "已通知收货人",
  "source_url": "https://cargo.koreanair.com/en/tracking",
  "fetched_at": "2026-11-17 21:30:00",
  "ok": true,
  "error": null,
  "duration_ms": 2380,
  "raw_excerpt": null
}]
```

字段含义：

| 字段 | 说明 |
| --- | --- |
| `awb` | 规范化后的运单号（`999-12345678`） |
| `batch_label` | 分批运单的趟次，如 `1/2`；未分批为 `null` |
| `flight_no` | 航班号，多程用 `/` 连接（如 `KE8314/KE0077`） |
| `pieces` | 该批次件数 |
| `departure_time` / `arrival_time` | 统一为 `YYYY-MM-DD HH:MM`（航司页面当地时间，不做时区换算） |
| `arrival_kind` | 落地时间来源：`实际` / `预计` / `计划`（优先级 实际 > 预计 > 计划） |
| `status` | 航司页面上的航班状态（已落地、运输中、延误等） |
| `source_url` | 数据来源页面，可点击打开 |
| `ok` / `error` | 是否成功 / 失败原因（未配置规则、页面无数据、超时等） |
| `raw_excerpt` | 失败时的页面文本摘要（排查用，前 500 字） |
| `milestones` | 全程里程碑（仅东航 112 / 南航 784 返回）：`time` / `station` / `flight` / `event` / `desc`；东航还带 `pieces` / `weight` |

**多程与分批口径**：起飞取该票**第一程**的起飞时间，落地取**最后一程**的目的站到达时间；
分批运单**每趟航班一行**，各自的航班号、件数、起降时间。

**落地时间口径（所有航司统一）**：优先 `实际`；航司还没给实际落地时，取 `预计`（再没有取 `计划`），
并如实写进 `arrival_kind`。工作台列表、详情、导出与企微通知都按这个口径展示，
所以「没实际落地」的票也会显示一个明确的预计落地时间，而不是空着。

> 站方数据只有已发生事件、或直接没有时间字段的航司（如 112 东航、784 南航、999 国航的
> `linkedList` 占位节点、014 加航的站点级降级接口），仍然拿不到预计时间——这类只会显示 `—`，
> 属于源数据缺失，不是解析问题。

**各航司的分批判定依据**（没有依据时按整票一行，不谎报分批）：

| 航司 | 分批依据 |
| --- | --- |
| 160 国泰 | 同一航段出现多条 `bookingStatuses` |
| 180 大韩 | 多个 `routeNo`，或同一航段出现多条航班段 |
| 297 华航 / 205 全日空 / 098 印航 | 站方拆分明细接口（`split_number` + `sub_splits`） |
| 695 长荣 / 932 维珍 | 多段都到达最终目的站（每段一批，中转段并入批次） |
| 999 国航 | `cargoDetails` 每行的件数（`number`/`weight`）分组 |
| 784 南航 | 结果表 Piece/Weight 列分组（「整票合计行」不单独成批） |
| 112 东航 | 详细状态表的件数/重量分组；运输节点件数合计小于整票件数时，补一条待运批次 |
| 014 加航 | 网关返回多段（站方结构未固化，待真实报文校准） |
| 079 / 086 / 125 / 235 / 489 / 731 / 369 | 暂不支持分批，固定整票一行 |

### 3.3 批量查询

```powershell
# 提交（自动去重、保序，单次上限 1000 条）
curl.exe -X POST http://127.0.0.1:8771/api/batch ^
  -H "Content-Type: application/json" ^
  -d "{\"awbs\":[\"888-12345678\",\"777-87654321\"]}"
# => {"job_id":"9f3c1d2a7b4e","total":2}

# 轮询
curl.exe http://127.0.0.1:8771/api/batch/9f3c1d2a7b4e
```

```json
{
  "job_id": "9f3c1d2a7b4e",
  "status": "done",
  "total": 2,
  "done": 2,
  "rows": 2,
  "created_at": "2026-11-17 21:30:00",
  "finished_at": "2026-11-17 21:30:08",
  "error": null,
  "results": [ ... ]
}
```

`status`：`running` / `done`（`results[].seq` 按「输入顺序 + 批次顺序」编号）。

### 3.4 导入 Excel / CSV

```powershell
curl.exe -X POST http://127.0.0.1:8771/api/import -F "file=@samples\提单号导入示例.xlsx"
```

```json
{"awbs":["888-12345678","777-87654321"],"count":2,"total_rows":7,"column":"提单号","skipped":[]}
```

- 支持 `.xlsx` / `.xlsm` / `.csv` / `.txt`（`.xls` 请先另存为 xlsx 或 CSV）
- 自动识别表头中含「提单号 / 运单号 / 单号 / AWB / MAWB」的列；无表头时取第 1 列里像运单号的值
- CSV 支持 UTF-8（含 BOM）与 GB18030/GBK；分隔符自动识别 `,` `;` `Tab`
- 上传上限 20MB，结果自动去重

### 3.5 查询历史

```powershell
curl.exe "http://127.0.0.1:8771/api/history?limit=20"
curl.exe "http://127.0.0.1:8771/api/history?limit=20&awb=888-12345678"
```

返回 `{"items":[…],"count":n}`，`items` 字段与 `results` 表列一致（多 `id`、`batch_id`）。

### 3.6 导出 Excel

```powershell
curl.exe -X POST http://127.0.0.1:8771/api/export ^
  -H "Content-Type: application/json" ^
  -d "{\"title\":\"落地时间\",\"results\":[{...}]}" -o arrival-times.xlsx
```

导出「落地时间」sheet（16 列、标题合并、表头配色、冻结窗格、自动筛选、来源超链接、
落地类型着色）+「查询说明」sheet。单次上限 10000 条。

---

## 4. 航司规则

规则全部在 `config/airlines.json`，**新增航司不需要改代码**（通用 `http` / `playwright` 适配器即可）。
修改后调用 `POST /api/airlines/reload` 生效。

```jsonc
{
  "airlines": [
    {
      "code": "888",                 // 3 位航司代码 = 运单号前缀
      "name": "演示航空",             // 展示名称
      "aliases": [],                 // 可选：其他前缀
      "enabled": true,               // false = 停用
      "adapter": "demo",             // demo/http/playwright/...（见下表）
      "source_url": "https://…",     // 结果里的「数据来源」
      "request": { "url": "…" },     // 抓取参数，支持 {awb}/{code}/{serial} 占位符
      "extract": {                   // 解析规则
        "type": "table",             // table | regex
        "table": {
          "row_selector": "#flight-table tbody tr",
          "take": "last",            // first | last | max_arrival
          "columns": { "arrival_time": "td:nth-child(5)" }
        }
      }
    }
  ]
}
```

内置适配器：

| adapter | 航司 | 方式 |
| --- | --- | --- |
| `cathay` | 160 国泰货运 | 浏览器（rod + 本机 Chrome/Edge） |
| `koreanair` | 180 大韩航空货运 | 纯 HTTP（Drupal 会话 + JSON 接口） |
| `chinaairlines` | 297 中华航空货运 | 纯 HTTP + GraphQL |
| `evaair` | 695 长荣航空货运 | 纯 HTTP（ASP.NET 会话） |
| `icargo` | 205 全日空 / 098 印度航空 | 纯 HTTP + GraphQL |
| `cargojet` | 489 Cargojet | 纯 HTTP（Oracle APEX 表单） |
| `xiamenair` | 731 厦门航空货运 | 纯 HTTP（含时区换算） |
| `iagcargo` | 125 IAG Cargo | 纯 HTTP（公开 JSON） |
| `westjet` | 838 西捷货运 | 纯 HTTP（服务端渲染页面） |
| `yunfreight` | 369 云途物流 | 纯 HTTP（JSON 接口） |
| `ceair` | 112 中国东方航空 | 纯 HTTP（GBK 表单）+ **ddddocr 验证码识别** |
| `csair` | 784 中国南方航空 | 纯 HTTP（滑块扫射 + WebForms 回传，单票 1~90s） |
| `http` | 通用 | 规则驱动，适合静态 HTML 的追踪页 |
| `playwright` | 通用 | 规则驱动，适合需要点击/等待的页面 |
| `demo` | 888/777 | 进程内模拟站点（离线自检） |

> `playwright` 适配器无需 Python/Node：用 rod 驱动本机浏览器执行 `request.steps`
> （`fill` / `click` / `press` / `select` / `wait_for` / `wait_ms` / `goto` / `check`）。

> **东航 112 的运行依赖**：验证码识别用 ddddocr（Python）。服务器需 `python3 -m pip install ddddocr`，
> 或用 `OCR_PYTHON` 指定解释器；未安装时该航司返回明确错误，其他航司不受影响。
> 识别失败会自动换图重试（规则里 `max_captcha_attempts`，默认 8）。
> **南航 784** 的滑块是暴力扫射，单票 1~90 秒，规则里用 `request.budget` 把整体预算放宽到 180 秒。
> 连续扫射可能被站点临时限流，稍后重试即可（服务已对同航司串行，避免自我竞争）。

> 规则里的 `request.budget`（秒）可覆盖该航司的整体超时预算（默认 `FETCH_TIMEOUT × 3`）。
> 东航/南航的查询结果额外带 `milestones` 字段（全程节点明细），其他航司没有该字段。

---

## 5. 目录结构

```
cmd/arrival-tracker/      启动入口（监听、日志、优雅关停）
internal/config/          环境变量配置
internal/awb/             运单号清洗与拆分
internal/timestr/         时间文本归一化（25+ 种格式）
internal/parser/          规则解析（regex / table）
internal/rules/           规则加载、校验、前缀匹配
internal/adapters/        16 个适配器 + 注册表（含东航 112 / 南航 784 / 加航 014）
internal/ocr/             东航验证码识别（内嵌 ddddocr 胶水脚本 + Python 子进程管理）
internal/query/           单票查询编排
internal/jobs/            批量任务（并发 + 快照）
internal/store/           SQLite 历史库（含旧库迁移）
internal/excel/           导入 / 导出
internal/tracktrace/      未配置前缀时的航司识别兜底
internal/demo/            演示航司模拟站点
internal/api/             HTTP 路由、处理函数与 CORS
internal/webui/           内置工作台 Web（原生 HTML/CSS/JS + go:embed）
internal/workbench/       工作台：跟踪表、定时轮询、企微通知 outbox、消息模板
internal/capture/         航司页面截图（rod、图片压缩、截图文件）
extension/                浏览器插件（MV3，后端客户端 + 局部浏览器补查，见 extension/README.md）
config/                   航司规则（与 Python 版一致，已并入东航/南航/加航）
deploy/                   systemd 单元 / Nginx 反代 / Dockerfile（含 ddddocr）
```

## 5.1 内置 Web 工作台

`internal/webui/` 是当前唯一的工作台前端，技术栈为**原生 HTML/CSS/JS**，
没有框架、没有打包器、没有 npm。静态文件通过 `go:embed` 打进 `arrival-tracker`
二进制，部署时只需要一个可执行文件。

- 访问：`http://<后端地址>:8771/`（根路径；hash 路由 `#/dashboard`、`#/query`、`#/notify`、`#/settings`）
- 能力：KPI、搜索/筛选/分页、跟踪详情抽屉、手工新增、Excel/CSV 导入预览、实时查询（单票/批量轮询）、
  企微 webhook 增删改测、通知记录、消息预览、连接令牌、后端状态、快捷键、20 秒自动刷新

  ![Web 工作台](internal/webui/docs/web-preview-dashboard.png)
- 连接：页面与接口同源，不需要填写服务器地址；后端设置了 `WORKBENCH_TOKEN` 时，首次打开会要求输入令牌，
  令牌保存在浏览器 `localStorage`
- 缓存：`/assets/*` 文件名不带 hash，因此服务端统一 `Cache-Control: no-cache`；升级二进制后刷新即可
- 目录：

  ```
  internal/webui/
  ├─ embed.go                 # go:embed + 静态资源路由/CSP/SPA 回退
  ├─ static/index.html        # 外壳 + 内联 SVG 图标
  ├─ static/assets/app.css    # 主题与布局
  ├─ static/assets/app.js     # 启动、路由、侧栏/顶栏、快捷键、自动刷新
  ├─ static/assets/core.js    # 状态、接口、Toast/横幅/确认框/右键菜单
  ├─ static/assets/dashboard.js
  ├─ static/assets/query.js
  ├─ static/assets/notify.js
  ├─ static/assets/settings.js
  ├─ static/assets/format.js  # 纯展示/解析函数
  └─ tests/format.test.mjs    # node --test（不用 npm）
  ```

- 验证：

  ```powershell
  go test ./internal/webui
  node --test internal/webui/tests/format.test.mjs
  # 浏览器冒烟：插件端到端（自带演示后端，不需要 puppeteer）
  node extension/tools/smoke.mjs
  ```

## 5.2 工作台后端行为

- 跟踪表 + 定时轮询：新提单立即检查一次，之后按该票的轮询间隔检查；
- **轮询参数可运行时调整**：「设置 → 轮询设置」可改开关、扫描节拍、默认间隔、每轮领取数、
  失败退避（倍数/封顶/放大次数）、通知重试（次数/间隔/派发节拍/每轮条数），
  保存后**立即生效、不需要重启**，配置存在 SQLite 的 `workbench_tracking_settings` 表；
  环境变量只作为「首次默认值」，页面上的「恢复默认」会把它们写回；
  唯一仍需改环境变量重启的是并发查询数 `TRACKING_CONCURRENCY`（要重建 worker 池）；
- 分批检测 + 通知 outbox：同指纹只入队一次，失败按策略重试（默认 3 次，第 N 次等 N 分钟）；
- 企微 markdown + 截图图片；截图失败回退航司来源链接；
- 截图只保留航司基本信息（`CAPTURE_MAX_HEIGHT`，默认 1200px），详细轨迹不截；
  需要更干净时可在规则里加 `trim_selectors` 直接隐藏轨迹区块；
- **只截查到了结果的页面**：空表单页/拦截页/航司拒绝（如大韩 ESC401）判失败不落盘；
  判定要求页面里有航班号/件数/时间/日期这类真实数据（只有「运单号/航班」这些字不算，
  聚合站没数据时跳回的查询页就是这种）；
  主站没结果时依次兜底：规则的 `fallback_url` → **AWBHub 聚合站** →
  **trackandtrace 门户跳转**（打开门户 → 点航司入口 → 截航司结果页），消息里会标注来源；
- 截图失败不再自己生成「来源数据快照」（要旧行为设 `CAPTURE_EVIDENCE_FALLBACK=1`），
  通知最后一行改为航司来源链接；兜底顺序与判定规则在「设置」页可见；
- 截图能力：首批精配 160/180/695/014，其余自动尝试（失败不阻塞通知）。

完整接口、配置和截图矩阵见 [docs/工作台接口.md](docs/工作台接口.md)。

## 6. 测试

```powershell
go vet ./...
go test ./...                                  # 后端（含 internal/webui 的嵌入/路由测试）
node --test internal/webui/tests/format.test.mjs  # Web 工作台的纯函数（Node 内置 test，不用 npm）
cd extension; node --test                      # 插件：共享库/适配器解析/面板纯函数
```

覆盖：运单号清洗、时间归一化（11 种格式 + 纯时间 + 无年份 + 无法识别）、表格/正则解析、
规则加载与校验、各适配器的解析夹具（含分批、时区、状态映射、东航/南航里程碑与模7校验）、
SQLite 迁移与读写、Excel 导入导出、track-trace 解析、以及全部 HTTP 接口（含演示航司端到端）。

真实航司联调（需外网，人工抽验）：

| 运单号 | 航司 | 实测结果 |
| --- | --- | --- |
| `160-19553936` | 国泰（浏览器） | ✅ `CX357/CX888` NKG→YVR，实际落地 2026-11-11 21:25，已交付 |
| `180-65710223` | 大韩航空 | ✅ `KE0314/KE8283` HKG→YYZ，实际落地，已交付 |
| `205-33910413` | 全日空（iCargo） | ✅ `NH0924/NH0116` CAN→YVR，28 件，已交付 |
| `297-12345675` | 中华航空（iCargo） | ✅ 接口已通（样本运单无时间，返回「待运输」） |
| `695-57162420` | 长荣航空 | ✅ `BR6536/BR0658` HKG→YYZ，实际落地 2026-11-14 17:18 |
| `731-90271941` | 厦门航空 | ✅ `MF805` XMN→YVR，北京时间已换算温哥华 2026-11-11 16:54 |
| `838-30387674` | 西捷货运 | ✅ `WE503/WS081/WS620` ICN→YYZ，实际落地 |
| `489-12345675` | Cargojet | ✅ APEX 会话/提交链路正常（该样本号被站点判为无效运单） |
| `369-12345675` | 云途物流 | ✅ 接口正常（该样本号无轨迹） |
| `125-12345675` | IAG Cargo | ⚠️ 本机 DNS 无法解析 `api.tracking.iagcargo.com`（环境问题，解析逻辑已用夹具覆盖） |
| `098` | 印度航空 | 与 205/297 共用 iCargo 适配器（已实测通过），待真实运单验收 |
| `784-12345675` | 南方航空 | ✅ 滑块扫射/回传/解析全链路跑通（样本号站点无轨迹 → 「未查询到运单」；单票 5~80s 视命中位置） |
| `112-95642621` | 东方航空 | ✅ `CK621` 重庆→多伦多，实际落地 2026-11-16 04:50，已交付 07:50，返回 8 条里程碑（ddddocr 识别验证码） |

> **东航 112 的 OCR 依赖**：`python3 -m pip install ddddocr`（或 `OCR_PYTHON=/path/to/python`）。
> 可用 `GET /api/ocr` 查看子进程状态（`alive` / `error`）。

## 7. 部署

**Web 版只部署一个 Go 二进制**，页面已内嵌，不需要 Node/npm 或任何前端产物。
**Debian / Ubuntu 部署请看 [docs/Linux后端部署操作文档.md](docs/Linux后端部署操作文档.md)**
（装依赖 → 放二进制 → systemd 常驻 → 局域网直接访问 `:8771`，**不需要 Nginx**）；
需要 Nginx/TLS、Docker 或其它发行版时见 [docs/Web版部署.md](docs/Web版部署.md)。

### 7.1 打包成可直接上传的压缩包（推荐）

```powershell
# 交叉编译
$env:CGO_ENABLED="0"; $env:GOOS="linux"; $env:GOARCH="amd64"
New-Item -ItemType Directory -Force dist | Out-Null
go build -trimpath -ldflags "-s -w" -o dist/arrival-tracker-linux-amd64 ./cmd/arrival-tracker

# 打成压缩包（二进制 + 规则 + systemd 单元 + env 样例 + 文档）
New-Item -ItemType Directory -Force dist/pkg/arrival-tracker/config, dist/pkg/arrival-tracker/deploy | Out-Null
Copy-Item dist/arrival-tracker-linux-amd64 dist/pkg/arrival-tracker/arrival-tracker
Copy-Item config/airlines.json            dist/pkg/arrival-tracker/config/
Copy-Item deploy/arrival-tracker.service  dist/pkg/arrival-tracker/deploy/
Copy-Item deploy/env.example              dist/pkg/arrival-tracker/deploy/
Copy-Item docs/Linux后端部署操作文档.md      dist/pkg/arrival-tracker/DEPLOY.md
tar -czf dist/arrival-tracker-linux-amd64.tar.gz -C dist/pkg arrival-tracker
```

服务器上只需要三步（完整命令见部署文档 §0）：

```bash
sudo tar -xzf /tmp/arrival-tracker-linux-amd64.tar.gz -C /opt
sudo cp /opt/arrival-tracker/deploy/env.example /etc/arrival-tracker/env    # 改令牌
sudo systemctl enable --now arrival-tracker
```

### 7.2 其它说明

- **systemd**：`deploy/arrival-tracker.service`（`User=arrival` + `EnvironmentFile=-/etc/arrival-tracker/env`），
  配置样例见 `deploy/env.example`；东航 112 需要 `python3 -m pip install ddddocr`，
  可用 `OCR_PYTHON` 指定解释器。
- **Nginx 反代**（可选，内网直连 8771 时可不用）：`deploy/nginx-arrival-tracker.conf`
  （上游 8771；`proxy_read_timeout` 已放宽到 300 秒）。
- **Docker**：`docker build -f deploy/Dockerfile -t arrivaltracker .`（镜像已含 Python + ddddocr，
  东航开箱可用；国泰 160 需另装 chromium 或禁用该规则）。
- **Ubuntu 装浏览器**：`apt install chromium` 会失败（已改 snap 包），请装 `google-chrome-stable`，
  详见部署文档 §2.1。

> 只有东航 112 依赖 Python；其余航司（含南航 784）纯 Go 即可运行。

## 8. 与 Python 版的差异

| 项 | Python 版 | Go 版 |
| --- | --- | --- |
| 端口 | 8770 | **8771**（可用 `APP_PORT` 改） |
| 前端 | FastAPI 模板 + `/static` | **内置工作台 Web**（`internal/webui/`，原生 HTML/CSS/JS + `go:embed`，无 npm）；浏览器插件在 `extension/` |
| 演示航司数据 | Python MT 随机 | 自实现哈希种子：同一运单稳定，但**具体航班号与 Python 版不同** |
| 浏览器 | Playwright | rod（CDP，直接用本机 Chrome/Edge，无需下载 driver） |
| 时间格式串 | Python `strptime` | 固定布局表 + `%Y%m%d%H%M` 等常见写法（配置里仍支持 `%Y-%m-%d` 风格） |
| iCargo 会话 | httpx 隐式 Cookie 罐 | 显式 Cookie 罐（匿名登录下发会话 Cookie，丢失会报 `notloggedIn`） |
| 请求体校验失败 | FastAPI 422 | 400 + `{"detail": …}` |
| 部署 | 需要 Python 3.10+ | 单文件可执行；**仅东航 112 需要 Python + ddddocr**（其他航司零依赖） |
| 航司范围 | 11 家 + 1 平台 | 13 家 + 1 平台（并入东航 112、南航 784、加航 014） |
| 里程碑明细 | 无 | 东航/南航额外返回 `milestones`（其余字段与其他航司一致；该字段不入历史库） |
| `data/history.db` | — | 表结构与列完全兼容；可用 `DB_PATH` 指向旧库直接读历史 |

---

## 9. 浏览器插件（`extension/`）

服务器版有少部分站点查不到、截图偶尔失败（服务器 IP 被风控 / 无头浏览器被识别）。
`extension/` 是一个 **Chrome / Edge 扩展**，作为后端的浏览器端补充：

- 跟踪表、分批、落地判定、企微推送、导出仍以后端为准，同事看到的是同一张表；
- 后端查不到 / 不稳的航司（验证码、滑块、风控），在工作台列表每行点「插件查询」，
  插件在真实浏览器里查一次并把结果与截图回传后端，走同一套入库与通知链路；
- 插件不需要配置「哪些航司归它」：按行触发，后端 `TRACKING_SKIP_PREFIXES` 仅用于让后端跳过自动轮询；
- 两边都带 **AWBHub 兜底**：航司自己的适配器失败后，自动用 `https://awbhub.com` 聚合页再查一次
  （后端 `AWBHUB_FALLBACK` 控制，插件默认开启），成功后来源地址会写成 AWBHub 的链接；
- **014 加航**额外多一层：原适配器失败后，先经 `trackandtrace.com` 门户跳到加航官方追踪页
  （门户链接自带 `?awbnb=`，页面会自动查询），仍失败才走 AWBHub。配置在 `config/airlines.json`
  的 `014.request.fallback_adapter=aircanada_portal` / `portal_url`，去掉即关闭；
- 回传接口：`POST /api/workbench/shipments/{awb}/report`。

完整安装、配置与排错见 **[extension/README.md](extension/README.md)**。