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
