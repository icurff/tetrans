package transfer

import (
	"bytes"
	"errors"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestStoreClaimsTasksInOrder(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(db)
	if err != nil {
		t.Fatal(err)
	}
	first, err := store.Create("https://example.com/one.mp4")
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Create("https://example.com/two.mp4")
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []uint{first.ID, second.ID} {
		got, err := store.Claim()
		if err != nil {
			t.Fatal(err)
		}
		if got.ID != expected || got.Status != "PREPARING" {
			t.Fatalf("unexpected claim: %+v", got)
		}
	}
	if _, err := store.Claim(); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("expected empty queue, got %v", err)
	}
}

func TestSourceIsEncryptedAndRecovered(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewSecureStore(db, bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}
	created, err := store.CreateTask(Task{URL: "https://example.com/video?token=secret", Cookie: "token=private"})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := store.Get(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(stored.Secret, []byte("secret")) || bytes.Contains(stored.Secret, []byte("private")) {
		t.Fatal("sensitive source stored in cleartext")
	}
	claimed, err := store.Claim()
	if err != nil {
		t.Fatal(err)
	}
	if claimed.URL != "https://example.com/video?token=secret" || claimed.Cookie != "token=private" {
		t.Fatal("source not recovered")
	}
}

func TestCorruptSourceDoesNotBlockQueue(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewSecureStore(db, bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}
	first, err := store.Create("https://example.com/one")
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Create("https://example.com/two")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Model(&Task{}).Where("id = ?", first.ID).Update("secret", []byte("bad")).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = store.Claim(); err == nil {
		t.Fatal("corrupt source accepted")
	}
	got, err := store.Get(first.ID)
	if err != nil || got.Status != "FAILED" {
		t.Fatalf("corrupt task status: %v %+v", err, got)
	}
	got, err = store.Claim()
	if err != nil || got.ID != second.ID {
		t.Fatalf("queue blocked: %v %+v", err, got)
	}
}

func TestAlbumSourcesEncryptedAndOrdered(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewSecureStore(db, bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	groups, err := store.CreateTasks([]Task{{URL: "https://example.com/one?token=secret", URLs: []string{"https://example.com/one?token=secret", "https://example.com/two"}, AlbumCount: 2}, {URL: "https://example.com/three"}})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := store.Get(groups[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(stored.Secret, []byte("secret")) || bytes.Contains(stored.Secret, []byte("two")) {
		t.Fatal("album URLs are not encrypted")
	}
	claimed, err := store.Claim()
	if err != nil || len(claimed.URLs) != 2 || claimed.URLs[1] != "https://example.com/two" {
		t.Fatalf("wrong first group: %+v %v", claimed, err)
	}
	claimed, err = store.Claim()
	if err != nil || claimed.ID != groups[1].ID {
		t.Fatalf("wrong second group: %+v %v", claimed, err)
	}
}

func TestEditFailedAndQueue(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewSecureStore(db, bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatal(err)
	}
	task, err := store.CreateTask(Task{URL: "https://example.com/old?token=secret", Cookie: "private", Referer: "old"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetFailedSource(task.ID); err == nil {
		t.Fatal("queued task exposed as editable")
	}
	if err := store.Update(task.ID, map[string]any{"status": "FAILED", "error": "source failed", "uploaded_bytes": 55}); err != nil {
		t.Fatal(err)
	}
	edit, err := store.GetFailedSource(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	old := append([]byte(nil), edit.Secret...)
	edit.URL = "https://example.com/new?token=replacement"
	edit.Referer = "https://example.com/"
	changed, err := store.EditFailedAndQueue(edit, old)
	if err != nil || !changed {
		t.Fatalf("edit failed: %v", err)
	}
	if changed, err := store.EditFailedAndQueue(edit, old); err != nil || changed {
		t.Fatal("stale edit was accepted", err)
	}
	stored, err := store.Get(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != "QUEUED" || stored.Error != "" || stored.UploadedBytes != 0 {
		t.Fatalf("bad state: %+v", stored)
	}
	if bytes.Contains(stored.Secret, []byte("replacement")) || bytes.Contains(stored.Secret, []byte("private")) {
		t.Fatal("edited source is not encrypted")
	}
	claimed, err := store.Claim()
	if err != nil || claimed.URL != edit.URL || claimed.Cookie != "private" || claimed.Referer != edit.Referer {
		t.Fatalf("source not preserved: %v", err)
	}
	if _, err := store.GetFailedSource(task.ID); err == nil {
		t.Fatal("active task exposed as editable")
	}
}
