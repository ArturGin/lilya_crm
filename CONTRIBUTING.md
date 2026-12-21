# Contributing

Thanks for helping! The short version:

1. **Read [AGENTS.md](AGENTS.md)** (it is short). It explains which parts of the code are open for changes
   (UI, features, data, prompts) and which are owner-reviewed (integrations, security, config, deploy). Coding
   agents such as Claude Code read it automatically.
2. **Run it locally without any keys:** see "Local development" in the [README](README.md).
   `TRANSCRIBE_PROVIDER=fake TAG_PROVIDER=fake` gives you the full analysis flow with canned results.
3. **Work on a branch and open a pull request** against `main`. Fill in the PR template.
4. **CI runs automatically** on your PR: Go vet and tests (with Postgres), web typecheck and build, and a Docker
   build. A PR needs green CI and an approving review to merge.
5. **Merged means deployed.** After a merge, CI publishes a new image and the server picks it up within a few
   minutes. If the new version fails its health check, the server rolls back automatically.

If your change touches owner-reviewed paths, that's fine. GitHub requests the owner's review automatically, and the
"integration guard" check comments on your PR and asks you to describe the change in the "Integration changes"
section. You don't need to ask anyone first.

Database changes: add a new numbered migration in `internal/db/migrations/`. Never edit one that is already on
`main`, and keep changes additive (new tables or columns) so a rollback keeps working.
