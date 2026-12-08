package transfer

import (
	"github.com/gotd/td/tg"
	"testing"
)

func TestAlbumReference(t *testing.T) {
	doc, err := albumReference(&tg.MessageMediaDocument{Document: &tg.Document{ID: 1, AccessHash: 2, FileReference: []byte{3}}})
	if err != nil {
		t.Fatal(err)
	}
	d := doc.(*tg.InputMediaDocument).ID.(*tg.InputDocument)
	if d.ID != 1 || d.AccessHash != 2 || len(d.FileReference) != 1 {
		t.Fatalf("bad document: %+v", d)
	}
	photo, err := albumReference(&tg.MessageMediaPhoto{Photo: &tg.Photo{ID: 4, AccessHash: 5, FileReference: []byte{6}}})
	if err != nil {
		t.Fatal(err)
	}
	p := photo.(*tg.InputMediaPhoto).ID.(*tg.InputPhoto)
	if p.ID != 4 || p.AccessHash != 5 || len(p.FileReference) != 1 {
		t.Fatalf("bad photo: %+v", p)
	}
	if _, err := albumReference(&tg.MessageMediaEmpty{}); err == nil {
		t.Fatal("accepted unsupported media")
	}
}
