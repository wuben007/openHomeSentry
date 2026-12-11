# HomeSentry 部署指南

## 一、系统架构

HomeSentry 采用**单实例全功能**部署：一套服务同时负责 ZLM 取流、AI 分析、录像切片、告警产生、云盘归档与回放消费。

- **应用服务**：Go 后端（API + Hook + 录制 + 调度 + 恢复）、Python AI Worker、React 前端（nginx）
- **外部依赖**：PostgreSQL（权威业务数据）、Redis（缓存 / 告警节流 / 任务锁）、联通云盘（录像权威存储）
- **历史数据**：录像切片以文件名承载流 ID 与时间戳，存于联通云盘；本地数据库仅存索引，可随时从云盘重建

不再区分内网/外网实例，也不再做多实例角色划分。需要多机分担时，可按需自行扩展，但核心部署目标是一套服务跑通全部能力。

## 二、前置准备

1. 外部 PostgreSQL（建议 14+），创建数据库 `vms`。
2. 外部 Redis（建议 6+）。
3. 联通云盘个人账号的 `access_token` 和 `refresh_token`。
4. ZLMediaKit 服务，开启 HTTP API 和 Hook。
5. 本机安装 `ffmpeg`（录制与缩略图依赖；Docker 镜像已内置）。

## 三、配置

```bash
cd backend
cp .env.example .env
# 编辑 .env，填写：
#   DB_HOST / DB_PORT / DB_USER / DB_PASSWORD / DB_NAME
#   REDIS_ADDR / REDIS_PASSWORD
#   WOPAN_ACCESS_TOKEN / WOPAN_REFRESH_TOKEN / WOPAN_ROOT_DIR_ID
#   ZLM_API_URL / ZLM_PLAY_URL / ZLM_SECRET / ZLM_HOOK_TOKEN
#   JWT_SECRET（务必修改）
#   RESTORE_ON_START（默认 true，启动自动从云盘恢复索引）
```

## 四、第一步：探测联通云盘接口（必做）

```bash
cd backend
chmod +x scripts/probe_and_configure.sh
./scripts/probe_and_configure.sh
```

脚本会验证三项能力并写入回放模式配置：

| 探测项 | 用途 | 不可用时的降级 |
|---|---|---|
| 直链 Range | 秒开、边下边播 | 预拉取回源（首帧几秒等待） |
| 删除接口 | 过期录像自动清理 | 标记过期 + 手动清理 |
| 目录列表 | 文件检索与历史数据恢复 | 无法列出云盘文件 |

目录列表能力是「从联通云盘恢复历史数据」的前提，务必确认可用。

## 五、ZLM Hook 配置

在 ZLMediaKit 配置文件（`config.ini`）的 `[hook]` 段：

```ini
[hook]
enable=1
on_publish=http://<服务IP>:8081/index/hook/on_publish?token=<ZLM_HOOK_TOKEN>
on_play=http://<服务IP>:8081/index/hook/on_play?token=<ZLM_HOOK_TOKEN>
on_stream_changed=http://<服务IP>:8081/index/hook/on_stream_changed?token=<ZLM_HOOK_TOKEN>
on_stream_none_reader=http://<服务IP>:8081/index/hook/on_stream_none_reader?token=<ZLM_HOOK_TOKEN>
on_server_keepalive=http://<服务IP>:8081/index/hook/on_server_keepalive?token=<ZLM_HOOK_TOKEN>
```

## 六、启动

### 本地开发

```bash
# 后端
cd backend && go run ./cmd/server

# AI Worker
cd ai && pip install -r requirements.txt && python worker.py

# 前端
cd web && npm install && npm run dev
```

### Docker 部署

Compose 默认从 Docker Hub 拉取镜像（命名空间 `wuben007`），同时保留本地构建能力。

```bash
# 单实例（从 Docker Hub 拉取）
cd deploy && docker compose -f docker-compose.yml up -d

# 使用本地源码构建（改了代码尚未推镜像时）
cd deploy && docker compose -f docker-compose.yml up -d --build

# 用其它 Docker Hub 命名空间
IMAGE_NS=yourname docker compose -f docker-compose.yml up -d
```

> `docker-compose.internal.yml` 与 `docker-compose.external.yml` 为兼容旧脚本保留，内容均与主文件相同（单实例全功能），建议统一使用 `docker-compose.yml`。

前端已集成进 Compose（nginx 容器，80 端口），并把 `/api` 反向代理到后端、支持 WebSocket。访问 `http://<主机IP>/` 即可，无需单独起 5173 开发服务。

三个镜像说明：

| 镜像 | 用途 | 端口 |
|---|---|---|
| `openhomesentry-backend` | API + Hook + 录制 + 调度 + 恢复（含 ffmpeg） | 8080 / 8081 |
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

**ZLM 播放地址格式**：新版 ZLM 的 HTTP-FLV 后缀是 `.live.flv`（如 `/live/cam001.live.flv`），HLS 是 `/{app}/{stream}/hls.m3u8`，不是旧版的 `/live/cam001.flv`。后端 `PlayURL` 已按新版格式生成；容器内 API 地址用 `ZLM_API_URL`，浏览器播放地址用 `ZLM_PLAY_URL`。

## 七、历史数据恢复（从联通云盘重建索引）

录像切片的**权威数据在联通云盘**，本地 PostgreSQL 只保存索引。当数据库重建、迁移机器或误删索引时，可从云盘目录恢复：

- 录像切片文件名格式：`{streamID}_YYYYMMDD_HHMMSS.mp4`，例如 `cam001_20261210_183000.mp4`
- 缩略图：`{同名前缀}_snap.jpg`；逐帧雪碧图：`{同名前缀}_sprite.jpg`
- 兼容历史路径：`{zone}/{streamID}/{date}/` 与 `{streamID}/{date}/` 均可识别

恢复方式：

1. **启动自动恢复**：`RESTORE_ON_START=true`（默认），服务启动后台扫描云盘并重建索引。
2. **界面手动恢复**：进入「数据恢复」页，可先「预览云盘」查看可恢复数量，再点「从云盘恢复历史数据」；也可选择指定流仅恢复该流。
3. **API**：

```bash
# 预览（只统计不写库）
curl -X POST 'http://<host>:8080/api/v1/restore/scan?preview=true' -H 'Authorization: Bearer <token>'

# 全量恢复
curl -X POST 'http://<host>:8080/api/v1/restore/scan' -H 'Authorization: Bearer <token>'

# 指定流恢复
curl -X POST 'http://<host>:8080/api/v1/restore/scan?stream_id=cam001' -H 'Authorization: Bearer <token>'

# 恢复记录
curl 'http://<host>:8080/api/v1/restore/records' -H 'Authorization: Bearer <token>'
```

恢复过程是幂等的：按云盘文件 ID 或（流 + 开始时间）去重，已存在的切片会跳过；缺失的流会按流 ID 自动补建。恢复后的快照/雪碧图会重新关联，回放时间条预览照常可用。

注意：AI 事件与告警属于数据库派生数据，不在云盘中，恢复录像切片后历史事件不会自动重建；如需保留，请另做数据库备份。

## 八、录像保留与生命周期

- 每条流可配置 `retention_days`（录像保留天数）、`record_schedule`（录制时段）、`alert_retention_days`（告警片段独立保留期）。
- 每天凌晨 3 点执行过期清理：删除云盘文件并标记索引为 `deleted`。带任务锁避免重复执行。
- 恢复时若切片原始保留期已过，会以恢复时刻为起点重新计算保留期，避免刚恢复就被清理。

## 九、注意事项

- 联通云盘接口是逆向接口，token 有效期 7 天或 2 个月，网页端登录会把 token 踢下线（手机端不受影响）。
- 录像切片默认 120 秒，按流可配置。每个切片除单帧缩略图外，还会生成一张 4×3 的逐帧雪碧图（12 帧，单帧 160×90），供回放时间条拖动时预览画面。
- 邮件通知用当前账号的 SMTP 配置；邮箱密码仅存数据库且不对外暴露，界面回显为 `********`。
- 邮件节流依赖外部 Redis（SetNX），同一用户+流+事件类型在间隔内只发一封；Redis 异常时不阻断通知。
- 家人人脸库按用户隔离，只有本人账号可见。

## 十、CI/CD：自动构建并推送 Docker Hub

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

> 安全说明：凭据只存放在 GitHub Secrets，不写入代码、Dockerfile 或 Compose 文件。部署时 `IMAGE_NS` 需与 `DOCKERHUB_USERNAME` 一致，才能拉到推送的镜像。

## 十一、目录结构

```
backend/          Go 后端（API + Hook + 定时任务 + 恢复 + 探测工具）
  Dockerfile       后端镜像（含 ffmpeg）
  cmd/server/      主服务
  cmd/probe/       云盘接口探测
  internal/restore/ 云盘历史数据恢复
ai/               Python AI Worker
web/              React 监控台（含数据恢复页）
deploy/           Docker Compose 配置（单实例 + 本机演示）
.github/workflows/ GitHub Actions（构建推送 Docker Hub）
docs/             本文档
```
