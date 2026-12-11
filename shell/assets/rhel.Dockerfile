# syntax=docker/dockerfile:1
# check=skip=FromPlatformFlagConstDisallowed
# Mola's RHEL image, Rocky Linux: rhel.erofs, the read-only root that
# Roomette mounts under the guest's overlay. build.sh rhel runs this build,
# compresses the image and writes it beside this file.
#
# The root is the official rockylinux/rockylinux:10-minimal for arm64, which
# leaves out documentation, with dnf and the packages below added from
# Rocky's mirrors. build.sh pulls the newest rockylinux:10-minimal and
# builds without Docker's cache, so the image has the newest packages of
# the newest Rocky Linux 10 release, security updates included. No file is
# newer than the build's start, SOURCE_DATE_EPOCH.

ARG ROCKY_IMAGE=rockylinux/rockylinux:10-minimal

# The packages on top of rockylinux:10-minimal, without their weak
# dependencies. dnf is the guest's package manager, as in RHEL, beside the
# image's microdnf, and dnf-plugins-core has config-manager, which turns on
# CRB for EPEL. Perl, with its sockets, is there as Debian's perl-base is.
# libatomic lets the official Node.js builds run.
ARG PACKAGES="dnf dnf-plugins-core sudo procps-ng iproute less vim-minimal tmux unzip xz zstd tar gzip findutils diffutils which hostname ncurses wget rootfiles perl-interpreter perl-IO libatomic"

# mkfs.erofs is the Debian image's, from the same Debian release.
ARG DEBIAN_IMAGE=debian:trixie-slim

FROM --platform=linux/arm64 ${ROCKY_IMAGE} AS rootfs
ARG PACKAGES SOURCE_DATE_EPOCH
SHELL ["/bin/bash", "-euo", "pipefail", "-c"]

# Roomette names the distro's state on the data disk after kw-distro: Rocky
# Linux's changes are kept apart from Debian's. kw-image identifies this
# build, and a new one is noted as an image update.
COPY <<EOF /usr/lib/kw-distro
rocky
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
# No weak dependencies and no documentation, as in the Debian image.
COPY <<EOF /etc/dnf/dnf.conf
[main]
gpgcheck=1
installonly_limit=3
clean_requirements_on_remove=True
best=True
skip_if_unavailable=False
install_weak_deps=False
tsflags=nodocs
EOF

# Mola's prompt: the working directory and an arrow, as in "~/src ⇒". Outside
# a UTF-8 locale the arrow is ASCII, so that bash counts its width right.
# Login shells read this from /etc/profile, others from /etc/bashrc, before
# ~/.bashrc, which can still set its own.
COPY <<"EOF" /etc/profile.d/mola.sh
if [ -n "${BASH_VERSION-}" ] && [ -n "${PS1-}" ] && ! [ -n "${SUDO_USER-}" -a -n "${SUDO_PS1-}" ]; then
  case ${LC_ALL:-${LC_CTYPE:-${LANG-}}} in
  *[Uu][Tt][Ff]-8* | *[Uu][Tt][Ff]8*) PS1='\[\e[36m\]\w \[\e[35m\]⇒\[\e[0m\] ' ;;
  *) PS1='\[\e[36m\]\w \[\e[35m\]>\[\e[0m\] ' ;;
  esac
fi
EOF
# RHEL's Bash, unlike Debian's, reads no file of the system's for an
# interactive shell that is not a login shell: the ~/.bashrc of a new
# account reads /etc/bashrc. The home here is the host's, so a session's
# Bash reads this in place of ~/.bashrc (launch.sh).
COPY <<"EOF" /usr/lib/mola/bashrc
# Mola: the system's settings, then the user's.
. /etc/bashrc
if [ -f ~/.bashrc ]; then . ~/.bashrc; fi
EOF

# The script expands its variables itself: the delimiter is quoted.
RUN <<"EOF"
set -euo pipefail
# The image's packages upgraded, and those above added, from the
# repositories of Rocky's own files, which the guest uses too.
microdnf -y --setopt=install_weak_deps=0 upgrade
microdnf -y --setopt=install_weak_deps=0 install $PACKAGES

# The user that Mola's sessions run as. Its home is the host's, mounted at
# boot. SOURCE_DATE_EPOCH fixes the password-change day in /etc/shadow.
useradd --uid 1000 --user-group --groups wheel,users --shell /bin/bash --home-dir /home/user --no-create-home user
install -d -o user -g user -m 755 /home/user

echo "rocky-$(. /etc/os-release && echo "$VERSION_ID")-$(date -u -d "@$SOURCE_DATE_EPOCH" +%Y%m%dT%H%M%SZ)" > /usr/lib/kw-image

# Nothing that differs between builds or that dnf fetches again: the
# repositories' metadata, dnf's history, logs and backups. Directories stay.
find /var/cache/dnf /var/cache/yum /var/log -type f -delete 2>/dev/null || :
rm -f /var/lib/dnf/history.sqlite* /var/cache/ldconfig/aux-cache /etc/*-
EOF

# mkfs.erofs from Debian, as for the Debian image, reads the root in place,
# with its owners and modes, and no file is newer than the build's start.
# Roomette finds the image by its kwroot label. The image is not compressed:
# the guest's kernel reads it as it is, and Mola keeps it compressed on the
# host.
FROM ${DEBIAN_IMAGE} AS erofs
ARG SOURCE_DATE_EPOCH
RUN apt-get -o Acquire::Retries=5 update && \
    apt-get -o Acquire::Retries=5 -y install --no-install-recommends erofs-utils
RUN --mount=type=bind,from=rootfs,target=/rootfs \
    mkfs.erofs --quiet --workers=1 -b4096 -Lkwroot \
        -T"$SOURCE_DATE_EPOCH" -U00000000-0000-0000-0000-000000000000 /rhel.erofs /rootfs && \
    fsck.erofs /rhel.erofs

FROM scratch AS image
COPY --from=erofs /rhel.erofs /
