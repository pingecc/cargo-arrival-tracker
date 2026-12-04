# 清关落地工作台（Go 内置 Web 页面 + 航司查询接口）
#
# 构建：docker build -f deploy/Dockerfile -t arrivaltracker .
# 运行：docker run -d -p 8771:8771 -v %cd%/data:/app/data \
#         -e WORKBENCH_TOKEN=change-me arrivaltracker
#
# Web 工作台通过 go:embed 打在二进制里，镜像不需要任何前端产物，也不需要 Node/npm。

# ---- 构建阶段：编译 Go 二进制 ----
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -ldflags "-s -w" -o /out/arrival-tracker ./cmd/arrival-tracker

# ---- 运行阶段：Python + ddddocr（东航验证码） ----
FROM python:3.12-slim
RUN pip install --no-cache-dir ddddocr
WORKDIR /app
COPY --from=build /out/arrival-tracker /app/arrival-tracker
COPY config /app/config
# 东航 112 需要调用 ddddocr；浏览器类适配器（160）与工作台截图需另行安装 chromium，
# 未装时截图能力自动禁用（通知回退来源链接），只影响截图和浏览器类航司
ENV APP_HOST=0.0.0.0 \
    APP_PORT=8771 \
    OCR_PYTHON=/usr/local/bin/python3
EXPOSE 8771
VOLUME ["/app/data"]
CMD ["/app/arrival-tracker"]