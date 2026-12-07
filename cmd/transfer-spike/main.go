// transfer-spike tests gotd's direct URL uploader against a real account.
package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"time"

	"github.com/gotd/td/examples"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/message"
	"github.com/gotd/td/telegram/message/html"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/telegram/uploader/source"
	"github.com/joho/godotenv"
)

func run(ctx context.Context, rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return fmt.Errorf("url must be an absolute HTTP or HTTPS URL")
	}
	client, err := telegram.ClientFromEnvironment(telegram.Options{})
	if err != nil {
		return fmt.Errorf("configure Telegram client: %w", err)
	}
	flow := auth.NewFlow(examples.Terminal{}, auth.SendCodeOptions{})
	return client.Run(ctx, func(ctx context.Context) error {
		if err := client.Auth().IfNecessary(ctx, flow); err != nil {
			return fmt.Errorf("Telegram authentication: %w", err)
		}
		started := time.Now()
		src := source.NewHTTPSource().WithClient(&http.Client{})
		upload := uploader.NewUploader(client.API()).WithThreads(1)
		file, err := upload.FromSource(ctx, src, rawURL)
		if err != nil {
			return fmt.Errorf("upload: %w", err)
		}
		var memory runtime.MemStats
		runtime.ReadMemStats(&memory)
		fmt.Fprintf(os.Stderr, "Upload completed in %s, Go heap in use %d bytes\n", time.Since(started).Round(time.Second), memory.HeapInuse)
		sender := message.NewSender(client.API()).WithUploader(upload)
		if _, err := sender.Self().Media(ctx, message.UploadedDocument(file, html.String(nil, "TeleTransfer test"))); err != nil {
			return fmt.Errorf("send to Saved Messages: %w", err)
		}
		fmt.Println("Sent to Saved Messages")
		return nil
	})
}

func main() {
	rawURL := flag.String("url", "", "HTTP or HTTPS URL to upload")
	flag.Parse()
	if err := godotenv.Load(); err != nil && !os.IsNotExist(err) {
		fmt.Fprintln(os.Stderr, "load .env:", err)
		os.Exit(1)
	}
	if sessionFile, ok := os.LookupEnv("SESSION_FILE"); ok {
		if sessionFile == "" {
			fmt.Fprintln(os.Stderr, "SESSION_FILE cannot be empty")
			os.Exit(1)
		}
		path, err := filepath.Abs(sessionFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, "invalid SESSION_FILE:", err)
			os.Exit(1)
		}
		if err := os.Setenv("SESSION_FILE", path); err != nil {
			fmt.Fprintln(os.Stderr, "configure SESSION_FILE:", err)
			os.Exit(1)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, *rawURL); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
