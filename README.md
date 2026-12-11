# HomeSentry

家庭视频监控与智能分析平台。视频流来自 ZLMediaKit，支持实时预览、智能分析（移动侦测 / 人形 / 区域入侵 / 家人与陌生人识别）、录像回放、邮件告警，录像归档到联通云盘。

## 功能

- **实时预览**：多宫格、FLV/HLS/WebRTC、播放鉴权
- **智能分析**：移动侦测、人形检测、区域入侵/越界、家人/陌生人识别（不含车牌）
- **告警通知**：WebSocket 实时推送 + 按用户配置的邮件通知（事件类型可勾选、可节流）
- **录像回放**：时间条拖动、逐帧雪碧图预览、事件打点、按日期日历、按事件类型筛选
- **录像归档**：2 分钟切片存入联通云盘，按流配置文件保留天数/录制时段/告警片段独立保留期
- **历史数据恢复**：扫描联通云盘目录，按录像文件名重建流、切片、缩略图索引，支持启动自动恢复与界面手动恢复；更换数据库或迁移机器后历史录像仍可回放
- **单实例部署**：一套服务即包含接入、分析、录制、回放、告警全部能力；外部 PostgreSQL / Redis / 联通云盘集中存放数据

## 技术栈

| 层 | 技术 |
|---|---|
| 后端 | Go 1.24 + Gin + GORM + JWT + Redis |
| AI | Python 3.11 + FastAPI + OpenCV（YuNet/SFace + YOLO） |
| 前端 | React 18 + TypeScript + Vite + Ant Design |
| 存储 | 外部 PostgreSQL + 外部 Redis + 联通云盘（抽象 StorageAdapter，预留 S3/OSS） |
| 部署 | Docker Compose + GitHub Actions（镜像推送 Docker Hub） |

## 快速开始

```bash
# 1. 配置后端环境变量（DB/Redis/云盘 token/ZLM/JWT 密钥）
cp backend/.env.example backend/.env
# 编辑 backend/.env 填入真实值

# 2. 探测联通云盘接口（决定回放走直链秒开还是预拉取）
cd backend && go run ./cmd/probe && cd ..

# 3. 启动（单实例，从 Docker Hub 拉取镜像）
cd deploy && docker compose -f docker-compose.yml up -d --build
```

浏览器访问 `http://<主机IP>/`，默认账号 `admin / admin123`（**首次登录后立即改密**）。

服务启动后会自动扫描联通云盘并恢复历史录像索引；也可在界面「数据恢复」手动触发、预览或按指定流恢复。

## Docker 镜像

GitHub Actions 自动构建并推送三个多架构镜像（`linux/amd64`、`linux/arm64`）：

```
<username>/openhomesentry-backend
<username>/openhomesentry-ai
<username>/openhomesentry-web
```

需要在仓库 Secrets 配置 `DOCKERHUB_USERNAME` 和 `DOCKERHUB_TOKEN`，详见 [部署文档](docs/DEPLOY.md) 自动构建章节。

## 文档

完整部署、配置与操作说明见 [docs/DEPLOY.md](docs/DEPLOY.md)。

## 许可

本项目采用 [MIT License](LICENSE) 开源，可自由使用、修改和分发。
