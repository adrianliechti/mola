#!/bin/bash
set -eu
workdir=$1
if [[ $2 != - ]]; then
    stty rows "$3" cols "$4"
    tty > "$2"
fi
shift 4
# A command that Debian does not have is the host's, as it is for Bash.
exec setpriv --reuid=user --regid=user --init-groups /bin/bash -c 'cd -- "$1" || exit 1; shift
if [[ $1 != */* ]] && ! type -P -- "$1" >/dev/null && declare -F command_not_found_handle >/dev/null; then
    command_not_found_handle "$@"
fi
exec "$@"' mola "$workdir" "$@"
