package zlm

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Client struct {
	baseURL    string // API 调用地址（容器内可达）
	playBaseURL string // 浏览器播放地址（对外可达），留空则同 baseURL
	secret     string
	http       *http.Client
}

func New(apiURL, playURL, secret string) *Client {
	if playURL == "" { playURL = apiURL }
	return &Client{
		baseURL: strings.TrimRight(apiURL, "/"),
		playBaseURL: strings.TrimRight(playURL, "/"),
		secret: secret,
		http: &http.Client{Timeout: 10 * time.Second},
	}
}

func (c *Client) call(path string, params map[string]string) (map[string]interface{}, error) {
	u, _ := url.Parse(c.baseURL + path)
	q := u.Query()
	if c.secret != "" { q.Set("secret", c.secret) }
	for k, v := range params { q.Set(k, v) }
	u.RawQuery = q.Encode()
	resp, err := c.http.Get(u.String())
	if err != nil { return nil, err }
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil { return nil, err }
	var out map[string]interface{}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("invalid zlm response: %s", string(body))
	}
	if code, ok := out["code"].(float64); ok && code != 0 {
		return nil, fmt.Errorf("zlm error %v: %v", code, out["msg"])
	}
	return out, nil
}

// GetMediaList 获取流列表
func (c *Client) GetMediaList() ([]map[string]interface{}, error) {
	r, err := c.call("/index/api/getMediaList", nil)
	if err != nil { return nil, err }
	data, _ := r["data"].([]interface{})
	out := make([]map[string]interface{}, 0, len(data))
	for _, item := range data {
		if m, ok := item.(map[string]interface{}); ok { out = append(out, m) }
	}
	return out, nil
}

// AddStreamProxy 添加拉流代理
func (c *Client) AddStreamProxy(app, stream, originURL string) (interface{}, error) {
	r, err := c.call("/index/api/addStreamProxy", map[string]string{
		"app": app, "stream": stream, "url": originURL, "enable": "1",
	})
	return r["data"], err
}

// DelStreamProxy 删除拉流代理
func (c *Client) DelStreamProxy(key string) error {
	_, err := c.call("/index/api/delStreamProxy", map[string]string{"key": key})
	return err
}

// GetSnap 截图（保存到 ZLM 服务器本地，返回路径）
func (c *Client) GetSnap(app, stream string) (string, error) {
	r, err := c.call("/index/api/getSnap", map[string]string{
		"app": app, "stream": stream, "timeout_sec": "10",
	})
	if err != nil { return "", err }
	path, _ := r["data"].(string)
	return path, nil
}

// StartRecord / StopRecord 录制控制（MP4 录制）
func (c *Client) StartRecord(app, stream, filePath string) error {
	params := map[string]string{"app": app, "stream": stream, "type": "1"}
	if filePath != "" { params["file_path"] = filePath }
	_, err := c.call("/index/api/startRecord", params)
	return err
}
func (c *Client) StopRecord(app, stream string) error {
	_, err := c.call("/index/api/stopRecord", map[string]string{"app": app, "stream": stream, "type": "1"})
	return err
}

// PlayURL 生成播放地址（用浏览器可达的 playBaseURL）
// 新版 ZLM(>=2024) 的 HTTP-FLV 后缀为 .live.flv，HLS 为 /{stream}/hls.m3u8
func (c *Client) PlayURL(app, stream, schema string) string {
	return c.playURL(c.playBaseURL, app, stream, schema)
}

// PlayURLInternal 生成服务端（ffmpeg / 后端进程）可用的播放地址。
// 浏览器侧 playBaseURL 可能是同源相对路径（如 /zlm），ffmpeg 无法直接使用，
// 因此服务端必须走容器内绝对地址（ZLM_API_URL）。
func (c *Client) PlayURLInternal(app, stream, schema string) string {
	return c.playURL(c.baseURL, app, stream, schema)
}

func (c *Client) playURL(base, app, stream, schema string) string {
	switch schema {
	case "hls":
		return fmt.Sprintf("%s/%s/%s/hls.m3u8", base, app, stream)
	case "flv":
		return fmt.Sprintf("%s/%s/%s.live.flv", base, app, stream)
	case "ts":
		return fmt.Sprintf("%s/%s/%s.live.ts", base, app, stream)
	case "rtc":
		return fmt.Sprintf("%s/index/api/webrtc?app=%s&stream=%s&type=play", base, app, stream)
	default:
		return fmt.Sprintf("%s/%s/%s.live.flv", base, app, stream)
	}
}
