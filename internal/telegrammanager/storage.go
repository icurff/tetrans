package telegrammanager

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/gotd/td/session"
)

var sessionHeader = []byte("TELETRANSFER-SESSION-1\n")

type EncryptedStorage struct {
	Path string
	Key  []byte
	mu   sync.Mutex
}

func (s *EncryptedStorage) aead() (cipher.AEAD, error) {
	block, err := aes.NewCipher(s.Key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (s *EncryptedStorage) LoadSession(ctx context.Context) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := os.ReadFile(s.Path)
	if os.IsNotExist(err) {
		return nil, session.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(data, sessionHeader) {
		if !json.Valid(data) {
			return nil, errors.New("invalid Telegram session")
		}
		// Migrate the previous gotd JSON session only after it is read successfully.
		if err := s.store(data); err != nil {
			return nil, err
		}
		return data, nil
	}
	aead, err := s.aead()
	if err != nil {
		return nil, err
	}
	data = data[len(sessionHeader):]
	if len(data) < aead.NonceSize() {
		return nil, errors.New("invalid encrypted Telegram session")
	}
	return aead.Open(nil, data[:aead.NonceSize()], data[aead.NonceSize():], sessionHeader)
}

func (s *EncryptedStorage) StoreSession(ctx context.Context, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.store(data)
}

func (s *EncryptedStorage) store(data []byte) error {
	if len(data) == 0 {
		err := os.Remove(s.Path)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	aead, err := s.aead()
	if err != nil {
		return err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err = io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	sealed := append(append([]byte(nil), sessionHeader...), nonce...)
	sealed = aead.Seal(sealed, nonce, data, sessionHeader)
	dir := filepath.Dir(s.Path)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".session-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(sealed)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp, s.Path)
}
