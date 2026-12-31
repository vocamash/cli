# Vocamash CLI and agent skill

Your language learning memory, accessible to any AI agent.

Use `vcm` to look up English vocabulary, study with spaced repetition and analyze the words in a book or a movie. Connect another client to the same Vocamash account to pick up your plans, review history and learning memory. The client talks only to `https://vocamash.com`.

## Install

The commands below describe this source tree. Run `vcm --help` to check your installed release. To use new commands before a release, run `go install ./cmd/vcm` from this checkout with Go 1.25 or later. Ensure your Go binary directory is on PATH and update the installed skill. The server must also offer the corresponding tools.

On macOS or Linux, download the installer, inspect it and run it as your user. It checks the binary against a pinned SHA-256 digest.

```sh
curl -fsSL https://vocamash.com/api/cli/install.sh -o install-vcm.sh
sh install-vcm.sh
export PATH="$HOME/.local/bin:$PATH"
vcm auth login
vcm skill install
```

On Windows, download the matching `.exe` from [Releases](https://github.com/vocamash/cli/releases), compare its SHA-256 with `SHA256SUMS` and put it on your PATH as `vcm.exe`. All platforms can also build from source with Go 1.25 or later.

```sh
go install github.com/vocamash/cli/cmd/vcm@latest
```

Login prints a browser link and a code. Open the link and check that the code matches before granting access. The skill installs to `~/.agents/skills/vocamash/SKILL.md`. Use `vcm skill install --dir ~/.claude/skills` for another skills root. Inspect the [skill](skills/vocamash/SKILL.md) before replacing a local customization with `--force`.

## Try it

```sh
vcm auth status
vcm context --json
vcm lookup resilient "figure out" --json
vcm vocab add resilient
vcm review due --limit 3
vcm progress --days 7
vcm lens analyze movie.srt --json
vcm assess
```

- `vcm review due` reserves prompts for 15 minutes. Rate each answer yourself with `vcm review submit ATTEMPT_ID good`, replacing the ID and choosing `again`, `hard`, `good` or `easy`. Report assistance with `--assistance hint` when appropriate.
- `vcm lens text -` reads a short passage from stdin without saving it. `vcm lens analyze` uploads the file for processing and saves its title, vocabulary statistics and cue times in your account. Use authorized TXT, SRT, VTT, transcript, EPUB, DOCX or [audio and video](#analyze-media) files.
- `vcm assess` runs the interactive vocabulary test in a terminal using a CLI login. Type `q` to pause and run `vcm assess` again to continue. Inspect completed results with `vcm assess history` and `vcm assess result SESSION_ID`.
- To continue an agent-assisted assessment in another chat, ask the agent to check `get_assessment_options` and resume your session. You can also inspect progress with `vcm call get_assessment_options --json`. Resuming is free. Assisted tests expire after 30 days of inactivity. Abandoning one ends it without a score or refund. Free accounts share one new test per UTC month across formal and assisted modes. If a test update interrupts an assisted session, check for a free replacement in the same UTC month.

## Manage vocabulary and lists

Use `vcm vocab count --status active` for the current vocabulary size. A plain count includes archived words. `saved` selects saved words without a schedule. `removed` and `encountered` select former saves and unsaved exposures respectively. `stats` reports overlapping categories such as starred, paused and weak. For the exact options and schemas on your connection, run `vcm tools --json`.

```sh
vcm vocab stats --status active --json
vcm vocab count --status due --json
vcm vocab list --words "bank,catch up" --fields status,mastery,plan_ids --json
vcm vocab list --tag travel --sort-by saved_at --order desc --limit 20 --json
vcm vocab add bank "catch up" --no-schedule
vcm vocab update bank --tags travel,business --starred true
vcm vocab profile bank
vcm plan create Travel --kind collection
vcm plan list --query Travel
vcm plan add "$PLAN_ID" bank --version "$VERSION"
vcm plan words "$PLAN_ID" --include-dictionary --limit 32 --json
```

Read `PLAN_ID` and `VERSION` from a current `plan list` result. Check the ID when names overlap. Plans and collections share membership commands. A collection never schedules its members. A study plan shares one FSRS state per word across lists. Preview workload with `vcm plan preview --word-count 90 --daily-new 5`. Set daily limits when creating or updating a study plan. Use `vcm timezone Asia/Shanghai` only for a confirmed local zone.

| Task | Command | Effect |
| --- | --- | --- |
| Store a private note from stdin | `vcm vocab update bank --note -` | Replaces the current note. Use `--clear-note` to erase it and `--clear-tags` to clear tags. |
| Pause or resume | `vcm vocab pause bank`, `vcm vocab resume bank` | Keeps memberships and history. |
| Archive or restore | `vcm vocab archive bank`, `vcm vocab restore bank` | Keeps memberships. Existing pauses persist. |
| Remove a member | `vcm plan remove ID bank --version N` | Removes only that membership. |
| Copy or move | `vcm plan copy ID TARGET_ID bank --version N --target-version M` | Use `move` to remove the original membership in the same operation. |
| Clear or delete a list | `vcm plan clear ID --version N`, `vcm plan delete ID --version N` | Both preserve vocabulary and reviews. Only clear keeps the list. |
| Unsave a word | `vcm vocab remove bank` | Detaches from every list and preserves history. |

Keep the exact returned spelling. Two headings with different apostrophes can refer to separate entries. For unambiguous changes, use `--entry-ids LIST` in place of words with `vocab update`, `pause`, `resume` or `remove`. For example, `vcm vocab remove --entry-ids "$ENTRY_ID"` uses the identifier from the vocabulary list. All IDs must belong to saved words.

Read versions again after membership changes. `vcm vocab add` without options enrolls in a study plan. Use `--plan-id ID` to select the target, including a collection. `--no-schedule` alone saves without enrolling. Existing schedules, archives and pauses persist. Check per-word results and rejections.

### Batch transfer

```sh
vcm vocab export --status active > words.txt
vcm vocab export --plan-id "$PLAN_ID" --fields word,tags,mastery --json > words.json
vcm vocab import - --no-schedule < words.txt
```

Keep exported files private. Export pages through all matches and streams lines or a JSON object with `words` and `total`. Use `--json --include-dictionary` for dictionary data. Avoid concurrent changes and discard partial output on errors. For manual pagination, use `--limit` up to 200 (32 with dictionary data) and advance `--offset` by the number returned while `has_more` is true.

Import accepts up to 8 MiB of UTF-8 lines, a JSON array of strings or exported JSON. It imports headings only, deduplicates exact repeats, then submits batches of 200. Check `accepted`, `rejected` and `rejections`. Batches commit separately. If interrupted, retry the entire original input with the same `--idempotency-key` on the same connection. For crash recovery, choose a fresh key before starting.

On HTTP 429, import and export follow `Retry-After` for up to three retries per batch or page. Each wait is at most one minute. The CLI stops if the header is missing, invalid or requests a longer wait. Retries keep the same export offset or import batch key.

## Review, practice and progress

```sh
vcm review forecast --days 7 --json
vcm review history --word bank --days 30 --json
vcm review stats --days 7 --skill recall --json
vcm review preview bank --json
vcm review due --words bank,"catch up" --limit 2 --json
```

- Forecast counts current due dates before quotas and includes overdue words separately. Preview estimates four unassisted intervals. Actual spacing can vary. Use `vcm vocab profile WORD` for current FSRS estimates.
- A queue claim expires at the returned `expires_at`, at most 15 minutes later. Changing the learner's time zone releases outstanding claims across all plans. Claim again before submitting. Use `--due-only` for due reviews or `--words LIST --allow-early` for deliberate early review. `--take-over` transfers another client's claims.
- After an explicit self-rating, use `vcm review submit ATTEMPT_ID RATING --state-version N`. Add actual `--assistance`, `--skill`, `--sense-id`, `--elapsed-ms` and comma-separated `--error-types` when known. Read `effective_rating` and `next_review_at`. Hints can cap a rating at hard. Revealing the answer yields again.
- `vcm review release ATTEMPT_ID` releases an unused claim. `vcm review skip ATTEMPT_ID` also returns `exclude_words`. Each skip returns only that word. Accumulate the distinct original headings and pass the full set on every subsequent `vcm review due --exclude-words LIST` in this session. The 50-item claim limit does not apply to exclusions. For long lists or headings containing commas, use `vcm review due --exclude-words -` with one heading per line on stdin. Clear the set at the end of the session.
- `vcm review practice WORD RATING` logs a self-rating for a saved term without changing FSRS or quota. `vcm review undo REVIEW_ID` restores the state before the latest valid review. `vcm review reset WORD --state-version N --confirm` starts a new schedule, preserves history and quota use, and prevents undo of earlier reviews. Prefer `vcm review reset --entry-id "$ENTRY_ID" --state-version N --confirm` when you have the entry ID.
- History includes undone ratings. `applied` and `summary` cover the full filtered window. Use `--end-date YYYY-MM-DD` for earlier dates and `--days` from 1 to 365. Practice counts are separate and have no plan.

## Analyze files

`vcm lens analyze FILE` saves text up to 20,000 characters directly unless you attach a playback link to a file or extract captions from local media. Longer text and EPUB or DOCX use a file-specific upload, up to 5 MiB. The CLI hashes the exact bytes, verifies the official destination, uploads them and polls for up to ten minutes. For an interrupted upload, inspect `vcm lens job JOB_ID` and retry the identical input with the same idempotency key. Failed or expired jobs need a new key. The completed response includes `source_id` for `vcm lens report SOURCE_ID` and `vcm lens candidates SOURCE_ID`. Prefer the dedicated command to a raw `create_content_upload` call, whose response contains a private upload token.

## Analyze media

### Local audio and video

Install `ffmpeg` and `ffprobe` on PATH. The CLI extracts an embedded English text subtitle track when available. It skips forced subtitles, image tracks and tracks without an English language tag. For media without suitable captions, install [whisper.cpp](https://github.com/ggml-org/whisper.cpp) with `whisper-cli` on PATH and supply a local English model using `--whisper-model` or `VCM_WHISPER_MODEL`.

```sh
vcm lens analyze movie.mkv --title "Movie"
vcm lens analyze lecture.mp4 --whisper-model ./ggml-base.en.bin
vcm lens analyze episode.mp3 --whisper-model ./ggml-base.en.bin --json
```

Use a local MP4, M4V, M4A, M4B, MOV, MKV, WebM, MKA, OGA, OGG, Opus, AAC, FLAC, MP3, WAV or AVI file. The CLI prefers the English audio track and falls back to the first audio track. Local transcription expects English speech. Allow about 115 MB per hour of temporary disk space for decoded audio. The CLI removes temporary files on exit after processing. It sends the VTT and its metadata to Vocamash for one file analysis. Audio and video stay on your device. The generated VTT must fit the 5 MiB upload limit. The CLI uses the filename as the default title, so pass `--title` to keep the filename private.

### YouTube

Copy an authorized transcript with its timestamps or supply a VTT or SRT file. Attach a YouTube video link for playback from the resulting report. Replace `VIDEO_ID` with the video ID. The CLI keeps only the public video ID in the link and makes no request to YouTube. A file with a playback link uses one upload. A pasted transcript on stdin uses the direct text path up to 20,000 characters.

```sh
vcm lens analyze - --format transcript --playback-url 'https://www.youtube.com/watch?v=VIDEO_ID' < transcript.txt
vcm lens analyze captions.vtt --playback-url 'https://youtu.be/VIDEO_ID'
```

### Podcast feeds

Use a public HTTPS RSS feed that you are authorized to process. Inspect the feed first, then choose an `episode_id` from the returned `episodes`. Replace the placeholders in the following commands.

```sh
vcm call inspect_media '{"feed_url":"https://example.org/feed.xml"}' --json
vcm call analyze_media '{"feed_url":"https://example.org/feed.xml","episode_id":"EPISODE_ID"}' --json
vcm lens job JOB_ID
```

Each episode uses one file analysis. Prefer episodes with a publisher transcript. Without one, the service can send audio to Deepgram for transcription with your explicit approval. If the service reports `cloud_available`, add `"max_minutes":30` to the analysis request only when you approve cloud transcription for up to 30 minutes. Choose a limit between 1 and 120 minutes within your remaining allowance. Check the returned job with `vcm lens job` and open the completed report with `vcm lens report SOURCE_ID`.

## Look up a meaning

Use `vcm lookup` with up to 32 English terms. Quote expressions, or pipe in one term per line with `vcm lookup -`. Each item has its own result and match status. Choose a detail level for the task.

| `--detail` | Use | Senses per term by default |
| --- | --- | ---: |
| `identity` | Check the heading and ID | 0 |
| `brief` | Understand a word in context | 2 |
| `standard` | Everyday lookup (default) | 3 |
| `detailed` | Study usage or compare meanings | 8 |
| `full` | Explore all available fields, page by page | 25 |

```sh
vcm lookup run --detail brief --context "She runs a small business." --pos verb --json
vcm lookup get --kind phrasal_verb --fields expression,definition --sense-limit 5 --json
vcm lookup lead --fields pronunciations --json
vcm lookup bank --detail detailed --sense-ids "$SENSE_ID" --json
vcm lookup go --detail full --cursor "$NEXT_CURSOR" --json
```

Use `--context -` to read a private sentence from stdin and keep it out of shell history. `--fields` replaces the preset content fields. The service returns available data and keeps identifiers for follow-up calls. Run `vcm lookup --help` for the field list and filters.

Set `SENSE_ID` to a returned `items[].senses[].sense_id` to expand a particular meaning. If `selection.status` is `ambiguous` or `unresolved`, compare the candidates or provide a clearer context. To continue a result, set `NEXT_CURSOR` to the item's `next_cursor` and repeat the same single-term request with `--cursor`. If the service reports `stale_cursor`, start again at the first page.

For different contexts in one call, send `queries` in place of `words`. Each query has a unique `id`, echoed in the corresponding result. A repeated word can have a different sense in each sentence.

```sh
vcm call lookup_words - --json <<'JSON'
{
  "detail": "brief",
  "queries": [
    {"id": "a", "word": "bank", "context": "We sat on the river bank."},
    {"id": "b", "word": "bank", "context": "I deposited money at the bank."}
  ]
}
JSON
```

## Connect an agent

For a remote MCP client, choose Streamable HTTP, enter `https://vocamash.com/api/mcp` and complete OAuth in the browser. A scoped personal token also works with clients that support bearer authentication. Manage access at [Connections](https://vocamash.com/connections).

For a shell-based agent, install the skill and run `vcm tools --json` to see the commands allowed by the current connection. Use `vcm call TOOL - --json` with a JSON object on stdin. Run `vcm --help` for aliases.

```sh
printf '%s\n' '{"words":["resilient"]}' | vcm call lookup_words - --json
vcm call preview_study_plan '{"daily_minutes":15,"word_count":60}' --json
```

Writes use a unique idempotency key. For an uncertain outcome retry the same request on the same connection with `--idempotency-key KEY`. The server keeps receipts for seven days. Do not reuse keys for different actions.

## Credentials and privacy

The device login stores a bearer token under the OS user configuration directory in `vocamash/token`. On Unix it is private to your user. `VCM_TOKEN` takes precedence for automation. Use your secret store and avoid passing credentials through prompts, command arguments or committed configuration. `vcm auth logout` revokes the active connection. If an environment variable is active, unset it separately. Losing or revoking a credential leaves your learning history in the account.

## Development

```sh
go test -race ./...
go vet ./...
go build -o vcm ./cmd/vcm
```

Optionally set `VOCAMASH_TOOL_CONTRACTS` to the path of an exported full-access `vcm tools --json` response when running `go test -race -count=1 ./...`. The HTTP fixtures check tool names, argument shapes and automatic idempotency keys against that file offline. The suite uses synthetic credentials. Install FFmpeg and ffprobe on PATH to run the local media integration tests. On Unix these tests use a simulated whisper-cli to verify audio conversion without downloading a model.

The MIT license covers this client and the bundled skill. Vocamash is a hosted service. Server code, data and assessment items are outside this repository. Dictionary results include attribution where applicable.
