package transfer

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"teletransfer/internal/hls"
	"teletransfer/internal/media"
	"teletransfer/internal/safehttp"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
	"gorm.io/gorm"
)

type TelegramProvider interface {
	Client() (*telegram.Client, bool)
	Peer(string) (tg.InputPeerClass, error)
}

type Worker struct {
	store    *Store
	telegram TelegramProvider
	http     *http.Client
	mu       sync.Mutex
	activeID uint
	cancel   context.CancelFunc
	paused   bool
	tempDir  string
	speedMu  sync.RWMutex
	speeds   map[uint]Speed
}

type Speed struct {
	DownloadSpeed int64
	UploadSpeed   int64
}

func (w *Worker) Speeds() map[uint]Speed {
	w.speedMu.RLock()
	defer w.speedMu.RUnlock()
	result := make(map[uint]Speed, len(w.speeds))
	for id, speed := range w.speeds {
		result[id] = speed
	}
	return result
}

func NewWorker(store *Store, provider TelegramProvider) *Worker {
	return &Worker{store: store, telegram: provider, http: safehttp.New(), speeds: make(map[uint]Speed)}
}

// SetTempDir configures the private temporary directory before Run starts.
func (w *Worker) SetTempDir(dir string) { w.tempDir = dir }

// Run processes a single task at a time until the application shuts down.
func (w *Worker) Run(ctx context.Context) {
	if err := w.store.Recover(); err != nil {
		return
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		w.mu.Lock()
		client, ready := w.telegram.Client()
		ready = ready && !w.paused
		if ready {
			task, err := w.store.Claim()
			if err == nil {
				taskCtx, cancel := context.WithCancel(ctx)
				w.activeID, w.cancel = task.ID, cancel
				w.mu.Unlock()
				w.process(taskCtx, client, task)
				cancel()
				w.mu.Lock()
				w.activeID, w.cancel = 0, nil
				w.mu.Unlock()
				continue
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) { /* retry after delay */
			}
		}
		w.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// BeginLogout prevents new claims while a Telegram account is disconnected.
func (w *Worker) BeginLogout() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.paused || w.activeID != 0 {
		return false
	}
	w.paused = true
	return true
}

func (w *Worker) EndLogout() {
	w.mu.Lock()
	w.paused = false
	w.mu.Unlock()
}

// Cancel requests cancellation of the active task. Queued tasks are cancelled by the API.
func (w *Worker) Cancel(id uint) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.activeID != id || w.cancel == nil {
		return false
	}
	w.cancel()
	return true
}

type countedReader struct {
	reader io.Reader
	bytes  atomic.Int64
	limit  int64
}

func (r *countedReader) Read(p []byte) (int, error) {
	remaining := r.limit - r.bytes.Load()
	if remaining < 0 {
		return 0, errors.New("file exceeds Telegram size limit")
	}
	if int64(len(p)) > remaining+1 {
		p = p[:remaining+1]
	}
	n, err := r.reader.Read(p)
	if r.bytes.Add(int64(n)) > r.limit {
		return n, errors.New("file exceeds Telegram size limit")
	}
	return n, err
}

type progress struct {
	uploaded atomic.Int64
}

func (p *progress) Chunk(_ context.Context, state uploader.ProgressState) error {
	p.uploaded.Store(state.Uploaded)
	return nil
}

func (w *Worker) track(ctx context.Context, id uint, reader *countedReader, uploaded *progress) func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		var prevDown, prevUp int64
		last := time.Now()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stop:
				return
			case now := <-ticker.C:
				down, up := reader.bytes.Load(), uploaded.uploaded.Load()
				elapsed := now.Sub(last).Seconds()
				w.speedMu.Lock()
				w.speeds[id] = Speed{DownloadSpeed: int64(float64(down-prevDown) / elapsed), UploadSpeed: int64(float64(up-prevUp) / elapsed)}
				w.speedMu.Unlock()
				_, _ = w.store.UpdateIfStatus(id, []string{"PREPARING", "TRANSFERRING"}, map[string]any{"downloaded_bytes": down, "uploaded_bytes": up})
				prevDown, prevUp, last = down, up, now
			}
		}
	}()
	return func() { close(stop); <-done; w.speedMu.Lock(); delete(w.speeds, id); w.speedMu.Unlock() }
}

func (w *Worker) process(ctx context.Context, client *telegram.Client, task Task) {
	finalizing := false
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if len(task.URLs) > 0 {
			err = w.transferAlbum(ctx, client, task, &finalizing)
		} else {
			err = w.transfer(ctx, client, task, &finalizing, nil)
		}
		var retryable retryableError
		if err == nil || finalizing || ctx.Err() != nil || !errors.As(err, &retryable) || attempt == 2 {
			break
		}
		ok, updateErr := w.store.UpdateIfStatus(task.ID, []string{"PREPARING", "TRANSFERRING"}, map[string]any{"status": "RETRYING", "error": "Temporary network error. Retrying.", "downloaded_bytes": 0, "uploaded_bytes": 0, "album_uploaded": 0})
		if updateErr != nil || !ok {
			break
		}
		timer := time.NewTimer(time.Duration(1<<attempt) * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
		if ctx.Err() != nil {
			break
		}
		ok, updateErr = w.store.UpdateIfStatus(task.ID, []string{"RETRYING"}, map[string]any{"status": "PREPARING", "error": ""})
		if updateErr != nil || !ok {
			break
		}
	}
	if err == nil {
		return
	}
	status, message := "FAILED", err.Error()
	if finalizing {
		status, message = "NEEDS_REVIEW", "Send result is unknown. Check the destination before retrying."
	} else if ctx.Err() != nil {
		status, message = "QUEUED", ""
	}
	_, _ = w.store.UpdateIfStatus(task.ID, []string{"PREPARING", "TRANSFERRING", "RETRYING", "FINALIZING"}, map[string]any{"status": status, "error": message})
}

type retryableError struct{ message string }

func (e retryableError) Error() string { return e.message }

func temporaryNetwork(err error) bool {
	var networkError net.Error
	var operationError *net.OpError
	return (errors.As(err, &networkError) && networkError.Timeout()) || errors.As(err, &operationError) || errors.Is(err, io.ErrUnexpectedEOF)
}

func looksLikeHLS(contentType string, prefix []byte) bool {
	return strings.Contains(strings.ToLower(contentType), "mpegurl") || bytes.HasPrefix(bytes.TrimSpace(prefix), []byte("#EXTM3U"))
}

func (w *Worker) transfer(ctx context.Context, client *telegram.Client, task Task, finalizing *bool, onUploaded func(tg.InputMediaClass) error) error {
	parsed, err := url.Parse(task.URL)
	if err != nil || safehttp.ValidateURL(parsed) != nil {
		return errors.New("invalid source URL")
	}
	peer, err := w.telegram.Peer(task.Destination)
	if err != nil {
		return errors.New("Telegram destination is unavailable")
	}
	self, err := client.Self(ctx)
	if err != nil {
		return errors.New("cannot determine Telegram account limit")
	}
	if task.TelegramUserID != 0 && task.TelegramUserID != self.ID {
		return errors.New("reconnect the Telegram account that created this transfer")
	}
	limit := int64(2) << 30
	if self.Premium {
		limit = int64(4) << 30
	}
	reader := &countedReader{limit: limit}
	reporter := &progress{}
	stopTracking := w.track(ctx, task.ID, reader, reporter)
	defer func() {
		if stopTracking != nil {
			stopTracking()
		}
	}()
	var uploadReader io.Reader
	var videoInfo media.Video
	var localInput string
	isImage := false
	var sourceContentType string
	var size int64
	name := task.Filename
	isHLS := strings.HasSuffix(strings.ToLower(parsed.Path), ".m3u8") || task.SourceType == "hls"
	remuxedSource := isHLS
	if isHLS {
		result, err := hls.Download(ctx, hls.Options{URL: task.URL, Quality: task.Quality, Headers: hls.Headers{Referer: task.Referer, UserAgent: task.UserAgent, Cookie: task.Cookie}, MaxBytes: limit * 2, TempDir: w.tempDir, OnProgress: func(n int64) { reader.bytes.Store(n) }})
		if err != nil {
			return fmt.Errorf("HLS processing failed: %w", err)
		}
		defer result.Cleanup()
		localInput = result.Path
		f, err := os.Open(result.Path)
		if err != nil {
			return errors.New("cannot open processed video")
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return errors.New("cannot read processed video size")
		}
		size = info.Size()
		if size > limit {
			return errors.New("file exceeds Telegram size limit")
		}
		uploadReader = f
		if name == "" {
			name = "video.mp4"
		}
		name = media.MP4Name(name)
		if task.MediaType == "video" {
			videoInfo, err = media.Probe(ctx, result.Path)
			if err != nil {
				return err
			}
		}
	} else {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, task.URL, nil)
		if err != nil {
			return errors.New("invalid source URL")
		}
		if task.Referer != "" {
			req.Header.Set("Referer", task.Referer)
		}
		if task.UserAgent != "" {
			req.Header.Set("User-Agent", task.UserAgent)
		}
		if task.Cookie != "" {
			req.Header.Set("Cookie", task.Cookie)
		}
		response, err := w.http.Do(req)
		if err != nil {
			if temporaryNetwork(err) {
				return retryableError{"temporary source network error"}
			}
			return errors.New("failed to connect to source")
		}
		defer response.Body.Close()
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			if response.StatusCode == 408 || response.StatusCode == 429 || response.StatusCode >= 500 {
				return retryableError{fmt.Sprintf("source returned HTTP %d", response.StatusCode)}
			}
			return fmt.Errorf("source returned HTTP %d", response.StatusCode)
		}
		buffered := bufio.NewReader(response.Body)
		prefix, peekErr := buffered.Peek(512)
		if peekErr != nil && !errors.Is(peekErr, io.EOF) {
			if temporaryNetwork(peekErr) {
				return retryableError{"temporary source network error"}
			}
			return errors.New("cannot read source")
		}
		if looksLikeHLS(response.Header.Get("Content-Type"), prefix) {
			_ = response.Body.Close()
			stopTracking()
			stopTracking = nil
			task.SourceType = "hls"
			return w.transfer(ctx, client, task, finalizing, onUploaded)
		}
		contentType := http.DetectContentType(prefix)
		sourceContentType = contentType
		isImage = contentType == "image/jpeg" || contentType == "image/png" || contentType == "image/webp"
		if response.ContentLength > limit {
			return errors.New("file exceeds Telegram size limit")
		}
		if name == "" {
			name = path.Base(response.Request.URL.Path)
			if _, params, err := mime.ParseMediaType(response.Header.Get("Content-Disposition")); err == nil && params["filename"] != "" {
				name = params["filename"]
			}
		}
		reader.reader = buffered
		uploadReader = reader
		size = response.ContentLength
		isTS := strings.EqualFold(path.Ext(response.Request.URL.Path), ".ts") || strings.EqualFold(path.Ext(name), ".ts") || strings.Contains(strings.ToLower(response.Header.Get("Content-Type")), "video/mp2t") || (len(prefix) > 376 && prefix[0] == 0x47 && prefix[188] == 0x47 && prefix[376] == 0x47)
		if size < 0 || isTS || (task.Rotation != 0 && !isImage) || (task.AlbumCount > 0 && !isImage) {
			f, err := os.CreateTemp(w.tempDir, "teletransfer-*")
			if err != nil {
				return errors.New("cannot create temporary file")
			}
			defer os.Remove(f.Name())
			defer f.Close()
			size, err = io.Copy(f, reader)
			if err != nil {
				return errors.New("cannot download source to temporary file")
			}
			if response.ContentLength >= 0 && reader.bytes.Load() != response.ContentLength {
				return errors.New("source ended before its advertised size")
			}
			localInput = f.Name()
			if _, err = f.Seek(0, io.SeekStart); err != nil {
				return errors.New("cannot read temporary file")
			}
			uploadReader = f
			if isTS {
				if response.ContentLength >= 0 && reader.bytes.Load() != response.ContentLength {
					return errors.New("source ended before its advertised size")
				}
				remuxed, err := media.RemuxTS(ctx, f.Name(), w.tempDir, limit)
				if err != nil {
					return err
				}
				defer os.Remove(remuxed)
				localInput = remuxed
				out, err := os.Open(remuxed)
				if err != nil {
					return errors.New("cannot open remuxed video")
				}
				defer out.Close()
				info, err := out.Stat()
				if err != nil {
					return errors.New("cannot read remuxed video size")
				}
				size, uploadReader = info.Size(), out
				name = media.MP4Name(name)
				if task.MediaType == "video" {
					videoInfo, err = media.Probe(ctx, remuxed)
					if err != nil {
						return err
					}
				}
				remuxedSource = true
			}
			if task.AlbumCount > 0 && !isImage && !isTS && task.Rotation == 0 {
				videoInfo, err = media.Probe(ctx, localInput)
				if err != nil {
					return err
				}
			}
		}
	}
	if task.Rotation != 0 && !isImage {
		rotated, info, err := media.RotateMP4(ctx, localInput, w.tempDir, task.Rotation, limit)
		if err != nil {
			return err
		}
		defer os.Remove(rotated)
		f, err := os.Open(rotated)
		if err != nil {
			return errors.New("cannot open rotated video")
		}
		defer f.Close()
		stat, err := f.Stat()
		if err != nil {
			return errors.New("cannot read rotated video size")
		}
		size, uploadReader, videoInfo = stat.Size(), f, info
		name = media.MP4Name(name)
		remuxedSource = true
	}
	if name == "." || name == "/" || name == "" {
		name = "video"
	}
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	if size == 0 {
		return errors.New("source file is empty")
	}
	ok, err := w.store.UpdateIfStatus(task.ID, []string{"PREPARING"}, map[string]any{"status": "TRANSFERRING", "filename": name, "total_bytes": size})
	if err != nil {
		return errors.New("cannot update transfer state")
	}
	if !ok {
		return context.Canceled
	}
	u := uploader.NewUploader(client.API()).WithThreads(1).WithPartSize(512 * 1024).WithProgress(reporter)
	file, err := u.Upload(ctx, uploader.NewUpload(name, uploadReader, size))
	if err != nil {
		if temporaryNetwork(err) {
			return retryableError{"temporary upload or download error"}
		}
		return errors.New("upload or source download failed")
	}
	if !remuxedSource && reader.bytes.Load() != size {
		return errors.New("source ended before its advertised size")
	}
	mimeType := mime.TypeByExtension(path.Ext(name))
	if mimeType == "" {
		mimeType = sourceContentType
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
	}
	var uploaded tg.InputMediaClass
	if isImage && task.MediaType == "video" {
		uploaded = &tg.InputMediaUploadedPhoto{File: file}
	} else {
		media := &tg.InputMediaUploadedDocument{File: file, MimeType: mimeType, ForceFile: task.MediaType != "video", Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: name}}}
		if task.MediaType == "video" {
			media.Attributes = append(media.Attributes, &tg.DocumentAttributeVideo{SupportsStreaming: true, Duration: videoInfo.Duration, W: videoInfo.Width, H: videoInfo.Height})
		}
		uploaded = media
	}
	if onUploaded != nil {
		return onUploaded(uploaded)
	}
	var randomBytes [8]byte
	if _, err := rand.Read(randomBytes[:]); err != nil {
		return errors.New("cannot create message identifier")
	}
	randomID := int64(binary.LittleEndian.Uint64(randomBytes[:]))
	if randomID == 0 {
		randomID = 1
	}
	ok, err = w.store.UpdateIfStatus(task.ID, []string{"TRANSFERRING"}, map[string]any{"status": "FINALIZING", "random_id": randomID, "downloaded_bytes": reader.bytes.Load(), "uploaded_bytes": size})
	if err != nil {
		return errors.New("cannot save transfer state")
	}
	if !ok {
		return context.Canceled
	}
	*finalizing = true
	request := &tg.MessagesSendMediaRequest{Peer: peer, Media: uploaded, Message: task.Caption, RandomID: randomID}
	request.ReplyTo = topicReply(task.TopicID)
	updates, err := client.API().MessagesSendMedia(ctx, request)
	if err != nil {
		return errors.New("failed to send Telegram message")
	}
	if err := w.store.Update(task.ID, map[string]any{"status": "COMPLETED", "error": "", "message_id": sentMessageID(updates, randomID)}); err != nil {
		return errors.New("cannot save Telegram result")
	}
	*finalizing = false
	return nil
}

func topicReply(topicID int) tg.InputReplyToClass {
	if topicID <= 1 {
		return nil
	}
	return &tg.InputReplyToMessage{ReplyToMsgID: topicID}
}

func sentMessageID(updates tg.UpdatesClass, randomID int64) int {
	var list []tg.UpdateClass
	switch value := updates.(type) {
	case *tg.UpdateShortSentMessage:
		return value.ID
	case *tg.Updates:
		list = value.Updates
	case *tg.UpdatesCombined:
		list = value.Updates
	}
	for _, update := range list {
		if item, ok := update.(*tg.UpdateMessageID); ok && item.RandomID == randomID {
			return item.ID
		}
	}
	return 0
}
