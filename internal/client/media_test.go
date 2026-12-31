package client

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestMediaTracks(t *testing.T) {
	var streams []mediaStream
	err := json.Unmarshal([]byte(`[
		{"index":1,"codec_type":"audio"},
		{"index":2,"codec_type":"subtitle","codec_name":"mov_text","tags":{"language":"deu"}},
		{"index":3,"codec_type":"subtitle","codec_name":"subrip","tags":{"language":"eng"},"disposition":{"forced":1}},
		{"index":4,"codec_type":"subtitle","codec_name":"hdmv_pgs_subtitle","tags":{"language":"en"}},
		{"index":5,"codec_type":"audio","tags":{"language":"ENG"}},
		{"index":6,"codec_type":"subtitle","codec_name":"ass","tags":{"language":"en-US"}}
	]`), &streams)
	if err != nil {
		t.Fatal(err)
	}
	if sub, audio := tracks(streams); sub != 6 || audio != 5 {
		t.Fatal(sub, audio)
	}
	if sub, audio := tracks(streams[:4]); sub != -1 || audio != 1 {
		t.Fatal(sub, audio)
	}
}

func TestRejectUnsafeMedia(t *testing.T) {
	c, _, _ := harness(t, nil)
	for _, args := range [][]string{
		{"movie.mp4", "--format", "docx"}, {"-", "--whisper-model", "model"},
		{"-", "--format", "transcript", "--playback-url", "http://youtu.be/abcdefghijk"},
		{"-", "--format", "transcript", "--playback-url", "https://youtube.com.invalid/watch?v=abcdefghijk"},
		{"-", "--format", "transcript", "--playback-url", "https://token@youtu.be/abcdefghijk"},
		{"-", "--format", "transcript", "--playback-url", "https://youtu.be/not-an-id"},
	} {
		c.in = strings.NewReader("private")
		if err := c.run(t.Context(), append([]string{"lens", "analyze"}, args...)); err == nil {
			t.Fatal(args)
		}
	}
	if needsKey("inspect_media") || !needsKey("analyze_media") {
		t.Fatal("incorrect podcast write policy")
	}
}

func mediaUpload(t *testing.T, originType, format, playback, want string, args ...string) {
	t.Helper()
	var uploaded bool
	var hash string
	c, out, diag := harness(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case agentAPI + "/tools/create_content_upload":
			in := readObject(t, r)
			if in["format"] != format || in["origin"] != originType || in["idempotency_key"] == nil || in["text"] != nil {
				t.Fatal("wrong media metadata")
			}
			if url, _ := in["playback_url"].(string); url != playback {
				t.Fatal("wrong playback URL")
			}
			hash = in["sha256"].(string)
			return reply(200, `{"status":"pending_upload","job_id":"`+testJob+`","upload_url":"`+origin+testPath+`","upload_token":"file-secret"}`)
		case testPath:
			body, err := io.ReadAll(r.Body)
			if err != nil || hash != fmt.Sprintf("%x", sha256.Sum256(body)) || !strings.Contains(string(body), want) || format == "vtt" && !strings.HasPrefix(string(body), "WEBVTT") {
				t.Fatal("unexpected upload body")
			}
			uploaded = true
			return reply(202, `{"accepted":true}`)
		case agentAPI + "/tools/get_content_analysis_job":
			return reply(200, `{"job_id":"`+testJob+`","status":"completed","source_id":"`+testJob+`"}`)
		}
		t.Fatal("unexpected request")
		return nil, nil
	})
	c.in = strings.NewReader(want)
	execute(t, c, append([]string{"lens", "analyze"}, args...)...)
	if !uploaded || !strings.Contains(out.String(), testJob) || strings.Contains(out.String()+diag.String(), want) {
		t.Fatal("missing upload, missing report, or leaked transcript")
	}
}

func TestYouTubeTranscript(t *testing.T) {
	const transcript = "0:02\nPrivate transcript"
	const link = "https://youtu.be/abcdefghijk?si=private"
	const canonical = "https://www.youtube.com/watch?v=abcdefghijk"
	c, _, _ := harness(t, func(r *http.Request) (*http.Response, error) {
		in := readObject(t, r)
		if r.URL.Path != agentAPI+"/tools/analyze_content" || in["playback_url"] != canonical || in["text"] != transcript || in["format"] != "transcript" || in["origin"] != nil {
			t.Fatal("unexpected short transcript request")
		}
		return reply(200, "{}")
	})
	c.in = strings.NewReader(transcript)
	execute(t, c, "lens", "analyze", "-", "--format", "transcript", "--playback-url", link)
	file := filepath.Join(t.TempDir(), "transcript.txt")
	if err := os.WriteFile(file, []byte(transcript), 0600); err != nil {
		t.Fatal(err)
	}
	mediaUpload(t, "user_provided", "transcript", canonical, transcript, file, "--format", "transcript", "--playback-url", link)
}

func TestLocalMedia(t *testing.T) {
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip("requires ffmpeg and ffprobe")
		}
	}
	dir := t.TempDir()
	makeFile := func(name, contents string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(contents), 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	convert := func(args ...string) {
		if out, err := exec.CommandContext(t.Context(), "ffmpeg", args...).CombinedOutput(); err != nil {
			t.Fatalf("fixture generation: %v %s", err, out)
		}
	}
	video := filepath.Join(dir, "Test Video.MKV")
	subtitle := makeFile("example.srt", "1\n00:00:00,000 --> 00:00:01,000\nPrivate captions\n")
	convert("-f", "lavfi", "-i", "color=size=16x16:duration=1", "-i", subtitle, "-c:v", "ffv1", "-c:s", "srt", "-metadata:s:s:0", "language=eng", video)
	mediaUpload(t, "embedded_subtitle", "vtt", "", "Private captions", video, "--whisper-model", "unused.bin")
	if runtime.GOOS == "windows" {
		return
	}
	// Only the model is simulated. Check the decoded WAV and the credential boundary.
	makeFile("whisper-cli", `#!/bin/sh
set -eu
test -z "${VCM_TOKEN:-}"
test "$1" = "-m"
test "$3 $4 $5" = "-l en -f"
test "$7 $8" = "-ovtt -of"
test "$(ffprobe -v error -show_entries stream=codec_name,sample_rate,channels -of csv=p=0 "$6")" = "pcm_s16le,16000,1"
printf 'WEBVTT\n\n00:00:00.000 --> 00:00:01.000\nPrivate speech\n' > "$9.vtt"
`)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("VCM_WHISPER_MODEL", "")
	audio := filepath.Join(dir, "audio file.m4a")
	convert("-f", "lavfi", "-i", "anullsrc=channel_layout=stereo:sample_rate=44100", "-t", "1", audio)
	c, _, _ := harness(t, nil)
	if err := c.run(t.Context(), []string{"lens", "analyze", audio}); err == nil || !strings.Contains(err.Error(), "--whisper-model") {
		t.Fatal("missing model should stop before an upload")
	}
	mediaUpload(t, "speech_recognition", "vtt", "", "Private speech", audio, "--whisper-model", makeFile("model.bin", "model"))
}
