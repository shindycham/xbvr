#!/bin/bash
# deploy-dev.sh - build the current checkout on the Unraid server and install
# the resulting binary into the running xbvr container.
#
# No git tag, no GitHub release, no registry push. The container keeps its
# image; only /usr/bin/xbvr is replaced in the container's writable layer. The
# UI is embedded in the binary, so this updates the frontend too.
#
# On the server (as root):
#   cd /mnt/user/data/development/xbvr
#   ./deploy-dev.sh                # git pull + build + restart
#   ./deploy-dev.sh --if-changed   # no-op unless origin/master moved (cron)
#   ./deploy-dev.sh --no-pull      # build exactly what is checked out
#   ./deploy-dev.sh --prune        # after deploying, drop dangling images and
#                                  # the Docker build cache
#   ./deploy-dev.sh --clean        # only clean: remove the dev build image,
#                                  # dangling images and the build cache
#
# Environment:
#   XBVR_CONTAINER   container name (default: xbvr)
#   XBVR_BRANCH      branch to follow (default: master)
#
# Note: recreating the container (Unraid "Force Update", template Apply) puts
# the image's binary back. Run this script again afterwards.

set -euo pipefail

REPO_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
CONTAINER=${XBVR_CONTAINER:-xbvr}
BRANCH=${XBVR_BRANCH:-master}
BUILD_IMAGE=${XBVR_BUILD_IMAGE:-xbvr-dev-build:latest}
DO_PULL=1
IF_CHANGED=0
PRUNE=0
CLEAN=0

for arg in "$@"; do
  case "$arg" in
    --no-pull)    DO_PULL=0 ;;
    --if-changed) IF_CHANGED=1 ;;
    --prune)      PRUNE=1 ;;
    --clean)      CLEAN=1 ;;
    -h|--help)    sed -n '2,24p' "$0"; exit 0 ;;
    *) echo "Unknown argument: $arg" >&2; exit 2 ;;
  esac
done

# Do not let a cron run and a manual run build at the same time.
if command -v flock >/dev/null 2>&1; then
  mkdir -p /var/lock
  exec 9>/var/lock/xbvr-dev-deploy.lock
  if ! flock -n 9; then
    echo "Another deploy-dev.sh is already running."
    exit 0
  fi
fi

# prune_docker removes images that no container references, then the build
# cache. The cache is not an image, so `docker image prune` alone does not
# reclaim the space the repeated builds use.
prune_docker() {
  echo "==> pruning dangling images and Docker build cache"
  docker image prune -f || echo "Warning: could not prune images." >&2
  docker builder prune -f || echo "Warning: could not prune the build cache." >&2
  docker system df || true
}

# clean_docker also removes the tagged build image itself, so the next deploy
# starts from the base images and a cold cache. Only the dev build image is
# touched; the running container's image is left alone.
clean_docker() {
  echo "==> removing $BUILD_IMAGE"
  docker image rm "$BUILD_IMAGE" >/dev/null 2>&1 || true
  prune_docker
}

if [ "$CLEAN" = 1 ]; then
  clean_docker
  exit 0
fi

cd "$REPO_DIR"

if [ "$IF_CHANGED" = 1 ]; then
  git fetch --quiet origin "$BRANCH"
  if [ "$(git rev-parse HEAD)" = "$(git rev-parse "origin/$BRANCH")" ]; then
    exit 0
  fi
fi

if [ "$DO_PULL" = 1 ]; then
  git pull --ff-only origin "$BRANCH"
fi

if ! docker inspect -f '{{.State.Running}}' "$CONTAINER" >/dev/null 2>&1; then
  echo "Container '$CONTAINER' not found." >&2
  exit 1
fi

REV=$(git rev-parse --short HEAD)
echo "==> $REV: building UI and binary (linux/amd64)"

# Remember the image that currently owns the tag. The build retags it, which
# leaves the previous image dangling; remove it once the new one exists.
OLD_BUILD_IMAGE_ID=""
if docker image inspect "$BUILD_IMAGE" >/dev/null 2>&1; then
  OLD_BUILD_IMAGE_ID=$(docker image inspect -f '{{.Id}}' "$BUILD_IMAGE")
fi

# Only the build stage is needed; the runtime image stays untouched.
docker build --target build -f Dockerfile.build \
  --build-arg VERSION="dev-$REV" \
  -t "$BUILD_IMAGE" .

NEW_BUILD_IMAGE_ID=$(docker image inspect -f '{{.Id}}' "$BUILD_IMAGE")
if [ -n "$OLD_BUILD_IMAGE_ID" ] && [ "$OLD_BUILD_IMAGE_ID" != "$NEW_BUILD_IMAGE_ID" ]; then
  echo "==> removing previous build image ${OLD_BUILD_IMAGE_ID#sha256:}"
  if ! docker image rm "$OLD_BUILD_IMAGE_ID" >/dev/null 2>&1; then
    echo "    (still referenced by a container, left in place)" >&2
  fi
fi

echo "==> extracting binary"
BIN_DIR=$(mktemp -d)
trap 'rm -rf "$BIN_DIR"' EXIT
BIN="$BIN_DIR/xbvr"
cid=$(docker create "$BUILD_IMAGE")
if ! docker cp "$cid:/out/xbvr" "$BIN"; then
  docker rm -f "$cid" >/dev/null
  echo "Could not extract the binary from the build image." >&2
  exit 1
fi
docker rm -f "$cid" >/dev/null
chmod 0755 "$BIN"

echo "==> installing into container $CONTAINER"
was_running=$(docker inspect -f '{{.State.Running}}' "$CONTAINER")
if [ "$was_running" = "true" ]; then
  docker stop "$CONTAINER" >/dev/null
fi

if ! docker cp "$BIN" "$CONTAINER:/usr/bin/xbvr"; then
  if [ "$was_running" = "true" ]; then
    docker start "$CONTAINER" >/dev/null
  fi
  echo "Could not install the binary; container left as it was." >&2
  exit 1
fi

if [ "$was_running" = "true" ]; then
  docker start "$CONTAINER" >/dev/null
fi

echo "==> deployed $REV (version dev-$REV) to $CONTAINER"

if [ "$PRUNE" = 1 ]; then
  prune_docker
fi
