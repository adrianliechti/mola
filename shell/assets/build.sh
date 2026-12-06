#!/bin/sh
# Builds debian.erofs with Docker (Dockerfile), compresses it to
# debian.erofs.zst with Roomette's zdisk, the form that Mola embeds, and
# records the SHA-256 of that in debian.erofs.zst.sha256. Run it from
# anywhere. Docker must run arm64 Linux programs: natively on Apple silicon
# and ARM64 Linux, through its emulation elsewhere. zstd -d gives the image
# back.
set -eu
umask 022
cd "$(dirname -- "$0")"

snapshot=$(sed -n 's/^ARG DEBIAN_SNAPSHOT=//p' Dockerfile)
# The snapshot's time, which no file is newer than, and /etc/shadow's day.
epoch=$(date -u -d "$(printf '%s' "$snapshot" | sed 's/^\(....\)\(..\)\(..\)T.*/\1-\2-\3/')" +%s 2>/dev/null) ||
    epoch=$(date -u -j -f %Y%m%dT%H%M%SZ "$snapshot" +%s)

out=$(mktemp -d)
trap 'rm -rf -- "$out"' EXIT
docker buildx build --build-arg SOURCE_DATE_EPOCH="$epoch" --target image \
    --output "type=local,dest=$out" "$@" .
go run github.com/adrianliechti/roomette/cmd/zdisk "$out/debian.erofs" debian.erofs.zst

if command -v sha256sum >/dev/null; then sha256sum debian.erofs.zst; else shasum -a 256 debian.erofs.zst; fi > debian.erofs.zst.sha256
cat debian.erofs.zst.sha256
