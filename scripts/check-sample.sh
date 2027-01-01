#!/usr/bin/env bash
# Checks sample/ with the Angelia version that sample/compose.yaml pins, so a
# migration is checked with the new version. Needs docker and jq.
#
# A model can write the files of sample/, so the compose file is only read,
# never run. Only the official image runs, with no network.
set -euo pipefail
cd "$(dirname "$0")/.."

image=$(docker compose -f sample/compose.yaml config --format json | jq -r .services.angelia.image)
official='^ghcr\.io/angelia-dev/angelia:[0-9]+\.[0-9]+\.[0-9]+(@sha256:[0-9a-f]{64})?$'
if [[ ! $image =~ $official ]]; then
  echo "sample/compose.yaml must pin an official Angelia release, found: $image" >&2
  exit 1
fi

# Docker follows the digest and ignores the tag, so both must be the same image.
if [[ $image == *@* ]]; then
  tag=${image%@*}
  # The digest of an image is the hash of its manifest.
  digest=sha256:$(docker buildx imagetools inspect --raw "$tag" | sha256sum | cut -d' ' -f1)
  if [[ $digest != "${image#*@}" ]]; then
    echo "$tag has the digest $digest, not the pinned ${image#*@}" >&2
    exit 1
  fi
fi

docker run --rm --network none --volume "$PWD/sample:/sample:ro" "$image" \
  config check --config /sample/angelia.yaml --watches /sample/watches.yaml
