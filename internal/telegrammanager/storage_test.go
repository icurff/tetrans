package telegrammanager

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/gotd/td/session"
)

func TestEncryptedStorageMigratesAndWipes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session")
	plain := []byte(`{"version":1,"data":"example"}`)
	if err := os.WriteFile(path, plain, 0600); err != nil {
		t.Fatal(err)
	}
	s := &EncryptedStorage{Path: path, Key: bytes.Repeat([]byte{7}, 32)}
	data, err := s.LoadSession(context.Background())
	if err != nil || !bytes.Equal(data, plain) {
		t.Fatalf("load: %v", err)
	}
	stored, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(stored, plain) || !bytes.HasPrefix(stored, sessionHeader) {
		t.Fatal("session was not encrypted")
	}
	data, err = s.LoadSession(context.Background())
	if err != nil || !bytes.Equal(data, plain) {
		t.Fatalf("decrypt: %v", err)
	}
	wrong := &EncryptedStorage{Path: path, Key: bytes.Repeat([]byte{8}, 32)}
	if _, err = wrong.LoadSession(context.Background()); err == nil {
		t.Fatal("incorrect key accepted")
	}
	if err = s.StoreSession(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err = s.LoadSession(context.Background()); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("session not wiped: %v", err)
	}
}
