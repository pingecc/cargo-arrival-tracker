# Linux 部署与更新

适用于带 systemd 的 Debian / Ubuntu 服务器。首次部署按下面的步骤做，之后更新直接运行 `deploy.bat`。

## 首次部署

### 1. 安装依赖

浏览器类航司查询需要 Chrome，验证码识别需要 Python 和 `ddddocr`，中文字体用于浏览器显示页面。时区不对会导致落地时间偏移。

```bash
sudo apt update
sudo apt install -y curl fonts-noto-cjk python3 python3-pip wget gnupg
sudo python3 -m pip install --break-system-packages ddddocr
sudo timedatectl set-timezone Asia/Shanghai
```

安装 Chrome（amd64）：

```bash
wget -qO- https://dl.google.com/linux/linux_signing_key.pub | sudo gpg --dearmor -o /usr/share/keyrings/google-chrome.gpg
echo "deb [arch=amd64 signed-by=/usr/share/keyrings/google-chrome.gpg] https://dl.google.com/linux/chrome/deb/ stable main" | sudo tee /etc/apt/sources.list.d/google-chrome.list > /dev/null
sudo apt update && sudo apt install -y google-chrome-stable
```

### 2. 编译

在 Windows 仓库根目录执行，产物在 `dist\linux\arrival-tracker-linux-amd64`：

```powershell
powershell -ExecutionPolicy Bypass -File tools\build-linux.ps1
```

### 3. 上传文件

把二进制、航司配置和两个部署模板传到服务器：

```powershell
scp dist\linux\arrival-tracker-linux-amd64 config\airlines.json docs\deploy\env.example docs\deploy\arrival-tracker.service root@服务器IP:/tmp/
```

### 4. 服务器安装

```bash
getent passwd arrival >/dev/null || sudo useradd --system --home /opt/arrival-tracker --shell /usr/sbin/nologin arrival
sudo install -d -o arrival -g arrival /opt/arrival-tracker/config /opt/arrival-tracker/data
sudo install -o arrival -g arrival -m 0755 /tmp/arrival-tracker-linux-amd64 /opt/arrival-tracker/arrival-tracker
sudo install -o arrival -g arrival -m 0644 /tmp/airlines.json /opt/arrival-tracker/config/airlines.json

sudo install -d /etc/arrival-tracker
sudo install -m 0600 /tmp/env.example /etc/arrival-tracker/env
sudo sed -i "s/^WORKBENCH_TOKEN=.*/WORKBENCH_TOKEN=$(openssl rand -hex 24)/" /etc/arrival-tracker/env

sudo install -m 0644 /tmp/arrival-tracker.service /etc/systemd/system/arrival-tracker.service
sudo systemctl daemon-reload
sudo systemctl enable --now arrival-tracker
```

### 5. 验证

```bash
curl -sS http://127.0.0.1:8771/api/health
journalctl -u arrival-tracker -n 30 --no-pager
```

健康检查返回 `"ok":true`，启动日志里有已加载的航司规则数。浏览器打开 `http://服务器IP:8771/`，在设置页填入令牌（查看命令：`sudo grep '^WORKBENCH_TOKEN=' /etc/arrival-tracker/env`）。

其他电脑访问前，需要在系统防火墙和云服务器安全组放行 `8771/tcp`。如果只通过 Nginx 访问，把 `/etc/arrival-tracker/env` 里的 `APP_HOST` 改为 `127.0.0.1` 再重启服务；Nginx 示例见 `docs/deploy/nginx-arrival-tracker.conf`。

## 日常更新

在 Windows 仓库根目录运行：

```powershell
deploy.bat
```

脚本会交叉编译 Linux 二进制，把当前改动提交到本地 git（不会 push），然后上传二进制和 `config/airlines.json`，依次停服务、备份、替换、启动并检查 `/api/health`。检查失败会自动回滚到上一版本。`data/` 和 `/etc/arrival-tracker/env` 不会被覆盖。

脚本默认部署到 `root@192.168.5.27`。换服务器时加 `-Server user@host`，首次连接先配置 SSH 免密：

```powershell
deploy.bat -SetupSsh
deploy.bat -Server user@host
```

常用的几个参数：

```powershell
deploy.bat -Test                 # 部署前先跑 go test ./...
deploy.bat -DryRun               # 只打印计划
deploy.bat -KeepConfig           # 保留服务器上的航司配置
deploy.bat -Rollback             # 回滚到最近一次备份
deploy.bat -ListBackups          # 查看服务器上的备份
```

`-Yes`、`-Message "说明"`、`-NoCommit`、`-KeepBackups N` 等参数见 `deploy.bat` 顶部说明。备份默认放在 `/var/backups/arrival-tracker/`，每次部署产生一份，成功后只保留最近两份。

不用脚本时，也可以手动替换二进制：

```powershell
scp dist\linux\arrival-tracker-linux-amd64 root@服务器IP:/tmp/
```

```bash
sudo systemctl stop arrival-tracker
sudo install -o arrival -g arrival -m 0755 /tmp/arrival-tracker-linux-amd64 /opt/arrival-tracker/arrival-tracker
sudo systemctl start arrival-tracker
curl -sS http://127.0.0.1:8771/api/health
```

## 排查

查看日志：

```bash
journalctl -u arrival-tracker -f
journalctl -u arrival-tracker -n 200 --no-pager
```

- 页面提示未授权：确认 `/etc/arrival-tracker/env` 里的 `WORKBENCH_TOKEN` 没有加引号，改完执行 `sudo systemctl restart arrival-tracker`。令牌保存在浏览器 localStorage，换浏览器需要重填。
- 页面打不开或一直未连接：先在服务器上执行 `curl -sS http://127.0.0.1:8771/api/health`。本机正常但其他电脑访问不了，检查防火墙和安全组。
- 日志出现 `Missing X server or $DISPLAY`：浏览器查询需要虚拟显示。安装 `xvfb` 后给服务加一个 drop-in：

  ```bash
  sudo apt install -y xvfb
  sudo mkdir -p /etc/systemd/system/arrival-tracker.service.d
  sudo tee /etc/systemd/system/arrival-tracker.service.d/xvfb.conf > /dev/null <<'EOF'
  [Service]
  ExecStart=
  ExecStart=/usr/bin/xvfb-run -a -s "-screen 0 1440x900x24" /opt/arrival-tracker/arrival-tracker
  EOF
  sudo systemctl daemon-reload && sudo systemctl restart arrival-tracker
  ```

- 菲律宾航空（079）报 `x509: certificate signed by unknown authority`：先补装中间证书，不要直接关闭校验。

  ```bash
  sudo curl -fsSL http://crt.sectigo.com/CorporationServiceCompanyRSADVSSLCA2.crt -o /tmp/pal.der
  sudo openssl x509 -inform DER -in /tmp/pal.der -out /usr/local/share/ca-certificates/pal-intermediate.crt
  sudo update-ca-certificates && sudo systemctl restart arrival-tracker
  ```

- 东航（112）验证码一直失败：确认 `ddddocr` 已装，并检查 `/etc/arrival-tracker/env` 里的 `OCR_PYTHON` 是否指向正确的 Python。

备份只需要保留两处：`/opt/arrival-tracker/data/`（数据库）和 `/etc/arrival-tracker/env`。

## Docker

Dockerfile 放在 `docs/deploy/Dockerfile`，构建时把仓库根目录作为上下文：

```bash
docker build -f docs/deploy/Dockerfile -t arrival-tracker .
```

镜像包含 `ddddocr`，没有安装 Chrome。需要浏览器类航司时，要基于它补装 Chromium 及中文字体。
