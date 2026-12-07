// Package hls downloads HLS VOD resources through the public URL policy and
// remuxes local copies with FFmpeg.
package hls

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"teletransfer/internal/safehttp"
)

const maxPlaylistBytes = 4 << 20
const defaultMaxBytes = int64(4) << 30

type Headers struct{ Referer, UserAgent, Cookie string }
type Variant struct {
	ID         string `json:"id"`
	Bandwidth  int64  `json:"bandwidth"`
	Resolution string `json:"resolution,omitempty"`
	uri        string
	audio      string
}
type Inspection struct {
	Master   bool      `json:"master"`
	Variants []Variant `json:"variants"`
}
type Options struct {
	URL        string
	Quality    string
	Headers    Headers
	MaxBytes   int64
	TempDir    string
	OnProgress func(downloaded int64)
}
type Result struct {
	Path string
	dir  string
}

func (r *Result) Cleanup() error { return os.RemoveAll(r.dir) }

type processor struct {
	client      *http.Client
	origin      *url.URL
	headers     Headers
	used, limit int64
	dir         string
	files       int
	cache       map[string]string
	onProgress  func(int64)
}

func sameOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}
func newProcessor(raw string, headers Headers) (*processor, error) {
	u, err := url.Parse(raw)
	if err != nil || safehttp.ValidateURL(u) != nil {
		return nil, errors.New("invalid HLS URL")
	}
	client := safehttp.New()
	check := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if !sameOrigin(u, req.URL) {
			req.Header.Del("Cookie")
			req.Header.Del("Authorization")
			req.Header.Del("Referer")
		}
		return check(req, via)
	}
	return &processor{client: client, origin: u, headers: headers}, nil
}

func (p *processor) get(ctx context.Context, target *url.URL) (*http.Response, error) {
	if err := safehttp.ValidateURL(target); err != nil {
		return nil, errors.New("invalid HLS resource URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, errors.New("invalid HLS resource URL")
	}
	if p.headers.UserAgent != "" {
		req.Header.Set("User-Agent", p.headers.UserAgent)
	}
	if sameOrigin(p.origin, target) {
		if p.headers.Referer != "" {
			req.Header.Set("Referer", p.headers.Referer)
		}
		if p.headers.Cookie != "" {
			req.Header.Set("Cookie", p.headers.Cookie)
		}
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, errors.New("cannot fetch HLS resource")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, fmt.Errorf("HLS resource returned HTTP %d", resp.StatusCode)
	}
	return resp, nil
}

func (p *processor) playlist(ctx context.Context, target *url.URL) (string, *url.URL, error) {
	resp, err := p.get(ctx, target)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPlaylistBytes+1))
	if err != nil || len(data) > maxPlaylistBytes {
		return "", nil, errors.New("HLS playlist is too large or unreadable")
	}
	text := strings.TrimPrefix(string(data), "\ufeff")
	if !strings.HasPrefix(strings.TrimSpace(text), "#EXTM3U") {
		return "", nil, errors.New("invalid HLS playlist")
	}
	return text, resp.Request.URL, nil
}

func lines(text string) []string {
	var result []string
	scanner := bufio.NewScanner(strings.NewReader(text))
	scanner.Buffer(make([]byte, 4096), maxPlaylistBytes)
	for scanner.Scan() {
		result = append(result, strings.TrimSpace(scanner.Text()))
	}
	return result
}

// attributes parses the comma-separated HLS attribute format, including quoted commas.
func attributes(text string) map[string]string {
	result := make(map[string]string)
	for len(text) > 0 {
		eq := strings.IndexByte(text, '=')
		if eq < 1 {
			break
		}
		key := strings.TrimSpace(text[:eq])
		text = text[eq+1:]
		var value string
		if strings.HasPrefix(text, "\"") {
			text = text[1:]
			end := strings.IndexByte(text, '"')
			if end < 0 {
				break
			}
			value, text = text[:end], text[end+1:]
		} else {
			end := strings.IndexByte(text, ',')
			if end < 0 {
				end = len(text)
			}
			value, text = strings.TrimSpace(text[:end]), text[end:]
		}
		result[key] = value
		text = strings.TrimPrefix(strings.TrimSpace(text), ",")
	}
	return result
}

type audioRendition struct {
	group, uri string
	preferred  bool
}

func parseMaster(text string) ([]Variant, []audioRendition, error) {
	var variants []Variant
	var audio []audioRendition
	var pending map[string]string
	for _, line := range lines(text) {
		switch {
		case strings.HasPrefix(line, "#EXT-X-STREAM-INF:"):
			if pending != nil {
				return nil, nil, errors.New("invalid HLS master playlist")
			}
			pending = attributes(strings.TrimPrefix(line, "#EXT-X-STREAM-INF:"))
		case strings.HasPrefix(line, "#EXT-X-MEDIA:"):
			a := attributes(strings.TrimPrefix(line, "#EXT-X-MEDIA:"))
			if a["TYPE"] == "AUDIO" && a["URI"] != "" {
				audio = append(audio, audioRendition{a["GROUP-ID"], a["URI"], a["DEFAULT"] == "YES"})
			}
		case strings.HasPrefix(line, "#EXT-X-SESSION-KEY:"):
			if err := validateKey(attributes(strings.TrimPrefix(line, "#EXT-X-SESSION-KEY:"))); err != nil {
				return nil, nil, err
			}
		case strings.HasPrefix(line, "#EXT-X-DEFINE:"):
			return nil, nil, errors.New("variable HLS playlists are unsupported")
		case line != "" && !strings.HasPrefix(line, "#") && pending != nil:
			bandwidth, _ := strconv.ParseInt(pending["BANDWIDTH"], 10, 64)
			identity := sha256.Sum256([]byte(line + "\x00" + pending["AUDIO"] + "\x00" + pending["RESOLUTION"] + "\x00" + pending["BANDWIDTH"]))
			variants = append(variants, Variant{ID: hex.EncodeToString(identity[:16]), Bandwidth: bandwidth, Resolution: pending["RESOLUTION"], uri: line, audio: pending["AUDIO"]})
			pending = nil
		}
	}
	if pending != nil {
		return nil, nil, errors.New("invalid HLS master playlist")
	}
	return variants, audio, nil
}

func resolve(base *url.URL, ref string) (*url.URL, error) {
	u, err := url.Parse(ref)
	if err != nil {
		return nil, errors.New("invalid HLS resource URL")
	}
	u = base.ResolveReference(u)
	if safehttp.ValidateURL(u) != nil {
		return nil, errors.New("invalid HLS resource URL")
	}
	return u, nil
}

// Inspect returns quality choices from an HLS master playlist.
func Inspect(ctx context.Context, raw string, headers Headers) (Inspection, error) {
	p, err := newProcessor(raw, headers)
	if err != nil {
		return Inspection{}, err
	}
	text, _, err := p.playlist(ctx, p.origin)
	if err != nil {
		return Inspection{}, err
	}
	variants, _, err := parseMaster(text)
	if err != nil {
		return Inspection{}, err
	}
	return Inspection{Master: len(variants) > 0, Variants: variants}, nil
}

func validateKey(a map[string]string) error {
	if a["METHOD"] == "NONE" {
		return nil
	}
	if a["METHOD"] != "AES-128" || (a["KEYFORMAT"] != "" && a["KEYFORMAT"] != "identity") {
		return errors.New("unsupported HLS encryption or DRM")
	}
	if a["URI"] == "" {
		return errors.New("HLS AES-128 key URI is missing")
	}
	if iv := a["IV"]; iv != "" {
		if !strings.HasPrefix(iv, "0x") || len(iv) < 3 || len(iv) > 34 {
			return errors.New("invalid HLS AES-128 IV")
		}
		for _, c := range iv[2:] {
			if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
				return errors.New("invalid HLS AES-128 IV")
			}
		}
	}
	return nil
}

func (p *processor) resource(ctx context.Context, target *url.URL) (string, error) {
	return p.resourceWithLimit(ctx, target, p.limit)
}

func (p *processor) resourceWithLimit(ctx context.Context, target *url.URL, resourceLimit int64) (string, error) {
	if name, ok := p.cache[target.String()]; ok {
		info, err := os.Stat(filepath.Join(p.dir, name))
		if err != nil || info.Size() > resourceLimit {
			return "", errors.New("HLS resource exceeds permitted size")
		}
		return name, nil
	}
	p.files++
	if p.files > 100000 {
		return "", errors.New("too many HLS segments")
	}
	resp, err := p.get(ctx, target)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	remaining := p.limit - p.used
	if resourceLimit < remaining {
		remaining = resourceLimit
	}
	if resp.ContentLength > remaining {
		return "", errors.New("HLS temporary storage limit exceeded")
	}
	name := fmt.Sprintf("part-%06d.ts", p.files)
	f, err := os.OpenFile(filepath.Join(p.dir, name), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", errors.New("cannot create HLS temporary file")
	}
	limited := &io.LimitedReader{R: resp.Body, N: remaining}
	writer := &resourceWriter{file: f, base: p.used, progress: p.onProgress}
	n, copyErr := io.Copy(writer, limited)
	var excess bool
	if copyErr == nil && limited.N == 0 && (resp.ContentLength < 0 || resp.ContentLength > n) {
		var one [1]byte
		read, readErr := resp.Body.Read(one[:])
		excess = read > 0
		if readErr != nil && readErr != io.EOF {
			copyErr = readErr
		}
	}
	var header [12]byte
	_, seekErr := f.Seek(0, io.SeekStart)
	if seekErr == nil {
		_, _ = io.ReadFull(f, header[:])
	}
	closeErr := f.Close()
	p.used += n
	if excess {
		return "", errors.New("HLS temporary storage limit exceeded")
	}
	if copyErr != nil || closeErr != nil {
		return "", errors.New("cannot download HLS segment")
	}
	ext := strings.ToLower(path.Ext(target.Path))
	switch ext {
	case ".ts", ".mp4", ".m4s", ".m4a", ".aac", ".mp3", ".vtt", ".webvtt":
	default:
		ext = ".ts"
	}
	switch string(header[4:8]) {
	case "ftyp", "moov":
		ext = ".mp4"
	case "styp", "moof", "sidx":
		ext = ".m4s"
	}
	if ext != ".ts" {
		newName := strings.TrimSuffix(name, ".ts") + ext
		if err := os.Rename(filepath.Join(p.dir, name), filepath.Join(p.dir, newName)); err != nil {
			return "", errors.New("cannot prepare HLS segment")
		}
		name = newName
	}
	if p.cache == nil {
		p.cache = make(map[string]string)
	}
	p.cache[target.String()] = name
	return name, nil
}

type resourceWriter struct {
	file          *os.File
	base, written int64
	progress      func(int64)
}

func (w *resourceWriter) Write(data []byte) (int, error) {
	n, err := w.file.Write(data)
	w.written += int64(n)
	if w.progress != nil {
		w.progress(w.base + w.written)
	}
	return n, err
}

func (p *processor) media(ctx context.Context, target *url.URL, filename string) (string, error) {
	text, base, err := p.playlist(ctx, target)
	if err != nil {
		return "", err
	}
	var output []string
	ended := false
	segments := 0
	for _, line := range lines(text) {
		if line == "#EXT-X-ENDLIST" {
			ended = true
		}
		if strings.HasPrefix(line, "#EXT-X-KEY:") {
			if err := validateKey(attributes(strings.TrimPrefix(line, "#EXT-X-KEY:"))); err != nil {
				return "", err
			}
		}
	}
	if !ended {
		return "", errors.New("live HLS is unsupported")
	}
	for _, line := range lines(text) {
		switch {
		case line == "#EXT-X-ENDLIST":
			ended = true
			output = append(output, line)
		case strings.HasPrefix(line, "#EXT-X-KEY:"):
			a := attributes(strings.TrimPrefix(line, "#EXT-X-KEY:"))
			if a["METHOD"] == "NONE" {
				output = append(output, "#EXT-X-KEY:METHOD=NONE")
				continue
			}
			u, err := resolve(base, a["URI"])
			if err != nil {
				return "", err
			}
			name, err := p.resourceWithLimit(ctx, u, 16)
			if err != nil {
				return "", err
			}
			info, err := os.Stat(filepath.Join(p.dir, name))
			if err != nil || info.Size() != 16 {
				return "", errors.New("HLS AES-128 key must be 16 bytes")
			}
			line = `#EXT-X-KEY:METHOD=AES-128,URI="` + name + `"`
			if a["IV"] != "" {
				line += ",IV=" + a["IV"]
			}
			output = append(output, line)
		case strings.HasPrefix(line, "#EXT-X-MAP:"):
			a := attributes(strings.TrimPrefix(line, "#EXT-X-MAP:"))
			if a["URI"] == "" {
				return "", errors.New("invalid HLS initialization segment")
			}
			u, err := resolve(base, a["URI"])
			if err != nil {
				return "", err
			}
			name, err := p.resource(ctx, u)
			if err != nil {
				return "", err
			}
			line = `#EXT-X-MAP:URI="` + name + `"`
			if a["BYTERANGE"] != "" {
				line += `,BYTERANGE="` + a["BYTERANGE"] + `"`
			}
			output = append(output, line)
		case strings.HasPrefix(line, "#EXT-X-STREAM-INF:") || strings.HasPrefix(line, "#EXT-X-DEFINE:") || strings.Contains(strings.ToUpper(line), "URI="):
			return "", errors.New("unsupported HLS playlist feature")
		case line != "" && !strings.HasPrefix(line, "#"):
			u, err := resolve(base, line)
			if err != nil {
				return "", err
			}
			name, err := p.resource(ctx, u)
			if err != nil {
				return "", err
			}
			output = append(output, name)
			segments++
		default:
			output = append(output, line)
		}
	}
	if !ended {
		return "", errors.New("live HLS is unsupported")
	}
	if segments == 0 {
		return "", errors.New("HLS playlist contains no segments")
	}
	path := filepath.Join(p.dir, filename)
	if err := os.WriteFile(path, []byte(strings.Join(output, "\n")+"\n"), 0600); err != nil {
		return "", errors.New("cannot write HLS playlist")
	}
	return path, nil
}

// Download fetches one HLS VOD variant and optional audio, then remuxes it.
// The caller must invoke Cleanup after using the result.
func Download(ctx context.Context, options Options) (*Result, error) {
	p, err := newProcessor(options.URL, options.Headers)
	if err != nil {
		return nil, err
	}
	return download(ctx, options, p)
}

type limitedWriter struct {
	writer    io.Writer
	remaining int64
	exceeded  bool
}

func (w *limitedWriter) Write(data []byte) (int, error) {
	if int64(len(data)) > w.remaining {
		w.exceeded = true
		return 0, errors.New("HLS temporary storage limit exceeded")
	}
	n, err := w.writer.Write(data)
	w.remaining -= int64(n)
	return n, err
}

func download(ctx context.Context, options Options, p *processor) (_ *Result, resultErr error) {
	var err error
	p.limit = options.MaxBytes
	p.onProgress = options.OnProgress
	if p.limit <= 0 {
		p.limit = defaultMaxBytes
	}
	p.dir, err = os.MkdirTemp(options.TempDir, "teletransfer-hls-*")
	if err != nil {
		return nil, errors.New("cannot create HLS temporary directory")
	}
	defer func() {
		if resultErr != nil {
			_ = os.RemoveAll(p.dir)
		}
	}()
	text, base, err := p.playlist(ctx, p.origin)
	if err != nil {
		return nil, err
	}
	variants, audio, err := parseMaster(text)
	if err != nil {
		return nil, err
	}
	videoURL := base
	var audioURL *url.URL
	if len(variants) > 0 {
		selected := variants[0]
		for _, v := range variants[1:] {
			if v.Bandwidth > selected.Bandwidth {
				selected = v
			}
		}
		if options.Quality != "" {
			found := false
			for _, v := range variants {
				if v.ID == options.Quality {
					selected = v
					found = true
					break
				}
			}
			if !found {
				return nil, errors.New("selected HLS quality is unavailable")
			}
		}
		videoURL, err = resolve(base, selected.uri)
		if err != nil {
			return nil, err
		}
		var chosen *audioRendition
		for i := range audio {
			if audio[i].group == selected.audio && (chosen == nil || audio[i].preferred) {
				chosen = &audio[i]
				if chosen.preferred {
					break
				}
			}
		}
		if chosen != nil {
			audioURL, err = resolve(base, chosen.uri)
			if err != nil {
				return nil, err
			}
		}
	} else if options.Quality != "" {
		return nil, errors.New("HLS quality selection requires a master playlist")
	}
	video, err := p.media(ctx, videoURL, "video.m3u8")
	if err != nil {
		return nil, err
	}
	args := []string{"-nostdin", "-v", "error", "-protocol_whitelist", "file,crypto", "-allowed_extensions", "ALL", "-i", video}
	audioInput := video
	if audioURL != nil {
		audioPath, err := p.media(ctx, audioURL, "audio.m3u8")
		if err != nil {
			return nil, err
		}
		audioInput = audioPath
		args = append(args, "-protocol_whitelist", "file,crypto", "-allowed_extensions", "ALL", "-i", audioPath, "-map", "0:v:0?", "-map", "1:a:0?")
	} else {
		args = append(args, "-map", "0:v:0?", "-map", "0:a:0?")
	}
	remaining := p.limit - p.used
	if remaining <= 0 {
		return nil, errors.New("HLS temporary storage limit exceeded")
	}
	out := filepath.Join(p.dir, "output.mp4")
	f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, errors.New("cannot create HLS output")
	}
	args = append(args, "-c", "copy")
	probe := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-protocol_whitelist", "file,crypto", "-allowed_extensions", "ALL", "-select_streams", "a:0", "-show_entries", "stream=codec_name", "-of", "csv=p=0", audioInput)
	codec, err := probe.Output()
	if err != nil {
		f.Close()
		return nil, errors.New("FFprobe could not read HLS media")
	}
	codecNames := strings.Fields(string(codec))
	if len(codecNames) > 0 && codecNames[0] == "aac" {
		args = append(args, "-bsf:a", "aac_adtstoasc")
	}
	args = append(args, "-movflags", "frag_keyframe+empty_moov", "-f", "mp4", "pipe:1")
	bounded := &limitedWriter{writer: f, remaining: remaining}
	command := exec.CommandContext(ctx, "ffmpeg", args...)
	command.Stdout = bounded
	runErr := command.Run()
	closeErr := f.Close()
	if bounded.exceeded {
		return nil, errors.New("HLS temporary storage limit exceeded")
	}
	if runErr != nil || closeErr != nil {
		return nil, errors.New("FFmpeg could not remux HLS media")
	}
	info, err := os.Stat(out)
	if err != nil || info.Size() == 0 {
		return nil, errors.New("HLS remux produced no output")
	}
	return &Result{Path: out, dir: p.dir}, nil
}

// CleanupStale removes directories left by interrupted HLS tasks. Call only
// before starting workers that use the same temporary directory.
func CleanupStale(tempDir string) error {
	if tempDir == "" {
		tempDir = os.TempDir()
	}
	entries, err := os.ReadDir(tempDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), "teletransfer-hls-") {
			if err := os.RemoveAll(filepath.Join(tempDir, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}
