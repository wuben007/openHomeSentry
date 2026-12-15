package handler

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"vms/internal/auth"
	"vms/internal/cloudauth"
	"vms/internal/config"
	"vms/internal/hub"
	"vms/internal/model"
	"vms/internal/restore"
	"vms/internal/service"
	"vms/internal/storage"
	"vms/internal/store"
	"vms/internal/zlm"
)

type Handler struct {
	cfg       *config.Config
	store     *store.Store
	auth      *auth.Manager
	zlm       *zlm.Client
	hub       *hub.Hub
	svc       *service.Service
	restore   *restore.Service
	cloudAuth *cloudauth.Manager
	factory   *storage.Factory
	upgrader  websocket.Upgrader
}

func New(cfg *config.Config, s *store.Store, authMgr *auth.Manager, z *zlm.Client, h *hub.Hub, svc *service.Service, restoreSvc *restore.Service, cloudAuth *cloudauth.Manager, factory *storage.Factory) *Handler {
	return &Handler{cfg: cfg, store: s, auth: authMgr, zlm: z, hub: h, svc: svc, restore: restoreSvc, cloudAuth: cloudAuth, factory: factory}
}

func (h *Handler) SetFactory(f *storage.Factory) { h.factory = f }

func (h *Handler) Routes(r *gin.Engine) {
	r.GET("/health", func(c *gin.Context) { c.JSON(200, gin.H{"status": "ok"}) })

	api := r.Group("/api/v1")
	{
		api.POST("/auth/login", h.Login)
		api.GET("/auth/me", h.auth.Middleware(), h.Me)
	}
	authed := api.Group("")
	authed.Use(h.auth.Middleware())
	{
		// 流管理
		authed.GET("/streams", h.ListStreams)
		authed.GET("/streams/:id", h.GetStream)
		authed.POST("/streams", auth.RequireRole("admin", "operator"), h.CreateStream)
		authed.PUT("/streams/:id", auth.RequireRole("admin", "operator"), h.UpdateStream)
		authed.DELETE("/streams/:id", auth.RequireRole("admin", "operator"), h.DeleteStream)
		authed.POST("/streams/sync", auth.RequireRole("admin", "operator"), h.SyncStreams)
		authed.GET("/streams/play-url", h.PlayURL)

		// 规则
		authed.GET("/streams/:id/rules", h.ListRules)
		authed.POST("/streams/:id/rules", auth.RequireRole("admin", "operator"), h.CreateRule)
		authed.PUT("/rules/:id", auth.RequireRole("admin", "operator"), h.UpdateRule)
		authed.DELETE("/rules/:id", auth.RequireRole("admin", "operator"), h.DeleteRule)

		// 录像回放
		authed.GET("/clips/calendar", h.ClipCalendar)
		authed.GET("/clips", h.ListClips)
		authed.GET("/clips/:id/play", h.PlayClip)
		authed.GET("/clips/:id/events", h.ClipEvents)
		authed.GET("/clips/file/:id", h.ServeClipFile)
		authed.GET("/clips/stream/:id", h.StreamClip)
		authed.GET("/snapshot/:fileId", h.ServeSnapshot)

		// 告警
		authed.GET("/alerts", h.ListAlerts)
		authed.GET("/alerts/:id", h.GetAlert)
		authed.PUT("/alerts/:id/handle", h.HandleAlert)
		authed.GET("/alerts/stats", h.AlertStats)

		// 事件
		authed.GET("/events", h.ListEvents)

		// 存储
		authed.GET("/storage/usage", h.StorageUsage)

		// 云盘存储配置与扫码登录
		authed.GET("/storage/providers", h.ListStorageProviders)
		authed.POST("/storage/qrcode/:provider", auth.RequireRole("admin"), h.GenStorageQR)
		authed.GET("/storage/qrcode/:provider/:session", auth.RequireRole("admin"), h.PollStorageQR)
		authed.POST("/storage/activate/:provider", auth.RequireRole("admin"), h.ActivateStorage)
		authed.DELETE("/storage/credential/:provider", auth.RequireRole("admin"), h.DeleteStorageCredential)
		authed.POST("/storage/test/:provider", auth.RequireRole("admin"), h.TestStorage)
		authed.PUT("/storage/upload-dir/:provider", auth.RequireRole("admin"), h.SetStorageUploadDir)

		// 从联通云盘历史目录恢复索引
		authed.POST("/restore/scan", auth.RequireRole("admin", "operator"), h.RestoreScan)
		authed.GET("/restore/records", h.RestoreRecords)

		// 邮件通知设置（按用户）
		authed.GET("/settings/mail", h.GetMailSettings)
		authed.PUT("/settings/mail", h.UpdateMailSettings)
		authed.POST("/settings/mail/test", h.SendTestMail)

		// 人脸库（家人档案，按用户）
		authed.GET("/faces", h.ListFacePersons)
		authed.POST("/faces", h.CreateFacePerson)
		authed.PUT("/faces/:id", h.UpdateFacePerson)
		authed.DELETE("/faces/:id", h.DeleteFacePerson)

		// WebSocket
		authed.GET("/ws", h.WS)
	}

	// ZLM Hook（不经过 JWT，用 token 校验）
	hook := r.Group("/index/hook")
	hook.Use(h.HookAuth())
	{
		hook.POST("/on_publish", h.OnPublish)
		hook.POST("/on_play", h.OnPlay)
		hook.POST("/on_stream_changed", h.OnStreamChanged)
		hook.POST("/on_stream_none_reader", h.OnStreamNoneReader)
		hook.POST("/on_server_keepalive", h.OnKeepalive)
	}
}

func (h *Handler) Login(c *gin.Context) {
	var req struct{ Username, Password string }
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	var u model.User
	if err := h.store.DB.Where("username = ? AND status = 1", req.Username).First(&u).Error; err != nil {
		c.JSON(401, gin.H{"error": "invalid credentials"})
		return
	}
	if !auth.CheckPassword(u.Password, req.Password) {
		c.JSON(401, gin.H{"error": "invalid credentials"})
		return
	}
	token, err := h.auth.Issue(u.ID.String(), u.Username, u.Role)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, gin.H{"token": token, "user": gin.H{"id": u.ID, "username": u.Username, "role": u.Role}})
}

func (h *Handler) Me(c *gin.Context) { c.JSON(200, auth.CurrentUser(c)) }

func (h *Handler) ListStreams(c *gin.Context) {
	var streams []model.Stream
	q := h.store.DB.Order("created_at desc")
	if s := c.Query("status"); s != "" {
		q = q.Where("status = ?", s)
	}
	if err := q.Find(&streams).Error; err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, streams)
}

func (h *Handler) GetStream(c *gin.Context) {
	var s model.Stream
	if err := h.store.DB.Where("id = ?", c.Param("id")).First(&s).Error; err != nil {
		c.JSON(404, gin.H{"error": "not found"})
		return
	}
	c.JSON(200, s)
}

func (h *Handler) CreateStream(c *gin.Context) {
	var s model.Stream
	if err := c.ShouldBindJSON(&s); err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	if s.ClipDurationSec == 0 {
		s.ClipDurationSec = h.cfg.Storage.ClipDurationSec
	}
	if err := h.store.DB.Create(&s).Error; err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(201, s)
}

func (h *Handler) UpdateStream(c *gin.Context) {
	var s model.Stream
	if err := h.store.DB.Where("id = ?", c.Param("id")).First(&s).Error; err != nil {
		c.JSON(404, gin.H{"error": "not found"})
		return
	}
	if err := c.ShouldBindJSON(&s); err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	if err := h.store.DB.Save(&s).Error; err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, s)
}

func (h *Handler) DeleteStream(c *gin.Context) {
	if err := h.store.DB.Where("id = ?", c.Param("id")).Delete(&model.Stream{}).Error; err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.Status(204)
}

// SyncStreams 从 ZLM 拉取流列表并同步到数据库
func (h *Handler) SyncStreams(c *gin.Context) {
	list, err := h.zlm.GetMediaList()
	if err != nil {
		c.JSON(502, gin.H{"error": err.Error()})
		return
	}
	count := 0
	for _, item := range list {
		app, _ := item["app"].(string)
		streamID, _ := item["stream"].(string)
		var existing model.Stream
		err := h.store.DB.Where("app = ? AND stream_id = ?", app, streamID).First(&existing).Error
		if err != nil {
			s := model.Stream{Name: streamID, App: app, StreamID: streamID, Status: "online", ClipDurationSec: h.cfg.Storage.ClipDurationSec}
			if err := h.store.DB.Create(&s).Error; err == nil {
				count++
			}
		} else {
			h.store.DB.Model(&existing).Update("status", "online")
		}
	}
	c.JSON(200, gin.H{"synced": count, "total": len(list)})
}

func (h *Handler) PlayURL(c *gin.Context) {
	app := c.Query("app")
	stream := c.Query("stream")
	schema := c.DefaultQuery("schema", "flv")
	if app == "" || stream == "" {
		c.JSON(400, gin.H{"error": "app and stream required"})
		return
	}
	c.JSON(200, gin.H{"url": h.zlm.PlayURL(app, stream, schema)})
}

func (h *Handler) ListRules(c *gin.Context) {
	var rules []model.DetectionRule
	if err := h.store.DB.Where("stream_id = ?", c.Param("id")).Find(&rules).Error; err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, rules)
}
func (h *Handler) CreateRule(c *gin.Context) {
	var r model.DetectionRule
	if err := c.ShouldBindJSON(&r); err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	r.StreamID = parseUUID(c.Param("id"))
	if err := h.store.DB.Create(&r).Error; err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(201, r)
}
func (h *Handler) UpdateRule(c *gin.Context) {
	var r model.DetectionRule
	if err := h.store.DB.Where("id = ?", c.Param("id")).First(&r).Error; err != nil {
		c.JSON(404, gin.H{"error": "not found"})
		return
	}
	if err := c.ShouldBindJSON(&r); err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	h.store.DB.Save(&r)
	c.JSON(200, r)
}
func (h *Handler) DeleteRule(c *gin.Context) {
	h.store.DB.Where("id = ?", c.Param("id")).Delete(&model.DetectionRule{})
	c.Status(204)
}

func (h *Handler) ClipCalendar(c *gin.Context) {
	days, _ := strconv.Atoi(c.DefaultQuery("days", "30"))
	streamID := c.Query("stream_id")
	result, err := h.svc.ClipCalendar(c.Request.Context(), streamID, days)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, result)
}

func (h *Handler) ListClips(c *gin.Context) {
	streamID := c.Query("stream_id")
	eventType := c.Query("event_type")
	start, _ := time.Parse(time.RFC3339, c.Query("start"))
	end, _ := time.Parse(time.RFC3339, c.Query("end"))
	onlyAlert := c.Query("only_alert") == "true" || c.Query("only_alert") == "1"
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "50"))
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 200 {
		size = 50
	}
	clips, total, err := h.svc.ListClips(c.Request.Context(), service.ClipFilter{
		StreamID: streamID, EventType: eventType, Start: start, End: end,
		OnlyAlert: onlyAlert, Page: page, Size: size,
	})
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, gin.H{"total": total, "page": page, "size": size, "items": clips})
}

func (h *Handler) PlayClip(c *gin.Context) {
	url, err := h.svc.PlayClipURL(c.Request.Context(), c.Param("id"))
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, gin.H{"url": url, "mode": h.svc.PlaybackMode()})
}

// StreamClip 流式转发录像切片（本地文件或云盘直链）
// 前端始终访问此接口，避免跨域与 token 暴露问题
func (h *Handler) StreamClip(c *gin.Context) {
	result, err := h.svc.OpenClipStream(c.Request.Context(), c.Param("id"), c.GetHeader("Range"))
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	defer result.Reader.Close()
	for k, v := range result.Headers {
		if k == "X-Local-Path" {
			continue
		}
		c.Header(k, v)
	}
	if _, ok := result.Headers["Content-Type"]; !ok {
		c.Header("Content-Type", "video/mp4")
	}
	c.Status(result.StatusCode)
	_, _ = io.Copy(c.Writer, result.Reader)
}

// ServeClipFile 提供本地缓存切片文件（支持 Range 请求，供兜底回放使用）
func (h *Handler) ServeClipFile(c *gin.Context) {
	var clip model.Clip
	if err := h.store.DB.Where("id = ?", c.Param("id")).First(&clip).Error; err != nil {
		c.JSON(404, gin.H{"error": "not found"})
		return
	}
	if clip.LocalPath == "" || !storage.FileExists(clip.LocalPath) {
		c.JSON(404, gin.H{"error": "file not cached"})
		return
	}
	c.File(clip.LocalPath)
}

// ServeSnapshot 代理云盘截图（fileId 可能是云盘 ID 或本地路径）
func (h *Handler) ServeSnapshot(c *gin.Context) {
	fileID := c.Param("fileId")
	if fileID == "" {
		c.JSON(404, gin.H{"error": "not found"})
		return
	}
	// 优先尝试本地缓存文件
	local := filepath.Join(h.cfg.Storage.LocalCache, "_snapshots", fileID+".jpg")
	if storage.FileExists(local) {
		c.File(local)
		return
	}
	if h.svc == nil {
		c.JSON(404, gin.H{"error": "not found"})
		return
	}
	// 从云盘回源
	data, err := h.svc.FetchSnapshot(c.Request.Context(), fileID)
	if err != nil {
		c.JSON(404, gin.H{"error": "snapshot not found"})
		return
	}
	c.Data(200, "image/jpeg", data)
}

func (h *Handler) ClipEvents(c *gin.Context) {
	var events []model.AIEvent
	if err := h.store.DB.Where("clip_id = ?", c.Param("id")).Order("event_time").Find(&events).Error; err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, events)
}

func (h *Handler) ListAlerts(c *gin.Context) {
	status := c.Query("status")
	level := c.Query("level")
	streamID := c.Query("stream_id")
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "50"))
	alerts, total, err := h.svc.ListAlerts(c.Request.Context(), streamID, status, level, page, size)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, gin.H{"total": total, "page": page, "items": alerts})
}
func (h *Handler) GetAlert(c *gin.Context) {
	var a model.Alert
	if err := h.store.DB.Where("id = ?", c.Param("id")).First(&a).Error; err != nil {
		c.JSON(404, gin.H{"error": "not found"})
		return
	}
	c.JSON(200, a)
}
func (h *Handler) HandleAlert(c *gin.Context) {
	var req struct{ Status, Note string }
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	cl := auth.CurrentUser(c)
	now := time.Now()
	updates := map[string]interface{}{"status": req.Status, "handled_by": cl.Username, "handled_at": now}
	if err := h.store.DB.Model(&model.Alert{}).Where("id = ?", c.Param("id")).Updates(updates).Error; err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, gin.H{"ok": true})
}
func (h *Handler) AlertStats(c *gin.Context) {
	var stats []map[string]interface{}
	h.store.DB.Raw(`SELECT level, status, count(*) AS count FROM alerts WHERE deleted_at IS NULL GROUP BY level, status`).Scan(&stats)
	c.JSON(200, stats)
}

func (h *Handler) ListEvents(c *gin.Context) {
	streamID := c.Query("stream_id")
	eventType := c.Query("type")
	start, _ := time.Parse(time.RFC3339, c.Query("start"))
	end, _ := time.Parse(time.RFC3339, c.Query("end"))
	var events []model.AIEvent
	q := h.store.DB.Order("event_time desc").Limit(500)
	if streamID != "" {
		q = q.Where("stream_id = ?", streamID)
	}
	if eventType != "" {
		q = q.Where("type = ?", eventType)
	}
	if !start.IsZero() {
		q = q.Where("event_time >= ?", start)
	}
	if !end.IsZero() {
		q = q.Where("event_time <= ?", end)
	}
	q.Find(&events)
	c.JSON(200, events)
}

func (h *Handler) StorageUsage(c *gin.Context) {
	var usage []model.StorageUsage
	h.store.DB.Order("date desc").Limit(500).Find(&usage)
	c.JSON(200, usage)
}

func (h *Handler) WS(c *gin.Context) {
	upgrader := websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool { return true },
	}
	conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	h.hub.Register(conn)
	defer h.hub.Unregister(conn)
	for {
		_, _, err := conn.ReadMessage()
		if err != nil {
			break
		}
	}
}

func (h *Handler) HookAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		if h.cfg.ZLM.HookToken == "" {
			c.Next()
			return
		}
		token := c.GetHeader("X-Hook-Token")
		if token == "" {
			token = c.Query("token")
		}
		if token != h.cfg.ZLM.HookToken {
			c.JSON(403, gin.H{"code": -1, "msg": "invalid hook token"})
			c.Abort()
			return
		}
		c.Next()
	}
}

func (h *Handler) OnPublish(c *gin.Context) {
	var req struct {
		App, Stream, IP string
		Params          string
	}
	c.ShouldBindJSON(&req)
	c.JSON(200, gin.H{"code": 0, "msg": "success"})
}

func (h *Handler) OnPlay(c *gin.Context) {
	var req struct{ App, Stream, IP, Params string }
	c.ShouldBindJSON(&req)
	c.JSON(200, gin.H{"code": 0, "msg": "success"})
}

func (h *Handler) OnStreamChanged(c *gin.Context) {
	// ZLM 的 regist 字段在不同版本里既可能是 bool(true/false)，也可能是数字(1/0)。
	// 用 json.RawMessage 兼容两种，否则绑定失败会静默丢掉状态变更，导致流永远 offline。
	var req struct {
		App, Stream, Schema string
		Regist              json.RawMessage
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(200, gin.H{"code": 0})
		return
	}
	regist := parseRegist(req.Regist)
	status := "offline"
	if regist {
		status = "online"
	}
	// 用 Unscoped 才能命中被软删除的流；流重新注册时同时恢复记录，
	// 保证录像/AI 调度器按 status='online' 能查到它。
	db := h.store.DB.Unscoped().Model(&model.Stream{}).
		Where("app = ? AND stream_id = ?", req.App, req.Stream)
	if regist {
		db = db.Update("status", status).Update("deleted_at", nil)
	} else {
		db = db.Update("status", status)
	}
	if db.Error != nil {
		log.Printf("hook OnStreamChanged: 更新状态失败 app=%s stream=%s: %v", req.App, req.Stream, db.Error)
	}
	c.JSON(200, gin.H{"code": 0, "msg": "success"})
}

// parseRegist 兼容 ZLM hook 中 regist 的 bool 与数字两种表示。
func parseRegist(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return b
	}
	var n int
	if json.Unmarshal(raw, &n) == nil {
		return n != 0
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s == "1" || strings.EqualFold(s, "true")
	}
	return false
}

func (h *Handler) OnStreamNoneReader(c *gin.Context) {
	c.JSON(200, gin.H{"code": 0, "close": false})
}

func (h *Handler) OnKeepalive(c *gin.Context) {
	c.JSON(200, gin.H{"code": 0, "msg": "success"})
}

func parseUUID(s string) uuid.UUID {
	u, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil
	}
	return u
}

var _ = context.Background
var _ = strings.TrimSpace
