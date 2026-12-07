// Package media prepares video files for Telegram playback.
package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type Video struct {
	Width      int
	Height     int
	Duration   float64
	VideoCodec string
	AudioCodec string
}

// Probe reads metadata from a local file. It never grants FFprobe network access.
func Probe(ctx context.Context, filename string) (Video, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-protocol_whitelist", "file", "-show_entries", "stream=codec_type,codec_name,width,height,duration:format=duration", "-of", "json", filename)
	output, err := cmd.Output()
	if err != nil {
		return Video{}, errors.New("cannot read video metadata with ffprobe")
	}
	var data struct {
		Streams []struct {
			Type     string `json:"codec_type"`
			Codec    string `json:"codec_name"`
			Width    int    `json:"width"`
			Height   int    `json:"height"`
			Duration string `json:"duration"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(output, &data); err != nil {
		return Video{}, errors.New("invalid video metadata")
	}
	var video Video
	for _, stream := range data.Streams {
		if stream.Type == "video" && video.VideoCodec == "" {
			video.VideoCodec, video.Width, video.Height = stream.Codec, stream.Width, stream.Height
			video.Duration, _ = strconv.ParseFloat(stream.Duration, 64)
		}
		if stream.Type == "audio" && video.AudioCodec == "" {
			video.AudioCodec = stream.Codec
		}
	}
	if video.Duration <= 0 {
		video.Duration, _ = strconv.ParseFloat(data.Format.Duration, 64)
	}
	if video.Width <= 0 || video.Height <= 0 || video.Duration <= 0 || math.IsNaN(video.Duration) || math.IsInf(video.Duration, 0) {
		return Video{}, errors.New("video dimensions or duration are unavailable")
	}
	if video.VideoCodec != "h264" || (video.AudioCodec != "" && video.AudioCodec != "aac") {
		return Video{}, fmt.Errorf("unsupported video codecs for playback: video %s, audio %s", video.VideoCodec, video.AudioCodec)
	}
	return video, nil
}

// RemuxTS converts a local MPEG-TS file to MP4 without re-encoding.
func RemuxTS(ctx context.Context, input, dir string, maxBytes int64) (string, error) {
	if maxBytes <= 0 {
		return "", errors.New("invalid video size limit")
	}
	f, err := os.CreateTemp(dir, "teletransfer-remux-*.mp4")
	if err != nil {
		return "", errors.New("cannot create temporary MP4")
	}
	output := f.Name()
	if err := f.Close(); err != nil {
		os.Remove(output)
		return "", err
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-y", "-protocol_whitelist", "file", "-i", input, "-map", "0:v:0", "-map", "0:a:0?", "-c", "copy", "-movflags", "+faststart", "-fs", strconv.FormatInt(maxBytes+1, 10), "-f", "mp4", output)
	if err := cmd.Run(); err != nil {
		os.Remove(output)
		return "", errors.New("cannot remux MPEG-TS to MP4")
	}
	info, err := os.Stat(output)
	if err != nil || info.Size() == 0 || info.Size() > maxBytes {
		os.Remove(output)
		return "", errors.New("remuxed video exceeds temporary storage limit or is empty")
	}
	return output, nil
}

func MP4Name(name string) string {
	ext := strings.ToLower(name)
	if strings.HasSuffix(ext, ".ts") || strings.HasSuffix(ext, ".m3u8") {
		return name[:strings.LastIndex(name, ".")] + ".mp4"
	}
	if strings.HasSuffix(ext, ".mp4") {
		return name
	}
	return name + ".mp4"
}
