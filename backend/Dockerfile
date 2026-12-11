# ---------- build ----------
FROM golang:1.24-alpine AS builder
# 国内网络下 proxy.golang.org 常不可达，使用 goproxy.cn
ENV GOPROXY=https://goproxy.cn,direct GOSUMDB=off
WORKDIR /build
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/vms-server ./cmd/server && \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/vms-probe ./cmd/probe

# ---------- runtime ----------
# 用 Debian slim：alpine 3.19 的 ffmpeg 包存在 so 依赖缺失，Debian apt 依赖完整
FROM debian:bookworm-slim
# ffmpeg: recorder 依赖它拉流切片 + 生成雪碧图
# ca-certificates: 访问 HTTPS(云盘/邮件)
# tzdata + 上海时区: 录像按本地时间归档
RUN apt-get update && apt-get install -y --no-install-recommends \
        ca-certificates tzdata ffmpeg wget && \
    cp /usr/share/zoneinfo/Asia/Shanghai /etc/localtime && \
    echo "Asia/Shanghai" > /etc/timezone && \
    rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY --from=builder /out/vms-server /out/vms-probe ./
RUN mkdir -p /app/data/cache
EXPOSE 8080 8081
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
    CMD wget -q -O - http://127.0.0.1:8080/health >/dev/null 2>&1 || exit 1
CMD ["./vms-server"]
