package handler

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"vms/internal/cloudauth"
	"vms/internal/storage"
)

// ListStorageProviders 列出云盘存储配置（脱敏）
func (h *Handler) ListStorageProviders(c *gin.Context) {
	creds, err := h.cloudAuth.ListCredentials(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	activeName := "local"
	if h.factory != nil {
		activeName = h.factory.CurrentName()
	}
	providers := make([]gin.H, 0, 3)
	// 内置支持的两个云盘 + 本地
	meta := map[string]string{"aliyun": "阿里云盘", "wopan": "联通云盘"}
	for _, p := range []string{"aliyun", "wopan"} {
		item := gin.H{
			"provider": p, "name": meta[p], "configured": false,
			"active": false, "display_name": "", "masked_token": "",
			"status": "", "status_msg": "", "token_expires": nil,
			"upload_dir": "",
		}
		for _, cred := range creds {
			if cred.Provider == p {
				item["configured"] = true
				item["active"] = cred.Active
				item["display_name"] = cred.DisplayName
				item["masked_token"] = cred.MaskedAccessToken()
				item["status"] = cred.Status
				item["status_msg"] = cred.StatusMsg
				item["token_expires"] = cred.TokenExpires
				item["upload_dir"] = cred.UploadDir
				if !cred.TokenExpires.IsZero() && cred.TokenExpires.Before(time.Now()) {
					item["status"] = "expired"
				}
				break
			}
		}
		if activeName == p {
			item["active"] = true
		}
		providers = append(providers, item)
	}
	providers = append(providers, gin.H{
		"provider": "local", "name": "仅本地缓存", "configured": true,
		"active": activeName == "local",
	})
	c.JSON(http.StatusOK, gin.H{
		"providers": providers, "active": activeName,
	})
}

// GenStorageQR 生成扫码登录二维码
// POST /api/v1/storage/qrcode/:provider  provider = aliyun | wopan
func (h *Handler) GenStorageQR(c *gin.Context) {
	provider := c.Param("provider")
	ctx := c.Request.Context()
	var (
		result interface{}
		err    error
	)
	switch provider {
	case "aliyun":
		result, err = h.cloudAuth.GenAliyunQR(ctx)
	case "wopan":
		result, err = h.cloudAuth.GenWoPanQR(ctx)
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "unsupported provider: " + provider})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, result)
}

// PollStorageQR 轮询扫码状态
// GET /api/v1/storage/qrcode/:provider/:session
func (h *Handler) PollStorageQR(c *gin.Context) {
	provider := c.Param("provider")
	session := c.Param("session")
	ctx := c.Request.Context()
	var (
		result interface{}
		err    error
	)
	switch provider {
	case "aliyun":
		result, err = h.cloudAuth.PollAliyunQR(ctx, session)
	case "wopan":
		result, err = h.cloudAuth.PollWoPanQR(ctx, session)
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "unsupported provider: " + provider})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	// 扫码确认后重建 adapter（让新凭据立即生效）
	if pr, ok := result.(*cloudauth.PollResult); ok && pr.Status == "confirmed" {
		h.rebuildFactory(c)
	}
	c.JSON(http.StatusOK, result)
}

// ActivateStorage 激活指定存储后端
func (h *Handler) ActivateStorage(c *gin.Context) {
	provider := c.Param("provider")
	if provider != "aliyun" && provider != "wopan" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unsupported provider: " + provider})
		return
	}
	if err := h.cloudAuth.Activate(c.Request.Context(), provider); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	h.rebuildFactory(c)
	c.JSON(http.StatusOK, gin.H{"ok": true, "active": provider})
}

// DeleteStorageCredential 删除云盘凭据
func (h *Handler) DeleteStorageCredential(c *gin.Context) {
	provider := c.Param("provider")
	if provider != "aliyun" && provider != "wopan" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unsupported provider: " + provider})
		return
	}
	if err := h.cloudAuth.DeleteCredential(c.Request.Context(), provider); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	h.rebuildFactory(c)
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// TestStorage 测试存储后端连通性
func (h *Handler) TestStorage(c *gin.Context) {
	provider := c.Param("provider")
	cred, err := h.cloudAuth.GetCredential(c.Request.Context(), provider)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "provider not configured: " + provider})
		return
	}
	var adapter storage.Adapter
	switch provider {
	case "aliyun":
		adapter = storage.NewAliyunAdapter(cred.AccessToken, cred.RefreshToken, cred.DriveID, cred.RootDirID).
			SetUploadDir(cred.UploadDir)
	case "wopan":
		adapter = storage.NewWoPanAdapter(cred.AccessToken, cred.RefreshToken, "", cred.RootDirID).
			SetUploadDir(cred.UploadDir)
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "unsupported provider"})
		return
	}
	prober, ok := adapter.(storage.Prober)
	if !ok {
		c.JSON(http.StatusOK, gin.H{"ok": true, "detail": "no probe implementation"})
		return
	}
	result, err := prober.Probe(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "result": result})
}

// SetStorageUploadDir 配置云盘上传目录
// PUT /api/v1/storage/upload-dir/:provider  body: {"dir":"HomeSentry"}
func (h *Handler) SetStorageUploadDir(c *gin.Context) {
	provider := c.Param("provider")
	if provider != "aliyun" && provider != "wopan" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unsupported provider: " + provider})
		return
	}
	var body struct {
		Dir string `json:"dir"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数错误: " + err.Error()})
		return
	}
	dir := storage.NormalizeUploadDir(body.Dir, "HomeSentry")
	if strings.Contains(dir, "..") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "目录名不能包含 .."})
		return
	}
	if err := h.cloudAuth.SetUploadDir(c.Request.Context(), provider, dir); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	h.rebuildFactory(c)
	c.JSON(http.StatusOK, gin.H{"ok": true, "provider": provider, "upload_dir": dir})
}

// rebuildFactory 重新构建存储适配器（凭据变更后立即生效）。
// 注意：此处仅替换 handler 持有的 factory 引用；recorder/restore/service 持有的 adapter
// 为启动时注入，切换后端后建议重启服务使其完全生效（界面会提示）。
func (h *Handler) rebuildFactory(c *gin.Context) {
	if h.factory == nil {
		return
	}
	// 必须原地重建：recorder/service/restore 持有的是本实例 Current 的方法值，
	// new 一个新 Factory 再塞回 handler 会让它们继续读旧实例的 nil 适配器。
	h.factory.Rebuild(c.Request.Context())
}
