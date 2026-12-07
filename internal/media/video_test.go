package media

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestRemuxTSAndProbe(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe unavailable")
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "source.ts")
	cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=160x120:rate=25:duration=2", "-f", "lavfi", "-i", "sine=frequency=440:duration=2", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", "-f", "mpegts", input)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate TS: %v %s", err, output)
	}
	output, err := RemuxTS(context.Background(), input, dir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	video, err := Probe(context.Background(), output)
	if err != nil {
		t.Fatal(err)
	}
	if video.Width != 160 || video.Height != 120 || video.Duration < 1.9 || video.VideoCodec != "h264" || video.AudioCodec != "aac" {
		t.Fatalf("unexpected metadata: %+v", video)
	}
	if _, err := RemuxTS(context.Background(), input, dir, 1); err == nil {
		t.Fatal("expected size limit error")
	}
	info, err := os.Stat(output)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RemuxTS(context.Background(), input, dir, info.Size()/2); err == nil {
		t.Fatal("expected truncation to be rejected")
	}
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	moov, mdat := bytes.Index(data, []byte("moov")), bytes.Index(data, []byte("mdat"))
	if moov < 0 || mdat < 0 || moov > mdat {
		t.Fatal("MP4 is not fast-start")
	}
}

func TestMP4Name(t *testing.T) {
	for name, want := range map[string]string{"clip.ts": "clip.mp4", "clip.m3u8": "clip.mp4", "clip.mp4": "clip.mp4", "clip": "clip.mp4"} {
		if got := MP4Name(name); got != want {
			t.Errorf("%q: got %q", name, got)
		}
	}
}
