# Web 版部署（清关落地工作台）

> 目标：把 **Web 工作台 + 后端接口** 部署到一台内网服务器，同事用浏览器打开 `http://<服务器IP>:8771/`。
> 不需要 Node/npm，不需要构建前端；页面已经通过 `go:embed` 打进 Go 二进制。
>
> **Debian / Ubuntu 且不需要 Nginx/TLS 时，直接看 [Linux后端部署操作文档](Linux后端部署操作文档.md)**
> （更短，含 §0 一键照抄的上传与安装命令）。
> 本文档保留给：需要 Nginx/HTTPS、用 Docker、或其它发行版（RHEL/CentOS 等）的场景。

## 1. 部署形态

只有**一个进程**：

```text
arrival-tracker（Linux 二进制）
├── 内置 Web 工作台：GET /
├── 内置静态资源：  GET /assets/*
├── 工作台接口：    /api/workbench/*
└── 查询接口：      /api/query、/api/batch、/api/import ...
```

- 页面与接口同源，浏览器直接访问服务器地址即可。
- 页面只有一个：内置工作台（`go:embed`），没有可选的前端构建产物目录。

推荐两种方式：

| 方式 | 适用 | 访问 |
| --- | --- | --- |
| A. 直接监听 8771 | 内网、最省事 | `http://<服务器IP>:8771/` |
| B. Nginx 反代 80/443 | 有域名 / 要 HTTPS / 统一入口 | `http://<域名>/` 或 `https://<域名>/` |
| C. Docker | 服务器已装 Docker | `http://<服务器IP>:8771/` |

---

## 2. 方式 A：单二进制 + systemd（推荐）

### 2.1 准备二进制

直接用开发方编译好的产物即可（纯 Go、静态链接，不依赖服务器上的 glibc 版本）：

- 发布包：`dist/arrival-tracker-linux-amd64.tar.gz`（含二进制 + 规则 + systemd 单元 + env 样例 + 文档）
- 裸二进制：`dist/arrival-tracker-linux-amd64`

> 本文档只讲部署，不涉及编译。需要自己构建（含交叉编译、打包）时看
> [README 第 7.1 节](../README.md)。

### 2.2 上传文件

只需要三个文件：

- `arrival-tracker-linux-amd64`（重命名为 `arrival-tracker`）
- `config/airlines.json`
- `deploy/arrival-tracker.service`（systemd 模板）

> 也可以直接上传打包好的 `dist/arrival-tracker-linux-amd64.tar.gz`（含二进制 + 规则 + systemd 单元 +
> `deploy/env.example` + 部署文档），解包即 `/opt/arrival-tracker/`，见
> [Linux后端部署操作文档](Linux后端部署操作文档.md) §0。

```powershell
scp dist/arrival-tracker-linux-amd64 user@SERVER_IP:/tmp/arrival-tracker
scp config/airlines.json             user@SERVER_IP:/tmp/airlines.json
scp deploy/arrival-tracker.service   user@SERVER_IP:/tmp/arrival-tracker.service
```

> 把 `SERVER_IP` 换成服务器地址；`user` 换成有 sudo 权限的登录账号。

### 2.3 服务器落位

```bash
# 专用运行账号（也可以继续用 www-data，届时把 service 和 chown 里的 arrival 换掉）
sudo useradd --system --home /opt/arrival-tracker --shell /usr/sbin/nologin arrival 2>/dev/null || true
sudo mkdir -p /opt/arrival-tracker/config /opt/arrival-tracker/data
sudo mv /tmp/arrival-tracker /opt/arrival-tracker/arrival-tracker
sudo mv /tmp/airlines.json   /opt/arrival-tracker/config/airlines.json
sudo chmod +x /opt/arrival-tracker/arrival-tracker
sudo chown -R arrival:arrival /opt/arrival-tracker
```

> 非 Debian/Ubuntu（如 CentOS/RHEL）没有 `www-data` 用户：把 service 里的 `User/Group` 改成实际运行账号（如 `nginx`），并同步 `chown`。

目录最终是：

```text
/opt/arrival-tracker/
├── arrival-tracker
├── config/airlines.json
└── data/                    # 启动后生成 history.db / screenshots / browser
```

> 如果 Windows 上已有 `data/history.db` 想延续，可以一并上传；`data/browser/` 是 Windows 的浏览器 profile，**不要传**。

### 2.4 安装 systemd 服务

仓库自带模板 [deploy/arrival-tracker.service](../deploy/arrival-tracker.service)：`User=arrival`、
配置走 `EnvironmentFile=-/etc/arrival-tracker/env`。先把样例复制过去：

```bash
sudo mkdir -p /etc/arrival-tracker
sudo cp deploy/env.example /etc/arrival-tracker/env      # 没有仓库时手写，内容见下
sudo chmod 600 /etc/arrival-tracker/env
sudo editor /etc/arrival-tracker/env                     # 至少改 WORKBENCH_TOKEN
```

`/etc/arrival-tracker/env` 的关键内容：

```ini
APP_HOST=0.0.0.0
APP_PORT=8771
BASE_DIR=/opt/arrival-tracker
WORKBENCH_TOKEN=change-me-to-a-long-random-string   # 生产务必改；网页设置页填同一个值
TRACKING_CONCURRENCY=2
CAPTURE_ENABLED=1
CAPTURE_HEADLESS=1
CAPTURE_TIMEOUT=45
# PROXY_URL=http://<代理IP>:7890
# OCR_PYTHON=/usr/bin/python3
```

> 定时轮询的间隔/节拍/退避/通知重试等参数，首次启动后以**网页设置页**为准（存 SQLite），
> 改环境变量不再生效；完整说明见 [Linux后端部署操作文档](Linux后端部署操作文档.md) §6。

安装：

```bash
sudo cp deploy/arrival-tracker.service /etc/systemd/system/arrival-tracker.service
sudo systemctl daemon-reload
sudo systemctl enable --now arrival-tracker
sudo systemctl status arrival-tracker --no-pager
```

日志：

```bash
journalctl -u arrival-tracker -f
journalctl -u arrival-tracker --since "10 min ago"
```

### 2.5 防火墙放行

```bash
# ufw（Debian/Ubuntu）
sudo ufw allow from 192.168.0.0/16 to any port 8771 proto tcp

# 或 firewalld（CentOS/RHEL/Rocky）
sudo firewall-cmd --permanent --add-rich-rule='rule family=ipv4 source address=192.168.0.0/16 port port=8771 protocol=tcp accept'
sudo firewall-cmd --reload
```

只想本机/容器访问时，不要放行 8771，改用 Nginx（见方式 B）。

### 2.6 验证

服务器本机：

```bash
curl -s http://127.0.0.1:8771/api/health
# {"ok":true,"airlines":20,"error":null,"time":"..."}   ← 条数以你的规则文件为准

curl -s -o /dev/null -w "%{http_code}\n" http://127.0.0.1:8771/     # 200
curl -s -o /dev/null -w "%{http_code}\n" http://127.0.0.1:8771/assets/app.js
```

同事电脑：

```text
http://<服务器IP>:8771/
```

首次打开如果设置了 `WORKBENCH_TOKEN`，会先显示「连接后端」页，输入令牌后进入工作台；令牌保存在该浏览器的 `localStorage`。

---

## 3. 方式 B：Nginx 反代（域名 / HTTPS）

适合已有域名、或不想让 8771 直接暴露。

1. systemd 只监听本机：

   ```bash
   sudo mkdir -p /etc/systemd/system/arrival-tracker.service.d
   printf '[Service]\nEnvironment=APP_HOST=127.0.0.1\n' | \
     sudo tee /etc/systemd/system/arrival-tracker.service.d/bind-local.conf >/dev/null
   sudo systemctl daemon-reload
   sudo systemctl restart arrival-tracker
   ```

2. 安装 Nginx 站点（仓库模板 [deploy/nginx-arrival-tracker.conf](../deploy/nginx-arrival-tracker.conf)）：

   ```nginx
   server {
       listen 80;
       server_name tracker.example.com;

       client_max_body_size 25m;

       location / {
           proxy_pass http://127.0.0.1:8771;
           proxy_http_version 1.1;
           proxy_set_header Connection "";
           proxy_set_header Host $host;
           proxy_set_header X-Real-IP $remote_addr;
           proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;

           # 批量查询/截图可能较慢，别调小
           proxy_connect_timeout 10s;
           proxy_send_timeout 300s;
           proxy_read_timeout 300s;
       }
   }
   ```

   ```bash
   # 开发机
   scp deploy/nginx-arrival-tracker.conf user@SERVER_IP:/tmp/

   # 服务器
   sudo cp /tmp/nginx-arrival-tracker.conf /etc/nginx/conf.d/arrival-tracker.conf
   sudo editor /etc/nginx/conf.d/arrival-tracker.conf   # 改 server_name
   sudo nginx -t && sudo systemctl reload nginx
   ```

3. HTTPS（可选）：

   ```bash
   sudo apt install -y certbot python3-certbot-nginx
   sudo certbot --nginx -d tracker.example.com
   ```

4. 验证：`http://tracker.example.com/` 或 `https://tracker.example.com/`。

> Nginx 只负责转发，不托管前端文件；页面和 `/assets/*` 仍然来自 Go 二进制。
> 工作台按根路径设计，请用独立域名/端口或 `location /` 反代，不要挂到 `/tracker/` 这类子路径。

---

## 4. 方式 C：Docker

服务器已装 Docker 时最省事。镜像里已包含 Go 二进制、内置工作台和 ddddocr：

```bash
# 在项目根目录构建
docker build -f deploy/Dockerfile -t arrival-tracker:latest .

docker run -d \
  --name arrival-tracker \
  --restart unless-stopped \
  -p 8771:8771 \
  -v /opt/arrival-tracker/data:/app/data \
  -e WORKBENCH_TOKEN='change-me-to-a-long-random-string' \
  arrival-tracker:latest
```

验证：

```bash
curl -s http://127.0.0.1:8771/api/health
curl -s -o /dev/null -w "%{http_code}\n" http://127.0.0.1:8771/
```

说明：

- Dockerfile 已设置 `APP_HOST=0.0.0.0`，容器内监听 8771。
- 工作台是内置的，不需要额外挂载任何前端产物。
- 镜像默认没有 Chromium；需要浏览器类航司/截图时，基于镜像追加安装，或把 `CAPTURE_ENABLED=0` 并接受截图能力关闭。
- 修改 `config/airlines.json` 后需要重建镜像，或把配置目录挂载进容器。

---

## 5. 可选依赖（按需安装）

只查纯 HTTP 航司时，不装也能用；以下两家/截图需要：

```bash
# Chromium + 中文字体：国泰 160、加航 014、土航 235、国航 999、新西兰 086、以及工作台截图
sudo apt update
sudo apt install -y fonts-noto-cjk
# Debian：仓库里就是真包
sudo apt install -y chromium
# Ubuntu：chromium 已改成 snap 包，apt 装不了，改用 Google Chrome（程序会自动识别）
#   wget -qO- https://dl.google.com/linux/linux_signing_key.pub | sudo gpg --dearmor -o /usr/share/keyrings/google-chrome.gpg
#   echo "deb [arch=amd64 signed-by=/usr/share/keyrings/google-chrome.gpg] https://dl.google.com/linux/chrome/deb/ stable main" | sudo tee /etc/apt/sources.list.d/google-chrome.list
#   sudo apt update && sudo apt install -y google-chrome-stable
# 细节见 [Linux后端部署操作文档](Linux后端部署操作文档.md) 的 §2.1

# 东航 112 / 国航 999 的验证码识别
sudo apt install -y python3 python3-pip
sudo python3 -m pip install --break-system-packages ddddocr
```

systemd 里建议加：

```ini
Environment=BROWSER_HEADLESS=1
# 如 python3 不在 PATH：
# Environment=OCR_PYTHON=/usr/bin/python3
```

不装 Chromium 时，截图/浏览器航司会失败但不影响其他航司；也可以显式关闭：

```ini
Environment=CAPTURE_ENABLED=0
```

代理（如果服务器访问航司网站需要）：

```ini
Environment=HTTP_PROXY=http://<代理IP>:7890
Environment=HTTPS_PROXY=http://<代理IP>:7890
Environment=NO_PROXY=localhost,127.0.0.1,192.168.0.0/16
```

> 浏览器类航司的代理还要看 `config/airlines.json` 里的 `request.proxy`，详见 [Linux后端部署操作文档](Linux后端部署操作文档.md) 的代理章节。

时区：

```bash
sudo timedatectl set-timezone Asia/Shanghai
```

---

## 6. 升级

```bash
# 把新二进制传到服务器（dist/arrival-tracker-linux-amd64 或发布包里的）
scp dist/arrival-tracker-linux-amd64 user@SERVER_IP:/tmp/arrival-tracker

# 服务器
sudo systemctl stop arrival-tracker
sudo mv /tmp/arrival-tracker /opt/arrival-tracker/arrival-tracker
sudo chmod +x /opt/arrival-tracker/arrival-tracker
sudo chown arrival:arrival /opt/arrival-tracker/arrival-tracker
sudo systemctl start arrival-tracker
curl -s http://127.0.0.1:8771/api/health
```

- 工作台页面在二进制里，替换二进制即完成前端升级，不需要清缓存或重新构建任何前端。
- `data/`（SQLite、截图、浏览器 profile）保留不动；数据库结构向后兼容。

---

## 7. 备份

```bash
sudo tar czf /backup/arrival-tracker-$(date +%F).tgz \
  -C /opt/arrival-tracker \
  data/history.db data/screenshots config/
```

- `data/browser/` 是航司风控养出来的 profile，建议一起备份，丢了要重新养。
- 只备份 `history.db` 时，通知/截图记录可能不完整。

---

## 8. 安全建议

- **一定设置 `WORKBENCH_TOKEN`**：它保护 `/api/workbench/*`（列表、详情、删除、批量清除、导出、webhook、截图）。
- `/api/query`、`/api/batch`、`/api/import` 是查询接口，不走工作台令牌；不要把 8771 直接裸露到公网。
- 公网/办公网大范围访问：用 Nginx + HTTPS，并在防火墙上限制来源网段。
- 令牌只保存在浏览器 `localStorage`；换电脑/换浏览器需要重新输入。
- 不要把 `data/history.db` 放在 Web 可访问目录（它本来就在 `data/`，Go 不会静态托管该目录）。

---

## 9. 常见问题

| 现象 | 处理 |
| --- | --- |
| 浏览器打不开，服务器本机 `curl` 正常 | 防火墙未放行 8771，或 `APP_HOST` 仍是 `127.0.0.1` |
| `systemctl status` 显示端口被占用 | 旧进程还在：`sudo ss -lptn 'sport = :8771'`，停掉或改 `APP_PORT` |
| 页面打开但一直显示「未连接后端」 | 反代/端口没通；看 `journalctl -u arrival-tracker -f` |
| 页面提示「未授权」 | `WORKBENCH_TOKEN` 与输入不一致；在设置页重新填 |
| 截图/浏览器航司失败 | 服务器没装浏览器；装 `google-chrome-stable`（Ubuntu）或 `chromium`（Debian），见第 5 节 |
| `Package 'chromium' has no installation candidate` | Ubuntu 已把 chromium 改成 snap 包，装 `google-chrome-stable` |
| 截图 `Access Denied` / `ERR_TIMED_OUT` | 站点风控或出口网络：检查代理是否进了服务进程 |
| 截图 `context canceled` | 服务正在重启，打断了在跑的截图，重试即可 |
| 东航 112 失败 | 没装 `ddddocr` 或 `OCR_PYTHON` 路径不对；`curl -sS localhost:8771/api/ocr` 看 `ok`/`error` |
| 时间差 8 小时 | 服务器时区不是 `Asia/Shanghai` |
| 上传 Excel 失败 | Nginx `client_max_body_size` 太小（默认示例 25m） |