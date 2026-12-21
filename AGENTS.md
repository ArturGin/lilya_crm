# Guide for contributors and coding agents

This file is for anyone changing this repository, people and AI coding agents alike (Claude Code reads it via
`CLAUDE.md`). Read it before you start. Every merge to `main` is deployed to production automatically, so the
rules below matter.

## The one idea: business logic vs integrations

The code is split into two zones.

**Business logic: change it freely.** This is what the product does: pages, components and styles, API handlers,
database queries and migrations, the analysis steps and how their results merge, the AI prompts and output
schema, the pose dictionary and vocabularies, the Telegram bot's conversations, and tests. Most tasks only
touch this zone.

**Integrations: owner-reviewed.** This is how the product talks to the outside world (AI providers, video
hosting, the Telegram API), plus security, configuration, dependencies and deployment. These paths are listed in
[`.github/CODEOWNERS`](.github/CODEOWNERS). Changing them is allowed when a task needs it, but GitHub then
automatically requests the owner's review, and the PR cannot merge without it.

The two zones meet at a few small interfaces:
[`internal/analysis/contracts.go`](internal/analysis/contracts.go) (`Transcriber`, `LLM`, `Step`) and
[`internal/videohost`](internal/videohost/videohost.go) (`Host`: upload, encode, stream). Business code uses only
those interfaces and never imports an `internal/integrations/...` package. The only place that picks
an integration and wires it in is `cmd/lilya/main.go`.

```
web/src/                     UI (React + TypeScript)                       business
internal/httpapi/            JSON API handlers                             business (auth.go, middleware.go, ratelimit.go: owner)
internal/store/              SQL queries                                   business
internal/db/migrations/      schema changes                                business (additive only, see below)
internal/pipeline/           background jobs: process → analyze            business
internal/analysis/           steps, merging, prompts.go, vocabularies      business (contracts.go: owner)
internal/telegram/           the admin bot's behaviour                     business
internal/integrations/       OpenRouter, Bunny, Whisper/Telegram APIs, fakes  owner
internal/videohost/          video host contract                           owner
internal/auth/, storage/     passwords, sessions, file storage            owner
internal/config/, cmd/       env settings, wiring                         owner
go.mod, web/package.json     dependencies                                  owner
Dockerfile, deploy/, .github/  build, deploy, CI                           owner
```

## Rules for coding agents

1. **Solve the task in the business zone when you can.** Examples:
   - Better AI tags: edit the prompt or schema in `internal/analysis/prompts.go`, or the vocabularies in
     `vocabulary.go` and `poses.go`.
   - Another model: it's a setting (`TAG_MODEL`, `TRANSCRIBE_MODEL`), not a code change.
   - New UI or data: change `web/src`, the handlers, the store and a new migration.
2. **If the task really needs an owner-reviewed path, change it.** Don't stop to ask the person you work for;
   that is normal development, and review is automatic. Then:
   - Keep the change minimal, and keep provider-specific code (HTTP calls, SDKs, credentials) inside
     `internal/integrations/<service>/`.
   - In the PR description, fill in the **Integration changes** section of the template: what changed and why.
     Add the line `cc @ArturGin` to notify the owner. A CI check also posts a comment mentioning the owner
     whenever owner-reviewed paths change, so nothing is missed.
   - Put integration changes in their own commit where practical, so they are easy to review.
3. **Never** commit secrets (`.env` is gitignored), weaken the security checks below, or disable tests or CI to
   get a change through.
4. **Before opening a PR, run the checks** (CI runs them too):
   ```bash
   go vet ./... && go test ./...
   createdb lilya_test_tmp && TEST_DATABASE_URL="postgres://$USER@localhost:5432/lilya_test_tmp?sslmode=disable" \
     go test -p 1 ./... ; dropdb lilya_test_tmp      # DB tests need a fresh empty database
   cd web && npm run typecheck && npm run build
   ```

## Running locally without API keys

Analysis works offline with stand-ins that return canned, plausible results:

```bash
export TRANSCRIBE_PROVIDER=fake TAG_PROVIDER=fake
```

Without Bunny settings, videos are stored and streamed by the local server (ffmpeg makes them web-playable), so
the whole upload → analysis → playback flow works offline. See the README for the full local setup. With real
keys the same code calls the real services.

## Conventions

- **Migrations** are new numbered files in `internal/db/migrations/` and run automatically on deploy. Never
  edit a migration that is already on `main`. Make changes additive (new tables or columns, nullable or with
  defaults) so the running version keeps working during a deploy.
- **Errors in analysis**: wrap failures that a retry cannot fix with `analysis.ErrPermanent`. Return
  `analysis.ErrSkip` (via `skipf`) when a step has nothing to do.
- **Comments** explain *why*, not *what*. Every package has a package comment saying what it is for.
- **UI text** goes through `web/src/i18n.tsx` (Russian and English).

## Security invariants (keep these true)

- Members only see published posts and their media (`store.MemberCanViewAsset`). Drafts are admin-only.
- Admin endpoints live under `/api/v1/admin` behind `requireAdmin`.
- Non-GET requests without a bearer token need the `X-Requested-With` header (CSRF guard).
- Never log or return secrets, session tokens or bot tokens. Members never see analysis errors or costs
  (`redactForMember`).
