package recorder

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"vms/internal/config"
	"vms/internal/model"
	"vms/internal/storage"
	"vms/internal/zlm"
)

// Recorder 录像归档服务
//
// 流程：
//  1. ZLM HTTP-FLV -> ffmpeg 实时转码（左上角烧录时间戳）并按 clip_duration_sec 切成小片，
//     小片只落本地缓存（缓冲突发故障，掉电最多丢一小段）。
//  2. 合成器把连续小片无损拼接成一整段档案（默认 30 片 = 30 分钟），
//     文件名用起始时间命名，如 前门_20261214_160000.mp4。
//  3. 档案上传云盘 UploadDir/流名称/日期/，建立索引后删除本地小片。
type Recorder struct {
	cfg     *config.Config
	db      *gorm.DB
	adapter storage.Adapter
	// adapterFn 动态获取当前存储适配器。扫码登录云盘成功后 factory 会重建，
	// 录像器无需重启即可拿到新适配器开始归档。
	adapterFn func() storage.Adapter
	cache     *storage.LocalCache
	zlm       *zlm.Client

	mu    sync.Mutex
	procs map[uuid.UUID]*recording
	// 文件稳定性检测：path -> {size, seenAt}
	stable map[string]fileState
	// 上传失败退避：archive path -> 下次重试时间
	retry map[string]time.Time
	// 错误日志节流（401 一次登录失效会牵连所有切片，避免刷屏）
	lastErrAt  time.Time
	lastErrMsg string
	stop       chan struct{}
}

type fileState struct {
	size   int64
	seenAt time.Time
}

// recording 保存一条录制进程的运行上下文，供自动看护判断「进程活着但不再出片」。
type recording struct {
	cmd       *exec.Cmd
	streamID  string
	started   time.Time
	lastWrite time.Time
	timeout   time.Duration
	log       *ringLog
}

// ringLog 是 ffmpeg stderr 的环形缓冲：平时不占内存，进程退出/被看护重启时
// 留下最后 16KB 现场，避免以前 stderr 直接丢到 /dev/null 无法排障。
type ringLog struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func newRingLog(max int) *ringLog { return &ringLog{max: max} }

func (l *ringLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := len(p)
	if n > l.max {
		p = p[n-l.max:]
	}
	if len(l.buf)+len(p) > l.max {
		extra := len(l.buf) + len(p) - l.max
		copy(l.buf, l.buf[extra:])
		l.buf = l.buf[:len(l.buf)-extra]
	}
	l.buf = append(l.buf, p...)
	return n, nil
}

func (l *ringLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return string(l.buf)
}

func New(cfg *config.Config, db *gorm.DB, adapter storage.Adapter, cache *storage.LocalCache, z *zlm.Client) *Recorder {
	return &Recorder{
		cfg: cfg, db: db, adapter: adapter, cache: cache, zlm: z,
		procs: make(map[uuid.UUID]*recording), stable: make(map[string]fileState),
		retry: make(map[string]time.Time), stop: make(chan struct{}),
	}
}

// SetAdapterProvider 注入动态适配器提供者（通常指向 storage.Factory.Current）
func (r *Recorder) SetAdapterProvider(fn func() storage.Adapter) { r.adapterFn = fn }

// currentAdapter 返回当前可用的存储适配器；未配置云盘时为 nil
func (r *Recorder) currentAdapter() storage.Adapter {
	if r.adapterFn != nil {
		if a := r.adapterFn(); a != nil {
			return a
		}
	}
	return r.adapter
}

// archiveRoot 合成档案的本地暂存目录（与切片目录分开，便于识别）
func (r *Recorder) archiveRoot(streamID string) string {
	dir := filepath.Join(r.cache.Root, ".archive", streamID)
	_ = os.MkdirAll(dir, 0755)
	return dir
}

// Start 启动录制同步、切片巡检与合成归档循环
func (r *Recorder) Start() {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		log.Printf("recorder disabled: ffmpeg not found in PATH")
		return
	}
	if r.currentAdapter() == nil {
		log.Printf("recorder waiting: storage adapter not configured yet, will start after cloud login")
	}
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-r.stop:
				return
			case <-ticker.C:
				r.syncRecordings()
			}
		}
	}()
	go func() {
		// 巡检切片稳定性（只观察，不上传）
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-r.stop:
				return
			case <-ticker.C:
				r.trackSegments()
			}
		}
	}()
	go func() {
		// 自动看护：进程还在但长时间不再写切片时重启 ffmpeg。
		// 典型场景是 ZLM 的 HTTP-FLV 连接僵住，ffmpeg 既不退出也不产片。
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-r.stop:
				return
			case <-ticker.C:
				r.watchdog()
			}
		}
	}()
	go func() {
		// 合成 + 上传 + 失败重试
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-r.stop:
				return
			case <-ticker.C:
				r.composeAndArchive(context.Background())
			}
		}
	}()
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-r.stop:
				return
			case <-ticker.C:
				r.associateEvents(context.Background())
				r.aggregateUsage(context.Background())
			}
		}
	}()
	log.Println("recorder started (watchdog: 3x clip duration, min 180s)")
}

func (r *Recorder) Stop() {
	close(r.stop)
	r.mu.Lock()
	for _, rec := range r.procs {
		if rec.cmd.Process != nil {
			_ = rec.cmd.Process.Kill()
		}
	}
	r.mu.Unlock()
}

// syncRecordings 根据流的录制策略和时段启停 ffmpeg
func (r *Recorder) syncRecordings() {
	var streams []model.Stream
	if err := r.db.Where("status = ? AND record_enabled = ?", "online", true).Find(&streams).Error; err != nil {
		return
	}
	if r.currentAdapter() == nil {
		streams = nil
	}

	want := make(map[uuid.UUID]bool)
	for _, s := range streams {
		if !inSchedule(time.Now(), s.RecordSchedule) {
			continue
		}
		want[s.ID] = true
		r.mu.Lock()
		_, running := r.procs[s.ID]
		r.mu.Unlock()
		if !running {
			r.startRecording(s)
		}
	}

	r.mu.Lock()
	for id, rec := range r.procs {
		if !want[id] {
			if rec.cmd.Process != nil {
				_ = rec.cmd.Process.Kill()
			}
			delete(r.procs, id)
		}
	}
	r.mu.Unlock()
}

// timestampFilter 生成左上角时间戳滤镜。
// 说明：ffmpeg 的 localtime 展开函数取的是「滤镜运行时」的系统时间，
// 实时录制场景下与画面时间一致；因此时间戳在录制阶段烧录，合成阶段可直接 -c copy。
func (r *Recorder) timestampFilter() string {
	font := findFont()
	if font == "" {
		log.Printf("recorder: 未找到可用字体，跳过时间戳烧录")
		return ""
	}
	// fontsize 用高度比例，兼容 640x360 与 1080p
	return fmt.Sprintf(
		"drawtext=fontfile=%s:text='%%{localtime}':x=w*0.012:y=h*0.02:fontsize=h/24:"+
			"fontcolor=white:box=1:boxcolor=black@0.45:boxborderw=6:shadowx=1:shadowy=1",
		font,
	)
}

var fontCandidates = []string{
	"/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf",
	"/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf",
	"/usr/share/fonts/truetype/noto/NotoSansCJK-Regular.ttc",
	"C:/Windows/Fonts/consola.ttf",
	"C:/Windows/Fonts/arial.ttf",
}

// fps 录像输出帧率，默认 8（源流实际 5~8fps）
func (r *Recorder) fps() int {
	if r.cfg.Storage.RecordFPS > 0 {
		return r.cfg.Storage.RecordFPS
	}
	return 8
}

func findFont() string {
	for _, p := range fontCandidates {
		if storage.FileExists(p) {
			return p
		}
	}
	return ""
}

// startRecording 启动 ffmpeg：实时转码 + 烧录时间戳 + 切片
func (r *Recorder) startRecording(s model.Stream) {
	clipSec := s.ClipDurationSec
	if clipSec <= 0 {
		clipSec = r.cfg.Storage.ClipDurationSec
	}
	if clipSec <= 0 {
		clipSec = 120
	}

	dir := r.cache.EnsureDir(s.StreamID)
	// ffmpeg 跑在服务端，必须用容器内可解析的绝对地址；
	// 浏览器侧的 ZLM_PLAY_URL 可能是同源相对路径（/zlm），不能给它用。
	flvURL := r.zlm.PlayURLInternal(s.App, s.StreamID, "flv")
	// 小片：{streamID}_YYYYMMDD_HHMMSS_seg.mp4（_seg 后缀只用于本地，不上云）
	pattern := filepath.Join(dir, fmt.Sprintf("%s_%%Y%%m%%d_%%H%%M%%S_seg.mp4", s.StreamID))

	args := []string{"-y", "-loglevel", "error", "-i", flvURL}
	if r.cfg.Storage.BurnTimestamp {
		preset := r.cfg.Storage.EncodePreset
		if preset == "" {
			preset = "veryfast"
		}
		if vf := r.timestampFilter(); vf != "" {
			args = append(args, "-vf", vf)
		}
		args = append(args,
			// 源流是 ~5-8fps 的 VFR，且时间戳基准异常（1/1000）。默认 cfr 会让
			// ffmpeg 疯狂补帧（实测 20 秒 3675 帧、11Mbps），passthrough 又会在
			// 时间戳跳变时解出花屏。强制 8fps CFR 最稳，体积也接近源流。
			"-r", strconv.Itoa(r.fps()),
			"-c:v", "libx264", "-preset", preset, "-tune", "zerolatency",
			"-crf", "24", "-maxrate", "1200k", "-bufsize", "2400k",
			"-pix_fmt", "yuv420p", "-g", "16",
			"-c:a", "aac", "-b:a", "64k", "-ac", "1",
		)
	} else {
		args = append(args, "-c", "copy")
	}
	args = append(args,
		"-f", "segment",
		"-segment_time", strconv.Itoa(clipSec),
		"-reset_timestamps", "1",
		"-strftime", "1",
		pattern,
	)
	cmd := exec.Command("ffmpeg", args...)
	cmd.Stdout = nil
	// stderr 写进环形缓冲，平时不落盘；异常退出时打印尾部用于定位。
	logBuf := newRingLog(16 * 1024)
	cmd.Stderr = logBuf

	timeout := time.Duration(3*clipSec) * time.Second
	if timeout < 180*time.Second {
		timeout = 180 * time.Second
	}
	rec := &recording{
		cmd: cmd, streamID: s.StreamID, started: time.Now(),
		lastWrite: time.Now(), timeout: timeout, log: logBuf,
	}
	r.mu.Lock()
	r.procs[s.ID] = rec
	r.mu.Unlock()

	if err := cmd.Start(); err != nil {
		log.Printf("start recording %s failed: %v (stderr: %s)", s.StreamID, err, logBuf.String())
		r.mu.Lock()
		delete(r.procs, s.ID)
		r.mu.Unlock()
		return
	}
	log.Printf("recording started: %s/%s (seg=%ds, burn_ts=%v, watchdog=%s)",
		s.App, s.StreamID, clipSec, r.cfg.Storage.BurnTimestamp, timeout)

	go func() {
		err := cmd.Wait()
		r.mu.Lock()
		delete(r.procs, s.ID)
		r.mu.Unlock()
		if err != nil {
			tail := logBuf.String()
			if len(tail) > 1500 {
				tail = tail[len(tail)-1500:]
			}
			log.Printf("recording exited: %s: %v; stderr tail: %s", s.StreamID, err, tail)
		} else {
			log.Printf("recording stopped: %s", s.StreamID)
		}
	}()
}

// latestSegmentWrite 返回该流当前所有本地切片中最新的写入时间。
// ffmpeg 正在写的那片也会随写入不断更新 mtime，因此足以判断它是否还在出片。
func (r *Recorder) latestSegmentWrite(streamID string) time.Time {
	dir := filepath.Join(r.cache.Root, streamID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return time.Time{}
	}
	var latest time.Time
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), "_seg.mp4") {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().After(latest) {
			latest = info.ModTime()
		}
	}
	return latest
}

// watchdog 处理「ffmpeg 进程存活但不再写切片」的僵死连接。
func (r *Recorder) watchdog() {
	type entry struct {
		id  uuid.UUID
		rec *recording
	}
	r.mu.Lock()
	items := make([]entry, 0, len(r.procs))
	for id, rec := range r.procs {
		items = append(items, entry{id: id, rec: rec})
	}
	r.mu.Unlock()

	now := time.Now()
	for _, it := range items {
		rec := it.rec
		last := r.latestSegmentWrite(rec.streamID)
		r.mu.Lock()
		// 文件全被清掉时 last 为零值，此时以进程启动时间作为「最后出片时间」，
		// 超过看护周期仍无新片就重启；否则僵死进程会永远逃过检查。
		if cur, ok := r.procs[it.id]; ok && cur == rec && !last.IsZero() && last.After(rec.lastWrite) {
			rec.lastWrite = last
		}
		idle := now.Sub(rec.lastWrite)
		stale := idle > rec.timeout && now.Sub(rec.started) > rec.timeout
		if stale {
			// 先更新时间，避免 Wait goroutine 清理前被重复 kill
			rec.lastWrite = now
		}
		r.mu.Unlock()
		if stale && rec.cmd.Process != nil {
			tail := rec.log.String()
			if len(tail) > 800 {
				tail = tail[len(tail)-800:]
			}
			log.Printf("watchdog: %s 已 %.0fs 无新切片，重启录制进程；stderr tail: %s",
				rec.streamID, idle.Seconds(), tail)
			_ = rec.cmd.Process.Kill()
		}
	}
}

// segment 本地小片
type segment struct {
	path  string
	start time.Time
	size  int64
	mod   time.Time
}

// trackSegments 记录切片稳定性（连续两轮大小不变视为写完），只做观察不做上传
func (r *Recorder) trackSegments() {
	_ = filepath.Walk(r.cache.Root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(path), "_seg.mp4") {
			return nil
		}
		r.mu.Lock()
		st, ok := r.stable[path]
		if !ok || st.size != info.Size() {
			r.stable[path] = fileState{size: info.Size(), seenAt: time.Now()}
		}
		r.mu.Unlock()
		return nil
	})
}

// loadSegments 扫描某个流目录下已稳定的切片，按时间升序返回
func (r *Recorder) loadSegments(streamID string, minAge time.Duration) []segment {
	dir := filepath.Join(r.cache.Root, streamID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	prefix := streamID + "_"
	out := make([]segment, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), "_seg.mp4") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if time.Since(info.ModTime()) < minAge {
			continue
		}
		// 稳定性：大小两轮一致
		r.mu.Lock()
		st, ok := r.stable[filepath.Join(dir, e.Name())]
		r.mu.Unlock()
		if !ok || st.size != info.Size() {
			continue
		}
		base := strings.TrimSuffix(e.Name(), ".mp4")
		base = strings.TrimSuffix(base, "_seg")
		if !strings.HasPrefix(base, prefix) {
			continue
		}
		ts := base[len(prefix):]
		start, err := time.ParseInLocation("20060102_150405", ts, time.Local)
		if err != nil {
			continue
		}
		out = append(out, segment{path: filepath.Join(dir, e.Name()), start: start, size: info.Size(), mod: info.ModTime()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].start.Before(out[j].start) })
	return out
}

// composeAndArchive 把连续小片合成整段档案并上传
func (r *Recorder) composeAndArchive(ctx context.Context) {
	ad := r.currentAdapter()
	if ad == nil {
		return
	}
	// 1. 先重试之前上传失败的档案
	r.retryPendingUploads(ctx, ad)

	var streams []model.Stream
	if err := r.db.Find(&streams).Error; err != nil {
		return
	}
	want := r.cfg.Storage.ArchiveSegments
	if want <= 0 {
		want = 30
	}

	for _, s := range streams {
		// 每条流用自己的切片时长（可能不同于全局配置），否则分组与档案时长会算错
		clipSec := s.ClipDurationSec
		if clipSec <= 0 {
			clipSec = r.cfg.Storage.ClipDurationSec
		}
		if clipSec <= 0 {
			clipSec = 120
		}
		maxGap := time.Duration(float64(clipSec)*1.8) * time.Second
		segs := r.loadSegments(s.StreamID, 12*time.Second)
		if len(segs) == 0 {
			continue
		}
		// 连续分组
		groups := make([][]segment, 0, 1)
		cur := []segment{segs[0]}
		for i := 1; i < len(segs); i++ {
			if segs[i].start.Sub(cur[len(cur)-1].start) <= maxGap {
				cur = append(cur, segs[i])
			} else {
				groups = append(groups, cur)
				cur = []segment{segs[i]}
			}
		}
		groups = append(groups, cur)

		for _, g := range groups {
			// 默认攒满 N 片（30 分钟）才上传。短暂停顿由自动看护重连，
			// 不应把半段录像提前传上去；只有流下线/关闭录像，或长时间没有新片
			// （超过 30 分钟，重连也失败）时才把残余切片归档。
			ready := len(g) >= want
			if !ready {
				last := g[len(g)-1]
				end := last.start.Add(time.Duration(clipSec) * time.Second)
				inactive := s.Status != "online" || !s.RecordEnabled
				ready = inactive || time.Since(end) > 30*time.Minute
			}
			if !ready {
				continue
			}
			take := want
			if len(g) < take {
				take = len(g)
			}
			if err := r.archive(ctx, ad, s, g[:take], clipSec); err != nil {
				log.Printf("archive %s failed: %v", s.StreamID, err)
			}
		}
	}
}

// archive 合成一个档案 -> 建索引 -> 上传 -> 清理小片
func (r *Recorder) archive(ctx context.Context, ad storage.Adapter, s model.Stream, segs []segment, clipSec int) error {
	// 合成前剔除未写完/损坏的切片（如没有 moov atom 的文件）。
	// 否则合成器会每 20 秒拿同一个坏片重试，日志刷屏且永远无法恢复。
	valid := make([]segment, 0, len(segs))
	for _, seg := range segs {
		if probeDuration(seg.path) <= 0 {
			log.Printf("recorder: 丢弃损坏切片 %s", seg.path)
			_ = os.Remove(seg.path)
			r.mu.Lock()
			delete(r.stable, seg.path)
			r.mu.Unlock()
			continue
		}
		valid = append(valid, seg)
	}
	if len(valid) == 0 {
		return fmt.Errorf("no valid segments")
	}
	segs = valid

	start := segs[0].start
	// 用最后一片的结束时间作为档案结束（近似，ffprobe 后再校正）
	end := segs[len(segs)-1].start.Add(time.Duration(clipSec) * time.Second)

	safeName := storage.SafeCloudName(s.Name, s.StreamID)
	// 文件名用具体时间：前门_20261214_160000.mp4
	fileName := fmt.Sprintf("%s_%s.mp4", safeName, start.Format("20060102_150405"))
	outPath := filepath.Join(r.archiveRoot(s.StreamID), fileName)

	// 已存在同名档案（上次合成成功后没来得及清理）直接复用
	if !storage.FileExists(outPath) {
		if err := r.concat(segs, outPath); err != nil {
			return fmt.Errorf("concat: %w", err)
		}
	}

	if dur := probeDuration(outPath); dur > 0 {
		end = start.Add(time.Duration(dur * float64(time.Second)))
	}
	durationSec := int(end.Sub(start).Seconds())
	if durationSec <= 0 {
		durationSec = clipSec * len(segs)
	}

	retain := int64(s.RetentionDays)
	if retain <= 0 {
		retain = 30
	}
	// 先落一条 uploading 记录：上传失败时下轮可直接用 LocalPath 重试
	clip := model.Clip{
		StreamID: s.ID, StartTime: start, EndTime: end, DurationSec: durationSec,
		LocalPath: outPath, Status: "uploading", SegmentCount: len(segs),
		Title:       fmt.Sprintf("%s %s", s.Name, start.Format("2006-01-02 15:04:05")),
		RetainUntil: time.Now().AddDate(0, 0, int(retain)),
	}
	if err := r.db.Create(&clip).Error; err != nil {
		return err
	}
	// 记录组成该档案的小片路径，成功归档后按此清理
	if err := writeSidecar(outPath, segs); err != nil {
		log.Printf("write sidecar failed: %v", err)
	}
	return r.uploadArchive(ctx, ad, &clip, s)
}

// retryPendingUploads 重试上传中的档案
func (r *Recorder) retryPendingUploads(ctx context.Context, ad storage.Adapter) {
	var clips []model.Clip
	if err := r.db.Where("status = ?", "uploading").Order("created_at asc").Limit(20).Find(&clips).Error; err != nil {
		return
	}
	for i := range clips {
		clip := &clips[i]
		if clip.LocalPath == "" || !storage.FileExists(clip.LocalPath) {
			continue
		}
		r.mu.Lock()
		next, retrying := r.retry[clip.LocalPath]
		r.mu.Unlock()
		if retrying && time.Now().Before(next) {
			continue
		}
		var s model.Stream
		if err := r.db.Where("id = ?", clip.StreamID).First(&s).Error; err != nil {
			continue
		}
		if err := r.uploadArchive(ctx, ad, clip, s); err != nil {
			// 指数退避，最多 10 分钟一次
			delay := 30 * time.Second
			if clip.CreatedAt.Add(time.Hour).Before(time.Now()) {
				delay = 10 * time.Minute
			}
			r.mu.Lock()
			r.retry[clip.LocalPath] = time.Now().Add(delay)
			r.mu.Unlock()
			r.logThrottled(fmt.Sprintf("archive upload retry later: %v", err))
		}
	}
}

// uploadArchive 上传档案（含缩略图/雪碧图）并更新索引
func (r *Recorder) uploadArchive(ctx context.Context, ad storage.Adapter, clip *model.Clip, s model.Stream) error {
	safeName := storage.SafeCloudName(s.Name, s.StreamID)
	dateDir := clip.StartTime.Format("2006-01-02")
	remoteDir := filepath.ToSlash(filepath.Join(safeName, dateDir))

	obj, err := ad.Upload(ctx, clip.LocalPath, remoteDir)
	if err != nil {
		return fmt.Errorf("upload segment: %w", err)
	}

	base := strings.TrimSuffix(filepath.Base(clip.LocalPath), filepath.Ext(clip.LocalPath))
	snapURL := r.uploadArtifact(ctx, ad, clip.LocalPath, base, "snap", remoteDir)
	sprite := r.uploadSprite(ctx, ad, clip.LocalPath, base, remoteDir, clip.DurationSec)

	updates := map[string]interface{}{
		"cloud_file_id": obj.FileID,
		"cloud_path":    obj.Path,
		"status":        "ready",
		"snap_url":      snapURL,
		"sprite_url":    sprite.FileID,
		"sprite_frames": sprite.Frames,
		"sprite_cols":   sprite.Cols,
		"sprite_frame_w": sprite.FrameW,
		"sprite_frame_h": sprite.FrameH,
		"sprite_interval": sprite.Interval,
		"size_bytes":    fileSize(clip.LocalPath),
	}
	if err := r.db.Model(clip).Updates(updates).Error; err != nil {
		return err
	}
	log.Printf("archive indexed: %s %s ~ %s (%d segs, %.1f MB) -> %s",
		s.Name, clip.StartTime.Format("15:04:05"), clip.EndTime.Format("15:04:05"),
		clip.SegmentCount, float64(fileSize(clip.LocalPath))/1024/1024, obj.Path)

	// 清理本地小片与 sidecar，保留合成档案作本地热缓存（缓存 LRU 会淘汰）
	r.mu.Lock()
	for _, p := range readSidecar(clip.LocalPath) {
		_ = os.Remove(p)
		delete(r.stable, p)
	}
	delete(r.retry, clip.LocalPath)
	r.mu.Unlock()
	_ = os.Remove(sidecarPath(clip.LocalPath))
	return nil
}

// concat 无损拼接小片（统一 ffmpeg 参数，直接 -c copy）
func (r *Recorder) concat(segs []segment, out string) error {
	listPath := out + ".txt"
	f, err := os.Create(listPath)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	for _, s := range segs {
		// concat demuxer 的 file 指令：单引号内的路径需转义单引号
		p := strings.ReplaceAll(s.path, "'", `'\''`)
		_, _ = fmt.Fprintf(w, "file '%s'\n", p)
	}
	_ = w.Flush()
	_ = f.Close()
	defer os.Remove(listPath)

	args := []string{"-y", "-loglevel", "error", "-f", "concat", "-safe", "0", "-i", listPath,
		"-c", "copy", "-movflags", "+faststart", out}
	if err := exec.Command("ffmpeg", args...).Run(); err != nil {
		// 参数不完全一致（如码率/分辨率变化）时退化为重编码
		log.Printf("concat copy failed (%v), fallback to re-encode", err)
		_ = os.Remove(out)
		args = []string{"-y", "-loglevel", "error", "-f", "concat", "-safe", "0", "-i", listPath,
			"-c:v", "libx264", "-preset", "veryfast", "-crf", "24", "-pix_fmt", "yuv420p",
			"-c:a", "aac", "-b:a", "64k", "-movflags", "+faststart", out}
		if err2 := exec.Command("ffmpeg", args...).Run(); err2 != nil {
			return fmt.Errorf("%v / re-encode: %w", err, err2)
		}
	}
	return nil
}

// uploadArtifact 抽帧并上传（snap）
func (r *Recorder) uploadArtifact(ctx context.Context, ad storage.Adapter, clipPath, base, kind, remoteDir string) string {
	dir := filepath.Dir(clipPath)
	snapPath := filepath.Join(dir, base+"_"+kind+".jpg")
	args := []string{"-y", "-loglevel", "error", "-ss", "1", "-i", clipPath, "-frames:v", "1", snapPath}
	if !storage.FileExists(snapPath) {
		if err := exec.Command("ffmpeg", args...).Run(); err != nil {
			return ""
		}
	}
	obj, err := ad.Upload(ctx, snapPath, filepath.ToSlash(filepath.Join(remoteDir, kind)))
	if err != nil {
		r.logThrottled(fmt.Sprintf("upload %s failed: %v", kind, err))
		return ""
	}
	_ = os.Remove(snapPath)
	return obj.FileID
}

// spriteInfo 雪碧图参数（前端据此计算 background-position）
type spriteInfo struct {
	FileID   string
	Frames   int
	Cols     int
	FrameW   int
	FrameH   int
	Interval float64
}

// uploadSprite 生成并上传逐帧雪碧图：5x4 = 20 帧，覆盖整段档案
func (r *Recorder) uploadSprite(ctx context.Context, ad storage.Adapter, clipPath, base, remoteDir string, durationSec int) spriteInfo {
	const cols, rows, frameW, frameH = 5, 4, 160, 90
	frames := cols * rows
	info := spriteInfo{Cols: cols, FrameW: frameW, FrameH: frameH, Frames: frames}
	if durationSec <= 0 {
		durationSec = 120
	}
	info.Interval = float64(durationSec) / float64(frames)

	spritePath := filepath.Join(filepath.Dir(clipPath), base+"_sprite.jpg")
	vf := fmt.Sprintf("fps=1/%.4f,scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,tile=%dx%d",
		info.Interval, frameW, frameH, frameW, frameH, cols, rows)
	if !storage.FileExists(spritePath) {
		cmd := exec.Command("ffmpeg", "-y", "-loglevel", "error", "-i", clipPath,
			"-vf", vf, "-frames:v", "1", "-q:v", "5", spritePath)
		if err := cmd.Run(); err != nil {
			log.Printf("make sprite failed for %s: %v", clipPath, err)
			// 至少让前端有个占位：退回单帧
			return info
		}
	}
	obj, err := ad.Upload(ctx, spritePath, filepath.ToSlash(filepath.Join(remoteDir, "sprite")))
	if err != nil {
		r.logThrottled(fmt.Sprintf("upload sprite failed: %v", err))
		return info
	}
	_ = os.Remove(spritePath)
	info.FileID = obj.FileID
	return info
}

// logThrottled 相同错误 3 分钟内只打一条日志（令牌失效时避免刷屏）
func (r *Recorder) logThrottled(msg string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if msg == r.lastErrMsg && time.Since(r.lastErrAt) < 3*time.Minute {
		return
	}
	r.lastErrMsg, r.lastErrAt = msg, time.Now()
	log.Print(msg)
}

func sidecarPath(p string) string { return p + ".segs" }

func writeSidecar(out string, segs []segment) error {
	return os.WriteFile(sidecarPath(out), []byte(strings.Join(pathsOf(segs), "\n")), 0644)
}

func readSidecar(out string) []string {
	raw, err := os.ReadFile(sidecarPath(out))
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	out2 := make([]string, 0, len(lines))
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			out2 = append(out2, l)
		}
	}
	return out2
}

func pathsOf(segs []segment) []string {
	out := make([]string, len(segs))
	for i, s := range segs {
		out[i] = s.path
	}
	return out
}

func fileSize(p string) int64 {
	if st, err := os.Stat(p); err == nil {
		return st.Size()
	}
	return 0
}

// probeDuration 用 ffprobe 读取时长（秒）
func probeDuration(path string) float64 {
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration",
		"-of", "default=nw=1:nk=1", path).Output()
	if err != nil {
		return 0
	}
	d, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil {
		return 0
	}
	return d
}

// associateEvents 将未关联的 AI 事件按时间落到对应档案
func (r *Recorder) associateEvents(ctx context.Context) {
	var events []model.AIEvent
	if err := r.db.Where("clip_id = ? OR clip_id = ?", uuid.Nil, "00000000-0000-0000-0000-000000000000").Limit(500).Find(&events).Error; err != nil {
		return
	}
	for _, ev := range events {
		var clip model.Clip
		err := r.db.Where("stream_id = ? AND start_time <= ? AND end_time >= ? AND status = ?", ev.StreamID, ev.EventTime, ev.EventTime, "ready").
			Order("start_time asc").First(&clip).Error
		if err != nil {
			continue
		}
		offset := ev.EventTime.Sub(clip.StartTime).Seconds()
		r.db.Model(&model.AIEvent{}).Where("id = ?", ev.ID).Updates(map[string]interface{}{
			"clip_id": clip.ID, "clip_offset": offset,
		})
		r.db.Model(&model.Alert{}).Where("event_id = ?", ev.ID).Updates(map[string]interface{}{
			"clip_id": clip.ID, "clip_offset": offset,
		})
		var stream model.Stream
		if r.db.Where("id = ?", ev.StreamID).First(&stream).Error == nil {
			alertRetain := int64(stream.AlertRetentionDays)
			if alertRetain <= 0 {
				alertRetain = 90
			}
			r.db.Model(&clip).Updates(map[string]interface{}{
				"is_alert":     true,
				"retain_until": time.Now().AddDate(0, 0, int(alertRetain)),
			})
		}
	}
}

// aggregateUsage 按流按天聚合存储用量
func (r *Recorder) aggregateUsage(ctx context.Context) {
	day := time.Now().Truncate(24 * time.Hour)
	var rows []struct {
		StreamID uuid.UUID
		Bytes    int64
		Cnt      int64
	}
	r.db.Model(&model.Clip{}).
		Select("stream_id, sum(size_bytes) as bytes, count(*) as cnt").
		Where("status = ? AND created_at >= ?", "ready", day).
		Group("stream_id").Scan(&rows)
	for _, row := range rows {
		var u model.StorageUsage
		err := r.db.Where("stream_id = ? AND date = ?", row.StreamID, day).First(&u).Error
		if err != nil {
			u = model.StorageUsage{StreamID: row.StreamID, Date: day, Bytes: row.Bytes, ClipCount: int(row.Cnt)}
			r.db.Create(&u)
		} else {
			r.db.Model(&u).Updates(map[string]interface{}{"bytes": row.Bytes, "clip_count": row.Cnt})
		}
	}
}

// inSchedule 解析 "00:00-24:00" 或 "08:00-18:00,20:00-22:00"
func inSchedule(now time.Time, schedule string) bool {
	if schedule == "" {
		return true
	}
	minute := now.Hour()*60 + now.Minute()
	for _, seg := range strings.Split(schedule, ",") {
		seg = strings.TrimSpace(seg)
		parts := strings.Split(seg, "-")
		if len(parts) != 2 {
			continue
		}
		start, err1 := parseHM(parts[0])
		end, err2 := parseHM(parts[1])
		if err1 != nil || err2 != nil {
			continue
		}
		if end == 0 {
			end = 1440
		}
		if minute >= start && minute < end {
			return true
		}
	}
	return false
}

func parseHM(s string) (int, error) {
	var h, m int
	if _, err := fmt.Sscanf(s, "%d:%d", &h, &m); err != nil {
		return 0, err
	}
	return h*60 + m, nil
}
