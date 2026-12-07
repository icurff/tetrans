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
	Rotation   float64
}

// Probe reads metadata from a local file. It never grants FFprobe network access.
func Probe(ctx context.Context, filename string) (Video, error) {
	video, err := ReadMetadata(ctx, filename)
	if err != nil {
		return Video{}, err
	}
	if video.Duration <= 0 {
		return Video{}, errors.New("video duration is unavailable")
	}
	if video.VideoCodec != "h264" || (video.AudioCodec != "" && video.AudioCodec != "aac") {
		return Video{}, fmt.Errorf("unsupported video codecs for playback: video %s, audio %s", video.VideoCodec, video.AudioCodec)
	}
	return video, nil
}

// ReadMetadata reads dimensions and duration without restricting the codecs.
func ReadMetadata(ctx context.Context, filename string) (Video, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-protocol_whitelist", "file", "-show_entries", "stream=codec_type,codec_name,width,height,duration:stream_side_data=rotation:format=duration", "-of", "json", filename)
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
			SideData []struct {
				Rotation *float64 `json:"rotation"`
			} `json:"side_data_list"`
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
			for _, item := range stream.SideData {
				if item.Rotation != nil {
					video.Rotation = *item.Rotation
					break
				}
			}
		}
		if stream.Type == "audio" && video.AudioCodec == "" {
			video.AudioCodec = stream.Codec
		}
	}
	if video.Duration <= 0 {
		video.Duration, _ = strconv.ParseFloat(data.Format.Duration, 64)
	}
	if video.Width <= 0 || video.Height <= 0 || math.IsNaN(video.Duration) || math.IsInf(video.Duration, 0) {
		return Video{}, errors.New("video dimensions or duration are unavailable")
	}
	return video, nil
}

// RotateMP4 applies clockwise rotation relative to the current display matrix.
func RotateMP4(ctx context.Context, input, dir string, clockwise int, maxBytes int64) (string, Video, error) {
	if clockwise != 90 && clockwise != 180 && clockwise != 270 {
		return "", Video{}, errors.New("invalid rotation")
	}
	if maxBytes <= 0 {
		return "", Video{}, errors.New("invalid video size limit")
	}
	before, err := ReadMetadata(ctx, input)
	if err != nil {
		return "", Video{}, err
	}
	output, err := os.CreateTemp(dir, "teletransfer-rotation-*.mp4")
	if err != nil {
		return "", Video{}, errors.New("cannot create rotated video")
	}
	name := output.Name()
	if err := output.Close(); err != nil {
		os.Remove(name)
		return "", Video{}, err
	}
	angle := math.Mod(before.Rotation-float64(clockwise), 360)
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-y", "-protocol_whitelist", "file", "-display_rotation:v:0", strconv.FormatFloat(angle, 'f', -1, 64), "-i", input, "-map", "0:v:0", "-map", "0:a:0?", "-c", "copy", "-movflags", "+faststart", "-f", "mp4", name)
	if err := cmd.Run(); err != nil {
		os.Remove(name)
		return "", Video{}, errors.New("cannot rotate video metadata")
	}
	info, err := os.Stat(name)
	if err != nil || info.Size() == 0 || info.Size() > maxBytes {
		os.Remove(name)
		return "", Video{}, errors.New("rotated video exceeds size limit or is empty")
	}
	after, err := Probe(ctx, name)
	if err != nil {
		os.Remove(name)
		return "", Video{}, err
	}
	if math.Abs(math.Remainder(after.Rotation-angle, 360)) > 0.1 {
		os.Remove(name)
		return "", Video{}, errors.New("rotation metadata could not be verified")
	}
	if math.Abs(math.Mod(math.Round(after.Rotation), 180)) == 90 {
		after.Width, after.Height = after.Height, after.Width
	}
	return name, after, nil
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
