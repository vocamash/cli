# Vocamash CLI and agent skill

Your language learning memory, accessible to any AI agent.

Use `vcm` to look up English vocabulary, study with spaced repetition and analyze the words in a book or a movie. Connect another client to the same Vocamash account to pick up your plans, review history and learning memory. The client talks only to `https://vocamash.com`.

## Install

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
go install github.com/vocamash/cli/cmd/vcm@v1.0.0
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
- `vcm lens text -` reads a short passage from stdin without saving it. `vcm lens analyze` uploads the file for processing and saves its title, vocabulary statistics and cue times in your account. Use TXT, SRT, VTT, a transcript, EPUB or DOCX you are authorized to process. For videos and podcasts, supply captions or a transcript.
- `vcm assess` runs the interactive vocabulary test in a terminal using a CLI login. Type `q` to pause. Agent-assisted assessments are recorded separately.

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

The MIT license covers this client and the bundled skill. Vocamash is a hosted service. Server code, data and assessment items are outside this repository. Dictionary results include attribution where applicable.
