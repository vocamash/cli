package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var youtubeID = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)

// Keep only the public video ID. Drop tracking, playlist and time parameters.
func youtubeLink(address string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Scheme != "https" || u.User != nil {
		return "", errors.New("invalid YouTube URL")
	}
	var id string
	switch strings.ToLower(u.Host) {
	case "youtu.be":
		id = strings.TrimPrefix(u.Path, "/")
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com":
		if u.Path == "/watch" {
			id = u.Query().Get("v")
		} else {
			kind, value, ok := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
			if ok && (kind == "embed" || kind == "shorts" || kind == "live") {
				id = value
			}
		}
	}
	if !youtubeID.MatchString(id) {
		return "", errors.New("invalid YouTube video ID")
	}
	return "https://www.youtube.com/watch?v=" + id, nil
}

// Pin a demuxer so a playlist disguised as an audio file cannot load other files.
func mediaFormat(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".m4v", ".m4a", ".m4b", ".mov":
		return "mov"
	case ".mkv", ".webm", ".mka":
		return "matroska"
	case ".oga", ".ogg", ".opus":
		return "ogg"
	case ".aac", ".flac", ".mp3", ".wav", ".avi":
		return strings.ToLower(filepath.Ext(path)[1:])
	}
	return ""
}

type mediaStream struct {
	Index       int
	Type        string `json:"codec_type"`
	Codec       string `json:"codec_name"`
	Tags        struct{ Language string }
	Disposition struct{ Forced int }
}

func tracks(streams []mediaStream) (subtitle, audio int) {
	subtitle, audio = -1, -1
	hasEnglish := false
	for _, s := range streams {
		language, _, _ := strings.Cut(strings.ToLower(s.Tags.Language), "-")
		english := language == "eng" || language == "en"
		if s.Type == "audio" && (audio < 0 || english && !hasEnglish) {
			audio, hasEnglish = s.Index, english
		}
		if s.Type == "subtitle" && english && subtitle < 0 && s.Disposition.Forced == 0 {
			switch s.Codec {
			case "mov_text", "subrip", "webvtt", "ass", "ssa", "text":
				subtitle = s.Index
			}
		}
	}
	return
}

func mediaCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	// Avoid passing the CLI bearer credential or enabling FFmpeg file logs.
	for _, item := range os.Environ() {
		env, _, _ := strings.Cut(item, "=")
		if !strings.EqualFold(env, "VCM_TOKEN") && !strings.EqualFold(env, "FFREPORT") {
			cmd.Env = append(cmd.Env, item)
		}
	}
	return cmd
}

func mediaCaptions(ctx context.Context, path, demux, model string) ([]byte, string, error) {
	input, err := filepath.Abs(path)
	if err != nil || strings.Contains(path, "://") {
		return nil, "", errors.New("expected a local media file")
	}
	if info, err := os.Stat(input); err != nil || !info.Mode().IsRegular() {
		return nil, "", errors.New("expected a local media file")
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	args := []string{"-v", "error", "-protocol_whitelist", "file", "-f", demux, "-i", input}
	probe := mediaCommand(ctx, "ffprobe", append(args, "-show_entries", "stream=index,codec_type,codec_name:stream_tags=language:stream_disposition=forced", "-of", "json")...)
	var info struct{ Streams []mediaStream }
	out, err := probe.Output()
	if err != nil || json.Unmarshal(out, &info) != nil {
		return nil, "", errors.New("cannot inspect local media, check ffprobe and the file format")
	}
	subtitle, audio := tracks(info.Streams)
	dir, err := os.MkdirTemp("", "vcm-lens-*")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(dir)
	base := filepath.Join(dir, "captions")
	convert := func(index int, output ...string) error {
		params := append(args, "-nostdin", "-map", "0:"+strconv.Itoa(index))
		return mediaCommand(ctx, "ffmpeg", append(params, output...)...).Run()
	}
	if subtitle >= 0 {
		if err := convert(subtitle, "-c:s", "webvtt", base+".vtt"); err == nil {
			if vtt, err := readVTT(base + ".vtt"); err == nil {
				return vtt, "embedded_subtitle", nil
			}
		}
	}
	if audio < 0 {
		return nil, "", errors.New("no usable English subtitles or audio track")
	}
	if model == "" {
		model = os.Getenv("VCM_WHISPER_MODEL")
	}
	if model == "" {
		return nil, "", errors.New("no usable English subtitles, set --whisper-model FILE or VCM_WHISPER_MODEL for local transcription")
	}
	model, err = filepath.Abs(model)
	if err != nil {
		return nil, "", err
	}
	if info, err := os.Stat(model); err != nil || !info.Mode().IsRegular() {
		return nil, "", errors.New("expected a local whisper.cpp model file")
	}
	wav := filepath.Join(dir, "audio.wav")
	if err := convert(audio, "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", wav); err != nil {
		return nil, "", errors.New("cannot decode audio, check ffmpeg and the media file")
	}
	base = filepath.Join(dir, "speech")
	if err := mediaCommand(ctx, "whisper-cli", "-m", model, "-l", "en", "-f", wav, "-ovtt", "-of", base).Run(); err != nil {
		return nil, "", errors.New("local transcription failed, check whisper-cli and the model")
	}
	vtt, err := readVTT(base + ".vtt")
	return vtt, "speech_recognition", err
}

func readVTT(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("no local transcript was produced")
	}
	defer file.Close()
	data, err := readBounded(file, maxSourceBytes)
	if err != nil {
		return nil, fmt.Errorf("cannot read generated subtitles: %w", err)
	}
	if !bytes.HasPrefix(data, []byte("WEBVTT")) || !bytes.Contains(data, []byte(" --> ")) {
		return nil, errors.New("local transcription produced no timed subtitles")
	}
	return data, nil
}
