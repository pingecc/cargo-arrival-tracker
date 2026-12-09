# Debian / Ubuntu 部署（照抄即可）

## 1. 上传这个文件

本机路径（就这一个文件，里面已包含二进制、航司规则、systemd 单元、env 样例）：

```
E:\关务系统\arrivaltracker\dist\arrival-tracker-linux-amd64.tar.gz
```

在 Windows 上执行（把 `服务器IP` 换成实际地址）：

```powershell
scp "E:\关务系统\arrivaltracker\dist\arrival-tracker-linux-amd64.tar.gz" root@服务器IP:/tmp/
```

## 2. 服务器上执行（整段复制粘贴）

```bash
sudo useradd --system --home /opt/arrival-tracker --shell /usr/sbin/nologin arrival 2>/dev/null || true
sudo tar -xzf /tmp/arrival-tracker-linux-amd64.tar.gz -C /opt
sudo chmod +x /opt/arrival-tracker/arrival-tracker
sudo chown -R arrival:arrival /opt/arrival-tracker

sudo mkdir -p /etc/arrival-tracker
sudo cp /opt/arrival-tracker/deploy/env.example /etc/arrival-tracker/env
sudo sed -i "s/^WORKBENCH_TOKEN=.*/WORKBENCH_TOKEN=$(openssl rand -hex 24)/" /etc/arrival-tracker/env
sudo chmod 600 /etc/arrival-tracker/env

sudo cp /opt/arrival-tracker/deploy/arrival-tracker.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now arrival-tracker
```

## 3. 验证

```bash
curl -sS http://127.0.0.1:8771/api/health
# 期望：{"ok":true,"airlines":20,...}

journalctl -u arrival-tracker -n 20 --no-pager
# 期望：已加载 20 条航司规则 / 访问地址：http://127.0.0.1:8771/
```

浏览器打开 `http://服务器IP:8771/` → 进「设置」→ 填入令牌（查看命令：`sudo grep WORKBENCH_TOKEN /etc/arrival-tracker/env`）。

页面若提示「未授权：令牌不正确」，按下面确认令牌：

```bash
# ① 看配置里的令牌
sudo grep '^WORKBENCH_TOKEN=' /etc/arrival-tracker/env

# ② 确认进程真的用上了（改过 env 必须重启）
sudo systemctl restart arrival-tracker
sudo tr '\0' '\n' < /proc/$(pidof arrival-tracker)/environ | grep WORKBENCH_TOKEN

# ③ 用这个令牌自测：200 = 令牌正确，401 = 不对或没重启
TOKEN=$(sudo grep '^WORKBENCH_TOKEN=' /etc/arrival-tracker/env | cut -d= -f2-)
curl -sS -o /dev/null -w '%{http_code}\n' -H "Authorization: Bearer $TOKEN" http://127.0.0.1:8771/api/workbench/summary
```

> `env` 里不要给值加引号（`WORKBENCH_TOKEN=abc`，不要 `"abc"`）；令牌只存在浏览器 localStorage，换浏览器要重填。

### 开放端口（其它电脑才能访问）

```bash
# ufw（Debian / Ubuntu 默认装的是这个）
sudo ufw status                       # 先看是不是 active
sudo ufw allow 8771/tcp
sudo ufw reload
sudo ufw status | grep 8771

# 如果装的是 firewalld
sudo firewall-cmd --permanent --add-port=8771/tcp
sudo firewall-cmd --reload
sudo firewall-cmd --list-ports
```

- 云服务器（阿里云/腾讯云等）还要在**安全组**里放行 8771/tcp。
- 只想本机访问：`/etc/arrival-tracker/env` 里把 `APP_HOST=0.0.0.0` 改成 `127.0.0.1`，就不用开端口。

## 4. 只有这几件事要注意

```bash
# ① 依赖（已装可跳过）：浏览器 + 中文字体 + 验证码识别
sudo apt install -y fonts-noto-cjk python3 python3-pip
sudo apt install -y wget gnupg
wget -qO- https://dl.google.com/linux/linux_signing_key.pub | sudo gpg --dearmor -o /usr/share/keyrings/google-chrome.gpg
echo "deb [arch=amd64 signed-by=/usr/share/keyrings/google-chrome.gpg] https://dl.google.com/linux/chrome/deb/ stable main" | sudo tee /etc/apt/sources.list.d/google-chrome.list
sudo apt update && sudo apt install -y google-chrome-stable     # Ubuntu 的 chromium 是 snap，装不了，用这个
sudo python3 -m pip install --break-system-packages ddddocr

# ② 时区（不对会导致落地时间整体偏移）
sudo timedatectl set-timezone Asia/Shanghai

# ③ 升级：换二进制即可（先停服务）
sudo systemctl stop arrival-tracker
sudo cp /tmp/arrival-tracker /opt/arrival-tracker/arrival-tracker
sudo chown arrival:arrival /opt/arrival-tracker/arrival-tracker
sudo systemctl start arrival-tracker

# ④ 备份：只备两样
#   /opt/arrival-tracker/data/         （数据库 + 截图）
#   /etc/arrival-tracker/env           （配置）
```

> 只是把已有部署更新到新版本（不备份、只换二进制）时，按 [Linux重新部署操作文档](Linux重新部署操作文档.md) 执行。

## 5. 看日志

```bash
journalctl -u arrival-tracker -f                  # 实时（Ctrl+C 退出）
journalctl -u arrival-tracker -n 200 --no-pager   # 最近 200 行
journalctl -u arrival-tracker --since today --no-pager
journalctl -u arrival-tracker --since today --no-pager > /tmp/at.log   # 导出

# 只看关键链路 / 某一票
journalctl -u arrival-tracker -f | grep -E '\[跟踪\]|\[截图\]|\[通知\]'
journalctl -u arrival-tracker --since today --no-pager | grep 014-24865153
```

日志关键行长这样：

```
已加载 20 条航司规则
[跟踪] 定时轮询已启动，扫描节拍 30 秒，间隔 30 分钟，并发 2
[跟踪] 014-24865153 更新成功：2 行，分批=true，落地=false
[截图] 014-24865153 页面没有结果：…（https://…）画面：…
[通知] 014-24865153 -> 海外渠道部分批群 发送成功（split）
```

## 6. 报错对照

| 报错                                                                      | 处理                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                 |
| ------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `Package 'chromium' has no installation candidate`                        | Ubuntu 已改 snap 包，按第 4 节 ① 装 `google-chrome-stable`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| 服务器本机 `curl` 通，别的电脑打不开                                      | 防火墙/安全组没放行 8771（见 §3 开放端口）                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| 页面一直「未连接」                                                        | 令牌不对，或 `curl -sS http://127.0.0.1:8771/api/health` 不通（看 `journalctl`）                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
| 截图 `browser_available=false`                                            | 浏览器没装：`google-chrome --version` 应为有输出                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                     |
| 截图 `Access Denied` / `ERR_TIMED_OUT`                                    | 站点风控或出口网络不通：在 `/etc/arrival-tracker/env` 加 `PROXY_URL=http://代理IP:7890` 后重启                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| 日志 `x509: certificate signed by unknown authority`（如 079 菲律宾航空） | 站点只发了叶子证书、没发中间证书，服务器根证书库里找不到签发者。补装中间证书：`sudo curl -fsSL http://crt.sectigo.com/CorporationServiceCompanyRSADVSSLCA2.crt -o /tmp/pal.der && sudo openssl x509 -inform DER -in /tmp/pal.der -out /usr/local/share/ca-certificates/pal-intermediate.crt && sudo update-ca-certificates && sudo systemctl restart arrival-tracker`（也可直接用随包提供的 `pal-intermediate.pem` 拷成 `.crt`）。验证：`curl -sS -o /dev/null -w '%{http_code}\n' https://cargo.pal.com.ph/` 不再是 000。仍不行才在该航司规则里加 `"verify": false` |
| 日志 `Missing X server or $DISPLAY`、`Failed to get the debug url`        | 浏览器类航司（999/086/235 等）在无桌面服务器上被以“有头”方式启动。装虚拟显示：`apt install -y xvfb`，再把启动命令包一层 `xvfb-run`：`sudo mkdir -p /etc/systemd/system/arrival-tracker.service.d` 后写入 `override.conf`（`[Service]` / `ExecStart=` / `ExecStart=/usr/bin/xvfb-run -a -s "-screen 0 1440x900x24" /opt/arrival-tracker/arrival-tracker`），`daemon-reload` 后重启                                                                                                                                                                                    |
| 东航 112 一直失败                                                         | `curl -sS http://127.0.0.1:8771/api/ocr` 看 `ok`/`error`；多半是 `OCR_PYTHON` 指错 python                                                                                                                                                                                                                                                                                                                                                                                                                                                                            |
| 换二进制报 `Text file busy`                                               | 先 `systemctl stop arrival-tracker`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                  |

配置项（端口、令牌、并发、截图、代理）都在 `/etc/arrival-tracker/env`，改完 `sudo systemctl restart arrival-tracker`。
轮询间隔/通知重试这类参数在网页「设置 → 轮询设置」里改，保存即生效，不用重启。

## 7. 一键部署（Windows + WSL，日常改完代码用这个）

不用再手工编译、scp、停服务。改完代码后，在仓库根目录任选一种：

```powershell
# 方式一：双击 deploy.bat，或在 cmd 里
deploy.bat

# 方式二：PowerShell
powershell -ExecutionPolicy Bypass -File tools\deploy.ps1
```

脚本会依次完成：Windows 侧交叉编译 Linux 二进制 → **自动 git 提交** → 检查服务器（架构/服务/磁盘/规则差异）→
停服务 → 备份旧二进制/规则/history.db 到 `/var/backups/arrival-tracker/` → 原子替换 →
启动 → 健康检查与 SHA256 复核；**任何一步失败会自动回滚并重新拉起旧版本**。

备份策略：每次部署留下一批备份（同一时间戳的二进制 + 规则 + `history.db` tar 包），
**健康检查通过后自动清理，只保留最近 2 批**（`-KeepBackups 5` 可改，`-KeepBackups 0` 表示不清理）。
清理只删 `/var/backups/arrival-tracker` 里这三种备份文件，失败时绝不删旧备份（回滚还要用）。

关于自动提交：

- 编译通过后才提交，编译失败不会留下半成品提交
- 只提交到本地仓库，**不会 push**（要推送请自己执行 `git push`）
- 提交说明默认是 `deploy: <时间> 自动提交`，正文自动列出改动文件；可用 `-Message "说明"` 自定义
- 工作区没有改动时自动跳过
- 不想提交就加 `-NoCommit`（例如只想重装一次二进制）
- `dist/`、`arrival-tracker*`、`*.bak-*` 等构建产物已在 `.gitignore` 里排除，不会被提交

常用参数：

```powershell
deploy.bat -Test             # 部署前先跑 go test ./...
deploy.bat -DryRun           # 只看计划，不动服务器
deploy.bat -Yes              # 不确认（脚本/定时用）
deploy.bat -Message "修 235 中介落地"   # 自定义提交说明
deploy.bat -NoCommit         # 这次不自动提交
deploy.bat -KeepConfig       # 不覆盖服务器上的 config/airlines.json
deploy.bat -Rollback         # 回滚到最近一次备份
deploy.bat -ListBackups      # 看服务器上有哪些备份
deploy.bat -KeepBackups 5    # 部署成功后只保留最近 5 份备份（默认 2，0 = 全部保留）
deploy.bat -SetupSsh         # 换电脑时配一次 SSH 免密
deploy.bat -CleanStray       # 顺手清掉服务器上误传的旧二进制
```

也可以不用 Windows 入口，直接在 WSL 里跑（产物已存在时）：

```bash
wsl -e bash tools/wsl-deploy.sh --skip-build --yes
wsl -e bash tools/wsl-deploy.sh --rollback
```

> 注意：`data/`（history.db、浏览器 profile、截图）永远不会被覆盖，只备份 `history.db`；
> 升级只换 `/opt/arrival-tracker/arrival-tracker` 这一个文件。