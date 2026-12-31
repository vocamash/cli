package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

func (c *command) input(s string, limit int64) ([]byte, error) {
	var r io.Reader = strings.NewReader(s)
	if s == "-" {
		r = c.in
	}
	data, err := readBounded(r, limit)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(data) {
		return nil, errors.New("input must use UTF-8")
	}
	return data, nil
}

func (c *command) words() ([]string, error) {
	data, err := c.input("-", 256<<10)
	if err != nil {
		return nil, err
	}
	var words []string
	for _, line := range strings.Split(string(data), "\n") {
		if word := strings.TrimSpace(line); word != "" {
			words = append(words, word)
		}
	}
	return words, nil
}

const maxSourceBytes = 5 << 20

func (c *command) source(ctx context.Context, path string, opts options) (object, []byte, error) {
	format, title := opts["format"], opts["title"]
	demux := mediaFormat(path)
	if demux != "" && format != "" {
		return nil, nil, errors.New("omit --format for local audio or video")
	}
	if demux == "" && opts["whisper-model"] != "" {
		return nil, nil, errors.New("--whisper-model requires a local audio or video file")
	}
	if format == "" {
		format = strings.TrimPrefix(filepath.Ext(path), ".")
		if path == "-" {
			format = "txt"
		}
	}
	format = strings.ToLower(format)
	binary := false
	if demux != "" {
		format = "vtt"
	}
	switch format {
	case "epub", "docx":
		binary = true
	case "txt", "srt", "vtt", "transcript":
	default:
		return nil, nil, errors.New("provide a supported media file or --format txt, epub, docx, srt, vtt or transcript")
	}
	if title == "" {
		title = filepath.Base(path)
		if path == "-" {
			title = "stdin"
		}
	}
	if !utf8.ValidString(title) || utf8.RuneCountInString(title) > 240 {
		return nil, nil, errors.New("provide a UTF-8 title of up to 240 characters with --title")
	}
	args := object{"title": title, "format": format}
	if address := opts["playback-url"]; address != "" {
		canonical, err := youtubeLink(address)
		if err != nil || (format != "transcript" && format != "srt" && format != "vtt") {
			return nil, nil, errors.New("provide an HTTPS YouTube video URL with a transcript, subtitles or local media")
		}
		args["playback_url"] = canonical
	}
	var data []byte
	var err error
	if demux != "" {
		data, args["origin"], err = mediaCaptions(ctx, path, demux, opts["whisper-model"])
	} else {
		r := c.in
		if path != "-" {
			file, err := os.Open(path)
			if err != nil {
				return nil, nil, err
			}
			defer file.Close()
			r = file
		}
		data, err = readBounded(r, maxSourceBytes)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("cannot read %s source: %w", format, err)
	}
	if len(data) == 0 {
		return nil, nil, errors.New("source is empty")
	}
	if !binary {
		text := bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
		if !utf8.Valid(text) || bytes.IndexByte(text, 0) >= 0 || utf8.RuneCount(text) > 2000000 {
			return nil, nil, errors.New("use UTF-8 text up to 2,000,000 characters")
		}
		// Preserve the short paste path for copied YouTube transcripts.
		paste := demux == "" && (args["playback_url"] == nil || (path == "-" && format == "transcript"))
		if utf8.RuneCount(text) <= 20000 && paste {
			args["text"] = string(text)
			return args, nil, nil
		}
	}
	if args["playback_url"] != nil && demux == "" {
		args["origin"] = "user_provided"
	}
	args["size_bytes"] = len(data)
	args["sha256"] = fmt.Sprintf("%x", sha256.Sum256(data))
	return args, data, nil
}
