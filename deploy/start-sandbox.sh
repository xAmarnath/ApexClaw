#!/bin/sh
set -eu
cd "$(dirname "$0")"
if [ "$(id -u)" = 0 ]; then
  echo 'Run as the dedicated unprivileged VPS user with rootless Docker.' >&2
  exit 1
fi
export XDG_RUNTIME_DIR="/run/user/$(id -u)"
export DOCKER_HOST="unix://$XDG_RUNTIME_DIR/docker.sock"
if ! docker info --format '{{json .SecurityOptions}}' | grep -q 'name=rootless'; then
  echo 'Refusing deployment: the selected Docker daemon is not rootless.' >&2
  exit 1
fi
if [ ! -f .env.sandbox ]; then
  echo 'Create deploy/.env.sandbox from the example and set a private web login code.' >&2
  exit 1
fi
docker compose -f compose.sandbox.yaml config --quiet
docker compose -f compose.sandbox.yaml up -d --build
docker compose -f compose.sandbox.yaml exec -T apexclaw sh -c 'id; cat /proc/self/uid_map; free -h; nproc'
