package handler

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"vms/internal/auth"
	"vms/internal/model"
	"vms/internal/notify"
)

// currentUserID 从 JWT 取当前用户 ID
func currentUserID(c *gin.Context) (uuid.UUID, bool) {
	v, ok := c.Get("user")
	if !ok {
		return uuid.Nil, false
	}
	claims, ok := v.(*auth.Claims)
	if !ok {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(claims.UserID)
	return id, err == nil
}

// --- 邮件通知设置（按用户）---

type mailSettings struct {
	MailEnabled     bool     `json:"mail_enabled"`
	SMTPHost        string   `json:"smtp_host"`
	SMTPPort        int      `json:"smtp_port"`
	SMTPUser        string   `json:"smtp_user"`
	SMTPPassword    string   `json:"smtp_password"`
	SMTPFrom        string   `json:"smtp_from"`
	MailUseTLS      bool     `json:"mail_use_tls"`
	MailRecipients  []string `json:"mail_recipients"`
	MailEventTypes  []string `json:"mail_event_types"`
	MailThrottleSec int      `json:"mail_throttle_sec"`
}

func (h *Handler) GetMailSettings(c *gin.Context) {
	id, ok := currentUserID(c)
	if !ok {
		c.JSON(401, gin.H{"error": "unauthorized"})
		return
	}
	var u model.User
	if err := h.store.DB.Where("id = ?", id).First(&u).Error; err != nil {
		c.JSON(404, gin.H{"error": "user not found"})
		return
	}
	c.JSON(200, mailSettings{
		MailEnabled: u.MailEnabled, SMTPHost: u.SMTPHost, SMTPPort: u.SMTPPort,
		SMTPUser: u.SMTPUser, SMTPPassword: u.MaskedSMTPPassword(), SMTPFrom: u.SMTPFrom,
		MailUseTLS: u.MailUseTLS, MailRecipients: parseArr(u.MailRecipients),
		MailEventTypes: parseArr(u.MailEventTypes), MailThrottleSec: u.MailThrottleSec,
	})
}

func (h *Handler) UpdateMailSettings(c *gin.Context) {
	id, ok := currentUserID(c)
	if !ok {
		c.JSON(401, gin.H{"error": "unauthorized"})
		return
	}
	var req mailSettings
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	if req.SMTPPort <= 0 {
		req.SMTPPort = 465
	}
	if req.MailThrottleSec <= 0 {
		req.MailThrottleSec = 300
	}

	var u model.User
	if err := h.store.DB.Where("id = ?", id).First(&u).Error; err != nil {
		c.JSON(404, gin.H{"error": "user not found"})
		return
	}
	recips, _ := json.Marshal(req.MailRecipients)
	types, _ := json.Marshal(req.MailEventTypes)
	updates := map[string]interface{}{
		"mail_enabled": req.MailEnabled, "smtp_host": req.SMTPHost, "smtp_port": req.SMTPPort,
		"smtp_user": req.SMTPUser, "smtp_from": req.SMTPFrom, "mail_use_tls": req.MailUseTLS,
		"mail_recipients": string(recips), "mail_event_types": string(types),
		"mail_throttle_sec": req.MailThrottleSec,
	}
	// 密码：空或掩码表示不修改
	if req.SMTPPassword != "" && req.SMTPPassword != u.MaskedSMTPPassword() {
		updates["smtp_password"] = req.SMTPPassword
	}
	if err := h.store.DB.Model(&u).Updates(updates).Error; err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, gin.H{"ok": true})
}

// SendTestMail 用当前用户配置发一封测试邮件
func (h *Handler) SendTestMail(c *gin.Context) {
	id, ok := currentUserID(c)
	if !ok {
		c.JSON(401, gin.H{"error": "unauthorized"})
		return
	}
	var u model.User
	if err := h.store.DB.Where("id = ?", id).First(&u).Error; err != nil {
		c.JSON(404, gin.H{"error": "user not found"})
		return
	}
	recips := parseArr(u.MailRecipients)
	if len(recips) == 0 {
		c.JSON(400, gin.H{"error": "请先配置收件人"})
		return
	}
	if err := notify.SendTest(u, recips); err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, gin.H{"ok": true})
}

// --- 人脸库（家人档案，按用户）---

type facePersonReq struct {
	Name        string `json:"name" binding:"required"`
	Description string `json:"description"`
	PhotoB64    string `json:"photo_b64" binding:"required"`
	Enabled     bool   `json:"enabled"`
}

func (h *Handler) ListFacePersons(c *gin.Context) {
	id, ok := currentUserID(c)
	if !ok {
		c.JSON(401, gin.H{"error": "unauthorized"})
		return
	}
	var persons []model.FacePerson
	if err := h.store.DB.Where("user_id = ?", id).Order("created_at desc").Find(&persons).Error; err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, persons)
}

func (h *Handler) CreateFacePerson(c *gin.Context) {
	id, ok := currentUserID(c)
	if !ok {
		c.JSON(401, gin.H{"error": "unauthorized"})
		return
	}
	var req facePersonReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	// 1) 提取人脸特征
	emb, err := h.svc.ExtractFaceEmbedding(c.Request.Context(), req.PhotoB64)
	if err != nil {
		c.JSON(422, gin.H{"error": "人脸特征提取失败: " + err.Error()})
		return
	}
	embJSON, _ := json.Marshal(emb)
	// 2) 上传照片到云盘
	fileID := h.svc.UploadFacePhoto(c.Request.Context(), id, req.PhotoB64)
	p := model.FacePerson{
		UserID: id, Name: req.Name, Description: req.Description,
		PhotoFileID: fileID, Embedding: string(embJSON), Enabled: req.Enabled,
	}
	if p.PhotoFileID != "" {
		p.PhotoURL = "/api/v1/snapshot/" + p.PhotoFileID
	}
	if err := h.store.DB.Create(&p).Error; err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, p)
}

func (h *Handler) UpdateFacePerson(c *gin.Context) {
	id, ok := currentUserID(c)
	if !ok {
		c.JSON(401, gin.H{"error": "unauthorized"})
		return
	}
	pid, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(400, gin.H{"error": "invalid id"})
		return
	}
	var req facePersonReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	var p model.FacePerson
	if err := h.store.DB.Where("id = ? AND user_id = ?", pid, id).First(&p).Error; err != nil {
		c.JSON(404, gin.H{"error": "not found"})
		return
	}
	updates := map[string]interface{}{
		"name": req.Name, "description": req.Description, "enabled": req.Enabled,
	}
	// 若重新上传了照片，重新提特征并上传
	if strings.TrimSpace(req.PhotoB64) != "" {
		emb, err := h.svc.ExtractFaceEmbedding(c.Request.Context(), req.PhotoB64)
		if err != nil {
			c.JSON(422, gin.H{"error": "人脸特征提取失败: " + err.Error()})
			return
		}
		embJSON, _ := json.Marshal(emb)
		updates["embedding"] = string(embJSON)
		fileID := h.svc.UploadFacePhoto(c.Request.Context(), id, req.PhotoB64)
		if fileID != "" {
			updates["photo_file_id"] = fileID
			updates["photo_url"] = "/api/v1/snapshot/" + fileID
		}
	}
	if err := h.store.DB.Model(&p).Updates(updates).Error; err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, gin.H{"ok": true})
}

func (h *Handler) DeleteFacePerson(c *gin.Context) {
	id, ok := currentUserID(c)
	if !ok {
		c.JSON(401, gin.H{"error": "unauthorized"})
		return
	}
	pid, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(400, gin.H{"error": "invalid id"})
		return
	}
	if err := h.store.DB.Where("id = ? AND user_id = ?", pid, id).Delete(&model.FacePerson{}).Error; err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, gin.H{"ok": true})
}

func parseArr(s string) []string {
	if s == "" {
		return []string{}
	}
	var arr []string
	if json.Unmarshal([]byte(s), &arr) != nil {
		return []string{}
	}
	return arr
}

// 保证 net/http 引入有意义（供未来扩展）
var _ = http.StatusOK
