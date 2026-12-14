package cloudauth

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"
	"gorm.io/gorm"

	"vms/internal/model"
	"vms/internal/storage"
)

// Manager 云盘扫码登录管理
type Manager struct {
	db    *gorm.DB
	http  *http.Client
	redis RedisStore
}

// RedisStore 扫码会话临时存储（复用 Redis）
type RedisStore interface {
	Set(ctx context.Context, key string, value interface{}, ttl time.Duration) error
	Get(ctx context.Context, key string) (string, error)
	Del(ctx context.Context, key string) error
}

func NewManager(db *gorm.DB, redis RedisStore) *Manager {
	return &Manager{db: db, http: &http.Client{Timeout: 20 * time.Second}, redis: redis}
}

// QRCodeResult 二维码结果
type QRCodeResult struct {
	SessionID string `json:"session_id"` // 轮询用 session id
	Image     string `json:"image"`      // data:image/png;base64,...
	ExpiresIn int    `json:"expires_in"` // 秒
	Provider  string `json:"provider"`
}

// PollResult 扫码状态
type PollResult struct {
	Status       string `json:"status"` // waiting | scanned | confirmed | expired | error
	Tip          string `json:"tip"`
	DisplayName  string `json:"display_name,omitempty"`
	Provider     string `json:"provider,omitempty"`
	CredentialID string `json:"credential_id,omitempty"`
}

type qrSession struct {
	Provider string `json:"provider"`
	CK       string `json:"ck"`   // 阿里云盘
	T        string `json:"t"`    // 阿里云盘
	UUID     string `json:"uuid"` // 联通云盘
	Created  int64  `json:"created"`
}

const sessionTTL = 5 * time.Minute

// ============ 阿里云盘扫码 ============

const (
	aliQRGenerate = "https://passport.aliyundrive.com/newlogin/qrcode/generate.do?appName=aliyun_drive&fromSite=52&appEntrance=web&isMobile=false&lang=zh_CN&returnUrl=&bizParams=&_bx-v=2.0.31"
	aliQRQuery    = "https://passport.aliyundrive.com/newlogin/qrcode/query.do?appName=aliyun_drive&fromSite=52&_bx-v=2.0.31"
	aliTokenURL   = "https://auth.aliyundrive.com/v2/account/token"
)

// GenAliyunQR 生成阿里云盘登录二维码
func (m *Manager) GenAliyunQR(ctx context.Context) (*QRCodeResult, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, aliQRGenerate, nil)
	resp, err := m.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var parsed struct {
		Content struct {
			Data struct {
				CodeContent string      `json:"codeContent"`
				CK          string      `json:"ck"`
				T           json.Number `json:"t"`
			} `json:"data"`
			Success bool `json:"success"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("解析二维码响应失败: %w", err)
	}
	data := parsed.Content.Data
	if data.CodeContent == "" || data.CK == "" {
		return nil, fmt.Errorf("阿里云盘未返回二维码: %s", string(raw))
	}
	// 生成二维码 PNG
	png, err := qrcode.Encode(data.CodeContent, qrcode.Medium, 256)
	if err != nil {
		return nil, err
	}
	sess := &qrSession{Provider: "aliyun", CK: data.CK, T: data.T.String(), Created: time.Now().Unix()}
	sessionID := randomHex(16)
	if err := m.redis.Set(ctx, "qrsess:"+sessionID, mustJSON(sess), sessionTTL); err != nil {
		return nil, err
	}
	return &QRCodeResult{
		SessionID: sessionID,
		Image:     "data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
		ExpiresIn: int(sessionTTL.Seconds()),
		Provider:  "aliyun",
	}, nil
}

// PollAliyunQR 轮询阿里云盘扫码状态
func (m *Manager) PollAliyunQR(ctx context.Context, sessionID string) (*PollResult, error) {
	var sess qrSession
	if err := m.loadSession(ctx, sessionID, &sess); err != nil {
		return nil, err
	}
	form := url.Values{
		"t": {sess.T}, "ck": {sess.CK},
		"appName": {"aliyun_drive"}, "appEntrance": {"web"}, "isMobile": {"false"},
		"lang": {"zh_CN"}, "returnUrl": {""}, "fromSite": {"52"}, "bizParams": {""},
		"navlanguage": {"zh-CN"}, "navPlatform": {"MacIntel"},
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, aliQRQuery, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	resp, err := m.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var parsed struct {
		Content struct {
			Data struct {
				QRCodeStatus string `json:"qrCodeStatus"`
				BizExt       string `json:"bizExt"`
			} `json:"data"`
		} `json:"content"`
	}
	// 修正 tag 拼写兼容
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("解析扫码状态失败: %w", err)
	}
	status := parsed.Content.Data.QRCodeStatus
	switch status {
	case "NEW":
		return &PollResult{Status: "waiting", Tip: "请用阿里云盘 App 扫码"}, nil
	case "SCANED", "SCANNED":
		return &PollResult{Status: "scanned", Tip: "请在手机上确认登录"}, nil
	case "EXPIRED", "CANCELED":
		return &PollResult{Status: "expired", Tip: "二维码已过期，请重新生成"}, nil
	case "CONFIRMED":
		// bizExt base64 -> JSON -> pds_login_result
		decoded, err := base64.StdEncoding.DecodeString(parsed.Content.Data.BizExt)
		if err != nil {
			return nil, fmt.Errorf("解码登录信息失败: %w", err)
		}
		var ext struct {
			PDSLoginResult struct {
				RefreshToken string `json:"refreshToken"`
				AccessToken  string `json:"accessToken"`
				NickName     string `json:"nickName"`
				UserID       string `json:"userId"`
			} `json:"pds_login_result"`
		}
		if err := json.Unmarshal(decoded, &ext); err != nil {
			return nil, fmt.Errorf("解析登录信息失败: %w", err)
		}
		result := ext.PDSLoginResult
		if result.RefreshToken == "" {
			return nil, fmt.Errorf("未获取到 refresh_token")
		}
		// 换取长期 access_token
		cred, err := m.exchangeAliyunToken(ctx, result.RefreshToken, result.NickName)
		if err != nil {
			return nil, err
		}
		_ = m.redis.Del(ctx, "qrsess:"+sessionID)
		return &PollResult{Status: "confirmed", Tip: "登录成功", DisplayName: cred.DisplayName, Provider: "aliyun", CredentialID: cred.Base.ID.String()}, nil
	default:
		return &PollResult{Status: "waiting", Tip: "等待扫码"}, nil
	}
}

func (m *Manager) exchangeAliyunToken(ctx context.Context, refreshToken, nickName string) (*model.StorageCredential, error) {
	body, _ := json.Marshal(map[string]string{"grant_type": "refresh_token", "refresh_token": refreshToken})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, aliTokenURL, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.http.Do(req)
	if err != nil {
		return nil, err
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
		return nil, err
	}
	if parsed.AccessToken == "" {
		return nil, fmt.Errorf("换取 token 失败: %s %s", parsed.Code, parsed.Message)
	}
	if parsed.RefreshToken == "" {
		parsed.RefreshToken = refreshToken
	}
	if nickName == "" {
		nickName = parsed.NickName
	}
	expires := time.Now().Add(time.Duration(parsed.ExpiresIn) * time.Second)
	return m.saveCredential(ctx, "aliyun", nickName, parsed.AccessToken, parsed.RefreshToken, parsed.DriveID, "", expires)
}

// ============ 联通云盘扫码 ============

const (
	woBase       = "https://panservice.mail.wo.cn"
	woQRGenerate = woBase + "/wohome/open/v1/QRCode/generate"
	woClientID   = "1001000210"
)

// GenWoPanQR 生成联通云盘登录二维码
func (m *Manager) GenWoPanQR(ctx context.Context) (*QRCodeResult, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, woQRGenerate, nil)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("client-id", woClientID)
	req.Header.Set("X-YP-Client-Id", woClientID)
	resp, err := m.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("联通云盘接口不可达: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var parsed struct {
		Meta struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"meta"`
		Result struct {
			Image string `json:"image"` // base64 PNG
			UUID  string `json:"uuid"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("解析二维码响应失败: %w", err)
	}
	if parsed.Meta.Code != "200" || parsed.Result.UUID == "" {
		return nil, fmt.Errorf("联通云盘未返回二维码: %s", string(raw))
	}
	// 兼容返回 png base64（无 data: 前缀）与纯二维码内容
	image := parsed.Result.Image
	if !strings.HasPrefix(image, "data:") {
		image = "data:image/png;base64," + strings.TrimPrefix(image, "data:image/png;base64,")
	}
	sess := &qrSession{Provider: "wopan", UUID: parsed.Result.UUID, Created: time.Now().Unix()}
	sessionID := randomHex(16)
	if err := m.redis.Set(ctx, "qrsess:"+sessionID, mustJSON(sess), sessionTTL); err != nil {
		return nil, err
	}
	return &QRCodeResult{SessionID: sessionID, Image: image, ExpiresIn: int(sessionTTL.Seconds()), Provider: "wopan"}, nil
}

// PollWoPanQR 轮询联通云盘扫码状态
func (m *Manager) PollWoPanQR(ctx context.Context, sessionID string) (*PollResult, error) {
	var sess qrSession
	if err := m.loadSession(ctx, sessionID, &sess); err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("%s/wohome/open/v1/QRCode/query?uuid=%s", woBase, url.QueryEscape(sess.UUID))
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	req.Header.Set("client-id", woClientID)
	req.Header.Set("X-YP-Client-Id", woClientID)
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var parsed struct {
		Meta struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"meta"`
		Result struct {
			State        int    `json:"state"`
			Token        string `json:"token"`
			RefreshToken string `json:"refreshToken"`
			UserName     string `json:"userName"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("解析扫码状态失败: %w", err)
	}
	if parsed.Meta.Code != "200" {
		return nil, fmt.Errorf("联通云盘查询失败: %s", parsed.Meta.Message)
	}
	switch parsed.Result.State {
	case 1:
		return &PollResult{Status: "waiting", Tip: "请用联通云盘 App 扫码"}, nil
	case 2:
		return &PollResult{Status: "scanned", Tip: "请在手机上确认登录"}, nil
	case 3:
		if parsed.Result.Token == "" {
			return nil, fmt.Errorf("联通云盘未返回 token")
		}
		cred, err := m.saveCredential(ctx, "wopan", parsed.Result.UserName, parsed.Result.Token, parsed.Result.RefreshToken, "", "0", time.Now().AddDate(0, 2, 0))
		if err != nil {
			return nil, err
		}
		_ = m.redis.Del(ctx, "qrsess:"+sessionID)
		return &PollResult{Status: "confirmed", Tip: "登录成功", DisplayName: cred.DisplayName, Provider: "wopan", CredentialID: cred.Base.ID.String()}, nil
	case 4:
		return &PollResult{Status: "expired", Tip: "二维码已过期，请重新生成"}, nil
	default:
		return &PollResult{Status: "waiting", Tip: "等待扫码"}, nil
	}
}

// ============ 通用凭据管理 ============

func (m *Manager) saveCredential(ctx context.Context, provider, displayName, access, refresh, driveID, rootDir string, expires time.Time) (*model.StorageCredential, error) {
	var cred model.StorageCredential
	err := m.db.WithContext(ctx).Where("provider = ?", provider).First(&cred).Error
	if err == gorm.ErrRecordNotFound {
		cred = model.StorageCredential{Provider: provider}
	} else if err != nil {
		return nil, err
	}
	cred.DisplayName = displayName
	cred.AccessToken = access
	cred.RefreshToken = refresh
	cred.DriveID = driveID
	if rootDir != "" {
		cred.RootDirID = rootDir
	}
	if cred.RootDirID == "" && provider == "aliyun" {
		cred.RootDirID = "root"
	}
	// 上传目录：首次登录给一个默认值，避免录像散落在云盘根目录
	if strings.TrimSpace(cred.UploadDir) == "" {
		cred.UploadDir = storage.NormalizeUploadDir("", "HomeSentry")
	}
	cred.TokenExpires = expires
	cred.LastSyncAt = time.Now()
	cred.Status = "ok"
	cred.StatusMsg = ""
	// 首次登录自动激活
	var activeCount int64
	m.db.WithContext(ctx).Model(&model.StorageCredential{}).Where("active = ?", true).Count(&activeCount)
	cred.Active = activeCount == 0
	if err := m.db.WithContext(ctx).Save(&cred).Error; err != nil {
		return nil, err
	}
	return &cred, nil
}

// SetUploadDir 设置云盘上传目录（录像归档根目录）
func (m *Manager) SetUploadDir(ctx context.Context, provider, dir string) error {
	dir = storage.NormalizeUploadDir(dir, "HomeSentry")
	res := m.db.WithContext(ctx).Model(&model.StorageCredential{}).
		Where("provider = ?", provider).Update("upload_dir", dir)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("provider %s 未配置，请先扫码登录", provider)
	}
	return nil
}

// Activate 激活指定 provider（互斥）
func (m *Manager) Activate(ctx context.Context, provider string) error {
	return m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.StorageCredential{}).Where("active = ?", true).Update("active", false).Error; err != nil {
			return err
		}
		res := tx.Model(&model.StorageCredential{}).Where("provider = ?", provider).Update("active", true)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("provider %s 未配置", provider)
		}
		return nil
	})
}

// ListCredentials 列出凭据（脱敏）
func (m *Manager) ListCredentials(ctx context.Context) ([]model.StorageCredential, error) {
	var creds []model.StorageCredential
	if err := m.db.WithContext(ctx).Order("active desc, created_at desc").Find(&creds).Error; err != nil {
		return nil, err
	}
	return creds, nil
}

// GetCredential 获取激活凭据（内部使用，含明文 token）
func (m *Manager) GetCredential(ctx context.Context, provider string) (*model.StorageCredential, error) {
	var cred model.StorageCredential
	if err := m.db.WithContext(ctx).Where("provider = ?", provider).First(&cred).Error; err != nil {
		return nil, err
	}
	return &cred, nil
}

// DeleteCredential 删除指定 provider 的凭据
func (m *Manager) DeleteCredential(ctx context.Context, provider string) error {
	return m.db.WithContext(ctx).Where("provider = ?", provider).Delete(&model.StorageCredential{}).Error
}

// ActiveCredential 返回当前激活的凭据（含明文 token），供 adapter 工厂使用
func (m *Manager) ActiveCredential(ctx context.Context) (*model.StorageCredential, error) {
	var cred model.StorageCredential
	if err := m.db.WithContext(ctx).Where("active = ?", true).First(&cred).Error; err != nil {
		return nil, err
	}
	return &cred, nil
}

func (m *Manager) loadSession(ctx context.Context, id string, sess *qrSession) error {
	raw, err := m.redis.Get(ctx, "qrsess:"+id)
	if err != nil || raw == "" {
		return fmt.Errorf("二维码会话已过期，请重新生成")
	}
	return json.Unmarshal([]byte(raw), sess)
}

func mustJSON(v interface{}) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
