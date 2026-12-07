package hls

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fakeProcessor(t *testing.T, responses map[string]string, headers Headers) *processor {
	t.Helper()
	u, _ := url.Parse("https://source.example/master.m3u8")
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body, ok := responses[r.URL.String()]
		status := http.StatusOK
		if !ok {
			t.Logf("fixture missing for %s", r.URL.String())
			status = http.StatusNotFound
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Request: r}, nil
	})}
	return &processor{client: client, origin: u, headers: headers, limit: 1 << 20, dir: t.TempDir()}
}

func TestParseMasterVariantsAndAudio(t *testing.T) {
	text := "#EXTM3U\n#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"aud\",NAME=\"English, US\",DEFAULT=YES,URI=\"audio.m3u8\"\n#EXT-X-STREAM-INF:BANDWIDTH=900,RESOLUTION=1280x720,AUDIO=\"aud\"\nvideo.m3u8\n"
	variants, audio, err := parseMaster(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(variants) != 1 || variants[0].Bandwidth != 900 || variants[0].Resolution != "1280x720" || len(audio) != 1 || audio[0].uri != "audio.m3u8" {
		t.Fatalf("variants %+v, audio %+v", variants, audio)
	}
	other, _, err := parseMaster(text)
	if err != nil || variants[0].ID != other[0].ID || strings.Contains(variants[0].ID, "video") {
		t.Fatal("variant identifier is unstable or exposes the source")
	}
}

func TestMediaRejectsLiveAndEncryptedBeforeSegments(t *testing.T) {
	for _, playlist := range []string{
		"#EXTM3U\n#EXTINF:1,\nvideo.ts\n",
		"#EXTM3U\n#EXTINF:1,\nvideo.ts\n#EXT-X-KEY:METHOD=SAMPLE-AES,URI=\"key\"\n#EXT-X-ENDLIST\n",
	} {
		p := fakeProcessor(t, map[string]string{pURL: playlist}, Headers{})
		if _, err := p.media(context.Background(), p.origin, "video.m3u8"); err == nil {
			t.Fatal("expected rejection")
		}
		if p.files != 0 {
			t.Fatal("downloaded segment before rejection")
		}
	}
}

func TestDownloadAES128(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	dir := t.TempDir()
	key := []byte("0123456789abcdef")
	if err := os.WriteFile(filepath.Join(dir, "key.bin"), key, 0600); err != nil {
		t.Fatal(err)
	}
	keyInfo := "https://keys.example/key\nkey.bin\n000102030405060708090a0b0c0d0e0f\n"
	if err := os.WriteFile(filepath.Join(dir, "keyinfo"), []byte(keyInfo), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=128x128:rate=25:duration=4", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-f", "hls", "-hls_time", "1", "-hls_playlist_type", "vod", "-hls_key_info_file", "keyinfo", "source.m3u8")
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create AES fixture: %v %s", err, output)
	}
	playlist, err := os.ReadFile(filepath.Join(dir, "source.m3u8"))
	if err != nil {
		t.Fatal(err)
	}
	responses := map[string]string{pURL: string(playlist), "https://keys.example/key": string(key)}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".ts") {
			data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			responses["https://source.example/"+entry.Name()] = string(data)
		}
	}
	p := fakeProcessor(t, responses, Headers{Cookie: "secret", Referer: "https://source.example/"})
	original := p.client.Transport
	p.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "keys.example" && (r.Header.Get("Cookie") != "" || r.Header.Get("Referer") != "") {
			t.Error("credentials leaked to key host")
		}
		return original.RoundTrip(r)
	})
	result, err := download(context.Background(), Options{URL: pURL, TempDir: t.TempDir(), MaxBytes: 1 << 20}, p)
	if err != nil {
		t.Fatal(err)
	}
	defer result.Cleanup()
	if probe, err := exec.LookPath("ffprobe"); err == nil {
		if output, err := exec.Command(probe, "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=codec_type", "-of", "csv=p=0", result.Path).Output(); err != nil || !strings.Contains(string(output), "video") {
			t.Fatalf("AES output not readable: %v %s", err, output)
		}
	}
}

const pURL = "https://source.example/master.m3u8"

func TestMediaRewritesResourcesAndEnforcesLimit(t *testing.T) {
	playlist := "#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:1,\nhttps://cdn.example/segment.ts\n#EXT-X-ENDLIST\n"
	p := fakeProcessor(t, map[string]string{pURL: playlist, "https://source.example/init.mp4": "init", "https://cdn.example/segment.ts": "data"}, Headers{Cookie: "secret", Referer: "https://source.example/"})
	original := p.client.Transport
	p.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "cdn.example" && (r.Header.Get("Cookie") != "" || r.Header.Get("Referer") != "") {
			t.Error("credential sent to another host")
		}
		return original.RoundTrip(r)
	})
	name, err := p.media(context.Background(), p.origin, "video.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "https://") || !strings.Contains(string(data), "part-000002.ts") {
		t.Fatalf("unsafe rewritten playlist: %s", data)
	}
	p = fakeProcessor(t, map[string]string{pURL: playlist, "https://source.example/init.mp4": "init", "https://cdn.example/segment.ts": "data"}, Headers{})
	p.limit = 5
	if _, err := p.media(context.Background(), p.origin, "video.m3u8"); err == nil {
		t.Fatal("expected quota error")
	}
}

func TestDownloadRemuxesAndCleansUp(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	dir := t.TempDir()
	playlistPath := filepath.Join(dir, "source.m3u8")
	cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=128x128:rate=25:duration=4", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-f", "hls", "-hls_time", "1", "-hls_playlist_type", "vod", playlistPath)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create fixture: %v %s", err, output)
	}
	playlist, err := os.ReadFile(playlistPath)
	if err != nil {
		t.Fatal(err)
	}
	responses := map[string]string{pURL: string(playlist)}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".ts") {
			data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			responses["https://source.example/"+entry.Name()] = string(data)
		}
	}
	p := fakeProcessor(t, responses, Headers{})
	result, err := download(context.Background(), Options{URL: pURL, TempDir: t.TempDir(), MaxBytes: 1 << 20}, p)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(result.Path)
	if err != nil || info.Size() == 0 {
		t.Fatalf("missing output: %v", err)
	}
	var inputSize int64
	for name, contents := range responses {
		if strings.HasSuffix(name, ".ts") {
			inputSize += int64(len(contents))
		}
	}
	limited := fakeProcessor(t, responses, Headers{})
	if truncated, err := download(context.Background(), Options{URL: pURL, TempDir: t.TempDir(), MaxBytes: inputSize + info.Size()/2}, limited); err == nil {
		truncated.Cleanup()
		t.Fatal("expected output quota to reject a truncated remux")
	}
	mp4, err := os.ReadFile(result.Path)
	if err != nil {
		t.Fatal(err)
	}
	moov, mdat := bytes.Index(mp4, []byte("moov")), bytes.Index(mp4, []byte("mdat"))
	if moov < 0 || mdat < 0 || moov > mdat || bytes.Contains(mp4, []byte("moof")) {
		t.Fatal("output is not a fast-start MP4")
	}
	if probe, err := exec.LookPath("ffprobe"); err == nil {
		if output, err := exec.Command(probe, "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=codec_type", "-of", "csv=p=0", result.Path).Output(); err != nil || !strings.Contains(string(output), "video") {
			t.Fatalf("output video not readable: %v %s", err, output)
		}
	}
	if err := result.Cleanup(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(result.Path); !os.IsNotExist(err) {
		t.Fatal("cleanup left output behind")
	}
}

func TestDownloadFragmentedMP4(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	dir := t.TempDir()
	playlistPath := filepath.Join(dir, "source.m3u8")
	cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=128x128:rate=25:duration=4", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-f", "hls", "-hls_segment_type", "fmp4", "-hls_time", "1", "-hls_playlist_type", "vod", "source.m3u8")
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create fMP4 fixture: %v %s", err, output)
	}
	playlist, err := os.ReadFile(playlistPath)
	if err != nil {
		t.Fatal(err)
	}
	responses := map[string]string{pURL: string(playlist)}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".m4s") || strings.HasSuffix(entry.Name(), ".mp4") {
			data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			responses["https://source.example/"+entry.Name()] = string(data)
		}
	}
	p := fakeProcessor(t, responses, Headers{})
	var progress int64
	result, err := download(context.Background(), Options{URL: pURL, TempDir: t.TempDir(), MaxBytes: 1 << 20, OnProgress: func(n int64) { progress = n }}, p)
	if err != nil {
		t.Fatal(err)
	}
	defer result.Cleanup()
	if progress == 0 {
		t.Fatal("no download progress")
	}
	if probe, err := exec.LookPath("ffprobe"); err == nil {
		if output, err := exec.Command(probe, "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=codec_type", "-of", "csv=p=0", result.Path).Output(); err != nil || !strings.Contains(string(output), "video") {
			t.Fatalf("fMP4 output not readable: %v %s", err, output)
		}
	}
}

func TestDownloadMasterWithSeparateAudio(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	root := t.TempDir()
	responses := map[string]string{}
	for _, fixture := range []struct{ dir, source, codec string }{
		{"video", "testsrc=size=128x128:rate=25:duration=4", "libx264"},
		{"audio", "sine=frequency=440:duration=4", "aac"},
	} {
		dir := filepath.Join(root, fixture.dir)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		args := []string{"-v", "error", "-f", "lavfi", "-i", fixture.source}
		if fixture.dir == "video" {
			args = append(args, "-c:v", fixture.codec, "-pix_fmt", "yuv420p")
		} else {
			args = append(args, "-c:a", fixture.codec)
		}
		args = append(args, "-f", "hls", "-hls_time", "1", "-hls_playlist_type", "vod", "stream.m3u8")
		cmd := exec.Command("ffmpeg", args...)
		cmd.Dir = dir
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("create %s fixture: %v %s", fixture.dir, err, output)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			responses["https://source.example/"+fixture.dir+"/"+entry.Name()] = string(data)
		}
	}
	responses[pURL] = "#EXTM3U\n#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"a\",NAME=\"Main\",DEFAULT=YES,URI=\"audio/stream.m3u8\"\n#EXT-X-STREAM-INF:BANDWIDTH=1000,RESOLUTION=128x128,AUDIO=\"a\"\nvideo/stream.m3u8\n"
	variants, _, err := parseMaster(responses[pURL])
	if err != nil {
		t.Fatal(err)
	}
	p := fakeProcessor(t, responses, Headers{})
	result, err := download(context.Background(), Options{URL: pURL, Quality: variants[0].ID, TempDir: t.TempDir(), MaxBytes: 2 << 20}, p)
	if err != nil {
		t.Fatal(err)
	}
	defer result.Cleanup()
	if probe, err := exec.LookPath("ffprobe"); err == nil {
		output, err := exec.Command(probe, "-v", "error", "-show_entries", "stream=codec_type", "-of", "csv=p=0", result.Path).Output()
		if err != nil || !strings.Contains(string(output), "video") || !strings.Contains(string(output), "audio") {
			t.Fatalf("missing audio or video: %v %s", err, output)
		}
	}
}
