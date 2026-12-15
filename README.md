# HomeSentry

家庭视频监控与智能分析平台。视频流来自 ZLMediaKit（可由和目取流网关 open-ga 推流），支持实时预览、智能分析（移动侦测 / 人形 / 区域入侵 / 家人与陌生人识别）、录像回放、邮件告警，录像可归档到阿里云盘或联通云盘（后台扫码登录配置）。

## 功能

- **实时预览**：多宫格、FLV/HLS/WebRTC、播放鉴权
- **智能分析**：移动侦测、人形检测、区域入侵/越界、家人/陌生人识别（不含车牌）
- **告警通知**：WebSocket 实时推送 + 按用户配置的邮件通知（事件类型可勾选、可节流）
- **录像回放**：以云盘归档列表为主视图，点击进入时间轴回放；支持时间条拖动、逐帧雪碧图预览、事件打点与事件跳转，事件类型/仅告警筛选叠加在时间轴上方
- **录像归档**：本地按 1 分钟切片缓冲（画面左上角烧录时间戳），连续多片无损拼接为整段档案（默认 30 片 = 30 分钟）后上传云盘，文件按起始时间命名（如 `前门_20261214_160000.mp4`）；落盘路径为 `<上传目录>/<流名称>/<日期>/`，上传目录可在「存储设置」按账号配置；按流配置文件保留天数/录制时段/告警片段独立保留期；录制进程若僵死（进程在但不写切片，超过 3 倍切片周期且至少 180 秒）会自动重启并保留错误现场
- **云盘扫码登录**：后台「存储设置」用 App 扫码授权阿里云盘/联通云盘，凭据加密入库、令牌失效自动刷新并重试（无需重新扫码），无需手填 token
- **历史数据恢复**：扫描当前云盘目录，按录像文件名重建流、切片、缩略图索引，支持启动自动恢复与界面手动恢复；更换数据库或迁移机器后历史录像仍可回放
- **单实例部署**：一套服务即包含接入、分析、录制、回放、告警全部能力；外部 PostgreSQL / Redis / 云盘集中存放数据

## 技术栈

| 层 | 技术 |
|---|---|
| 后端 | Go 1.24 + Gin + GORM + JWT + Redis |
| AI | Python 3.11 + FastAPI + OpenCV（YuNet/SFace + YOLO） |
| 前端 | React 18 + TypeScript + Vite + Ant Design |
| 存储 | 外部 PostgreSQL + 外部 Redis + 阿里云盘/联通云盘（抽象 StorageAdapter，扫码登录） |
| 部署 | Docker Compose + GitHub Actions（镜像推送 Docker Hub） |

## 快速开始

```bash
# 1. 配置后端环境变量（DB/Redis/ZLM/JWT 密钥；云盘可后台扫码免填）
cp backend/.env.example backend/.env
# 编辑 backend/.env 填入真实值

# 2. 启动（单实例，从 Docker Hub 拉取镜像）
cd deploy && docker compose -f docker-compose.yml up -d --build
```

浏览器访问 `http://<主机IP>/`，默认账号 `admin / admin123`（**首次登录后立即改密**）。

首次进入后到「存储设置」用云盘 App 扫码登录即可启用录像归档；切换后端后建议重启服务使录制器生效。服务启动会自动扫描已激活云盘恢复历史录像索引，也可在「数据恢复」手动触发。

### 云盘扫码登录

| 云盘 | 扫码方式 | token 机制 |
|---|---|---|
| 阿里云盘 | App 扫一扫 | 扫码得 refresh_token → 自动换 access_token（2h）→ 过期自动刷新 |
| 联通云盘 | App → 我的 → 扫一扫 | 扫码得 accessToken + refreshToken，过期可重新扫码 |

- 扫码会话存 Redis（5 分钟），凭据存 PostgreSQL，界面仅显示脱敏令牌。
- 数据库激活凭据优先于环境变量；旧部署的环境变量 token 仍可回退使用。
- 联通云盘扫码依赖其客户端私有接口（`panservice.mail.wo.cn`）；若网络不通，可退回手动填 `WOPAN_ACCESS_TOKEN`。
- 阿里云盘接口为个人版 OpenAPI（`api.aliyundrive.com/adrive/v3/*`），接口可能变更，集中在 `internal/storage/aliyun.go` 常量区便于调整。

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
