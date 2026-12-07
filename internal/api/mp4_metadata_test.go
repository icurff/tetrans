package api

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestInspectMP4Range(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe unavailable")
	}
	file := filepath.Join(t.TempDir(), "source.mp4")
	cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x120:rate=10", "-t", "1", "-c:v", "libx264", file)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v %s", err, out)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	// Place a large free box before moov, forcing a range lookup.
	var moov int
	for offset := 0; offset+8 <= len(data); {
		size := int(binary.BigEndian.Uint32(data[offset:]))
		if size < 8 || offset+size > len(data) {
			t.Fatal("bad fixture")
		}
		if string(data[offset+4:offset+8]) == "moov" {
			moov = offset
			break
		}
		offset += size
	}
	if moov == 0 {
		t.Fatal("missing moov")
	}
	padding := make([]byte, 3<<20)
	binary.BigEndian.PutUint32(padding, uint32(len(padding)))
	copy(padding[4:], "free")
	data = append(append(append([]byte{}, data[:moov]...), padding...), data[moov:]...)
	for _, allowRange := range []bool{true, false} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !allowRange {
				r.Header.Del("Range")
			}
			http.ServeContent(w, r, "video.mp4", time.Time{}, bytes.NewReader(data))
		}))
		req, _ := http.NewRequest(http.MethodGet, server.URL, nil)
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		first := make([]byte, 512)
		if _, err = io.ReadFull(resp.Body, first); err != nil {
			t.Fatal(err)
		}
		info, err := inspectMP4(context.Background(), server.Client(), req, resp, first)
		resp.Body.Close()
		server.Close()
		if allowRange && (err != nil || info.Width != 160 || info.Height != 120) {
			t.Fatalf("range inspection: %+v %v", info, err)
		}
		if !allowRange && err == nil {
			t.Fatal("server ignoring ranges was accepted")
		}
	}
}
