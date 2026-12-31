# arrival-tracker

航空货运提单落地追踪工具。服务按提单前缀定时查询航司，记录落地时间和分批到货，提供 Web 工作台和企业微信通知。

本项目是一份 FDE（Forward Deployed Engineer）案例作品，涵盖航司数据接入、落地/分批判定、工作台和部署运维。

后端用 Go 编写，网页通过 `go:embed` 打进二进制，数据存在 SQLite，不需要单独部署前端。

## 运行

需要 Go 1.26。航司浏览器查询需要本机有 Chrome/Chromium，东航的验证码识别需要 `ddddocr`。

```powershell
# 工作台令牌。不设置也可以启动，但任何能访问端口的人都能改数据
$env:WORKBENCH_TOKEN = "换成一个足够长的随机串"
go run ./cmd/arrival-tracker
```

启动后打开 <http://127.0.0.1:8771/>。

常用环境变量：

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| `APP_HOST` / `APP_PORT` | `0.0.0.0` / `8771` | 监听地址和端口 |
| `WORKBENCH_TOKEN` | 空 | 工作台访问令牌，留空时不鉴权 |
| `AIRLINES_FILE` | `config/airlines.json` | 航司配置 |
| `DB_PATH` | `data/history.db` | SQLite 路径 |
| `TRACKING_ENABLED` / `TRACKING_INTERVAL` | `true` / `30` | 定时轮询开关、间隔（分钟） |
| `TRACKING_CONCURRENCY` | `2` | 同时查询的提单数，范围 1–8 |
| `TRACKING_SKIP_PREFIXES` | 空 | 不参与后端轮询的航司前缀，逗号分隔 |
| `PROXY_URL` | 空 | 出站代理，也兼容 `HTTPS_PROXY` / `HTTP_PROXY` |
| `AWBHUB_FALLBACK` | `true` | 航司站点查询失败后，用 AWBHub 兜底 |

其余配置和接口见 [工作台接口与配置](docs/工作台接口.md)。

## 支持的航司

| 前缀 | 航司 | 适配器 |
| --- | --- | --- |
| 014 | 加拿大航空货运 Air Canada Cargo | `aircanada` |
| 071 | 埃塞俄比亚航空货运 Ethiopian Cargo | `ethiopian` |
| 079 | 菲律宾航空货运 Philippine Airlines Cargo | `pal` |
| 086 | 新西兰航空货运 Air New Zealand Cargo | `airnz` |
| 098 | 印度航空货运 Air India Cargo | `icargo` |
| 112 | 中国东方航空货运 China Eastern Cargo | `ceair` |
| 125 | IAG Cargo | `iagcargo` |
| 160 | 国泰货运 Cathay Cargo | `cathay` |
| 180 | 大韩航空货运 Korean Air Cargo | `koreanair` |
| 205 | 全日空货运 ANA Cargo | `icargo` |
| 235 | 土耳其航空货运 Turkish Cargo | `turkish` |
| 297 | 中华航空货运 China Airlines Cargo | `chinaairlines` |
| 369 | 云途物流 YunExpress | `yunfreight` |
| 489 | Cargojet | `cargojet` |
| 695 | 长荣航空货运 EVA Air Cargo | `evaair` |
| 731 | 厦门航空货运 Xiamen Air Cargo | `xiamenair` |
| 784 | 中国南方航空货运 China Southern Cargo | `csair` |
| 838 | 西捷货运 WestJet Cargo | `westjet` |
| 932 | 维珍大西洋货运 Virgin Atlantic Cargo | `virgin` |
| 999 | 中国国际货运航空 Air China Cargo | `airchina` |

航司站点改版后，对应适配器可能失效。适配器和解析测试都在 `internal/adapters/`。

## 部署

Linux 首次安装、依赖和常用运维命令见 [Linux 部署与更新](docs/Linux部署.md)。日常更新在仓库根目录运行：

```powershell
deploy.bat
```

部署模板放在 [docs/deploy](docs/deploy/)：`Dockerfile`、systemd 单元、环境变量示例和 Nginx 配置。

## 开发

```powershell
go test ./...
go build ./...
```

新增航司时，在 `internal/adapters/` 实现适配器并补解析测试，再到 `config/airlines.json` 注册前缀。
