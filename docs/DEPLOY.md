# 视频监控与智能分析平台 - 部署指南

## 一、系统架构

- **内网实例**：连接 ZLM 取流、AI 分析、录像切片、告警产生、云盘写入。
- **公网实例**：不连 ZLM，只提供录像回放和告警中心，从云盘读取。
- **共享基础设施**：外部 PostgreSQL、外部 Redis、联通云盘（个人 token）。

两套实例通过 Redis Pub/Sub 同步告警事件，共享同一套账号体系。

## 二、前置准备

1. 外部 PostgreSQL（建议 14+），创建数据库 `vms`。
2. 外部 Redis（建议 6+）。
3. 联通云盘个人账号的 `access_token` 和 `refresh_token`。
4. ZLMediaKit 服务（仅内网需要），开启 HTTP API 和 Hook。

## 三、配置

```bash
cd backend
cp .env.example .env
# 编辑 .env，填写：
#   DB_HOST / DB_PORT / DB_USER / DB_PASSWORD / DB_NAME
#   REDIS_ADDR / REDIS_PASSWORD
#   WOPAN_ACCESS_TOKEN / WOPAN_REFRESH_TOKEN
#   ZLM_API_URL / ZLM_SECRET / ZLM_HOOK_TOKEN
#   JWT_SECRET（务必修改，内外网必须一致）
```

## 四、第一步：探测联通云盘接口（必做）

```bash
cd backend
chmod +x scripts/probe_and_configure.sh
./scripts/probe_and_configure.sh
```

脚本会验证三项能力并自动写入回放模式配置：

| 探测项 | 用途 | 不可用时的降级 |
|---|---|---|
| 直链 Range | 秒开、边下边播 | 预拉取回源（首帧几秒等待） |
| 删除接口 | 过期录像自动清理 | 标记过期 + 手动清理 |
| 目录列表 | 文件检索 | 无法列出云盘文件 |

**这一步必须在启动服务前完成**，回放模式由 `WOPAN_RANGE_SUPPORTED` 环境变量决定。

## 五、ZLM Hook 配置

在 ZLMediaKit 配置文件（`config.ini`）的 `[hook]` 段：

```ini
[hook]
enable=1
on_publish=http://<内网实例IP>:8081/index/hook/on_publish?token=<ZLM_HOOK_TOKEN>
on_play=http://<内网实例IP>:8081/index/hook/on_play?token=<ZLM_HOOK_TOKEN>
on_stream_changed=http://<内网实例IP>:8081/index/hook/on_stream_changed?token=<ZLM_HOOK_TOKEN>
on_stream_none_reader=http://<内网实例IP>:8081/index/hook/on_stream_none_reader?token=<ZLM_HOOK_TOKEN>
on_server_keepalive=http://<内网实例IP>:8081/index/hook/on_server_keepalive?token=<ZLM_HOOK_TOKEN>
```

## 六、启动

### 本地开发

```bash
# 后端（内网）
cd backend && go run ./cmd/server

# AI Worker（内网）
cd ai && pip install -r requirements.txt && python worker.py

# 前端
cd web && npm install && npm run dev
```

### Docker 部署

 Compose 默认从 Docker Hub 拉取镜像（命名空间 `wuben007`），同时保留本地构建能力。

```bash
# 内网实例（从 Docker Hub 拉取）
cd deploy && docker compose -f docker-compose.internal.yml up -d

# 公网实例（在公网服务器上，共享同一 backend/.env）
cd deploy && docker compose -f docker-compose.external.yml up -d

# 使用本地源码构建（改了代码尚未推镜像时）
cd deploy && docker compose -f docker-compose.internal.yml up -d --build

# 用其它 Docker Hub 命名空间
IMAGE_NS=yourname docker compose -f docker-compose.internal.yml up -d
```

前端已集成进 Compose（nginx 容器，80 端口），并把 `/api` 反向代理到后端、支持 WebSocket。访问 `http://<实例IP>/` 即可，无需单独起 5173 开发服务。

三个镜像说明：

| 镜像 | 用途 | 端口 |
|---|---|---|
| `openhomesentry-backend` | API + Hook + 录制 + 调度（含 ffmpeg） | 8080 / 8081 |
| `openhomesentry-ai` | AI 分析 Worker | 8000 |
| `openhomesentry-web` | React 前端 + nginx 反向代理 | 80 |

### 本机一键演示（含 ZLM + 管理界面 + 测试流）

`deploy/docker-compose.demo.yml` 自带 PostgreSQL、Redis、ZLMediaKit（含 webassist 管理界面）和一路 ffmpeg 测试流，无需外部依赖即可在本机看完整效果：

```bash
cd deploy && docker compose -f docker-compose.demo.yml up -d --build
```

访问：

| 地址 | 说明 | 账号/密钥 |
|---|---|---|
| `http://localhost:8080` | HomeSentry 监控台 | `admin / admin123` |
| `http://localhost:8082/webassist/?secret=ohsdemo-fixed-secret-2026` | ZLM 管理界面（流列表/WebRTC/代理/服务器配置） | secret 见 URL |
| `http://localhost:18080/health` | 后端健康检查 | — |

流管理页点「同步 ZLM 流」，测试流 `live/cam001` 会出现在实时预览中（testsrc2 彩条测试画面）。推送测试流由 `pusher` 服务完成，不需要时注释掉即可。

演示编排里的 ZLM secret 固定为 `ohsdemo-fixed-secret-2026`（已写入 volume 的 config.ini）。生产环境请改成自己的随机密钥，并通过 `ZLM_SECRET` 配给后端。

**ZLM 播放地址格式**：新版 ZLM 的 HTTP-FLV 后缀是 `.live.flv`（如 `/live/cam001.live.flv`），HLS 是 `/{app}/{stream}/hls.m3u8`，不是旧版的 `/live/cam001.flv`。后端 `PlayURL` 已按新版格式生成；容器内 API 地址用 `ZLM_API_URL`，浏览器播放地址用 `ZLM_PLAY_URL` 单独配置（内外网不一致时必需）。

## 七、验证

1. 访问前端 `http://<实例IP>:5173`，默认账号 `admin / admin123`（首次启动自动创建，请立即修改）。
2. 内网实例：进入「流管理」→「同步 ZLM 流」→ 进入「实时预览」查看画面。
3. 配置流的存储和策略：编辑流 → 开启存储、设置保留天数、切片时长（默认120秒）。
4. 公网实例：登录后应能看到共享的录像回放和告警，但不显示流管理写操作。
5. 告警跨实例验证：内网产生告警 → 公网告警中心应通过 WebSocket 实时收到。

## 八、录像归档（P3）

内网实例开启某条流的「存储」后，录制链路自动启动：

1. `ffmpeg` 从 ZLM 的 HTTP-FLV 地址拉流，按流配置的切片时长（默认 120 秒）切成 MP4。
2. 切片文件写入本地缓存目录，连续两轮检测文件大小不变后视为完成。
3. 上传到联通云盘，路径为 `{zone}/{stream_id}/{date}/`，同步生成缩略帧（`_snap.jpg`）。
4. 写入 `clips` 索引表，包含云盘 fileId、起止时间、大小、保留到期时间。
5. AI 事件每隔 30 秒按时间落到对应切片，自动关联 `clip_id` 和 `clip_offset`；命中告警的事件会把切片标记为告警片段并延长保留期。

**依赖**：内网服务器需安装 `ffmpeg` 并在 PATH 中。未安装时 recorder 自动禁用，但预览和分析不受影响。

**回放**：前端始终访问 `/api/v1/clips/stream/:id`，后端透传 Range 请求到云盘直链，实现边下边播。直链不支持 Range 时走预拉取兜底（首帧几秒等待）。

**停止录制**：关闭流的「存储」开关或设为离线后，recorder 在 10 秒内停止对应 ffmpeg 进程。

## 九、AI 模型

AI Worker 支持三种分析能力，模型文件统一放到 `ai/models/`（详见 `ai/models/README.md`）：

- **目标检测**：两种 YOLO 后端。Ultralytics（需 GPU）安装 `ultralytics` 后放入 `yolo.onnx`；OpenCV DNN（CPU 可用）放 ONNX + cfg。未放模型时目标检测自动禁用。
- **人脸识别（家人/陌生人）**：需 `face_recognition_sface_2021dec.onnx`（必需）与 `face_detection_yunet_2023mar.onnx`（可选，缺失回退到 Haar）。两者均来自 OpenCV Zoo，下载方式见 `ai/models/README.md`。阈值用环境变量 `FACE_THRESHOLD` 调整（默认 0.363）。
- **移动侦测 / 区域入侵 / 越界 / 连续性**：无需模型，开箱可用。

没有 SFace 模型时，人脸识别降级为「检测到人脸一律记为陌生人」，添加家人档案会失败；其它分析不受影响。本版本**不支持车牌识别**。

## 十、人脸识别使用流程

1. 在 `ai/models/` 放好 SFace 模型，重启 AI Worker，`GET /health` 应返回 `"face_model": true`。
2. 在「流管理」中，对需要识别的摄像头打开「人脸识别」开关。
3. 进入「家人人脸库」，为每位家人上传一张清晰正面照片，系统提取特征建档。
4. 之后画面中出现人脸时：匹配到档案记为「识别到家人」（label 为姓名），未匹配记为「发现陌生人」。
5. 事件可在「事件记录」「录像回放时间轴」按类型筛选，也可配置邮件通知。

## 十一、邮件通知使用流程

异常通知通过邮件发送，**按用户配置**（每个账号只用自己的 SMTP 与收件人）：

1. 用当前账号登录，进入左侧「邮件通知」。
2. 填写 SMTP 地址、端口、邮箱账号、授权码，选择是否 SSL/TLS（QQ/163 邮箱一般用 465 + SSL）。
3. 添加收件人邮箱，勾选需要发邮件的事件类型（如「发现陌生人」「区域入侵」）。移动侦测高频，默认不建议勾选。
4. 设置节流间隔（同一流同一类型的最小发送间隔，默认 300 秒），防止刷屏。
5. 点「发送测试邮件」验证配置，再点「保存配置」。
6. 配置保存在共享 PostgreSQL 中，内外网实例均生效；实际发信由内网实例产生告警时触发。

事件类型与平台内告警的对应关系：识别到家人 / 发现陌生人 / 区域入侵 / 越界 / 持续异常 / 人形 / 车辆 / 移动侦测。勾选「所有事件」可订阅全部。

## 十二、注意事项

- 联通云盘接口是逆向接口，token 有效期 7 天或 2 个月，网页端登录会把 token 踢下线（手机端不受影响）。
- 录像切片默认 120 秒，按流可配置。每个切片除单帧缩略图外，还会生成一张 4×3 的逐帧雪碧图（12 帧，单帧 160×90），供回放时间条拖动时预览画面；鼠标悬停时间条即可看到对应时刻的画面。旧录像（升级前已归档的切片）没有雪碧图，拖动时只显示时间点文字，属正常降级。
- 生命周期清理每天凌晨 3 点由内网实例执行，带 Redis 分布式锁。
- 公网实例的本地缓存只用于回放预拉取，不写云盘。
- 邮件通知用当前账号的 SMTP 配置；邮箱密码仅存数据库且不对外暴露，界面回显为 `********`。
- 邮件节流依赖外部 Redis（SetNX），同一用户+流+事件类型在间隔内只发一封；Redis 异常时不阻断通知。
- 家人人脸库按用户隔离，只有本人账号可见；人脸识别库与告警都基于共享数据库。

## 十三、CI/CD：自动构建并推送 Docker Hub

`.github/workflows/docker-publish.yml` 会在以下情况自动构建三个镜像并推送到 Docker Hub：

- 推送到 `main` / `master` 分支 → 打 `latest` 及分支名标签
- 推送 `v*` 标签（如 `v1.0.0`）→ 打语义化版本标签
- Pull Request → 只构建验证，不推送
- 手动触发（workflow_dispatch）

镜像同时支持 `linux/amd64` 和 `linux/arm64` 多架构。

### 首次配置（只需一次）

在 GitHub 仓库 `Settings → Secrets and variables → Actions → New repository secret` 添加两个 Secret：

| Secret 名 | 值 | 说明 |
|---|---|---|
| `DOCKERHUB_USERNAME` | 你的 Docker Hub 用户名 | 同时作为镜像命名空间（如 `wuben007`） |
| `DOCKERHUB_TOKEN` | Docker Hub Access Token | 在 Docker Hub → Account Settings → Security → New Access Token 生成，**不要用登录密码** |

配置完成后，任意一次 push 即可在 Actions 页看到构建过程；成功后 Docker Hub 上会出现三个仓库：

```
<username>/openhomesentry-backend
<username>/openhomesentry-ai
<username>/openhomesentry-web
```

> 安全说明：凭据只存放在 GitHub Secrets，不写入代码、Dockerfile 或 Compose 文件。部署时 `IMAGE_NS` 需与 `DOCKERHUB_USERNAME` 一致，才能拉到推送的镜像。

## 十四、目录结构

```
backend/          Go 后端（API + Hook + 定时任务 + 探测工具）
  Dockerfile       后端镜像（含 ffmpeg）
  cmd/server/     主服务
  cmd/probe/      云盘接口探测
  internal/       配置/模型/存储/服务/处理器/ZLM客户端
ai/               Python AI Worker
  Dockerfile       AI 镜像
web/              React 监控台
  Dockerfile       前端镜像（多阶段构建）
  nginx.conf       前端 nginx（/api 反代 + WebSocket）
deploy/           内外网 Docker Compose 配置
.github/workflows/ GitHub Actions（构建推送 Docker Hub）
docs/             本文档
```
