# Practice library

A members-only library of recorded yoga and movement practices. An admin uploads a video post. The video is stored
and streamed by [Bunny Stream](https://bunny.net/stream/) (or by the server itself in development), and the server
runs a pluggable analysis pipeline on it: speech transcription → pose dictionary matching →
AI tagging (both AI steps through [OpenRouter](https://openrouter.ai), one key). The pipeline produces the poses, targeted body areas and focus, which become searchable tags.
Members search and filter the library, watch practices and mark them as done.

See **[PLAN.md](PLAN.md)** for the architecture, design decisions and roadmap, and **[AGENTS.md](AGENTS.md)** for
how the code is split between business logic and integrations (read it before contributing).

```
cmd/lilya/            entrypoint: serve | migrate | create-user | set-password | set-role
internal/
  config/             env configuration
  db/                 Postgres pool + embedded SQL migrations
  store/              data access (users, sessions, posts, media, tags, analyses, completions, jobs)
  auth/               argon2id passwords, session tokens
  storage/            Storage interface + local-disk implementation (S3 later)
  media/              ffprobe / ffmpeg wrapper
  analysis/           pipeline steps (transcribe, keywords, tagging), prompts, vocabularies, contracts.go
  videohost/          the video host contract
  pipeline/           background jobs: video.process → video.analyze
  worker/             Postgres-backed job runner
  httpapi/            JSON API + SPA hosting
  telegram/           admin bot: pipeline notifications, video uploads
  integrations/       external services behind interfaces (owner-reviewed, see AGENTS.md)
    openrouter/       transcription + tagging LLM calls
    bunny/            video hosting: upload, encoding status, signed HLS URLs
    whisperapi/       optional OpenAI-compatible Whisper transcription
    telegram/         Telegram Bot API client
    fake/             offline stand-ins for development and tests
web/                  React + TypeScript SPA (built into web/dist and embedded into the binary)
deploy/Caddyfile      reverse proxy with automatic HTTPS
```

## Local development

Requirements: Go 1.26+, Node 20.19+, PostgreSQL 14+, ffmpeg.

```bash
createdb lilya
export DATABASE_URL="postgres://$USER@localhost:5432/lilya?sslmode=disable"
export COOKIE_SECURE=false ALLOW_SIGNUP=true DATA_DIR=./data
export TRANSCRIBE_PROVIDER=fake TAG_PROVIDER=fake   # analysis with canned results, no keys needed
# or real models: export OPENROUTER_API_KEY=sk-or-...

go run ./cmd/lilya create-user -email you@example.com -admin   # prompts for a password
go run ./cmd/lilya serve                                        # API on :8080

cd web && npm install && npm run dev                            # UI on :5173 (proxies /api to :8080)
```

To serve everything from the Go binary instead, run `cd web && npm run build` and then `go run ./cmd/lilya serve`.
Open http://localhost:8080.

Tests:

```bash
go test ./...
# database tests: use a fresh, empty database each time and run packages one at a time
createdb lilya_test && TEST_DATABASE_URL="postgres://$USER@localhost:5432/lilya_test?sslmode=disable" go test -p 1 ./...
cd web && npm run typecheck
```

The pipeline test runs the full flow (process → transcribe in chunks → keywords → refining step → tags → search →
transcript cache) against a real database, using fake transcriber and LLM steps, so it needs no API keys. The
keyword tests use real faster-whisper output, including its recognition errors.

## Deploy (single VPS, Docker Compose)

Every merge to `main` is deployed automatically:

```
PR → CI (tests, typecheck, image build) → review → merge
   → CI pushes ghcr.io/arturgin/lilya_crm:main (+ :sha-<commit>)
   → the server's timer (every 2 min) pulls it, restarts the app, checks health, rolls back if unhealthy
```

GitHub never logs in to the server: the server pulls a public image. See [CONTRIBUTING.md](CONTRIBUTING.md).

**First-time server setup** (Ubuntu/Debian VPS with Docker and the compose plugin installed):

1. Point a DNS record at the server and open ports 80 and 443.
2. Get the deploy files and configure:
   ```bash
   sudo git clone https://github.com/ArturGin/lilya_crm.git /opt/lilya && cd /opt/lilya
   sudo cp .env.example .env && sudo nano .env   # DOMAIN, POSTGRES_PASSWORD, OPENROUTER_API_KEY, BUNNY_*
   sudo docker compose pull && sudo docker compose up -d
   sudo docker compose exec app lilya create-user -email you@example.com -admin
   ```
3. Turn on automatic updates:
   ```bash
   sudo cp deploy/systemd/lilya-update.* /etc/systemd/system/
   sudo systemctl daemon-reload && sudo systemctl enable --now lilya-update.timer
   journalctl -u lilya-update -f      # watch deploys
   ```
4. Caddy gets a TLS certificate automatically. The database lives in the `pgdata` volume. Back it up (videos are on
   Bunny; local `media` holds posters, images and any videos from before Bunny).

**Operating it**

- Migrations run automatically when the app starts. They must be additive so a rollback keeps working.
- Roll back manually or freeze a version: set `APP_TAG=sha-<commit>` in `.env`, then `docker compose up -d app`.
  Remove the line to follow `main` again.
- A version that fails its health check is rolled back and skipped until a newer image is published
  (`/var/lib/lilya-deploy/bad-images`).
- Changes to `docker-compose.yml` or `deploy/` are not applied automatically: run
  `git pull && docker compose up -d` on the server after merging them.

Registration is closed by default (`ALLOW_SIGNUP=false`): invite members from **Members** in the web app (a
one-time link, valid 7 days, to copy or send by email), create them with `lilya create-user -email … [-name …]`, or
open sign-up. Invite links use `PUBLIC_URL`, so set it to the site's address.

## Configuration

All settings are environment variables. See `.env.example`. The main ones:

| Variable | Default | |
|---|---|---|
| `DATABASE_URL` | — | required |
| `DATA_DIR` | `./data` | media + scratch space |
| `PUBLIC_URL` | `http://localhost:8080` | |
| `COOKIE_SECURE` | `true` | set `false` only for plain-HTTP local development |
| `TRUST_PROXY` | `false` | honour `X-Forwarded-For` (enable only behind your own proxy) |
| `ALLOW_SIGNUP` | `false` | open self-registration |
| `ANALYSIS_STEPS` | all available | steps that run automatically after upload |
| `ANALYSIS_LANGUAGE` | `ru` | language of summaries, pose names and the transcription hint |
| `OPENROUTER_API_KEY` | — | enables the `transcribe` and `tagging` steps |
| `TRANSCRIBE_PROVIDER` | `openrouter` with a key | `openrouter` \| `whisper` (OpenAI-compatible API, set `TRANSCRIBE_BASE_URL`/`_API_KEY`) \| `fake` \| `none` |
| `TRANSCRIBE_MODEL` | `google/gemini-3.1-flash-lite` | (`whisper-1` for `whisper`) |
| `KEYWORDS_ENABLED` | `true` | the `keywords` step |
| `TAG_PROVIDER` | `openrouter` with a key | `openrouter` \| `fake` \| `none` |
| `TAG_MODEL` / `TAG_EFFORT` | `anthropic/claude-haiku-5.5` / model default | |
| `TAG_INPUTS` | `transcript,frames` | what the tagging model looks at |
| `TAG_MAX_FRAMES` | `90` | frames sampled per video (at most 1 frame per 8 s) |
| `BUNNY_LIBRARY_ID` / `BUNNY_API_KEY` / `BUNNY_CDN_HOST` | — | enables Bunny Stream video hosting |
| `BUNNY_TOKEN_KEY` | — | signs playback URLs (strongly recommended) |
| `VIDEO_HOST` | `bunny` with a library id, else `local` | |
| `MAX_VIDEO_MB` / `MAX_IMAGE_MB` | `4096` / `20` | the video limit covers files that pass through this server (Telegram, local mode), not direct uploads to Bunny |
| `TELEGRAM_BOT_TOKEN` | — | enables the admin Telegram bot |
| `TELEGRAM_API_URL` | `https://api.telegram.org` | Bot API endpoint; a local server lifts the 20 MB download limit |

## Video hosting

With Bunny configured, videos are stored, encoded and streamed by Bunny Stream; without it (development) the
server makes them web-playable with ffmpeg and streams them itself.

- **Uploads from the admin page** go straight from the browser to Bunny over TUS (resumable, any size). The file
  never passes through our server, so proxy limits such as Cloudflare's 100 MB don't apply.
- **Uploads through the Telegram bot** arrive at the server, which forwards them to Bunny.
- The server polls Bunny until encoding finishes, keeps a copy of the thumbnail as the poster, and starts the
  analysis on a small MP4 rendition it downloads.
- Members play HLS from Bunny's CDN in the site's own player (hls.js where the browser has no native HLS), so
  jumping to a pose's timestamp works. URLs are signed and expire after 6 hours.

**Bunny setup** (once, in the Bunny dashboard):

1. Stream → Add Video Library. In the library's **API** tab, copy the library ID, the API key and the CDN hostname
   into `BUNNY_LIBRARY_ID`, `BUNNY_API_KEY` and `BUNNY_CDN_HOST`.
2. **Encoding**: enable **MP4 fallback** (analysis downloads a small MP4; this applies to videos uploaded after you
   enable it). Choose the resolutions you want (e.g. 360p, 720p, 1080p).
3. **Security**: enable **CDN token authentication** and copy its key into `BUNNY_TOKEN_KEY`. Without it,
   playback links never expire and can be shared. Optionally add your domain to the allowed referrers.
4. Deleting a post or replacing its video also deletes the video in Bunny.

## Telegram bot

With `TELEGRAM_BOT_TOKEN` set (create a bot with [@BotFather](https://t.me/BotFather)), the server runs an admin bot:

- **Notifications.** Logged-in admins get a message when a video is processed (or fails), and when its analysis is
  ready (summary, focus, body areas, poses, plus a link to the post) or fails.
- **Uploads.** An admin sends a video to the bot, and it becomes a draft post. The first line of the caption is the
  title and the rest is the description. The video then goes through the usual processing and analysis. Send videos
  *as a file* (📎 → File) so Telegram doesn't re-compress them.

**Logging in.** Open the bot and send `/login`. It asks for the email and password of your website account and
deletes the password message from the chat right away. Admins get notifications and can upload videos. Members can
log in too, but get nothing until they're made admins. `/logout` stops notifications. Changing your password, on the
site or with `lilya set-password`, also logs you out of the bot. Failed logins are rate-limited (5 per 15 minutes
per Telegram account and per email).

**Large videos.** The public Bot API only lets bots download files up to **20 MB**. To accept real practice
videos (up to 2 GB, or 4 GB with Telegram Premium), run the local Bot API server bundled as a Compose profile:

1. Get `api_id` and `api_hash` at <https://my.telegram.org> (API development tools).
2. Move the bot off the public API once: `curl https://api.telegram.org/bot<TOKEN>/logOut`.
3. In `.env`, set `TELEGRAM_API_ID`, `TELEGRAM_API_HASH` and `TELEGRAM_API_URL=http://telegram-bot-api:8081`.
4. `docker compose --profile telegram up -d`.

The server stores downloads on the app's `/data` volume. The app moves each video into media storage and deletes
the server's copy.

## Video analysis

Analysis is a pipeline of independent **steps**. Each step reads what earlier steps produced and adds its own
findings. Every run stores each step's status, provider/model, duration, token usage, notes and output, so tools
and models can be compared side by side in the admin UI.

| Step | Uses | Produces | Cost |
|---|---|---|---|
| `transcribe` | audio track | timestamped transcript. The transcript is cached per video, made full-text searchable, and readable by admins. | Gemini Flash-Lite: ~$0.10 per hour of audio |
| `keywords` | transcript | poses (with timestamps), focus and body areas from the built-in RU/EN/Sanskrit pose dictionary | free |
| `tagging` | transcript, frames, earlier findings | summary, level, intensity, props, cautions, and a verified pose/focus/body-area list | Claude Haiku: ~$0.01–0.02 per video |

Merging: `keywords` adds its findings to what earlier steps found. `tagging` refines: it sees earlier findings as
hints and returns its own verdict. For example, the keyword step reports "headstand" for "стойку на голове сегодня
не делаем" ("no headstand today"); the model can drop it. (`claude`, the step's old name, still works as an alias.) Every pose, focus and body-area tag records which steps
found it (`origin`). Manual tag edits survive re-analysis.

Admins can re-run analysis with any combination of steps, and can force a fresh transcription.

**Changing what the AI does** (prompt wording, schema fields, vocabularies): edit `internal/analysis/prompts.go`,
`vocabulary.go` and `poses.go`. That is business logic and needs no integration changes. To try another model,
set `TAG_MODEL` / `TRANSCRIBE_MODEL` to any OpenRouter model id.

**Adding a tool, model or approach** (pose estimation, another provider): implement `analysis.Step`, or
`analysis.Transcriber` / `analysis.LLM` (see `internal/analysis/contracts.go`), put the provider code under
`internal/integrations/`, and register it in `buildAnalysis` in `cmd/lilya/main.go`. The DB schema, API and UI don't need changes. Pose slugs come from the shared dictionary in
`internal/analysis/poses.go`, so the same pose becomes the same tag whichever tool finds it.

## API (v1)

Responses are JSON. Errors look like `{"error":{"code":"…","message":"…"}}`.

**Auth.** Web clients get an HttpOnly cookie. Other clients pass `"client":"mobile"` (or `"telegram"`) on
login/register, get a `token`, and send `Authorization: Bearer <token>`. Non-GET requests that don't use a bearer
token must include the `X-Requested-With` header (CSRF protection).

| Method | Path | |
|---|---|---|
| POST | `/api/v1/auth/register` | `{email, password, display_name?, client?}` (if sign-up is enabled) |
| POST | `/api/v1/auth/login` | `{email, password, client?}` (rate-limited) |
| POST | `/api/v1/auth/logout` | |
| POST | `/api/v1/auth/invite` | `{token}`: spends an invite, creates the account, signs in (web), returns `{user, password}` with the generated password |
| POST | `/api/v1/auth/invite/status` | `{token}` → `{email, status}` without spending it |
| GET | `/api/v1/me` | |
| PATCH | `/api/v1/me` | `{current_password, email?, new_password?}`; a new password signs out other sessions |
| POST | `/api/v1/me/password` | `{current_password, new_password}`; signs out other sessions |
| GET | `/api/v1/config` | public client config |
| GET | `/api/v1/posts` | `q`, `min_duration`, `max_duration` (seconds), `tag=kind:slug` (repeatable, AND), `done=true\|false`, `limit`, `offset` |
| GET | `/api/v1/posts/{id}` | post with video, images, tags, analysis, own completion |
| POST | `/api/v1/posts/{id}/completions` | mark done |
| DELETE | `/api/v1/posts/{id}/completions/latest` | undo |
| GET | `/api/v1/tags` | facets with counts (published posts) |
| GET | `/api/v1/vocabulary` | focus / body-area / level terms (ru + en) |
| GET | `/api/v1/media/{id}` | video/image bytes (range requests supported) |
| | `/api/v1/admin/…` | posts CRUD, `POST posts/{id}/video` and `posts/{id}/images` (multipart, field `file`), `PUT posts/{id}/tags`, `POST posts/{id}/analysis` (`{steps?, retranscribe?}`), `GET posts/{id}/transcript`, `GET analysis/steps`, `GET tags`, `GET users`, `GET/POST invites` (`{email, role?}` → `{invite, url}`), `DELETE invites/{id}` (revoke) |

## Security notes

- Passwords use argon2id. Session tokens are 256-bit random values, and only their SHA-256 is stored.
- Login is rate-limited per IP and per email (failed attempts only). Unknown emails take the same time to reject as
  wrong passwords.
- Invite links are single-use and expire after 7 days; only the token's SHA-256 is stored. The token is in the URL
  fragment, so it never reaches server logs, and the web app spends it with a POST, so mail scanners that prefetch
  links can't use it up.
- Members can only reach media that belongs to published posts. Drafts and their files are admin-only.
- The CSP, `nosniff` and HSTS (via Caddy) headers are set.
- Not built yet: password reset by email (admins use `lilya set-password`), and 2FA.
