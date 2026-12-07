// upload-spike is a temporary development check of gotd upload behaviours.
// It uploads small generated payloads with messages.uploadMedia, so no
// message is posted. Remove after use.
package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"github.com/joho/godotenv"
)

var sessionHeader = []byte("TELETRANSFER-SESSION-1\n")

type memory struct{ data []byte }

func (m *memory) LoadSession(context.Context) ([]byte, error) {
	if m.data == nil {
		return nil, session.ErrNotFound
	}
	return m.data, nil
}
func (m *memory) StoreSession(_ context.Context, data []byte) error { m.data = data; return nil }

func load(path, keyPath string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(data, sessionHeader) {
		return data, nil
	}
	key, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	data = data[len(sessionHeader):]
	return aead.Open(nil, data[:aead.NonceSize()], data[aead.NonceSize():], sessionHeader)
}

func payload(n int) io.Reader { return io.LimitReader(rand.Reader, int64(n)) }

func main() {
	_ = godotenv.Load()
	id, err := strconv.Atoi(os.Getenv("APP_ID"))
	if err != nil || os.Getenv("APP_HASH") == "" {
		fmt.Fprintln(os.Stderr, "APP_ID/APP_HASH are required")
		os.Exit(1)
	}
	data, err := load(os.Args[1], os.Args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, "session:", err)
		os.Exit(1)
	}
	client := telegram.NewClient(id, os.Getenv("APP_HASH"), telegram.Options{SessionStorage: &memory{data: data}})
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	err = client.Run(ctx, func(ctx context.Context) error {
		self, err := client.Self(ctx)
		if err != nil {
			return err
		}
		fmt.Printf("self: id=%d premium=%v\n", self.ID, self.Premium)
		api := client.API()
		type item struct {
			name    string
			pool    bool
			total   int64
			threads int
			bytes   int
		}
		const kb512 = 524288
		for _, it := range []item{
			{"unknown-1000001-pool", true, -1, 0, 1000001},
			{"unknown-2x512k-pool", true, -1, 0, 2 * kb512},
			{"unknown-1x512k-pool", true, -1, 0, kb512},
			{"unknown-1x128k-pool", true, -1, 0, 131072},
			{"unknown-empty-pool", true, -1, 0, 0},
			{"known-1000001-pool", true, 1000001, 0, 1000001},
			{"known-1000001-api-2threads", false, 1000001, 0, 1000001},
			{"known-1000001-api-1thread", false, 1000001, 1, 1000001},
		} {
			var u *uploader.Uploader
			if it.pool {
				u = client.Uploader()
			} else {
				u = uploader.NewUploader(api)
				if it.threads > 0 {
					u = u.WithThreads(it.threads)
				}
			}
			started := time.Now()
			file, err := u.Upload(ctx, uploader.NewUpload(it.name+".bin", payload(it.bytes), it.total))
			elapsed := time.Since(started).Round(time.Millisecond)
			if err != nil {
				fmt.Printf("%-30s upload ERR %v (%s)\n", it.name, describe(err), elapsed)
				continue
			}
			big, ok := file.(*tg.InputFileBig)
			if ok {
				fmt.Printf("%-30s uploaded big id? parts=%d (%s)\n", it.name, big.Parts, elapsed)
			} else {
				small := file.(*tg.InputFile)
				fmt.Printf("%-30s uploaded small parts=%d (%s)\n", it.name, small.Parts, elapsed)
			}
			media := &tg.InputMediaUploadedDocument{File: file, MimeType: "application/octet-stream", Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: it.name + ".bin"}}}
			result, err := api.MessagesUploadMedia(ctx, &tg.MessagesUploadMediaRequest{Peer: &tg.InputPeerSelf{}, Media: media})
			if err != nil {
				fmt.Printf("%-30s uploadMedia ERR %v\n", it.name, describe(err))
				continue
			}
			doc, ok := result.(*tg.MessageMediaDocument)
			if !ok {
				fmt.Printf("%-30s uploadMedia unexpected %T\n", it.name, result)
				continue
			}
			d, ok := doc.Document.(*tg.Document)
			if !ok {
				fmt.Printf("%-30s uploadMedia document %T\n", it.name, doc.Document)
				continue
			}
			fmt.Printf("%-30s uploadMedia OK size=%d\n", it.name, d.Size)
		}
		const big = 20 << 20
		for _, it := range []item{
			{"20MiB-pool-8conn", true, big, 0, big},
			{"20MiB-api-default(2)", false, big, 0, big},
			{"20MiB-api-1thread", false, big, 1, big},
		} {
			var u *uploader.Uploader
			if it.pool {
				u = client.Uploader()
			} else {
				u = uploader.NewUploader(api)
				if it.threads > 0 {
					u = u.WithThreads(it.threads)
				}
			}
			started := time.Now()
			_, err := u.Upload(ctx, uploader.NewUpload(it.name+".bin", payload(it.bytes), it.total))
			elapsed := time.Since(started)
			if err != nil {
				fmt.Printf("%-30s upload ERR %v (%s)\n", it.name, describe(err), elapsed.Round(time.Millisecond))
				continue
			}
			fmt.Printf("%-30s OK %s = %.2f MiB/s\n", it.name, elapsed.Round(100*time.Millisecond), float64(big)/elapsed.Seconds()/(1<<20))
		}
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "ERR:", describe(err))
		os.Exit(1)
	}
}

func describe(err error) string {
	if rpc, ok := tgerr.As(err); ok {
		return fmt.Sprintf("rpc %d %s (type %s arg %d)", rpc.Code, rpc.Message, rpc.Type, rpc.Argument)
	}
	return err.Error()
}
