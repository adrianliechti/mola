#!/bin/bash
# Reports the guest's listening TCP ports to the host: one line with the
# whole set whenever it changes. The host opens each port on its own loopback
# and connects through the guest's loopback, so a service bound to another
# single address is left out.
last=
while :; do
    listening=()
    while read -r _ addr _ state _; do
        [[ $state == 0A && ${addr%:*} == @(00000000|??????7F) ]] || continue
        listening[16#${addr#*:}]=1
    done </proc/net/tcp
    ports=${!listening[*]}
    if [[ $ports != "$last" ]]; then
        printf '%s\n' "$ports" || exit 0
        last=$ports
    fi
    # The host sends nothing. A read that times out paces the loop without
    # starting a process, and end of file means the host has stopped.
    read -r -t 1 _
    (( $? > 128 )) || exit 0
done
