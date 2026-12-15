# 取流网关：Debian + Google Chrome + ffmpeg
#
# 音频方案（重要）：Linux 版 Chrome/Chromium 的 WebCodecs 都不带 AAC 编码器，
# 实测 isConfigSupported('mp4a.40.2')=false、MediaRecorder(audio/mp4) 里是 Opus，
# 所以换浏览器编不出 AAC。真正的解法在 andmu-bridge/index.js：
#   浏览器抓 PCM(16k mono) -> CDP 推 Node -> ffmpeg 编 AAC -> 封装进 TS。
# 这里用 Google Chrome 仅为替换 Alpine 开源 Chromium（行为更稳定），
# ffmpeg 才是音频编码的关键。
#
# 构建前需准备两个本地文件（见 README.md）：
#   google-chrome-stable.deb  —— 宿主机下载：curl -L -o ... https://dl.google.com/linux/direct/google-chrome-stable_current_amd64.deb
#   bin/rg                    —— 从旧镜像导出：docker cp <container>:/usr/local/bin/rg bin/rg
FROM node:22-bookworm

ENV DEBIAN_FRONTEND=noninteractive TZ=Asia/Shanghai

# 替换为华为云国内源，避免容器内走国际源极慢（实测 apt-get update 194s）
RUN sed -i 's|http://deb.debian.org/debian|https://repo.huaweicloud.com/debian|g; s|http://deb.debian.org/debian-security|https://repo.huaweicloud.com/debian-security|g' /etc/apt/sources.list.d/debian.sources 2>/dev/null || true

# Chrome 依赖较多，apt install 会自动拉全依赖；deb 由宿主机下载后 COPY，避开容器内慢下载
COPY google-chrome-stable.deb /tmp/chrome.deb
RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        fonts-liberation fonts-noto-core \
        libasound2 libatk-bridge2.0-0 libatk1.0-0 libcups2 libdrm2 \
        libgbm1 libgtk-3-0 libnspr4 libnss3 libx11-xcb1 libxcomposite1 \
        libxdamage1 libxfixes3 libxkbcommon0 libxrandr2 xdg-utils \
        ffmpeg \
    && apt-get install -y /tmp/chrome.deb \
    && rm -f /tmp/chrome.deb \
    && apt-get clean && rm -rf /var/lib/apt/lists/* \
    && google-chrome --version

# 静态编译的 rg 网关 + 桥接脚本（从运行镜像原样导出）
COPY bin/rg /usr/local/bin/rg
COPY andmu-bridge /opt/rg/andmu-bridge
RUN chmod +x /usr/local/bin/rg && mkdir -p /data && chmod 700 /data

ENV RG_LISTEN=0.0.0.0:8080 \
    RG_DATA_DIR=/data \
    RG_RTSP_BIND=0.0.0.0 \
    RG_RTSP_PORT=8554 \
    RG_ANDMU_BRIDGE_ENABLED=1 \
    RG_ANDMU_BRIDGE_NODE=node \
    RG_ANDMU_BRIDGE_SCRIPT=/opt/rg/andmu-bridge/index.js \
    RG_ANDMU_BRIDGE_EDGE_BIN=/usr/bin/google-chrome \
    ANDMU_BRIDGE_HEADLESS=1

EXPOSE 8080/tcp 8554/tcp 8555/udp
VOLUME ["/data"]
ENTRYPOINT ["/usr/local/bin/rg"]
