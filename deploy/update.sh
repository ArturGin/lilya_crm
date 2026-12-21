#!/usr/bin/env bash
# Pull-based deploy: run on the server by lilya-update.timer every 2 minutes.
#
#  1. Pull the app image (ghcr.io/arturgin/lilya_crm:main by default; CI
#     publishes it on every merge to main).
#  2. If it changed, restart the app with it and wait for the health check.
#  3. If the new version doesn't become healthy, roll back to the previous
#     image and remember the bad one, so it isn't retried until a newer
#     image is published.
#
# GitHub never connects to the server: the server only pulls a public image.
# To pause auto-updates, pin a version in .env: APP_TAG=sha-<commit>.
# Database migrations run on startup and are additive (see AGENTS.md), so the
# previous version keeps working after a rollback.
#
# Usage: deploy/update.sh   (from anywhere; it works in the repo checkout)
set -euo pipefail

cd "$(dirname "$0")/.."
STATE_DIR=${STATE_DIR:-/var/lib/lilya-deploy}
HEALTH_TIMEOUT=${HEALTH_TIMEOUT:-180} # seconds; migrations run before the app is healthy
mkdir -p "$STATE_DIR"
touch "$STATE_DIR/bad-images"

log() { echo "$(date -u +%FT%TZ) $*"; }

# Only one run at a time (the timer can fire during a slow deploy).
exec 9>"$STATE_DIR/lock"
if command -v flock >/dev/null; then
	flock -n 9 || { log "another update is running"; exit 0; }
fi

image=$(docker compose config --images app | head -n1)
container=$(docker compose ps -q app || true)
current=""
if [ -n "$container" ]; then
	current=$(docker inspect -f '{{.Image}}' "$container")
fi

if ! docker compose pull -q app; then
	log "pull failed for $image (network or registry problem); keeping the current version"
	exit 0
fi
new=$(docker image inspect -f '{{.Id}}' "$image")

if [ "$new" = "$current" ]; then
	exit 0
fi
if grep -qxF "$new" "$STATE_DIR/bad-images"; then
	log "skipping $image ($new): it failed its health check before"
	exit 0
fi

log "deploying $image ($new), replacing ${current:-nothing}"
docker compose up -d --no-deps app

container=$(docker compose ps -q app)
deadline=$((SECONDS + HEALTH_TIMEOUT))
status=starting
while [ $SECONDS -lt $deadline ]; do
	status=$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$container" 2>/dev/null || echo missing)
	case "$status" in
	healthy) break ;;
	unhealthy | exited | dead | missing) break ;;
	esac
	sleep 5
done

if [ "$status" = healthy ]; then
	log "deployed $image ($new)"
	echo "$new" >"$STATE_DIR/last-good"
	docker image prune -f >/dev/null || true
	exit 0
fi

log "new version is $status after ${HEALTH_TIMEOUT}s; rolling back"
docker compose logs --tail 50 app || true
echo "$new" >>"$STATE_DIR/bad-images"
if [ -n "$current" ]; then
	# Point the tag back at the previous image; compose won't re-pull it.
	docker tag "$current" "$image"
	docker compose up -d --no-deps app
	log "rolled back to $current"
fi
exit 1
