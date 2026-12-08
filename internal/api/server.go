package api

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"teletransfer/internal/safehttp"
	"teletransfer/internal/telegrammanager"
	"teletransfer/internal/transfer"
)

type Worker interface {
	Cancel(uint) bool
	Speeds() map[uint]transfer.Speed
	BeginLogout() bool
	EndLogout()
}

type Server struct {
	store     *transfer.Store
	telegram  *telegrammanager.Manager
	worker    Worker
	db        *gorm.DB
	password  [32]byte
	webOrigin string
	mu        sync.Mutex
	sessions  map[string]time.Time
	attempts  map[string][]time.Time
	monitorMu sync.RWMutex
	metrics   MonitorData
}

// SetWebOrigin allows the browser origin of a trusted external reverse proxy.
func (s *Server) SetWebOrigin(value string) error {
	if value == "" {
		return nil
	}
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("WEB_ORIGIN must be an HTTPS origin without a path")
	}
	s.webOrigin = u.Scheme + "://" + strings.ToLower(u.Host)
	return nil
}

type setting struct {
	Key   string `gorm:"primaryKey"`
	Value string
}

func New(store *transfer.Store, telegram *telegrammanager.Manager, worker Worker, db *gorm.DB, password string) (*Server, error) {
	if password == "" {
		return nil, errors.New("WEB_PASSWORD is required")
	}
	if err := db.AutoMigrate(&setting{}); err != nil {
		return nil, err
	}
	return &Server{store: store, telegram: telegram, worker: worker, db: db, password: sha256.Sum256([]byte(password)), sessions: map[string]time.Time{}, attempts: map[string][]time.Time{}}, nil
}

func (s *Server) Router(static http.Handler) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	_ = r.SetTrustedProxies(nil)
	r.Use(gin.Recovery())
	r.Use(func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Cache-Control", "no-store")
		c.Next()
	})
	r.GET("/api/auth/session", s.session)
	r.POST("/api/auth/login", s.sameOrigin(), s.login)
	api := r.Group("/api", s.sameOrigin(), s.authorize())
	api.POST("/auth/logout", s.logout)
	api.GET("/transfers", s.list)
	api.POST("/transfers", s.create)
	api.GET("/transfers/:id/edit", s.getFailedEdit)
	api.POST("/transfers/:id/edit", s.editFailed)
	api.POST("/transfers/:id/cancel", s.cancel)
	api.POST("/transfers/:id/retry", s.retry)
	api.DELETE("/transfers/:id", s.remove)
	api.GET("/telegram/status", func(c *gin.Context) { c.JSON(200, s.telegram.Status()) })
	api.GET("/telegram/chats", s.chats)
	api.GET("/telegram/topics", s.topics)
	api.POST("/telegram/auth/start", s.startAuth)
	api.POST("/telegram/auth/code", s.code)
	api.POST("/telegram/auth/password", s.telegramPassword)
	api.POST("/telegram/logout", s.telegramLogout)
	api.GET("/telegram/default", s.getDefault)
	api.PUT("/telegram/default", s.setDefault)
	api.POST("/sources/inspect", s.inspect)
	api.GET("/events", s.events)
	api.GET("/monitor", s.monitor)
	r.NoRoute(func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/api/") {
			c.JSON(404, gin.H{"error": "Not found"})
			return
		}
		static.ServeHTTP(c.Writer, c.Request)
	})
	return r
}

func (s *Server) sameOrigin() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method != http.MethodGet && c.GetHeader("Origin") != "" {
			origin, err := url.Parse(c.GetHeader("Origin"))
			ownOrigin := err == nil && origin.User == nil && origin.Path == "" && origin.RawQuery == "" && origin.Fragment == "" && strings.EqualFold(origin.Host, c.Request.Host) && (origin.Scheme == "http" || origin.Scheme == "https")
			proxyOrigin := err == nil && s.webOrigin != "" && origin.Scheme == "https" && strings.EqualFold(origin.Scheme+"://"+origin.Host, s.webOrigin) && origin.Path == "" && origin.RawQuery == "" && origin.Fragment == "" && origin.User == nil
			if !ownOrigin && !proxyOrigin {
				c.AbortWithStatusJSON(403, gin.H{"error": "Invalid origin"})
				return
			}
		}
		c.Next()
	}
}
func (s *Server) authorized(c *gin.Context) bool {
	token, err := c.Cookie("teletransfer_session")
	if err != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	expiry, ok := s.sessions[token]
	if !ok || time.Now().After(expiry) {
		delete(s.sessions, token)
		return false
	}
	return true
}
func (s *Server) authorize() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !s.authorized(c) {
			c.AbortWithStatusJSON(401, gin.H{"error": "Authentication required"})
			return
		}
		c.Next()
	}
}
func (s *Server) session(c *gin.Context) { c.JSON(200, gin.H{"authenticated": s.authorized(c)}) }
func (s *Server) login(c *gin.Context) {
	var input struct {
		Password string `json:"password"`
	}
	if c.ShouldBindJSON(&input) != nil {
		c.JSON(400, gin.H{"error": "Invalid request"})
		return
	}
	now := time.Now()
	ip := c.ClientIP()
	s.mu.Lock()
	attempts := s.attempts[ip][:0]
	for _, t := range s.attempts[ip] {
		if now.Sub(t) < time.Minute {
			attempts = append(attempts, t)
		}
	}
	if len(attempts) >= 5 {
		s.attempts[ip] = attempts
		s.mu.Unlock()
		c.JSON(429, gin.H{"error": "Try again later"})
		return
	}
	digest := sha256.Sum256([]byte(input.Password))
	if subtle.ConstantTimeCompare(digest[:], s.password[:]) != 1 {
		s.attempts[ip] = append(attempts, now)
		s.mu.Unlock()
		c.JSON(401, gin.H{"error": "Invalid password"})
		return
	}
	delete(s.attempts, ip)
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		s.mu.Unlock()
		c.JSON(500, gin.H{"error": "Could not create session"})
		return
	}
	token := base64.RawURLEncoding.EncodeToString(bytes)
	s.sessions[token] = now.Add(24 * time.Hour)
	s.mu.Unlock()
	c.SetSameSite(http.SameSiteStrictMode)
	c.SetCookie("teletransfer_session", token, 86400, "/", "", c.Request.TLS != nil || c.GetHeader("X-Forwarded-Proto") == "https", true)
	c.JSON(200, gin.H{"authenticated": true})
}
func (s *Server) logout(c *gin.Context) {
	token, _ := c.Cookie("teletransfer_session")
	s.mu.Lock()
	delete(s.sessions, token)
	s.mu.Unlock()
	c.SetSameSite(http.SameSiteStrictMode)
	c.SetCookie("teletransfer_session", "", -1, "/", "", c.Request.TLS != nil || c.GetHeader("X-Forwarded-Proto") == "https", true)
	c.Status(204)
}
func (s *Server) list(c *gin.Context) {
	tasks, err := s.tasks()
	if err != nil {
		fail(c, 500, "Cannot load transfers")
		return
	}
	if tasks == nil {
		tasks = []transfer.Task{}
	}
	c.JSON(200, tasks)
}

func (s *Server) tasks() ([]transfer.Task, error) {
	tasks, err := s.store.List()
	if err != nil {
		return nil, err
	}
	speeds := s.worker.Speeds()
	for i := range tasks {
		if speed, ok := speeds[tasks[i].ID]; ok {
			tasks[i].DownloadSpeed = speed.DownloadSpeed
			tasks[i].UploadSpeed = speed.UploadSpeed
		}
	}
	return tasks, nil
}

func (s *Server) create(c *gin.Context) {
	var in struct {
		URL, Filename, Caption, Referer, UserAgent, Cookie, Destination, MediaType, Quality, SourceType string
		TopicID, Rotation                                                                               int
		URLs                                                                                            []string
	}
	if c.ShouldBindJSON(&in) != nil {
		fail(c, 400, "Invalid request")
		return
	}
	if len(in.URLs) == 0 {
		in.URLs = []string{in.URL}
	}
	if len(in.URLs) > 100 {
		fail(c, 400, "Maximum 100 URLs per request")
		return
	}
	for _, raw := range in.URLs {
		u, err := url.Parse(raw)
		if len(raw) > 8192 || err != nil || safehttp.ValidateURL(u) != nil {
			fail(c, 400, "Enter valid public HTTP or HTTPS URLs")
			return
		}
	}
	var err error
	status := s.telegram.Status()
	if !status.Connected {
		fail(c, 409, "Connect Telegram first")
		return
	}
	if in.Destination == "" {
		in.Destination = s.defaultDestination()
	}
	if _, err = s.telegram.Peer(in.Destination); err != nil {
		fail(c, 400, "Destination unavailable; refresh chats")
		return
	}
	if in.TopicID < 0 {
		fail(c, 400, "Invalid topic")
		return
	}
	if in.Rotation != 0 && in.Rotation != 90 && in.Rotation != 180 && in.Rotation != 270 {
		fail(c, 400, "Invalid rotation")
		return
	}
	var topicTitle string
	if in.TopicID > 0 {
		topics, err := s.telegram.Topics(c.Request.Context(), in.Destination)
		if err != nil {
			fail(c, 502, "Cannot load Telegram topics")
			return
		}
		found := false
		for _, topic := range topics {
			if topic.ID == in.TopicID && !topic.Closed {
				found = true
				topicTitle = topic.Title
				break
			}
		}
		if !found {
			fail(c, 400, "Topic unavailable or closed; refresh topics")
			return
		}
	}
	if in.MediaType == "" {
		in.MediaType = "document"
	}
	if in.SourceType == "" {
		in.SourceType = "direct"
	}
	if in.SourceType != "direct" && in.SourceType != "hls" {
		fail(c, 400, "Invalid source type")
		return
	}
	if in.MediaType != "document" && in.MediaType != "video" {
		fail(c, 400, "Invalid media type")
		return
	}
	if len(in.Filename) > 255 || len(in.Caption) > 1024 || len(in.URL) > 8192 || len(in.Cookie) > 8192 {
		fail(c, 400, "Input too long")
		return
	}
	base := transfer.Task{Filename: in.Filename, Caption: in.Caption, Referer: in.Referer, UserAgent: in.UserAgent, Cookie: in.Cookie, Destination: in.Destination, TopicID: in.TopicID, TopicTitle: topicTitle, Rotation: in.Rotation, MediaType: in.MediaType, Quality: in.Quality, SourceType: in.SourceType, TelegramUserID: status.UserID}
	if len(in.URLs) > 1 {
		tasks, err := s.store.CreateTasks(albumTasks(base, in.URLs))
		if err != nil {
			fail(c, 500, "Cannot create transfers")
			return
		}
		c.JSON(202, tasks)
		return
	}
	base.URL = in.URLs[0]
	task, err := s.store.CreateTask(base)
	if err != nil {
		fail(c, 500, "Cannot create transfer")
		return
	}
	c.JSON(202, task)
}
func albumTasks(base transfer.Task, urls []string) []transfer.Task {
	var groups []transfer.Task
	for start := 0; start < len(urls); start += 10 {
		end := start + 10
		if end > len(urls) {
			end = len(urls)
		}
		task := base
		task.URLs = append([]string(nil), urls[start:end]...)
		task.URL = task.URLs[0]
		task.AlbumCount = len(task.URLs)
		task.Filename = fmt.Sprintf("Nhóm %d (%d mục)", len(groups)+1, task.AlbumCount)
		task.MediaType, task.SourceType, task.Quality = "video", "direct", ""
		groups = append(groups, task)
	}
	return groups
}

func taskID(c *gin.Context) (uint, error) {
	v, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || v == 0 {
		return 0, errors.New("invalid ID")
	}
	return uint(v), nil
}
func (s *Server) cancel(c *gin.Context) {
	id, err := taskID(c)
	if err != nil {
		fail(c, 400, "Invalid ID")
		return
	}
	changed, err := s.store.Transition(id, []string{"QUEUED", "PREPARING", "TRANSFERRING", "RETRYING"}, "CANCELLED")
	if err != nil {
		fail(c, 500, "Cannot cancel transfer")
		return
	}
	if !changed {
		fail(c, 409, "Transfer cannot be cancelled")
		return
	}
	s.worker.Cancel(id)
	c.Status(204)
}
func (s *Server) retry(c *gin.Context) {
	id, err := taskID(c)
	if err != nil {
		fail(c, 400, "Invalid ID")
		return
	}
	task, err := s.store.Get(id)
	if err != nil {
		fail(c, 404, "Transfer not found")
		return
	}
	if task.TelegramUserID != s.telegram.Status().UserID || !s.telegram.Status().Connected {
		fail(c, 409, "Reconnect the original Telegram account")
		return
	}
	changed, err := s.store.UpdateIfStatus(id, []string{"FAILED", "CANCELLED"}, map[string]any{"status": "QUEUED", "error": "", "downloaded_bytes": 0, "uploaded_bytes": 0, "total_bytes": 0, "random_id": 0, "album_uploaded": 0})
	if err != nil {
		fail(c, 500, "Cannot retry transfer")
		return
	}
	if !changed {
		fail(c, 409, "Transfer cannot be retried")
		return
	}
	c.Status(204)
}
func (s *Server) remove(c *gin.Context) {
	id, err := taskID(c)
	if err != nil {
		fail(c, 400, "Invalid ID")
		return
	}
	task, err := s.store.Get(id)
	if err != nil {
		fail(c, 404, "Transfer not found")
		return
	}
	if task.Status != "COMPLETED" && task.Status != "FAILED" && task.Status != "CANCELLED" && task.Status != "NEEDS_REVIEW" {
		fail(c, 409, "Cancel this transfer first")
		return
	}
	if err = s.store.Delete(id); err != nil {
		fail(c, 500, "Cannot delete transfer")
		return
	}
	c.Status(204)
}
func fail(c *gin.Context, status int, message string) { c.JSON(status, gin.H{"error": message}) }
func telegramError(c *gin.Context, err error) {
	if err != nil {
		fail(c, 400, err.Error())
		return
	}
	c.Status(204)
}
func (s *Server) chats(c *gin.Context) {
	chats, err := s.telegram.Chats(c.Request.Context())
	if err != nil {
		fail(c, 502, "Cannot load Telegram chats")
		return
	}
	c.JSON(200, chats)
}

func (s *Server) topics(c *gin.Context) {
	topics, err := s.telegram.Topics(c.Request.Context(), c.Query("destination"))
	if err != nil {
		fail(c, 502, "Cannot load Telegram topics")
		return
	}
	c.JSON(200, topics)
}
func (s *Server) startAuth(c *gin.Context) {
	var v struct {
		Phone string `json:"phone"`
	}
	if c.ShouldBindJSON(&v) != nil {
		fail(c, 400, "Invalid request")
		return
	}
	if err := s.telegram.Start(c.Request.Context(), v.Phone); err != nil {
		telegramError(c, err)
		return
	}
	c.JSON(200, s.telegram.Status())
}
func (s *Server) code(c *gin.Context) {
	var v struct {
		Code string `json:"code"`
	}
	if c.ShouldBindJSON(&v) != nil {
		fail(c, 400, "Invalid request")
		return
	}
	if err := s.telegram.Code(c.Request.Context(), v.Code); err != nil {
		telegramError(c, err)
		return
	}
	c.JSON(200, s.telegram.Status())
}
func (s *Server) telegramPassword(c *gin.Context) {
	var v struct {
		Password string `json:"password"`
	}
	if c.ShouldBindJSON(&v) != nil {
		fail(c, 400, "Invalid request")
		return
	}
	if err := s.telegram.Password(c.Request.Context(), v.Password); err != nil {
		telegramError(c, err)
		return
	}
	c.JSON(200, s.telegram.Status())
}
func (s *Server) telegramLogout(c *gin.Context) {
	if !s.worker.BeginLogout() {
		fail(c, 409, "Wait for active transfers before disconnecting")
		return
	}
	defer s.worker.EndLogout()
	telegramError(c, s.telegram.Logout(c.Request.Context()))
}
func (s *Server) defaultDestination() string {
	var v setting
	if s.db.First(&v, "key = ?", "destination").Error != nil {
		return "self"
	}
	return v.Value
}
func (s *Server) getDefault(c *gin.Context) {
	c.JSON(200, gin.H{"destination": s.defaultDestination()})
}
func (s *Server) setDefault(c *gin.Context) {
	var v struct {
		Destination string `json:"destination"`
	}
	if c.ShouldBindJSON(&v) != nil {
		fail(c, 400, "Invalid request")
		return
	}
	if _, err := s.telegram.Peer(v.Destination); err != nil {
		fail(c, 400, "Destination unavailable")
		return
	}
	if err := s.db.Save(&setting{Key: "destination", Value: v.Destination}).Error; err != nil {
		fail(c, 500, "Cannot save destination")
		return
	}
	c.JSON(200, v)
}
func (s *Server) events(c *gin.Context) {
	c.Header("Content-Type", "text/event-stream")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		tasks, err := s.tasks()
		if err != nil {
			return
		}
		c.SSEvent("update", gin.H{"transfers": tasks, "telegram": s.telegram.Status(), "monitor": s.monitorData()})
		c.Writer.Flush()
		select {
		case <-c.Request.Context().Done():
			return
		case <-ticker.C:
		}
	}
}
func (s *Server) monitor(c *gin.Context) { c.JSON(200, s.monitorData()) }
