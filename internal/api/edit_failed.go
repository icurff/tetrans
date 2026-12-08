package api

import (
	"net/url"

	"github.com/gin-gonic/gin"
	"teletransfer/internal/safehttp"
	"teletransfer/internal/transfer"
)

func (s *Server) failedForEdit(c *gin.Context) (transfer.Task, bool) {
	id, err := taskID(c)
	if err != nil {
		fail(c, 400, "Invalid ID")
		return transfer.Task{}, false
	}
	task, err := s.store.Get(id)
	if err != nil {
		fail(c, 404, "Transfer not found")
		return transfer.Task{}, false
	}
	if task.Status != "FAILED" {
		fail(c, 409, "Only failed transfers can be edited")
		return transfer.Task{}, false
	}
	status := s.telegram.Status()
	if !status.Connected || status.UserID != task.TelegramUserID {
		fail(c, 409, "Reconnect the original Telegram account")
		return transfer.Task{}, false
	}
	task, err = s.store.GetFailedSource(id)
	if err != nil {
		fail(c, 409, "Cannot read failed transfer source")
		return transfer.Task{}, false
	}
	return task, true
}

func (s *Server) getFailedEdit(c *gin.Context) {
	task, ok := s.failedForEdit(c)
	if !ok {
		return
	}
	urls := task.URLs
	if len(urls) == 0 {
		urls = []string{task.URL}
	}
	c.JSON(200, gin.H{"id": task.ID, "urls": urls, "referer": task.Referer, "userAgent": task.UserAgent,
		"hasCookie": task.Cookie != "", "filename": task.Filename, "caption": task.Caption,
		"destination": task.Destination, "topicId": task.TopicID, "rotation": task.Rotation,
		"mediaType": task.MediaType, "quality": task.Quality, "sourceType": task.SourceType})
}

func (s *Server) editFailed(c *gin.Context) {
	task, ok := s.failedForEdit(c)
	if !ok {
		return
	}
	var in struct {
		URLs                                                                               []string `json:"urls"`
		Filename, Caption, Referer, UserAgent, Destination, MediaType, Quality, SourceType string
		Cookie                                                                             *string `json:"cookie"`
		TopicID, Rotation                                                                  int
	}
	if c.ShouldBindJSON(&in) != nil || len(in.URLs) == 0 || len(in.URLs) > 10 {
		fail(c, 400, "Enter 1 to 10 URLs")
		return
	}
	for _, raw := range in.URLs {
		u, err := url.Parse(raw)
		if len(raw) > 8192 || err != nil || safehttp.ValidateURL(u) != nil {
			fail(c, 400, "Enter valid public HTTP or HTTPS URLs")
			return
		}
	}
	if len(in.Filename) > 255 || len(in.Caption) > 1024 || len(in.Referer) > 8192 || len(in.UserAgent) > 8192 || (in.Cookie != nil && len(*in.Cookie) > 8192) {
		fail(c, 400, "Input too long")
		return
	}
	if in.Rotation != 0 && in.Rotation != 90 && in.Rotation != 180 && in.Rotation != 270 {
		fail(c, 400, "Invalid rotation")
		return
	}
	if in.TopicID < 0 || (in.MediaType != "video" && in.MediaType != "document") || (in.SourceType != "direct" && in.SourceType != "hls") {
		fail(c, 400, "Invalid transfer options")
		return
	}
	if _, err := s.telegram.Peer(in.Destination); err != nil {
		fail(c, 400, "Destination unavailable; refresh chats")
		return
	}
	var title string
	if in.TopicID > 0 {
		topics, err := s.telegram.Topics(c.Request.Context(), in.Destination)
		if err != nil {
			fail(c, 502, "Cannot load Telegram topics")
			return
		}
		found := false
		for _, topic := range topics {
			if topic.ID == in.TopicID && !topic.Closed {
				title, found = topic.Title, true
				break
			}
		}
		if !found {
			fail(c, 400, "Topic unavailable or closed; refresh topics")
			return
		}
	}
	oldSecret := append([]byte(nil), task.Secret...)
	// Never carry a saved cookie to a newly introduced source origin.
	oldURLs := task.URLs
	if len(oldURLs) == 0 {
		oldURLs = []string{task.URL}
	}
	origins := make(map[string]bool, len(oldURLs))
	for _, raw := range oldURLs {
		if u, err := url.Parse(raw); err == nil {
			origins[u.Scheme+"://"+u.Host] = true
		}
	}
	if in.Cookie == nil && task.Cookie != "" {
		for _, raw := range in.URLs {
			u, _ := url.Parse(raw)
			if !origins[u.Scheme+"://"+u.Host] {
				task.Cookie = ""
				break
			}
		}
	}
	task.URL, task.URLs = in.URLs[0], nil
	task.AlbumCount = 0
	if len(in.URLs) > 1 {
		task.URLs = append([]string(nil), in.URLs...)
		task.AlbumCount = len(in.URLs)
		in.MediaType = "video"
		in.SourceType = "direct"
		in.Quality = ""
	}
	task.Filename, task.Caption, task.Referer, task.UserAgent = in.Filename, in.Caption, in.Referer, in.UserAgent
	task.Destination, task.TopicID, task.TopicTitle = in.Destination, in.TopicID, title
	task.Rotation, task.MediaType, task.Quality, task.SourceType = in.Rotation, in.MediaType, in.Quality, in.SourceType
	if in.Cookie != nil {
		task.Cookie = *in.Cookie
	}
	changed, err := s.store.EditFailedAndQueue(task, oldSecret)
	if err != nil {
		fail(c, 500, "Cannot update transfer")
		return
	}
	if !changed {
		fail(c, 409, "Transfer changed; refresh and try again")
		return
	}
	c.Status(204)
}
