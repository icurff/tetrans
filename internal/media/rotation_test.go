package media

import (
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestRotateMP4(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe unavailable")
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "input.mp4")
	cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x120:rate=10", "-f", "lavfi", "-i", "sine=frequency=1000", "-t", "1", "-c:v", "libx264", "-c:a", "aac", input)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create fixture: %v %s", err, out)
	}
	for _, angle := range []int{90, 180, 270} {
		rotated, info, err := RotateMP4(context.Background(), input, dir, angle, 10<<20)
		if err != nil {
			t.Fatalf("rotate %d: %v", angle, err)
		}
		if math.Abs(math.Remainder(info.Rotation+float64(angle), 360)) > .1 {
			t.Fatalf("unexpected rotation %v", info.Rotation)
		}
		if info.VideoCodec != "h264" || info.AudioCodec != "aac" {
			t.Fatalf("codecs changed: %+v", info)
		}
		if angle == 180 && (info.Width != 160 || info.Height != 120) || angle != 180 && (info.Width != 120 || info.Height != 160) {
			t.Fatalf("wrong display dimensions: %+v", info)
		}
		if angle == 90 {
			twice, twiceInfo, err := RotateMP4(context.Background(), rotated, dir, 90, 10<<20)
			if err != nil {
				t.Fatal(err)
			}
			if math.Abs(math.Remainder(twiceInfo.Rotation+180, 360)) > .1 {
				t.Fatalf("rotation did not compose: %+v", twiceInfo)
			}
			os.Remove(twice)
		}
		os.Remove(rotated)
	}
	if _, err := os.Stat(input); err != nil {
		t.Fatal("original was removed", err)
	}
	if _, _, err := RotateMP4(context.Background(), input, dir, 45, 10<<20); err == nil {
		t.Fatal("invalid angle accepted")
	}
}
