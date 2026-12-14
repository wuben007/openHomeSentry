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
	// UploadDir 上传根目录（相对 DriveID 根），如 "HomeSentry"。
	// 录像按 UploadDir/流名称/日期/ 的层级落盘，便于用户在云盘里按天找到文件。
	UploadDir string
	http      *http.Client
	baseURL   string
	authURL   string
	// tokenExpires access_token 过期时间；lastRefresh 上次刷新时间。
	// 老数据里 token_expires 是零值（未知），此时按 lastRefresh 周期主动刷新，
	// 否则 access_token 两小时一过期就会出现整片 401。
	tokenExpires time.Time
	lastRefresh  time.Time

	refreshMu sync.Mutex
	onToken   func(access, refresh, driveID string, expires time.Time) // token 刷新回调（持久化）
	onStatus  func(status, msg string)                                 // 授权状态回调（过期/失效时提示重新扫码）

	dirMu    sync.Mutex
	dirCache map[string]string // 目录路径 -> fileId，避免每次上传都列目录
}

const (
	aliyunBase      = "https://api.aliyundrive.com"
	aliyunAuth      = "https://auth.aliyundrive.com"
	aliyunChunkSize = 4 * 1024 * 1024 // 4MB 分片

	apiAliList     = "/adrive/v3/file/list"
	apiAliCreate   = "/v2/file/create" // 文件与目录都走这个接口；/adrive/v1/file/create 已不存在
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
		dirCache: make(map[string]string),
	}
}

// SetUploadDir 设置上传根目录
func (a *AliyunAdapter) SetUploadDir(dir string) *AliyunAdapter {
	a.UploadDir = NormalizeUploadDir(dir, "HomeSentry")
	return a
}

// SetTokenCallback 设置 token 刷新回调（用于持久化回数据库）
func (a *AliyunAdapter) SetTokenCallback(cb func(access, refresh, driveID string, expires time.Time)) {
	a.onToken = cb
}

// SetStatusCallback 设置授权状态回调（ok / expired / error）
func (a *AliyunAdapter) SetStatusCallback(cb func(status, msg string)) { a.onStatus = cb }

func (a *AliyunAdapter) report(status, msg string) {
	if a.onStatus != nil {
		a.onStatus(status, msg)
	}
}

// RefreshAccessToken 用 refresh_token 换取 access_token
// 并发保护 + 双检：多个上传 goroutine 同时撞到 401 时只真正刷新一次。
func (a *AliyunAdapter) RefreshAccessToken(ctx context.Context) error {
	a.refreshMu.Lock()
	defer a.refreshMu.Unlock()

	a.mu.RLock()
	rt := a.RefreshToken
	tok := a.AccessToken
	last := a.lastRefresh
	a.mu.RUnlock()

	if rt == "" {
		a.report("expired", "refresh_token 为空，请重新扫码登录")
		return fmt.Errorf("refresh_token is empty")
	}
	// 刚刚（10 秒内）已经被别的 goroutine 刷新过，直接用新 token
	if !last.IsZero() && time.Since(last) < 10*time.Second && tok != "" {
		return nil
	}

	body := map[string]string{"grant_type": "refresh_token", "refresh_token": rt}
	data, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, a.authURL+"/v2/account/token", bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		a.report("error", "刷新令牌失败：网络不可达")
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
		msg := parsed.Code + " " + parsed.Message
		a.report("expired", "刷新令牌失败（"+strings.TrimSpace(msg)+"），请重新扫码登录")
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
	a.lastRefresh = time.Now()
	access, refresh, drive := a.AccessToken, a.RefreshToken, a.DriveID
	a.mu.Unlock()
	if a.onToken != nil {
		a.onToken(access, refresh, drive, expires)
	}
	return nil
}

// EnsureToken 确保 access_token 有效
func (a *AliyunAdapter) EnsureToken(ctx context.Context) error {
	a.mu.RLock()
	tok, exp, last := a.AccessToken, a.tokenExpires, a.lastRefresh
	a.mu.RUnlock()
	if tok == "" {
		return a.RefreshAccessToken(ctx)
	}
	if !exp.IsZero() {
		// 过期前 5 分钟主动刷新
		if time.Now().Add(5 * time.Minute).After(exp) {
			return a.RefreshAccessToken(ctx)
		}
		return nil
	}
	// 过期时间未知（历史凭据）：每 90 分钟主动换一次，避免 2 小时后集体 401
	if last.IsZero() || time.Since(last) > 90*time.Minute {
		return a.RefreshAccessToken(ctx)
	}
	return nil
}

// isAuthFailure 判断响应是否为「令牌失效」
func (a *AliyunAdapter) isAuthFailure(status int, raw []byte) bool {
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return true
	}
	var chk struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(raw, &chk) != nil {
		return false
	}
	switch chk.Code {
	case "AccessTokenInvalid", "AccessTokenExpired", "TokenExpired", "IincompatibleUser":
		return true
	}
	return strings.Contains(chk.Code, "Unauthorized")
}

// do 调用 OpenAPI：令牌失效时刷新并重试一次。
// 之前把 401 当硬错误直接返回，token 一过期上传就永久 401（后台刷屏 AccessTokenInvalid）。
func (a *AliyunAdapter) do(ctx context.Context, method, path string, body interface{}) ([]byte, error) {
	raw, status, err := a.doOnce(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	if a.isAuthFailure(status, raw) {
		if rerr := a.RefreshAccessToken(ctx); rerr != nil {
			return nil, fmt.Errorf("阿里云盘登录状态失效，请到「存储设置」重新扫码登录: %w", rerr)
		}
		raw, status, err = a.doOnce(ctx, method, path, body)
		if err != nil {
			return nil, err
		}
	}
	if status >= 400 {
		return nil, fmt.Errorf("aliyun api %s -> %d: %s", path, status, truncateStr(string(raw), 300))
	}
	return raw, nil
}

// doOnce 单次请求，不做刷新重试（避免递归）
func (a *AliyunAdapter) doOnce(ctx context.Context, method, path string, body interface{}) ([]byte, int, error) {
	if err := a.EnsureToken(ctx); err != nil {
		// 刷新失败也继续尝试一次：可能只是刷新接口抖动，旧 token 仍有效
		_ = err
	}
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.baseURL+path, reader)
	if err != nil {
		return nil, 0, err
	}
	a.mu.RLock()
	req.Header.Set("Authorization", "Bearer "+a.AccessToken)
	a.mu.RUnlock()
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Referer", "https://www.aliyundrive.com/")
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return raw, resp.StatusCode, nil
}

// aliyunFile 阿里云盘文件节点
type aliyunFile struct {
	FileID       string    `json:"file_id"`
	Name         string    `json:"name"`
	FileName     string    `json:"file_name"`
	Type         string    `json:"type"` // file | folder
	Size         int64     `json:"size"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	ParentFileID string    `json:"parent_file_id"`
	DriveID      string    `json:"drive_id"`
}

// GetDriveInfo 获取 driveId / root_file_id（若未配置）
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
	a.mu.Lock()
	if parsed.DefaultDriveID != "" {
		a.DriveID = parsed.DefaultDriveID
	}
	if parsed.RootFileID != "" && (a.RootDirID == "" || a.RootDirID == "root") {
		a.RootDirID = parsed.RootFileID
	}
	drive := a.DriveID
	root := a.RootDirID
	access, refresh, expires := a.AccessToken, a.RefreshToken, a.tokenExpires
	a.mu.Unlock()
	// 把补全的 drive_id / root_file_id 回写数据库，避免每次启动重新探测
	if parsed.DefaultDriveID != "" && a.onToken != nil {
		a.onToken(access, refresh, drive, expires)
	}
	_ = root
	return nil
}

// ensureDrive 确保 drive_id 已就绪
// 阿里云盘 v3 接口在 drive_id 为空时会走「分享」分支并报
// InvalidParameter.ShareId,DriveId: drive_id and share_id are mutually exclusive，
// 所以任何列目录/上传动作前都必须先补全 drive_id。
func (a *AliyunAdapter) ensureDrive(ctx context.Context) error {
	a.mu.RLock()
	drive := a.DriveID
	a.mu.RUnlock()
	if drive != "" {
		return nil
	}
	return a.GetDriveInfo(ctx)
}

// rootID 返回目录树起点（"root" 是虚拟根）
func (a *AliyunAdapter) rootID() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.RootDirID != "" && a.RootDirID != "root" {
		return a.RootDirID
	}
	return "root"
}

// listChildren 列出某个目录下的直接子项
func (a *AliyunAdapter) listChildren(ctx context.Context, dirID string) ([]aliyunFile, error) {
	if err := a.ensureDrive(ctx); err != nil {
		return nil, err
	}
	a.mu.RLock()
	drive := a.DriveID
	a.mu.RUnlock()
	out := make([]aliyunFile, 0)
	marker := ""
	for {
		body := map[string]interface{}{
			"drive_id": drive, "parent_file_id": dirID, "limit": 200,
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
		out = append(out, parsed.Items...)
		if parsed.NextMarker == "" {
			break
		}
		marker = parsed.NextMarker
	}
	return out, nil
}

// createFolder 在 parent 下创建目录，返回 fileId
func (a *AliyunAdapter) createFolder(ctx context.Context, parent, name string) (string, error) {
	a.mu.RLock()
	drive := a.DriveID
	a.mu.RUnlock()
	raw, err := a.do(ctx, http.MethodPost, apiAliCreate, map[string]interface{}{
		"drive_id": drive, "parent_file_id": parent, "name": name,
		"type": "folder", "check_name_mode": "refuse",
	})
	if err != nil {
		return "", err
	}
	var parsed struct {
		FileID  string `json:"file_id"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &parsed)
	if parsed.FileID == "" {
		return "", fmt.Errorf("创建目录 %s 失败: %s %s", name, parsed.Code, parsed.Message)
	}
	return parsed.FileID, nil
}

// ensureRemoteDir 逐级解析（不存在则创建） UploadDir + remoteDir 目录，返回目标目录 fileId。
// remoteDir 视为 UploadDir 下的相对路径；两者都为空时返回根目录。
func (a *AliyunAdapter) ensureRemoteDir(ctx context.Context, remoteDir string) (string, error) {
	if err := a.ensureDrive(ctx); err != nil {
		return "", err
	}
	full := joinCloudPath(a.UploadDir, remoteDir)
	root := a.rootID()
	if full == "" {
		return root, nil
	}

	a.dirMu.Lock()
	defer a.dirMu.Unlock()
	if a.dirCache == nil {
		a.dirCache = make(map[string]string)
	}
	if id, ok := a.dirCache[full]; ok {
		return id, nil
	}
	parent := root
	for _, seg := range strings.Split(full, "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		child, err := a.findChild(ctx, parent, seg)
		if err != nil {
			return "", err
		}
		if child == "" {
			child, err = a.createFolder(ctx, parent, seg)
			if err != nil {
				// 并发创建会撞 check_name_mode=refuse，再查一次
				if again, ferr := a.findChild(ctx, parent, seg); ferr == nil && again != "" {
					child = again
				} else {
					return "", fmt.Errorf("确保云盘目录 %q 失败: %w", seg, err)
				}
			}
		}
		parent = child
	}
	a.dirCache[full] = parent
	return parent, nil
}

// findChild 在 parent 下按名称查找子目录
func (a *AliyunAdapter) findChild(ctx context.Context, parent, name string) (string, error) {
	items, err := a.listChildren(ctx, parent)
	if err != nil {
		return "", err
	}
	for _, it := range items {
		n := it.Name
		if n == "" {
			n = it.FileName
		}
		if n == name && (it.Type == "folder" || it.Type == "dir") {
			return it.FileID, nil
		}
	}
	return "", nil
}

// Upload 上传文件：create -> 分片 PUT -> complete；落到 UploadDir/remoteDir 下
func (a *AliyunAdapter) Upload(ctx context.Context, localPath, remoteDir string) (*ObjectInfo, error) {
	f, err := os.Open(localPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	stat, _ := f.Stat()
	fileName := filepath.Base(localPath)
	parentID, err := a.ensureRemoteDir(ctx, remoteDir)
	if err != nil {
		return nil, err
	}
	a.mu.RLock()
	drive := a.DriveID
	a.mu.RUnlock()

	// 1. create（无论大小文件都带 part_info_list，create 响应的每个 part 直接带 upload_url）
	var createResp struct {
		FileID       string `json:"file_id"`
		FileName     string `json:"file_name"`
		Name         string `json:"name"`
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
		"drive_id":        drive,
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
	storedName := createResp.FileName
	if storedName == "" {
		storedName = createResp.Name
	}
	if storedName == "" {
		storedName = fileName
	}
	cloudPath := joinCloudPath(a.UploadDir, remoteDir, storedName)
	if createResp.Exist {
		return &ObjectInfo{FileID: createResp.FileID, Name: storedName, Path: cloudPath, Size: stat.Size(), ModTime: stat.ModTime()}, nil
	}

	// 2. 分片上传：按 create 返回的 part_info_list 顺序 PUT（每个 part 自带 upload_url）
	if len(createResp.PartInfoList) == 0 {
		return nil, fmt.Errorf("aliyun create returned no part_info_list: %s", truncateStr(string(raw), 200))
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
		"drive_id": drive, "file_id": createResp.FileID, "upload_id": createResp.UploadID,
	})
	if err != nil {
		return nil, err
	}
	return &ObjectInfo{FileID: createResp.FileID, Name: storedName, Path: cloudPath, Size: stat.Size(), ModTime: stat.ModTime()}, nil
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
	a.mu.RLock()
	drive := a.DriveID
	a.mu.RUnlock()
	_, err := a.do(ctx, http.MethodPost, apiAliDelete, map[string]interface{}{
		"drive_id": drive, "file_id": fileID,
	})
	return err
}

// List 列出目录：remoteDir 支持「相对 UploadDir 的路径」或直接传目录 fileId
func (a *AliyunAdapter) List(ctx context.Context, remoteDir string) ([]ObjectInfo, error) {
	dirID := a.rootID()
	if remoteDir != "" && remoteDir != "/" {
		if strings.Contains(remoteDir, "/") || a.isPlainName(remoteDir) {
			// 作为路径解析（不存在时确保创建会失败，这里只读，用 findOnly 语义）
			if id, err := a.ensureRemoteDir(ctx, remoteDir); err == nil && id != "" {
				dirID = id
			} else if remoteDir != "" {
				// 回退：remoteDir 视为目录 fileId
				dirID = remoteDir
			}
		} else {
			dirID = remoteDir
		}
	}
	return a.ListDirByID(ctx, dirID)
}

func (a *AliyunAdapter) isPlainName(s string) bool {
	// 阿里云盘 fileId 为 40 位十六进制/数字长串，其余按目录名处理
	if len(s) < 20 {
		return true
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9') && !(r >= 'a' && r <= 'f') && !(r >= 'A' && r <= 'F') {
			return true
		}
	}
	return false
}

// ListDirByID 按目录 fileId 列出内容（恢复扫描递归用）
func (a *AliyunAdapter) ListDirByID(ctx context.Context, dirID string) ([]ObjectInfo, error) {
	items, err := a.listChildren(ctx, dirID)
	if err != nil {
		return nil, err
	}
	out := make([]ObjectInfo, 0, len(items))
	for _, it := range items {
		name := it.Name
		if name == "" {
			name = it.FileName
		}
		out = append(out, ObjectInfo{
			FileID: it.FileID, Name: name, Path: name,
			Size: it.Size, ModTime: it.UpdatedAt, IsDir: it.Type == "folder" || it.Type == "dir",
		})
	}
	return out, nil
}

// GetDirectURL 获取下载直链
func (a *AliyunAdapter) GetDirectURL(ctx context.Context, fileID string) (string, error) {
	a.mu.RLock()
	drive := a.DriveID
	a.mu.RUnlock()
	raw, err := a.do(ctx, http.MethodPost, apiAliDownload, map[string]interface{}{
		"drive_id": drive, "file_id": fileID, "expire_sec": 3600,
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
	a.mu.RLock()
	drive := a.DriveID
	a.mu.RUnlock()
	raw, err := a.do(ctx, http.MethodPost, apiAliGetFile, map[string]interface{}{
		"drive_id": drive, "file_id": fileID,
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
	name := parsed.Name
	if name == "" {
		name = parsed.FileName
	}
	return &ObjectInfo{FileID: parsed.FileID, Name: name, Path: name, Size: parsed.Size, ModTime: parsed.UpdatedAt, IsDir: parsed.Type == "folder"}, nil
}

// Probe 探测接口能力
func (a *AliyunAdapter) Probe(ctx context.Context) (*ProbeResult, error) {
	result := &ProbeResult{Details: make(map[string]string)}
	if err := a.GetDriveInfo(ctx); err != nil {
		result.Details["auth"] = err.Error()
		return result, nil
	}
	result.Details["auth"] = "ok, drive=" + a.DriveID
	// 探测上传目录可创建/可写
	dirID, err := a.ensureRemoteDir(ctx, "")
	if err != nil {
		result.Details["upload_dir"] = err.Error()
	} else {
		result.Details["upload_dir"] = "ok, id=" + dirID + " path=" + a.UploadDir
	}
	list, err := a.ListDirByID(ctx, dirID)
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

func truncateStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
