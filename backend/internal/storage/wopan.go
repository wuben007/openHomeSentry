package storage

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// WoPanAdapter 联通云盘个人 token 适配器
// 基于公开的逆向接口（与 AList/OpenList wopan 驱动同源）
// 接口可能变更，通过 Adapter 抽象隔离
type WoPanAdapter struct {
	AccessTok  string
	RefreshTok string
	FamilyID   string
	RootDirID  string
	// UploadDir 上传根目录（相对空间根），如 "HomeSentry"；录像按 UploadDir/流名称/日期/ 落盘
	UploadDir string
	http      *http.Client
	baseURL   string
	uploadURL string

	dirMu    sync.Mutex
	dirCache map[string]string
}

const (
	wopanBase   = "https://pan.wo.cn"
	wopanUpload = "https://tjupload.pan.wo.cn/openapi/client/upload2C"
	wopanIV     = "wNSOYIB1k1DjY5lA" // 16 bytes, 公开资料中的固定 IV
	chunkSize   = 8 * 1024 * 1024

	// 以下为逆向接口路径，来自 AList/OpenList wopan 驱动的公开实现。
	// 接口可能随官方版本变更；部署时请用 cmd/probe 实测，必要时调整这些常量。
	apiFileList = "/openapi/client/getFileList"
	apiDelete   = "/openapi/client/deleteFile"
	apiDownload = "/openapi/client/getDownloadUrl"
	apiMkdir    = "/openapi/client/createFolder"
)

func NewWoPanAdapter(access, refresh, family, rootDir string) *WoPanAdapter {
	return &WoPanAdapter{
		AccessTok: access, RefreshTok: refresh, FamilyID: family, RootDirID: rootDir,
		http:    &http.Client{Timeout: 60 * time.Second},
		baseURL: wopanBase, uploadURL: wopanUpload,
		dirCache: make(map[string]string),
	}
}

// SetUploadDir 设置上传根目录
func (w *WoPanAdapter) SetUploadDir(dir string) *WoPanAdapter {
	w.UploadDir = NormalizeUploadDir(dir, "HomeSentry")
	return w
}

type wopanResp struct {
	Code int         `json:"code"`
	Msg  string      `json:"msg"`
	Data interface{} `json:"data"`
}

func (w *WoPanAdapter) do(ctx context.Context, method, url string, body io.Reader, contentType string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", w.AccessTok)
	req.Header.Set("User-Agent", "Mozilla/5.0")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := w.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}

// fileTypeCode 文件类型映射
func fileTypeCode(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".bmp", ".gif":
		return "1"
	case ".mp4", ".mkv", ".avi", ".mov", ".flv", ".ts":
		return "2"
	case ".mp3", ".wav", ".flac":
		return "3"
	case ".doc", ".docx", ".pdf", ".txt":
		return "4"
	default:
		return "5"
	}
}

// encryptFileInfo AES-CBC 加密元数据（key = access_token 前16位）
func (w *WoPanAdapter) encryptFileInfo(info map[string]interface{}) (string, error) {
	key := w.AccessTok
	if len(key) < 16 {
		return "", fmt.Errorf("access_token too short for AES key")
	}
	plain, err := json.Marshal(info)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher([]byte(key[:16]))
	if err != nil {
		return "", err
	}
	// PKCS7 padding
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	padded := make([]byte, len(plain)+pad)
	copy(padded, plain)
	for i := len(plain); i < len(padded); i++ {
		padded[i] = byte(pad)
	}
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, []byte(wopanIV)).CryptBlocks(out, padded)
	return base64.StdEncoding.EncodeToString(out), nil
}

// Upload 分片上传（8MB/片）
func (w *WoPanAdapter) Upload(ctx context.Context, localPath, remoteDir string) (*ObjectInfo, error) {
	f, err := os.Open(localPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	stat, _ := f.Stat()
	fileName := filepath.Base(localPath)
	uniqueID := fmt.Sprintf("%d_%s", time.Now().UnixMilli(), RandomSuffix())

	// 获取目录 ID
	dirID, err := w.resolveDir(ctx, remoteDir)
	if err != nil {
		return nil, err
	}

	batchNo := time.Now().Format("20060102150405")
	var lastResp map[string]interface{}

	buf := make([]byte, chunkSize)
	partIndex := 0
	for {
		n, readErr := io.ReadFull(f, buf)
		if n == 0 {
			break
		}
		part := buf[:n]
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		_ = mw.WriteField("uniqueId", uniqueID)
		_ = mw.WriteField("accessToken", w.AccessTok)
		_ = mw.WriteField("fileName", fileName)
		_ = mw.WriteField("fileType", fileTypeCode(fileName))
		_ = mw.WriteField("spaceType", "0")
		_ = mw.WriteField("directoryId", dirID)
		_ = mw.WriteField("batchNo", batchNo)
		_ = mw.WriteField("partIndex", strconv.Itoa(partIndex))
		_ = mw.WriteField("isEnd", boolStr(readErr == io.EOF || n < chunkSize))
		fw, _ := mw.CreateFormFile("file", fileName)
		_, _ = fw.Write(part)
		_ = mw.Close()

		respBytes, err := w.do(ctx, http.MethodPost, w.uploadURL, &body, mw.FormDataContentType())
		if err != nil {
			return nil, err
		}
		var parsed map[string]interface{}
		if err := json.Unmarshal(respBytes, &parsed); err != nil {
			return nil, err
		}
		if code, _ := parsed["code"].(float64); code != 0 && code != 200 {
			return nil, fmt.Errorf("upload chunk failed: %s", string(respBytes))
		}
		lastResp = parsed
		partIndex++
		if readErr != nil {
			break
		}
	}
	if lastResp == nil {
		return nil, fmt.Errorf("empty file")
	}
	fileID := extractFileID(lastResp)
	return &ObjectInfo{
		FileID: fileID, Name: fileName, Path: joinCloudPath(w.UploadDir, remoteDir, fileName),
		Size: stat.Size(), ModTime: stat.ModTime(),
	}, nil
}

// Download 下载文件（用于预拉取兜底）
func (w *WoPanAdapter) Download(ctx context.Context, fileID, localPath string) error {
	u, err := w.GetDirectURL(ctx, fileID)
	if err != nil {
		return err
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	resp, err := w.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	out, err := os.Create(localPath)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, resp.Body)
	return err
}

// Delete 删除文件
func (w *WoPanAdapter) Delete(ctx context.Context, fileID string) error {
	endpoint := w.baseURL + apiDelete
	body := url.Values{"accessToken": {w.AccessTok}, "fileId": {fileID}, "spaceType": {"0"}}
	respBytes, err := w.do(ctx, http.MethodPost, endpoint, strings.NewReader(body.Encode()), "application/x-www-form-urlencoded")
	if err != nil {
		return err
	}
	var parsed wopanResp
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return err
	}
	if parsed.Code != 0 && parsed.Code != 200 {
		return fmt.Errorf("delete failed: %s", parsed.Msg)
	}
	return nil
}

// List 列出目录文件（含子目录，IsDir 标记）
func (w *WoPanAdapter) List(ctx context.Context, remoteDir string) ([]ObjectInfo, error) {
	dirID, err := w.resolveDir(ctx, remoteDir)
	if err != nil {
		return nil, err
	}
	return w.listByDirID(ctx, dirID, remoteDir)
}

// ListDirByID 按目录 ID 列出内容（供历史数据恢复递归遍历目录树）
func (w *WoPanAdapter) ListDirByID(ctx context.Context, dirID string) ([]ObjectInfo, error) {
	return w.listByDirID(ctx, dirID, "")
}

func (w *WoPanAdapter) listByDirID(ctx context.Context, dirID, remoteDir string) ([]ObjectInfo, error) {
	endpoint := w.baseURL + apiFileList
	body := url.Values{"accessToken": {w.AccessTok}, "directoryId": {dirID}, "spaceType": {"0"}}
	respBytes, err := w.do(ctx, http.MethodPost, endpoint, strings.NewReader(body.Encode()), "application/x-www-form-urlencoded")
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			List []map[string]interface{} `json:"list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return nil, err
	}
	if parsed.Code != 0 && parsed.Code != 200 && parsed.Data.List == nil {
		return nil, fmt.Errorf("list dir %s failed: %s", remoteDir, parsed.Msg)
	}
	out := make([]ObjectInfo, 0, len(parsed.Data.List))
	for _, item := range parsed.Data.List {
		name := fmt.Sprint(item["fileName"])
		isDir := toBool(item["isDir"]) || toBool(item["isDirectory"]) ||
			strings.EqualFold(fmt.Sprint(item["fileType"]), "dir") ||
			strings.EqualFold(fmt.Sprint(item["fileType"]), "folder") ||
			fmt.Sprint(item["fileType"]) == "0" && toBool(item["isDir"])
		mod := time.Time{}
		if s := fmt.Sprint(item["modifyTime"]); s != "" && s != "<nil>" {
			if ms := toInt64(item["modifyTime"]); ms > 0 {
				mod = time.UnixMilli(ms)
			}
		}
		out = append(out, ObjectInfo{
			FileID: fmt.Sprint(item["fid"]), Name: name,
			Size: toInt64(item["fileSize"]), Path: filepath.Join(remoteDir, name),
			ModTime: mod, IsDir: isDir,
		})
	}
	return out, nil
}

func toBool(v interface{}) bool {
	switch b := v.(type) {
	case bool:
		return b
	case float64:
		return b != 0
	case string:
		return b == "1" || strings.EqualFold(b, "true")
	}
	return false
}

// GetDirectURL 获取文件下载直链（302）
func (w *WoPanAdapter) GetDirectURL(ctx context.Context, fileID string) (string, error) {
	endpoint := w.baseURL + apiDownload
	body := url.Values{"accessToken": {w.AccessTok}, "fileId": {fileID}}
	respBytes, err := w.do(ctx, http.MethodPost, endpoint, strings.NewReader(body.Encode()), "application/x-www-form-urlencoded")
	if err != nil {
		return "", err
	}
	var parsed struct {
		Code int `json:"code"`
		Data struct {
			DownloadURL string `json:"downloadUrl"`
		} `json:"data"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return "", err
	}
	if parsed.Data.DownloadURL == "" {
		return "", fmt.Errorf("no direct url: %s", string(respBytes))
	}
	return parsed.Data.DownloadURL, nil
}

// Stat 查询文件信息
func (w *WoPanAdapter) Stat(ctx context.Context, fileID string) (*ObjectInfo, error) {
	list, err := w.List(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, o := range list {
		if o.FileID == fileID {
			return &o, nil
		}
	}
	return nil, ErrNotFound
}

// Probe 探测接口能力
func (w *WoPanAdapter) Probe(ctx context.Context) (*ProbeResult, error) {
	result := &ProbeResult{Details: make(map[string]string)}
	// 1. 上传目录（不存在则创建）
	dirID, derr := w.resolveDir(ctx, "")
	if derr != nil {
		result.Details["upload_dir"] = derr.Error()
	} else {
		result.Details["upload_dir"] = "ok, id=" + dirID + " path=" + w.UploadDir
	}
	// 2. 目录列表
	list, err := w.List(ctx, "")
	if err != nil {
		result.Details["list"] = err.Error()
	} else {
		result.ListSupported = true
		result.Details["list"] = fmt.Sprintf("ok, %d files", len(list))
	}
	// 2. 直链 + Range
	if len(list) > 0 {
		u, err := w.GetDirectURL(ctx, list[0].FileID)
		if err != nil {
			result.Details["direct_url"] = err.Error()
		} else {
			result.DirectURLSupported = true
			result.Details["direct_url"] = "ok"
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
			req.Header.Set("Range", "bytes=0-1023")
			resp, err := w.http.Do(req)
			if err != nil {
				result.Details["range"] = err.Error()
			} else {
				defer resp.Body.Close()
				result.RangeSupported = resp.StatusCode == http.StatusPartialContent
				result.Details["range"] = fmt.Sprintf("status=%d", resp.StatusCode)
			}
		}
	} else {
		result.Details["direct_url"] = "no files to test"
		result.Details["range"] = "no files to test"
	}
	// 3. 删除能力（仅探测接口可达性，不实际删除）
	endpoint := w.baseURL + apiDelete
	body := url.Values{"accessToken": {w.AccessTok}, "fileId": {"__probe_nonexistent__"}}
	respBytes, err := w.do(ctx, http.MethodPost, endpoint, strings.NewReader(body.Encode()), "application/x-www-form-urlencoded")
	if err != nil {
		result.Details["delete"] = err.Error()
	} else {
		var parsed wopanResp
		if err := json.Unmarshal(respBytes, &parsed); err == nil && parsed.Code != 0 && !strings.Contains(parsed.Msg, "token") {
			result.DeleteSupported = true
			result.Details["delete"] = "endpoint reachable"
		} else {
			result.Details["delete"] = string(respBytes)
		}
	}
	return result, nil
}

func (w *WoPanAdapter) resolveDir(ctx context.Context, remoteDir string) (string, error) {
	root := w.RootDirID
	if root == "" {
		root = "0"
	}
	full := joinCloudPath(w.UploadDir, remoteDir)
	if full == "" {
		return root, nil
	}

	w.dirMu.Lock()
	defer w.dirMu.Unlock()
	if w.dirCache == nil {
		w.dirCache = make(map[string]string)
	}
	if id, ok := w.dirCache[full]; ok {
		return id, nil
	}
	parent := root
	for _, seg := range strings.Split(full, "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		child := w.findChild(ctx, parent, seg)
		if child == "" {
			id, err := w.createFolder(ctx, parent, seg)
			if err != nil {
				// 联通云盘建目录接口未公开，失败时不要阻断录像：保持父目录继续上传，
				// 并在日志里说明，便于用户知道目录没建成。
				log.Printf("wopan: 创建目录 %q 失败(%v)，本次上传回退到父目录", seg, err)
				w.dirCache[full] = parent
				return parent, nil
			}
			child = id
		}
		parent = child
	}
	w.dirCache[full] = parent
	return parent, nil
}

// findChild 在 parent 下按名称查找子目录（找不到返回空串）
func (w *WoPanAdapter) findChild(ctx context.Context, parent, name string) string {
	items, err := w.listByDirID(ctx, parent, "")
	if err != nil {
		return ""
	}
	for _, it := range items {
		if it.IsDir && it.Name == name {
			return it.FileID
		}
	}
	return ""
}

// createFolder 创建目录（接口未公开，失败由调用方降级处理）
func (w *WoPanAdapter) createFolder(ctx context.Context, parent, name string) (string, error) {
	body := url.Values{
		"accessToken": {w.AccessTok}, "directoryId": {parent},
		"fileName": {name}, "folderName": {name}, "spaceType": {"0"},
	}
	respBytes, err := w.do(ctx, http.MethodPost, w.baseURL+apiMkdir, strings.NewReader(body.Encode()), "application/x-www-form-urlencoded")
	if err != nil {
		return "", err
	}
	var parsed struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Fid      string `json:"fid"`
			FileID   string `json:"fileId"`
			ID       string `json:"id"`
			FileName string `json:"fileName"`
		} `json:"data"`
	}
	if err := json.Unmarshal(respBytes, &parsed); err != nil {
		return "", err
	}
	if parsed.Code != 0 && parsed.Code != 200 {
		return "", fmt.Errorf("code=%d %s", parsed.Code, parsed.Msg)
	}
	id := parsed.Data.Fid
	if id == "" {
		id = parsed.Data.FileID
	}
	if id == "" {
		id = parsed.Data.ID
	}
	if id == "" {
		// 有些实现只返回成功、需要再列一次目录拿 id
		id = w.findChild(ctx, parent, name)
	}
	if id == "" {
		return "", fmt.Errorf("create folder %s returned no id", name)
	}
	return id, nil
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func extractFileID(resp map[string]interface{}) string {
	if data, ok := resp["data"].(map[string]interface{}); ok {
		for _, k := range []string{"fid", "fileId", "id"} {
			if v, ok := data[k]; ok {
				return fmt.Sprint(v)
			}
		}
	}
	return fmt.Sprint(resp["data"])
}

func toInt64(v interface{}) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case string:
		i, _ := strconv.ParseInt(n, 10, 64)
		return i
	default:
		return 0
	}
}

func RandomSuffix() string {
	return fmt.Sprintf("%x", time.Now().UnixNano())
}
