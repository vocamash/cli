package client

import (
	"bytes"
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

func (c *command) source(path, format, title string) (object, []byte, error) {
	if format == "" {
		format = strings.TrimPrefix(filepath.Ext(path), ".")
		if path == "-" {
			format = "txt"
		}
	}
	format = strings.ToLower(format)
	binary := false
	const limit = 5 << 20
	switch format {
	case "epub", "docx":
		binary = true
	case "txt", "srt", "vtt", "transcript":
	default:
		return nil, nil, errors.New("provide --format txt, epub, docx, srt, vtt or transcript")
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
	r := c.in
	if path != "-" {
		file, err := os.Open(path)
		if err != nil {
			return nil, nil, err
		}
		defer file.Close()
		r = file
	}
	data, err := readBounded(r, limit)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot read %s source: %w", format, err)
	}
	if len(data) == 0 {
		return nil, nil, errors.New("source is empty")
	}
	args := object{"title": title, "format": format}
	if !binary {
		text := bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
		if !utf8.Valid(text) || bytes.IndexByte(text, 0) >= 0 || utf8.RuneCount(text) > 2000000 {
			return nil, nil, errors.New("use UTF-8 text up to 2,000,000 characters")
		}
		if utf8.RuneCount(text) <= 20000 {
			args["text"] = string(text)
			return args, nil, nil
		}
	}
	args["size_bytes"] = len(data)
	args["sha256"] = fmt.Sprintf("%x", sha256.Sum256(data))
	return args, data, nil
}
