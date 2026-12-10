package notify

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"vms/internal/model"
)

// Notifier 邮件通知：按用户配置 SMTP、收件人、订阅的事件类型，带 Redis 节流
type Notifier struct {
	db    *gorm.DB
	redis *redis.Client
}

func New(db *gorm.DB, rdb *redis.Client) *Notifier {
	return &Notifier{db: db, redis: rdb}
}

// Dispatch 对一条告警，找出所有订阅了该事件类型且启用邮件的用户并异步发送
func (n *Notifier) Dispatch(event model.AIEvent, alert model.Alert) {
	if n == nil || n.db == nil { return }
	var users []model.User
	if err := n.db.Where("mail_enabled = ? AND status = ?", true, 1).Find(&users).Error; err != nil {
		return
	}
	for _, u := range users {
		types := parseJSONArray(u.MailEventTypes)
		if !contains(types, event.Type) && !contains(types, "*") { continue }
		recipients := parseJSONArray(u.MailRecipients)
		if len(recipients) == 0 { continue }
		if u.SMTPHost == "" || u.SMTPUser == "" { continue }

		// 节流：同一用户 + 同一流 + 同一事件类型
		if !n.allow(u.ID, event.StreamID, event.Type, u.MailThrottleSec) { continue }

		streamName := streamNameOf(n.db, event.StreamID)
		u := u // 捕获副本
		go func() {
			body := buildBody(streamName, event, alert)
			subject := fmt.Sprintf("[VMS] %s · %s", displayType(event.Type), streamName)
			if err := sendMail(u, recipients, subject, body); err != nil {
				log.Printf("mail to %s failed: %v", u.Username, err)
			}
		}()
	}
}

// allow 基于 Redis 的节流，返回是否允许发送
func (n *Notifier) allow(userID, streamID uuid.UUID, eventType string, throttleSec int) bool {
	if throttleSec <= 0 { throttleSec = 300 }
	if n.redis == nil { return true }
	key := fmt.Sprintf("notify:%s:%s:%s", userID, streamID, eventType)
	ok, err := n.redis.SetNX(context.Background(), key, "1", time.Duration(throttleSec)*time.Second).Result()
	if err != nil { return true } // Redis 异常时不阻断通知
	return ok
}

func buildBody(streamName string, ev model.AIEvent, alert model.Alert) string {
	var b strings.Builder
	b.WriteString("<h3>视频监控异常通知</h3>")
	b.WriteString("<table cellpadding='6' cellspacing='0' border='1' style='border-collapse:collapse'>")
	row := func(k, v string) { b.WriteString(fmt.Sprintf("<tr><td><b>%s</b></td><td>%s</td></tr>", k, v)) }
	row("视频流", streamName)
	row("事件类型", displayType(ev.Type))
	row("识别结果", ev.Label)
	row("置信度", fmt.Sprintf("%.2f", ev.Confidence))
	row("告警级别", alert.Level)
	row("发生时间", ev.EventTime.Format("2006-01-02 15:04:05"))
	b.WriteString("</table>")
	if ev.SnapshotURL != "" {
		b.WriteString(fmt.Sprintf("<p>截图：%s</p>", ev.SnapshotURL))
	}
	b.WriteString("<p style='color:#999;font-size:12px'>此邮件由视频监控平台自动发送</p>")
	return b.String()
}

// sendMail 支持 SMTPS(465)、STARTTLS(587)、明文三种模式
func sendMail(u model.User, recipients []string, subject, htmlBody string) error {
	addr := net.JoinHostPort(u.SMTPHost, strconv.Itoa(u.SMTPPort))
	from := u.SMTPFrom
	if from == "" { from = u.SMTPUser }
	headers := []string{
		"From: " + from,
		"To: " + strings.Join(recipients, ", "),
		"Subject: " + subject,
		"MIME-Version: 1.0",
		"Content-Type: text/html; charset=UTF-8",
	}
	msg := strings.Join(headers, "\r\n") + "\r\n\r\n" + htmlBody
	auth := smtp.PlainAuth("", u.SMTPUser, u.SMTPPassword, u.SMTPHost)

	if u.MailUseTLS {
		// SMTPS：直接 TLS 连接
		tlsCfg := &tls.Config{ServerName: u.SMTPHost, MinVersion: tls.VersionTLS12}
		conn, err := tls.Dial("tcp", addr, tlsCfg)
		if err != nil { return err }
		defer conn.Close()
		c, err := smtp.NewClient(conn, u.SMTPHost)
		if err != nil { return err }
		defer c.Close()
		if err := c.Auth(auth); err != nil { return err }
		if err := c.Mail(from); err != nil { return err }
		for _, rcpt := range recipients {
			if err := c.Rcpt(rcpt); err != nil { return err }
		}
		w, err := c.Data()
		if err != nil { return err }
		if _, err := w.Write([]byte(msg)); err != nil { return err }
		return w.Close()
	}

	// 非 SMTPS：明文连接，若支持则 STARTTLS
	c, err := smtp.Dial(addr)
	if err != nil { return err }
	defer c.Close()
	if ok, _ := c.Extension("STARTTLS"); ok {
		tlsCfg := &tls.Config{ServerName: u.SMTPHost, MinVersion: tls.VersionTLS12}
		if err := c.StartTLS(tlsCfg); err != nil { return err }
	}
	if ok, _ := c.Extension("AUTH"); ok {
		if err := c.Auth(auth); err != nil { return err }
	}
	if err := c.Mail(from); err != nil { return err }
	for _, rcpt := range recipients {
		if err := c.Rcpt(rcpt); err != nil { return err }
	}
	w, err := c.Data()
	if err != nil { return err }
	if _, err := w.Write([]byte(msg)); err != nil { return err }
	return w.Close()
}

// SendTest 使用用户配置发送一封测试邮件（同步，用于界面"发送测试"）
func SendTest(u model.User, recipients []string) error {
	if len(recipients) == 0 { return fmt.Errorf("no recipients") }
	body := "<h3>邮件通知测试</h3><p>这是一封来自视频监控平台的测试邮件，收到即表示配置正确。</p>"
	return sendMail(u, recipients, "[VMS] 邮件通知测试", body)
}

func parseJSONArray(s string) []string {
	if s == "" { return nil }
	var arr []string
	if json.Unmarshal([]byte(s), &arr) != nil { return nil }
	out := make([]string, 0, len(arr))
	for _, v := range arr { if v = strings.TrimSpace(v); v != "" { out = append(out, v) } }
	return out
}

func contains(arr []string, v string) bool {
	for _, a := range arr { if a == v { return true } }
	return false
}

func streamNameOf(db *gorm.DB, id uuid.UUID) string {
	var s model.Stream
	if db.Where("id = ?", id).First(&s).Error == nil { return s.Name }
	return id.String()
}

func displayType(t string) string {
	switch t {
	case "motion": return "移动侦测"
	case "person": return "检测到人形"
	case "vehicle": return "检测到车辆"
	case "region": return "区域入侵"
	case "line": return "越界"
	case "continuous": return "持续异常"
	case "face_known": return "识别到家人"
	case "face_unknown": return "发现陌生人"
	default: return t
	}
}
