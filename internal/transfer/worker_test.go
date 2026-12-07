package transfer

import (
	"io"
	"strings"
	"testing"

	"github.com/gotd/td/tg"
)

func TestCountedReaderLimit(t *testing.T) {
	r := &countedReader{reader: strings.NewReader("abcdef"), limit: 5}
	if _, err := io.Copy(io.Discard, r); err == nil {
		t.Fatal("expected size limit error")
	}
	if r.bytes.Load() != 6 {
		t.Fatalf("unexpected byte count: %d", r.bytes.Load())
	}
}

func TestLooksLikeHLSWithoutFileExtension(t *testing.T) {
	if !looksLikeHLS("application/octet-stream", []byte("#EXTM3U\n")) {
		t.Fatal("playlist prefix not detected")
	}
	if !looksLikeHLS("application/vnd.apple.mpegurl", nil) {
		t.Fatal("playlist content type not detected")
	}
	if looksLikeHLS("video/mp4", []byte("\x00\x00\x00\x18ftyp")) {
		t.Fatal("MP4 detected as HLS")
	}
}

func TestSentMessageID(t *testing.T) {
	updates := &tg.Updates{Updates: []tg.UpdateClass{&tg.UpdateMessageID{RandomID: 42, ID: 17}}}
	if got := sentMessageID(updates, 42); got != 17 {
		t.Fatalf("got %d", got)
	}
	if got := sentMessageID(updates, 43); got != 0 {
		t.Fatalf("got unrelated ID %d", got)
	}
}

func TestTopicReply(t *testing.T) {
	if topicReply(0) != nil || topicReply(1) != nil {
		t.Fatal("ordinary chats and General must not use reply-to")
	}
	reply, ok := topicReply(42).(*tg.InputReplyToMessage)
	if !ok || reply.ReplyToMsgID != 42 {
		t.Fatalf("unexpected topic reply: %+v", reply)
	}
}
