package transfer

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"gorm.io/gorm"
)

// Task is the durable record for a single transfer.
type Task struct {
	ID              uint      `gorm:"primaryKey" json:"id"`
	URL             string    `gorm:"-" json:"-"`
	URLs            []string  `gorm:"-" json:"-"`
	Referer         string    `gorm:"-" json:"-"`
	UserAgent       string    `gorm:"-" json:"-"`
	Cookie          string    `gorm:"-" json:"-"`
	Secret          []byte    `json:"-"`
	Filename        string    `json:"filename"`
	Caption         string    `json:"caption"`
	Destination     string    `json:"destination"`
	TopicID         int       `json:"topicId,omitempty"`
	Rotation        int       `json:"rotation,omitempty"`
	AlbumCount      int       `json:"albumCount,omitempty"`
	AlbumUploaded   int       `json:"albumUploaded,omitempty"`
	TopicTitle      string    `json:"topicTitle,omitempty"`
	MediaType       string    `json:"mediaType"`
	Quality         string    `json:"quality,omitempty"`
	SourceType      string    `json:"sourceType"`
	DownloadedBytes int64     `json:"downloadedBytes"`
	UploadedBytes   int64     `json:"uploadedBytes"`
	TotalBytes      int64     `json:"totalBytes"`
	DownloadSpeed   int64     `gorm:"-" json:"downloadSpeed"`
	UploadSpeed     int64     `gorm:"-" json:"uploadSpeed"`
	RandomID        int64     `json:"-"`
	TelegramUserID  int64     `json:"-"`
	MessageID       int       `json:"messageId,omitempty"`
	Status          string    `gorm:"index;not null" json:"status"`
	Error           string    `json:"error,omitempty"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

type Store struct {
	db  *gorm.DB
	key []byte
}

func NewStore(db *gorm.DB) (*Store, error) {
	if err := db.AutoMigrate(&Task{}); err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

func NewSecureStore(db *gorm.DB, key []byte) (*Store, error) {
	if len(key) != 32 {
		return nil, errors.New("encryption key must contain 32 bytes")
	}
	s, err := NewStore(db)
	if err != nil {
		return nil, err
	}
	s.key = append([]byte(nil), key...)
	return s, nil
}

type sourceData struct {
	URL, Referer, UserAgent, Cookie string
	URLs                            []string `json:",omitempty"`
}

func (s *Store) seal(task *Task) error {
	data, err := json.Marshal(sourceData{URL: task.URL, Referer: task.Referer, UserAgent: task.UserAgent, Cookie: task.Cookie, URLs: task.URLs})
	if err != nil {
		return err
	}
	if len(s.key) == 0 {
		task.Secret = data
		return nil
	}
	block, err := aes.NewCipher(s.key)
	if err != nil {
		return err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	task.Secret = aead.Seal(nonce, nonce, data, nil)
	return nil
}

func (s *Store) unseal(task *Task) error {
	data := task.Secret
	if len(s.key) != 0 {
		block, err := aes.NewCipher(s.key)
		if err != nil {
			return err
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return err
		}
		if len(data) < aead.NonceSize() {
			return errors.New("invalid encrypted task source")
		}
		data, err = aead.Open(nil, data[:aead.NonceSize()], data[aead.NonceSize():], nil)
		if err != nil {
			return fmt.Errorf("decrypt task source: %w", err)
		}
	}
	var source sourceData
	if err := json.Unmarshal(data, &source); err != nil {
		return err
	}
	task.URL, task.Referer, task.UserAgent, task.Cookie = source.URL, source.Referer, source.UserAgent, source.Cookie
	task.URLs = source.URLs
	return nil
}

func (s *Store) Create(url string) (Task, error) {
	return s.CreateTask(Task{URL: url})
}

func (s *Store) CreateTask(task Task) (Task, error) {
	task.Status = "QUEUED"
	if err := s.seal(&task); err != nil {
		return Task{}, err
	}
	err := s.db.Create(&task).Error
	return task, err
}

// CreateTasks enqueues all groups together, preserving their ordering.
func (s *Store) CreateTasks(tasks []Task) ([]Task, error) {
	err := s.db.Transaction(func(tx *gorm.DB) error {
		for i := range tasks {
			tasks[i].Status = "QUEUED"
			if err := s.seal(&tasks[i]); err != nil {
				return err
			}
			if err := tx.Create(&tasks[i]).Error; err != nil {
				return err
			}
		}
		return nil
	})
	return tasks, err
}

func (s *Store) List() ([]Task, error) {
	var tasks []Task
	err := s.db.Order("id DESC").Find(&tasks).Error
	return tasks, err
}

// Claim atomically assigns the oldest waiting task to a worker.
func (s *Store) Claim() (Task, error) {
	var task Task
	var sourceErr error
	err := s.db.Transaction(func(tx *gorm.DB) error {
		found := tx.Where("status = ?", "QUEUED").Order("id ASC").Limit(1).Find(&task)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		if sourceErr = s.unseal(&task); sourceErr != nil {
			return tx.Model(&Task{}).Where("id = ? AND status = ?", task.ID, "QUEUED").Updates(map[string]any{"status": "FAILED", "error": "Cannot decrypt transfer source"}).Error
		}
		result := tx.Model(&Task{}).Where("id = ? AND status = ?", task.ID, "QUEUED").Update("status", "PREPARING")
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("task already claimed")
		}
		task.Status = "PREPARING"
		return nil
	})
	if err == nil {
		err = sourceErr
	}
	return task, err
}

func (s *Store) Update(id uint, values map[string]any) error {
	return s.db.Model(&Task{}).Where("id = ?", id).Updates(values).Error
}
func (s *Store) Get(id uint) (Task, error) {
	var task Task
	err := s.db.First(&task, id).Error
	return task, err
}

// GetFailedSource reads the encrypted source only for a failed task.
func (s *Store) GetFailedSource(id uint) (Task, error) {
	task, err := s.Get(id)
	if err != nil {
		return Task{}, err
	}
	if task.Status != "FAILED" {
		return Task{}, errors.New("task is not failed")
	}
	if err := s.unseal(&task); err != nil {
		return Task{}, err
	}
	return task, nil
}

// EditFailedAndQueue persists the edited source and queues it in one conditional update.
func (s *Store) EditFailedAndQueue(task Task, expectedSecret []byte) (bool, error) {
	if err := s.seal(&task); err != nil {
		return false, err
	}
	values := map[string]any{
		"secret": task.Secret, "filename": task.Filename, "caption": task.Caption,
		"destination": task.Destination, "topic_id": task.TopicID, "topic_title": task.TopicTitle,
		"rotation": task.Rotation, "media_type": task.MediaType, "quality": task.Quality,
		"source_type": task.SourceType, "album_count": task.AlbumCount, "album_uploaded": 0,
		"status": "QUEUED", "error": "", "downloaded_bytes": 0, "uploaded_bytes": 0,
		"total_bytes": 0, "random_id": 0, "message_id": 0,
	}
	r := s.db.Model(&Task{}).Where("id = ? AND status = ? AND secret = ?", task.ID, "FAILED", expectedSecret).Updates(values)
	return r.RowsAffected == 1, r.Error
}
func (s *Store) Delete(id uint) error { return s.db.Delete(&Task{}, id).Error }
func (s *Store) Transition(id uint, from []string, to string) (bool, error) {
	r := s.db.Model(&Task{}).Where("id = ? AND status IN ?", id, from).Updates(map[string]any{"status": to, "error": ""})
	return r.RowsAffected == 1, r.Error
}
func (s *Store) UpdateIfStatus(id uint, states []string, values map[string]any) (bool, error) {
	r := s.db.Model(&Task{}).Where("id = ? AND status IN ?", id, states).Updates(values)
	return r.RowsAffected == 1, r.Error
}
func (s *Store) Recover() error {
	if err := s.db.Model(&Task{}).Where("status = ?", "FINALIZING").Updates(map[string]any{"status": "NEEDS_REVIEW", "error": "Send result is unknown; check the destination before retrying."}).Error; err != nil {
		return err
	}
	return s.db.Model(&Task{}).Where("status IN ?", []string{"PREPARING", "TRANSFERRING", "RETRYING"}).Updates(map[string]any{"status": "QUEUED", "album_uploaded": 0}).Error
}
