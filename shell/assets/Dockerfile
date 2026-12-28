# syntax=docker/dockerfile:1
# Mola's Debian image: debian.erofs, the read-only root that Roomette mounts
# under the guest's overlay. build.sh runs this build, compresses the image
# and writes it beside this file.
#
# The root is the official debian:trixie-slim for the processor that the
# build's platform names, arm64 or amd64, which leaves out
# documentation, man pages and translations, with the packages below added
# from snapshot.debian.org at DEBIAN_SNAPSHOT. Both are pinned, and no file
# is newer than the snapshot, so a rebuild makes the same image.

ARG DEBIAN_IMAGE=debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0
ARG DEBIAN_SNAPSHOT=20261130T000000Z

# The packages on top of debian:trixie-slim, without their recommends.
# libatomic1 lets the official Node.js builds run.
ARG PACKAGES="ca-certificates curl wget sudo less procps iproute2 htop tmux vim-tiny unzip xz-utils zstd libatomic1"

FROM ${DEBIAN_IMAGE} AS rootfs
ARG TARGETARCH DEBIAN_SNAPSHOT PACKAGES SOURCE_DATE_EPOCH
SHELL ["/bin/bash", "-euo", "pipefail", "-c"]

# Roomette names the distro's state on the data disk after kw-distro. Mola
# keeps "debian", so existing data disks keep their changes. kw-image
# identifies this build, and a new one is noted as an image update. Both
# processors' images have the same name, so a data disk that moves from one to
# the other keeps its changes, with their programs for the first.
COPY <<EOF /usr/lib/kw-distro
debian
EOF
COPY <<EOF /etc/hostname
mola
EOF
COPY <<EOF /etc/hosts
127.0.0.1	localhost
127.0.1.1	mola
::1	localhost ip6-localhost ip6-loopback
EOF
COPY --chmod=0440 <<EOF /etc/sudoers.d/mola
# The guest's user administers it.
user ALL=(ALL:ALL) NOPASSWD: ALL
EOF
# The guest has one slow CPU: no recommends and no index diffs, and dpkg
# writes no pseudo-terminal output. The binary caches stay off, so apt
# keeps no stale copies of the package lists in the image.
COPY <<EOF /etc/apt/apt.conf.d/90mola
APT::Install-Recommends "false";
Acquire::PDiffs "false";
Dpkg::Use-Pty "false";
Dir::Cache::pkgcache "";
Dir::Cache::srcpkgcache "";
EOF

# The script expands its variables itself: the delimiter is quoted.
RUN <<"EOF"
set -euo pipefail
sources=/etc/apt/sources.list.d/debian.sources
cp "$sources" /tmp/debian.sources
sed -i -e "s|http://deb.debian.org/debian-security|http://snapshot.debian.org/archive/debian-security/$DEBIAN_SNAPSHOT|" \
    -e "s|http://deb.debian.org/debian|http://snapshot.debian.org/archive/debian/$DEBIAN_SNAPSHOT|" "$sources"
grep -q snapshot.debian.org/archive/debian/ "$sources"
snapshot=(-o Acquire::Check-Valid-Until=false -o Acquire::Retries=5)
apt-get "${snapshot[@]}" update
DEBIAN_FRONTEND=noninteractive apt-get "${snapshot[@]}" -y upgrade
DEBIAN_FRONTEND=noninteractive apt-get "${snapshot[@]}" -y install $PACKAGES
# The guest uses Debian's mirrors, not the snapshot.
mv /tmp/debian.sources "$sources"

# Package scripts ask nothing, also without a terminal. An installed
# service starts, as on a Debian system, and runs as long as the session
# that installed it.
echo 'debconf debconf/frontend select Noninteractive' | debconf-set-selections
rm /usr/sbin/policy-rc.d

# Interactive shells read this before ~/.bashrc, which can still set its own.
cat >> /etc/bash.bashrc <<'PROMPT'

# Mola's prompt: the working directory and an arrow, as in "~/src ⇒". Outside
# a UTF-8 locale the arrow is ASCII, so that bash counts its width right.
if ! [ -n "${SUDO_USER-}" -a -n "${SUDO_PS1-}" ]; then
  case ${LC_ALL:-${LC_CTYPE:-${LANG-}}} in
  *[Uu][Tt][Ff]-8* | *[Uu][Tt][Ff]8*) PS1='\[\e[36m\]\w \[\e[35m\]⇒\[\e[0m\] ' ;;
  *) PS1='\[\e[36m\]\w \[\e[35m\]>\[\e[0m\] ' ;;
  esac
fi
PROMPT

# The user that Mola's sessions run as. Its home is the host's, mounted at
# boot. SOURCE_DATE_EPOCH fixes the password-change day in /etc/shadow.
useradd --uid 1000 --user-group --groups sudo,users --shell /bin/bash --home-dir /home/user --no-create-home user
install -d -o user -g user -m 755 /home/user

echo "debian-$(cat /etc/debian_version)-${DEBIAN_SNAPSHOT%%T*}$([ "$TARGETARCH" = arm64 ] || echo "-$TARGETARCH")" > /usr/lib/kw-image

# Nothing that differs between builds or that apt fetches again: the
# package lists, apt's caches, logs and backups. Directories stay.
find /var/lib/apt/lists /var/cache/apt /var/log -type f -delete
rm -f /var/cache/ldconfig/aux-cache /var/lib/dpkg/*-old /var/cache/debconf/*-old /etc/*-
EOF

# mkfs.erofs from the same Debian release reads the root in place, with its
# owners and modes, and no file is newer than the snapshot. Roomette finds
# the image by its kwroot label. The image is not compressed: the guest's
# kernel reads it as it is, and Mola keeps it compressed on the host.
FROM --platform=$BUILDPLATFORM ${DEBIAN_IMAGE} AS erofs
ARG DEBIAN_SNAPSHOT SOURCE_DATE_EPOCH
RUN sed -i -e "s|http://deb.debian.org/debian-security|http://snapshot.debian.org/archive/debian-security/$DEBIAN_SNAPSHOT|" \
        -e "s|http://deb.debian.org/debian|http://snapshot.debian.org/archive/debian/$DEBIAN_SNAPSHOT|" /etc/apt/sources.list.d/debian.sources && \
    apt-get -o Acquire::Check-Valid-Until=false -o Acquire::Retries=5 update && \
    apt-get -o Acquire::Check-Valid-Until=false -o Acquire::Retries=5 -y install --no-install-recommends erofs-utils
RUN --mount=type=bind,from=rootfs,target=/rootfs \
    mkfs.erofs --quiet --workers=1 -b4096 -Lkwroot \
        -T"$SOURCE_DATE_EPOCH" -U00000000-0000-0000-0000-000000000000 /debian.erofs /rootfs && \
    fsck.erofs /debian.erofs

FROM scratch AS image
COPY --from=erofs /debian.erofs /
