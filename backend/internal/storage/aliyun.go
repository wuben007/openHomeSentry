package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// AliyunAdapter 阿里云盘适配器（www.aliyundrive.com 个人版 OpenAPI）
// 认证：Bearer access_token；access_token 由 refresh_token 换取（2小时有效，自动刷新）。
// 接口可能与官方版本变更，统一在常量区便于调整。
type AliyunAdapter struct {
	mu           sync.RWMutex
	AccessToken  string
	RefreshToken string
	DriveID      string
	RootDirID    string
	http         *http.Client
	baseURL      string
	authURL      string
	tokenExpires time.Time
	onToken      func(access, refresh, driveID string, expires time.Time) // token 刷新回调（持久化）
}

const (
	aliyunBase      = "https://api.aliyundrive.com"
	aliyunAuth      = "https://auth.aliyundrive.com"
	aliyunChunkSize = 4 * 1024 * 1024 // 4MB 分片

	apiAliList     = "/adrive/v3/file/list"
	apiAliCreate   = "/v2/file/create"
	apiAliComplete = "/v2/file/complete"
	apiAliDelete   = "/v2/file/delete"
	apiAliGetFile  = "/v2/file/get"
	apiAliDownload = "/v2/file/get_download_url"
	apiAliSpace    = "/v2/user/get" // 返回 default_drive_id；旧路径 /adrive/v1/user/getDriveInfo 已废弃(404)
)

// NewAliyunAdapter 创建阿里云盘适配器
func NewAliyunAdapter(access, refresh, driveID, rootDirID string) *AliyunAdapter {
	return &AliyunAdapter{
		AccessToken: access, RefreshToken: refresh, DriveID: driveID,
		RootDirID: rootDirID, http: &http.Client{Timeout: 120 * time.Second},
		baseURL: aliyunBase, authURL: aliyunAuth,
	}
}

// SetTokenCallback 设置 token 刷新回调（用于持久化回数据库）
func (a *AliyunAdapter) SetTokenCallback(cb func(access, refresh, driveID string, expires time.Time)) {
	a.onToken = cb
}

// RefreshAccessToken 用 refresh_token 换取 access_token
func (a *AliyunAdapter) RefreshAccessToken(ctx context.Context) error {
	if a.RefreshToken == "" {
		return fmt.Errorf("refresh_token is empty")
	}
	body := map[string]string{"grant_type": "refresh_token", "refresh_token": a.RefreshToken}
	data, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, a.authURL+"/v2/account/token", bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var parsed struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		DriveID      string `json:"drive_id"`
		NickName     string `json:"nick_name"`
		ExpiresIn    int64  `json:"expires_in"`
		Code         string `json:"code"`
		Message      string `json:"message"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return err
	}
	if parsed.Code != "" || parsed.AccessToken == "" {
		return fmt.Errorf("refresh token failed: %s %s", parsed.Code, parsed.Message)
	}
	a.mu.Lock()
	a.AccessToken = parsed.AccessToken
	if parsed.RefreshToken != "" {
		a.RefreshToken = parsed.RefreshToken
	}
	if parsed.DriveID != "" {
		a.DriveID = parsed.DriveID
	}
	expires := time.Now().Add(time.Duration(parsed.ExpiresIn) * time.Second)
	if parsed.ExpiresIn <= 0 {
		expires = time.Now().Add(2 * time.Hour)
	}
	a.tokenExpires = expires
	a.mu.Unlock()
	if a.onToken != nil {
		a.onToken(a.AccessToken, a.RefreshToken, a.DriveID, expires)
	}
	return nil
}

// EnsureToken 确保 access_token 有效（过期前 5 分钟自动刷新）
func (a *AliyunAdapter) EnsureToken(ctx context.Context) error {
	a.mu.RLock()
	tok, exp := a.AccessToken, a.tokenExpires
	a.mu.RUnlock()
	if tok == "" {
		return a.RefreshAccessToken(ctx)
	}
	if !exp.IsZero() && time.Now().Add(5*time.Minute).After(exp) {
		return a.RefreshAccessToken(ctx)
	}
	return nil
}

func (a *AliyunAdapter) do(ctx context.Context, method, path string, body interface{}) ([]byte, error) {
	if err := a.EnsureToken(ctx); err != nil {
		return nil, err
	}
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.baseURL+path, reader)
	if err != nil {
		return nil, err
	}
	a.mu.RLock()
	req.Header.Set("Authorization", "Bearer "+a.AccessToken)
	a.mu.RUnlock()
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Referer", "https://www.aliyundrive.com/")
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("aliyun api %s -> %d: %s", path, resp.StatusCode, string(raw))
	}
	// token 失效，尝试刷新重试一次
	var chk struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(raw, &chk) == nil && (chk.Code == "AccessTokenInvalid" || strings.Contains(chk.Code, "Unauthorized")) {
		if err := a.RefreshAccessToken(ctx); err == nil {
			return a.do(ctx, method, path, body)
		}
	}
	return raw, nil
}

// aliyunFile 阿里云盘文件节点
type aliyunFile struct {
	FileID       string    `json:"file_id"`
	Name         string    `json:"name"`
	Type         string    `json:"type"` // file | folder
	Size         int64     `json:"size"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	ParentFileID string    `json:"parent_file_id"`
	DriveID      string    `json:"drive_id"`
}

// GetDriveInfo 获取 driveId（若未配置）
func (a *AliyunAdapter) GetDriveInfo(ctx context.Context) error {
	raw, err := a.do(ctx, http.MethodPost, apiAliSpace, map[string]interface{}{})
	if err != nil {
		return err
	}
	var parsed struct {
		DefaultDriveID string `json:"default_drive_id"`
		RootFileID     string `json:"root_file_id"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return err
	}
	if parsed.DefaultDriveID != "" {
		a.DriveID = parsed.DefaultDriveID
	}
	if parsed.RootFileID != "" && (a.RootDirID == "" || a.RootDirID == "root") {
		a.RootDirID = parsed.RootFileID
	}
	// 把补全的 drive_id / root_file_id 回写数据库，避免每次启动重新探测
	if parsed.DefaultDriveID != "" && a.onToken != nil {
		a.onToken(a.AccessToken, a.RefreshToken, a.DriveID, a.tokenExpires)
	}
	return nil
}

// ensureDrive 确保 drive_id 已就绪
// 阿里云盘 v3 接口在 drive_id 为空时会走「分享」分支并报
// InvalidParameter.ShareId,DriveId: drive_id and share_id are mutually exclusive，
// 所以任何列目录/上传动作前都必须先补全 drive_id。
func (a *AliyunAdapter) ensureDrive(ctx context.Context) error {
	if a.DriveID != "" {
		return nil
	}
	return a.GetDriveInfo(ctx)
}

// ensureDir 递归确保目录存在，返回根目录 fileId（简化：所有文件上传到 RootDirID，
// 目录层级通过文件名前缀体现，与 wopan adapter 行为一致，便于恢复扫描兼容）。
func (a *AliyunAdapter) ensureDir(ctx context.Context, remoteDir string) (string, error) {
	if a.DriveID == "" || a.RootDirID == "" {
		if err := a.GetDriveInfo(ctx); err != nil {
			return "", err
		}
	}
	return a.RootDirID, nil
}

// Upload 上传文件：create -> 分片 PUT -> complete
func (a *AliyunAdapter) Upload(ctx context.Context, localPath, remoteDir string) (*ObjectInfo, error) {
	f, err := os.Open(localPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	stat, _ := f.Stat()
	fileName := filepath.Base(localPath)
	parentID, err := a.ensureDir(ctx, remoteDir)
	if err != nil {
		return nil, err
	}

	// 1. create（无论大小文件都带 part_info_list，create 响应的每个 part 直接带 upload_url）
	var createResp struct {
		FileID       string `json:"file_id"`
		UploadID     string `json:"upload_id"`
		DriveID      string `json:"drive_id"`
		PartInfoList []struct {
			PartNumber int    `json:"part_number"`
			UploadURL  string `json:"upload_url"`
		} `json:"part_info_list"`
		Exist   bool   `json:"exist"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	createBody := map[string]interface{}{
		"drive_id":        a.DriveID,
		"parent_file_id":  parentID,
		"name":            fileName,
		"type":            "file",
		"check_name_mode": "auto_rename",
		"size":            stat.Size(),
	}
	createBody["part_info_list"] = buildPartInfo(stat.Size())
	raw, err := a.do(ctx, http.MethodPost, apiAliCreate, createBody)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &createResp); err != nil {
		return nil, err
	}
	if createResp.Code != "" && !createResp.Exist {
		return nil, fmt.Errorf("aliyun create failed: %s %s", createResp.Code, createResp.Message)
	}
	if createResp.Exist {
		return &ObjectInfo{FileID: createResp.FileID, Name: fileName, Path: filepath.Join(remoteDir, fileName), Size: stat.Size(), ModTime: stat.ModTime()}, nil
	}

	// 2. 分片上传：按 create 返回的 part_info_list 顺序 PUT（每个 part 自带 upload_url）
	if len(createResp.PartInfoList) == 0 {
		return nil, fmt.Errorf("aliyun create returned no part_info_list: %s", string(raw))
	}
	for i, part := range createResp.PartInfoList {
		buf := make([]byte, aliyunChunkSize)
		n, _ := io.ReadFull(f, buf)
		if n == 0 {
			break
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodPut, part.UploadURL, bytes.NewReader(buf[:n]))
		resp, err := a.http.Do(req)
		if err != nil {
			return nil, err
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusConflict {
			return nil, fmt.Errorf("upload part %d failed: %d", i, resp.StatusCode)
		}
	}

	// 3. complete
	_, err = a.do(ctx, http.MethodPost, apiAliComplete, map[string]interface{}{
		"drive_id": a.DriveID, "file_id": createResp.FileID, "upload_id": createResp.UploadID,
	})
	if err != nil {
		return nil, err
	}
	return &ObjectInfo{FileID: createResp.FileID, Name: fileName, Path: filepath.Join(remoteDir, fileName), Size: stat.Size(), ModTime: stat.ModTime()}, nil
}

func buildPartInfo(size int64) []map[string]interface{} {
	n := int((size + aliyunChunkSize - 1) / aliyunChunkSize)
	parts := make([]map[string]interface{}, 0, n)
	for i := 1; i <= n; i++ {
		parts = append(parts, map[string]interface{}{"part_number": i})
	}
	return parts
}

// Download 下载文件
func (a *AliyunAdapter) Download(ctx context.Context, fileID, localPath string) error {
	u, err := a.GetDirectURL(ctx, fileID)
	if err != nil {
		return err
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	resp, err := a.http.Do(req)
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

// Delete 删除文件（阿里云盘为软删除到回收站）
func (a *AliyunAdapter) Delete(ctx context.Context, fileID string) error {
	_, err := a.do(ctx, http.MethodPost, apiAliDelete, map[string]interface{}{
		"drive_id": a.DriveID, "file_id": fileID,
	})
	return err
}

// List 列出目录文件
func (a *AliyunAdapter) List(ctx context.Context, remoteDir string) ([]ObjectInfo, error) {
	dirID := a.RootDirID
	if remoteDir != "" && remoteDir != "/" {
		dirID = remoteDir // 允许直接传 fileId
	}
	return a.ListDirByID(ctx, dirID)
}

// ListDirByID 按目录 fileId 列出内容（恢复扫描递归用）
func (a *AliyunAdapter) ListDirByID(ctx context.Context, dirID string) ([]ObjectInfo, error) {
	if err := a.ensureDrive(ctx); err != nil {
		return nil, err
	}
	out := make([]ObjectInfo, 0)
	marker := ""
	for {
		body := map[string]interface{}{
			"drive_id": a.DriveID, "parent_file_id": dirID, "limit": 200,
			"order_by": "name", "order_direction": "ASC", "type": "",
		}
		if marker != "" {
			body["marker"] = marker
		}
		raw, err := a.do(ctx, http.MethodPost, apiAliList, body)
		if err != nil {
			return nil, err
		}
		var parsed struct {
			Items      []aliyunFile `json:"items"`
			NextMarker string       `json:"next_marker"`
			Code       string       `json:"code"`
			Message    string       `json:"message"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return nil, err
		}
		if parsed.Code != "" {
			return nil, fmt.Errorf("aliyun list failed: %s %s", parsed.Code, parsed.Message)
		}
		for _, it := range parsed.Items {
			out = append(out, ObjectInfo{
				FileID: it.FileID, Name: it.Name, Path: it.Name,
				Size: it.Size, ModTime: it.UpdatedAt, IsDir: it.Type == "folder" || it.Type == "dir",
			})
		}
		if parsed.NextMarker == "" {
			break
		}
		marker = parsed.NextMarker
	}
	return out, nil
}

// GetDirectURL 获取下载直链
func (a *AliyunAdapter) GetDirectURL(ctx context.Context, fileID string) (string, error) {
	raw, err := a.do(ctx, http.MethodPost, apiAliDownload, map[string]interface{}{
		"drive_id": a.DriveID, "file_id": fileID, "expire_sec": 3600,
	})
	if err != nil {
		return "", err
	}
	var parsed struct {
		URL     string `json:"url"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", err
	}
	if parsed.URL == "" {
		return "", fmt.Errorf("aliyun download url failed: %s %s", parsed.Code, parsed.Message)
	}
	return parsed.URL, nil
}

// Stat 查询文件信息
func (a *AliyunAdapter) Stat(ctx context.Context, fileID string) (*ObjectInfo, error) {
	raw, err := a.do(ctx, http.MethodPost, apiAliGetFile, map[string]interface{}{
		"drive_id": a.DriveID, "file_id": fileID,
	})
	if err != nil {
		return nil, err
	}
	var parsed aliyunFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	if parsed.FileID == "" {
		return nil, ErrNotFound
	}
	return &ObjectInfo{FileID: parsed.FileID, Name: parsed.Name, Path: parsed.Name, Size: parsed.Size, ModTime: parsed.UpdatedAt, IsDir: parsed.Type == "folder"}, nil
}

// Probe 探测接口能力
func (a *AliyunAdapter) Probe(ctx context.Context) (*ProbeResult, error) {
	result := &ProbeResult{Details: make(map[string]string)}
	if err := a.GetDriveInfo(ctx); err != nil {
		result.Details["auth"] = err.Error()
		return result, nil
	}
	result.Details["auth"] = "ok, drive=" + a.DriveID
	list, err := a.ListDirByID(ctx, a.RootDirID)
	if err != nil {
		result.Details["list"] = err.Error()
	} else {
		result.ListSupported = true
		result.Details["list"] = fmt.Sprintf("ok, %d files", len(list))
	}
	if len(list) > 0 {
		u, err := a.GetDirectURL(ctx, list[0].FileID)
		if err != nil {
			result.Details["direct_url"] = err.Error()
		} else {
			result.DirectURLSupported = true
			result.Details["direct_url"] = "ok"
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
			req.Header.Set("Range", "bytes=0-1023")
			resp, err := a.http.Do(req)
			if err != nil {
				result.Details["range"] = err.Error()
			} else {
				defer resp.Body.Close()
				result.RangeSupported = resp.StatusCode == http.StatusPartialContent
				result.Details["range"] = fmt.Sprintf("status=%d", resp.StatusCode)
			}
		}
	}
	result.DeleteSupported = true
	result.Details["delete"] = "supported"
	return result, nil
}
