# Cargo Arrival Tracker（航空货运落地追踪）

追踪航空货运提单（AWB）的落地状态：自动轮询多家航司货运站点，识别「已落地 / 分批到货」，
内置 Web 工作台（列表/详情/搜索/筛选/导入/导出），多人共用一张跟踪表。

## 功能

- **自动轮询**：跟踪表中的提单按前缀自动分配到对应航司适配器，定时批量查询；
- **落地判定**：按「实际到达 > 预计到达 > 计划到达」优先级解析到达时间，判定落地；
- **分批识别**：同一提单多班次/多批次到货时自动打「分批」标记；
- **企业微信推送**：落地/分批事件推送到企微群机器人（webhook 可配置多个群，防 SSRF 校验）；
- **Web 工作台**：内置列表/详情/搜索/筛选/导入/导出/通知设置，多人通过浏览器共用一张跟踪表；
- **Excel 导入导出**：上传 Excel/CSV 自动识别列导入，按当前筛选条件导出；
- **AWBHub 兜底**：航司站点查询失败时，可选走 awbhub.com 聚合站兜底（`AWBHUB_FALLBACK`）；
- **浏览器兜底查询**：验证码/风控类站点走内置无头浏览器（go-rod），支持人工接管验证。

## 技术栈

| 组件 | 选型 |
| --- | --- |
| 语言 | Go 1.26 |
| 浏览器自动化 | [go-rod/rod](https://github.com/go-rod/rod)（Chromium，无头/有头可配） |
| 存储 | SQLite（[modernc.org/sqlite](https://gitlab.com/cznic/sqlite)，纯 Go 无 CGO，单文件部署） |
| Excel | [xuri/excelize](https://github.com/xuri/excelize/v2)（xlsx 读写） |
| 前端 | 后端内嵌静态页（`internal/webui`），无独立前端构建 |
| 部署 | 单二进制；附 `deploy/Dockerfile` 与 Linux 部署文档 |

## 快速开始

```powershell
# 1. 安装依赖（本机需有 Chromium/Edge，无头浏览器查询用到）
go build ./...

# 2. 启动
$env:WORKBENCH_TOKEN = "换成一个足够长的随机串"   # 工作台令牌，建议设置
go run ./cmd/arrival-tracker

# 3. 打开 Web 工作台
# http://127.0.0.1:8771/
```

常用环境变量（全部可选，见 `internal/config/config.go`）：

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `APP_HOST` / `APP_PORT` | `0.0.0.0` / `8771` | 监听地址与端口 |
| `WORKBENCH_TOKEN` | 空 | 工作台访问令牌，建议必设 |
| `AIRLINES_FILE` | `config/airlines.json` | 航司适配器配置 |
| `DB_PATH` | `data/history.db` | SQLite 数据库路径 |
| `TRACKING_ENABLED` / `TRACKING_INTERVAL` | `true` / `30` | 自动轮询开关与间隔（秒） |
| `TRACKING_SKIP_PREFIXES` | 空 | 跳过轮询的航司前缀（逗号分隔，如 `112,784,999`） |
| `TRACKING_CONCURRENCY` | `2` | 轮询并发（1–8） |
| `PROXY_URL` | 直连 | 出站代理，兼容 `HTTPS_PROXY`/`HTTP_PROXY` |
| `BROWSER_HEADLESS` / `BROWSER_PATH` | `false` / 自动 | 无头模式与浏览器路径 |
| `AWBHUB_FALLBACK` | `true` | 航司失败后是否走 AWBHub 兜底 |
| `CORS_ORIGINS` | `*` | 允许的跨域来源 |
| `WECOM_ALLOWED_HOSTS` | `qyapi.weixin.qq.com` | 允许的企微 webhook 主机 |

配置示例见 `config/airlines.demo.json`（真实配置 `config/airlines.json` 含内网信息，不入库时请自行调整）。

## 支持的航司（20 个前缀）

| 前缀 | 航司 | 适配器 |
| --- | --- | --- |
| 014 | 加拿大航空货运 Air Canada Cargo | `aircanada`（网关 + 页面兜底） |
| 071 | 埃塞俄比亚航空货运 Ethiopian Cargo | `ethiopian`（服务端渲染页，URL 直带单号） |
| 079 | 菲律宾航空货运 Philippine Airlines Cargo | `pal`（WCF JSON） |
| 086 | 新西兰航空货运 Air New Zealand Cargo | `airnz`（页面自动化） |
| 098 | 印度航空货运 Air India Cargo | `icargo`（iCargo GraphQL） |
| 112 | 中国东方航空货运 China Eastern Cargo | `ceair`（页面 + 人工验证码） |
| 125 | IAG Cargo（英航/伊比利亚等） | `iagcargo`（公开 JSON） |
| 160 | 国泰货运 Cathay Cargo | `cathay`（站内接口 + 页面） |
| 180 | 大韩航空货运 Korean Air Cargo | `koreanair`（站内接口 + 页面兜底） |
| 205 | 全日空货运 ANA Cargo | `icargo`（iCargo GraphQL，与 098 共用） |
| 235 | 土耳其航空货运 Turkish Cargo | `turkish`（站内接口 + PerimeterX 人工验证） |
| 297 | 中华航空货运 China Airlines Cargo（iCargo 系） | `chinaairlines`（GraphQL） |
| 369 | 云途物流 YunExpress | `yunfreight`（JSON 接口） |
| 489 | Cargojet 货运航空 | `cargojet`（Oracle APEX） |
| 695 | 长荣航空货运 EVA Air Cargo | `evaair`（ASP.NET 会话） |
| 731 | 厦门航空货运 Xiamen Air Cargo | `xiamenair`（JSON + 时区换算） |
| 784 | 中国南方航空货运 China Southern Cargo | `csair`（页面 + 人工滑块） |
| 838 | 西捷货运 WestJet Cargo | `westjet`（WebForms） |
| 932 | 维珍大西洋货运 Virgin Atlantic Cargo | `virgin`（Angular 页面） |
| 999 | 中国国际货运航空 Air China Cargo | `airchina`（页面 + 人工验证码） |

> 航司站点会不时改版，适配器按真实页面解析；遇失败信息会写明原因，欢迎 PR 补充/修复适配器。

## 目录结构

```
├─ cmd/arrival-tracker/   入口
├─ internal/
│  ├─ adapters/           航司适配器（每个航司一个文件 + 单测）
│  ├─ api/  workbench/    HTTP 接口与工作台业务
│  ├─ webui/              内嵌 Web 工作台
│  ├─ store/              SQLite 存储
│  ├─ parser/  rules/     记录解析与落地/分批规则
│  ├─ jobs/               轮询与通知任务调度
│  ├─ excel/              Excel 导入导出
│  ├─ ocr/                验证码 OCR 辅助
│  └─ config/             环境变量配置
├─ config/                airlines.json（航司配置）
├─ deploy/                Dockerfile 与部署文档
├─ docs/                  部署/接口文档
├─ samples/               提单号导入示例
└─ tools/                 辅助脚本
```

## 开发与测试

```bash
go test ./...        # 单元测试（含各适配器解析回归）
go build ./...       # 编译检查
```

新增航司适配器：参考 `internal/adapters/` 中现有实现（推荐抄 `xiamenair.go` 或 `yunfreight.go` 这类 JSON 接口型），
在 `config/airlines.json` 增加前缀映射，并补对应 `_test.go`。

## 部署

- Linux：见 [`docs/Linux后端部署操作文档.md`](docs/Linux后端部署操作文档.md) 与 [`docs/Linux重新部署操作文档.md`](docs/Linux重新部署操作文档.md)；
- Docker：见 [`deploy/`](deploy/)（`docker build` 后以 `-e WORKBENCH_TOKEN=change-me` 启动）；
- 工作台接口说明：[`docs/工作台接口.md`](docs/工作台接口.md)。

## 免责声明

本项目仅查询公开发布的货运追踪信息，用于内部物流跟踪；请遵守各航司站点的使用条款，控制查询频率。
