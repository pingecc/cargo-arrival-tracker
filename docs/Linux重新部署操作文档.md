# Linux 重新部署

把已有部署更新到新版本：前端已打进二进制，**只换二进制**，不用 Node/npm，不备份，不动
`config/`、`data/` 和 `/etc/arrival-tracker/env`。

## 1. 本机编译

```powershell
cd E:\关务系统\arrivaltracker
$env:CGO_ENABLED="0"; $env:GOOS="linux"; $env:GOARCH="amd64"
go build -trimpath -ldflags "-s -w" -o dist/arrival-tracker-linux-amd64 ./cmd/arrival-tracker
```

## 2. 上传

```powershell
scp dist\arrival-tracker-linux-amd64 root@服务器IP:/tmp/arrival-tracker-linux-amd64
```

上传后确认是文件而不是目录（大小约 24 MB）：

```bash
ls -lh /tmp/arrival-tracker-linux-amd64
```

## 3. 服务器替换并重启

```bash
sudo systemctl stop arrival-tracker
sudo install -m 0755 -o arrival -g arrival /tmp/arrival-tracker-linux-amd64 /opt/arrival-tracker/arrival-tracker
sudo systemctl start arrival-tracker
curl -sS http://127.0.0.1:8771/api/health
```

起不来时看日志：`journalctl -u arrival-tracker -n 50 --no-pager`。

## 4. 浏览器验证

打开 `http://服务器IP:8771/`，**Ctrl+F5 强制刷新**（令牌不用重填），
打开一张分批提单 → 详情抽屉 →「清关邮件」，能看到中/英文模板即部署成功。