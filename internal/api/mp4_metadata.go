package api

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"teletransfer/internal/media"
)

const maxMP4MetadataBytes = 8 << 20

// inspectMP4 reads only MP4 box headers and the moov box, with a bounded prefix
// and validated range requests for files whose metadata is at the end.
func inspectMP4(ctx context.Context, client *http.Client, request *http.Request, response *http.Response, first []byte) (media.Video, error) {
	total := response.ContentLength
	if total < 8 {
		return media.Video{}, fmt.Errorf("unknown MP4 size")
	}
	extra, err := io.ReadAll(io.LimitReader(response.Body, (2<<20)-int64(len(first))))
	if err != nil {
		return media.Video{}, err
	}
	prefix := append(append([]byte(nil), first...), extra...)
	validator := response.Header.Get("ETag")
	if strings.HasPrefix(validator, "W/") {
		validator = ""
	}
	if validator == "" {
		validator = response.Header.Get("Last-Modified")
	}
	fetch := func(offset, length int64) ([]byte, error) {
		if offset < 0 || length <= 0 || length > maxMP4MetadataBytes || offset > total-length {
			return nil, fmt.Errorf("invalid MP4 range")
		}
		if offset+length <= int64(len(prefix)) {
			return prefix[offset : offset+length], nil
		}
		req := request.Clone(ctx)
		req.Header = request.Header.Clone()
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, offset+length-1))
		req.Header.Set("Accept-Encoding", "identity")
		if validator != "" {
			req.Header.Set("If-Range", validator)
		}
		res, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		var start, end, size int64
		if res.StatusCode != http.StatusPartialContent {
			return nil, fmt.Errorf("source does not support byte ranges")
		}
		if _, err = fmt.Sscanf(res.Header.Get("Content-Range"), "bytes %d-%d/%d", &start, &end, &size); err != nil || start != offset || end != offset+length-1 || size != total {
			return nil, fmt.Errorf("unexpected content range")
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, length+1))
		if err != nil || int64(len(data)) != length {
			return nil, fmt.Errorf("incomplete MP4 range")
		}
		return data, nil
	}
	var ftyp, moov []byte
	for offset, count := int64(0), 0; offset+8 <= total && count < 64; count++ {
		headerSize := int64(16)
		if total-offset < headerSize {
			headerSize = total - offset
		}
		header, err := fetch(offset, headerSize)
		if err != nil {
			return media.Video{}, err
		}
		size := int64(binary.BigEndian.Uint32(header[:4]))
		kind := string(header[4:8])
		if size == 1 {
			if len(header) < 16 {
				return media.Video{}, fmt.Errorf("invalid MP4 box")
			}
			large := binary.BigEndian.Uint64(header[8:16])
			if large > uint64(total-offset) {
				return media.Video{}, fmt.Errorf("invalid MP4 box")
			}
			size = int64(large)
		} else if size == 0 {
			size = total - offset
		}
		if size < 8 || size > total-offset {
			return media.Video{}, fmt.Errorf("invalid MP4 box")
		}
		if kind == "ftyp" || kind == "moov" {
			if kind == "ftyp" && len(ftyp) != 0 {
				return media.Video{}, fmt.Errorf("duplicate MP4 file type box")
			}
			box, err := fetch(offset, size)
			if err != nil {
				return media.Video{}, err
			}
			if kind == "ftyp" {
				ftyp = box
			} else {
				moov = box
				break
			}
		}
		offset += size
	}
	if len(ftyp) == 0 || len(moov) == 0 {
		return media.Video{}, fmt.Errorf("MP4 metadata unavailable")
	}
	f, err := os.CreateTemp("", "teletransfer-metadata-*.mp4")
	if err != nil {
		return media.Video{}, err
	}
	defer os.Remove(f.Name())
	_, err = io.Copy(f, io.MultiReader(bytes.NewReader(ftyp), bytes.NewReader(moov)))
	closeErr := f.Close()
	if err != nil {
		return media.Video{}, err
	}
	if closeErr != nil {
		return media.Video{}, closeErr
	}
	return media.ReadMetadata(ctx, f.Name())
}
