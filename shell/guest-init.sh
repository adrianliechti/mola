#!/bin/bash
# PID 1 after the Roomette initramfs has mounted the Debian overlay.
set -eu
bb=/run/kw-lower/bin/busybox
trap 'echo "Debian guest setup failed" >&2; exec "$bb" halt -f' EXIT
source /run/kw-lower/mola-config
grep -qx upper=data /run/kw-base || { cat /run/kw-base >&2; exit 1; }
/usr/lib/kw/rc
/usr/lib/kw/net
mount -t virtiofs -o nodev,nosuid home /home/user
# A removable drive can disappear after the host opened it.
for i in "${!drives[@]}"; do
    mkdir -p "${drives[$i]}"
    mount -t virtiofs -o nodev,nosuid "drive$i" "${drives[$i]}" ||
        echo "Could not mount ${drives[$i]}" >&2
done
# Sockets and other runtime files go here, as under systemd-logind, rather
# than into the shared home.
install -d -m 700 -o user -g user /run/user/1000
export HOME=/home/user USER=user LOGNAME=user SHELL=/bin/bash
# The host opens a stream to port 1024 for each session, and one to port
# 1025 for each connection to a TCP port of the guest's loopback.
kwbox vsock listen -d 1024 -- /bin/bash /run/kw-lower/mola-session
kwbox vsock forward -d 1025
kwbox vsock open 0,1=2001 -- /bin/bash /run/kw-lower/mola-ports &
# This stream tells the host that the guest is ready. The host closes it to
# shut the guest down.
kwbox vsock open 0=2000 -- "$bb" cat >/dev/null || :
trap - EXIT
cd /
/usr/lib/kw/shutdown
exec "$bb" poweroff -f
