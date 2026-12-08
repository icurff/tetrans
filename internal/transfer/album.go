package transfer

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
)

// transferAlbum uploads each item before sending a single grouped message.
func (w *Worker) transferAlbum(ctx context.Context, client *telegram.Client, task Task, finalizing *bool) error {
	if len(task.URLs) == 0 || len(task.URLs) > 10 {
		return errors.New("invalid album size")
	}
	if len(task.URLs) == 1 {
		task.URL, task.Filename = task.URLs[0], ""
		return w.transfer(ctx, client, task, finalizing, nil)
	}
	peer, err := w.telegram.Peer(task.Destination)
	if err != nil {
		return errors.New("Telegram destination is unavailable")
	}
	items := make([]tg.InputSingleMedia, 0, len(task.URLs))
	for index, source := range task.URLs {
		item := task
		item.URL, item.Filename, item.SourceType, item.Quality = source, "", "direct", ""
		err := w.transfer(ctx, client, item, finalizing, func(uploaded tg.InputMediaClass) error {
			media, err := client.API().MessagesUploadMedia(ctx, &tg.MessagesUploadMediaRequest{Peer: peer, Media: uploaded})
			if err != nil {
				return errors.New("cannot prepare media on Telegram")
			}
			ref, err := albumReference(media)
			if err != nil {
				return err
			}
			var random [8]byte
			if _, err = rand.Read(random[:]); err != nil {
				return errors.New("cannot create message identifier")
			}
			id := int64(binary.LittleEndian.Uint64(random[:]))
			if id == 0 {
				id = 1
			}
			entry := tg.InputSingleMedia{Media: ref, RandomID: id}
			if index == 0 {
				entry.Message = task.Caption
			}
			items = append(items, entry)
			ok, err := w.store.UpdateIfStatus(task.ID, []string{"TRANSFERRING"}, map[string]any{"status": "PREPARING", "album_uploaded": index + 1, "downloaded_bytes": 0, "uploaded_bytes": 0, "total_bytes": 0})
			if err != nil {
				return errors.New("cannot update album progress")
			}
			if !ok {
				return context.Canceled
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("item %d/%d: %w", index+1, len(task.URLs), err)
		}
	}
	ok, err := w.store.UpdateIfStatus(task.ID, []string{"PREPARING"}, map[string]any{"status": "FINALIZING"})
	if err != nil {
		return errors.New("cannot save album state")
	}
	if !ok {
		return context.Canceled
	}
	*finalizing = true
	updates, err := client.API().MessagesSendMultiMedia(ctx, &tg.MessagesSendMultiMediaRequest{Peer: peer, ReplyTo: topicReply(task.TopicID), MultiMedia: items})
	if err != nil {
		return errors.New("failed to send Telegram album")
	}
	if err := w.store.Update(task.ID, map[string]any{"status": "COMPLETED", "error": "", "message_id": sentMessageID(updates, items[0].RandomID)}); err != nil {
		return errors.New("cannot save Telegram result")
	}
	*finalizing = false
	return nil
}

func albumReference(media tg.MessageMediaClass) (tg.InputMediaClass, error) {
	switch m := media.(type) {
	case *tg.MessageMediaDocument:
		if d, ok := m.Document.(*tg.Document); ok {
			return &tg.InputMediaDocument{ID: &tg.InputDocument{ID: d.ID, AccessHash: d.AccessHash, FileReference: d.FileReference}}, nil
		}
	case *tg.MessageMediaPhoto:
		if p, ok := m.Photo.(*tg.Photo); ok {
			return &tg.InputMediaPhoto{ID: &tg.InputPhoto{ID: p.ID, AccessHash: p.AccessHash, FileReference: p.FileReference}}, nil
		}
	}
	return nil, errors.New("Telegram returned unsupported album media")
}
