# oga-chrome：带音频的和目取流网关镜像

## 背景

原镜像 `wufei2019/open-ga`（Alpine + 开源 Chromium）只能推纯视频，没有音频。

排查结论：**Linux 下换浏览器编不出 AAC**。实测开源 Chromium 158 与 Google Chrome 159 的
`AudioEncoder.isConfigSupported('mp4a.40.2')` 均返回 `false`；
`MediaRecorder('audio/mp4')` 虽可用，但封装的是 Opus（`Opus`/`dOps` fourcc），不是 AAC。
这是 Linux 平台不带专有 AAC 编码器的限制。

## 方案

在 `andmu-bridge/index.js` 里把音频改为 PCM 路线：

1. 浏览器用 `createMediaElementSource` + `ScriptProcessor` 抓 PCM；
2. 48kHz 立体声降采样到 16kHz 单声道（f32le，约 32KB/s），经 CDP `Runtime.bindingCalled` 推给 Node；
3. Node 端每路流起一个常驻 ffmpeg：`-f f32le -ar 16000 -ac 1 -i pipe:0 -c:a aac -b:a 32k -f adts pipe:1`；
4. 解析 stdout 的 ADTS 帧（0xFFF 同步 + frameLength），剥掉 7 字节头得到 raw AAC，
   配 ASC `0x14 0x10`（AAC-LC / 16kHz / mono）送入现有 TSMuxer 封装进 TS。

视频编码链路（WebCodecs H.264）保持不变。

## 构建

准备两个不入库的本地文件：

```bash
# 1. Google Chrome deb（约 145MB，宿主机下载后 COPY，避免容器内走国际源极慢）
curl -L -o google-chrome-stable.deb \
  https://dl.google.com/linux/direct/google-chrome-stable_current_amd64.deb

# 2. 静态 rg 网关二进制（从当前运行镜像导出）
CID=$(docker create openhome-sentry/open-ga:pumpfix11)
docker cp "$CID:/usr/local/bin/rg" bin/rg
docker rm "$CID"
```

构建：

```bash
docker build --progress=plain -t openhome-sentry/open-ga:audio-aac .
```

然后在 `deploy/.env` 设置 `OGA_IMAGE=openhome-sentry/open-ga:audio-aac`，并重建容器：

```bash
docker compose -f docker-compose.full.yml up -d --force-recreate oga
```

容器重建后推流目标会丢失，需重新配置（见 `deploy/oga-setup.sh` 的 push 步骤）：

```bash
TOK=$(curl -s -X POST -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"<OGA_ADMIN_PASS>"}' http://127.0.0.1:8081/api/login \
  | node -e "let d='';process.stdin.on('data',c=>d+=c);process.stdin.on('end',()=>console.log(JSON.parse(d).token))")
curl -s -X POST -H "X-RG-Token: $TOK" -H 'Content-Type: application/json' \
  -d '{"url":"rtmp://zlm:1935/live/andmu_64f2fb02141e"}' \
  http://127.0.0.1:8081/api/streams/andmu_64f2fb02141e/push
```

## 验证

```bash
# bridge 音频帧统计（audio_frames > 0 即成功）
docker compose -f docker-compose.full.yml exec -T oga \
  wget -qO- http://127.0.0.1:1985/health

# ZLM 流应有 h264 + aac 两条轨道
docker compose -f docker-compose.full.yml exec -T vms-api \
  ffprobe -v error -show_entries stream=codec_type,codec_name \
  -of csv=p=0 http://zlm:80/live/andmu_64f2fb02141e.live.flv

# 录像分片应有音轨
ffprobe -v error -show_entries stream=codec_type,codec_name \
  -of csv=p=0 <cache>/andmu_64f2fb02141e_*_seg.mp4
```
