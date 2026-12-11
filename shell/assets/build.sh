#!/bin/sh
# build.sh [debian | rhel] [DOCKER BUILDX OPTION...]
#
# Builds a distro's image with Docker from its Dockerfile here, DISTRO.erofs,
# compresses it to DISTRO.erofs.zst with Roomette's zdisk, the form that
# Mola embeds, and records the SHA-256 of that in DISTRO.erofs.zst.sha256.
# The distro is debian unless named. Each build pulls the newest base image
# and runs without Docker's cache, so it installs the distro's newest
# packages, and two builds differ. Run it from anywhere. Docker must run
# arm64 Linux programs: natively on Apple silicon and ARM64 Linux, through
# its emulation elsewhere. zstd -d gives the image back.
set -eu
umask 022
cd "$(dirname -- "$0")"

distro=debian
case ${1-} in
debian | rhel)
    distro=$1
    shift ;;
esac

out=$(mktemp -d)
trap 'rm -rf -- "$out"' EXIT

# The build's start: no file of the image is newer, and it is the day in
# /etc/shadow and the time in /usr/lib/kw-image.
epoch=$(date -u +%s)

docker buildx build -f "$distro.Dockerfile" --pull --no-cache --build-arg SOURCE_DATE_EPOCH="$epoch" \
    --target image --output "type=local,dest=$out" "$@" .
go run github.com/adrianliechti/roomette/cmd/zdisk "$out/$distro.erofs" "$distro.erofs.zst"

if command -v sha256sum >/dev/null; then sha256sum "$distro.erofs.zst"; else shasum -a 256 "$distro.erofs.zst"; fi > "$distro.erofs.zst.sha256"
cat "$distro.erofs.zst.sha256"
