package api

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"teletransfer/internal/hls"
	"teletransfer/internal/safehttp"
)

func (s *Server) inspect(c *gin.Context) {
	var input struct{ URL, Referer, UserAgent, Cookie string }
	if c.ShouldBindJSON(&input) != nil {
		fail(c, 400, "Invalid request")
		return
	}
	u, err := url.Parse(input.URL)
	if err != nil || safehttp.ValidateURL(u) != nil {
		fail(c, 400, "Enter a valid public HTTP or HTTPS URL")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 45*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, input.URL, nil)
	if err != nil {
		fail(c, 400, "Invalid source URL")
		return
	}
	req.Header.Set("Accept-Encoding", "identity")
	if input.Referer != "" {
		req.Header.Set("Referer", input.Referer)
	}
	if input.UserAgent != "" {
		req.Header.Set("User-Agent", input.UserAgent)
	}
	if input.Cookie != "" {
		req.Header.Set("Cookie", input.Cookie)
	}
	client := safehttp.New()
	resp, err := client.Do(req)
	if err != nil {
		fail(c, 502, "Cannot reach source")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		fail(c, 502, fmt.Sprintf("Source returned HTTP %d", resp.StatusCode))
		return
	}
	first := make([]byte, 512)
	n, readErr := io.ReadFull(resp.Body, first)
	if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
		fail(c, 502, "Cannot read source")
		return
	}
	first = first[:n]
	name := path.Base(resp.Request.URL.Path)
	if _, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil && params["filename"] != "" {
		name = path.Base(strings.ReplaceAll(params["filename"], "\\", "/"))
	}
	if name == "." || name == "/" || name == "" {
		name = "video"
	}
	content := strings.ToLower(resp.Header.Get("Content-Type"))
	isHLS := strings.Contains(content, "mpegurl") || bytes.HasPrefix(bytes.TrimSpace(first), []byte("#EXTM3U"))
	if !isHLS {
		result := gin.H{"type": "direct", "filename": name, "size": resp.ContentLength, "qualities": []any{}}
		if len(first) >= 8 && string(first[4:8]) == "ftyp" {
			if info, err := inspectMP4(ctx, client, req, resp, first); err == nil {
				result["width"], result["height"], result["duration"] = info.Width, info.Height, info.Duration
			}
		}
		c.JSON(200, result)
		return
	}
	inspection, err := hls.Inspect(ctx, input.URL, hls.Headers{Referer: input.Referer, UserAgent: input.UserAgent, Cookie: input.Cookie})
	if err != nil {
		fail(c, 422, "Cannot inspect HLS playlist")
		return
	}
	type quality struct {
		ID    string `json:"id"`
		Label string `json:"label"`
	}
	qualities := make([]quality, 0, len(inspection.Variants))
	for _, v := range inspection.Variants {
		label := v.Resolution
		if label != "" && v.Bandwidth > 0 {
			label = fmt.Sprintf("%s · %d kbps", label, v.Bandwidth/1000)
		} else if label == "" {
			label = fmt.Sprintf("%d kbps", v.Bandwidth/1000)
		}
		qualities = append(qualities, quality{ID: v.ID, Label: label})
	}
	c.JSON(200, gin.H{"type": "hls", "filename": name, "size": int64(-1), "qualities": qualities})
}
