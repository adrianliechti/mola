#!/bin/sh
# Builds debian.erofs for arm64 and amd64 with Docker (Dockerfile), compresses
# each to debian-ARCH.erofs.zst with Roomette's zdisk, the form that Mola
# embeds, and records the SHA-256 of that in debian-ARCH.erofs.zst.sha256. Run
# it from anywhere. ARCHS="amd64" builds one alone, and arguments go to docker
# buildx build. Docker must run Linux programs of both processors, one of them
# through its emulation. zstd -d gives an image back.
set -eu
umask 022
cd "$(dirname -- "$0")"

snapshot=$(sed -n 's/^ARG DEBIAN_SNAPSHOT=//p' Dockerfile)
# The snapshot's time, which no file is newer than, and /etc/shadow's day.
epoch=$(date -u -d "$(printf '%s' "$snapshot" | sed 's/^\(....\)\(..\)\(..\)T.*/\1-\2-\3/')" +%s 2>/dev/null) ||
    epoch=$(date -u -j -f %Y%m%dT%H%M%SZ "$snapshot" +%s)

out=$(mktemp -d)
trap 'rm -rf -- "$out"' EXIT
for arch in ${ARCHS:-arm64 amd64}; do
    image=debian-$arch.erofs.zst
    docker buildx build --platform "linux/$arch" --build-arg SOURCE_DATE_EPOCH="$epoch" --target image \
        --output "type=local,dest=$out/$arch" "$@" .
    go run github.com/adrianliechti/roomette/cmd/zdisk "$out/$arch/debian.erofs" "$image"
    if command -v sha256sum >/dev/null; then sha256sum "$image"; else shasum -a 256 "$image"; fi >"$image.sha256"
    cat "$image.sha256"
done
