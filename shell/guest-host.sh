#!/bin/bash
# mola host: run a command of the host's as this one: with this command's
# input, output and error, in the host's directory for this one, and with
# the host program's exit status. Bash calls it for a command that Debian
# does not have (command_not_found_handle).
if [[ ${1-} != --streams ]]; then
    fallback=no
    if [[ ${1-} == --not-found ]]; then
        fallback=yes
        shift
    fi
    if [[ $fallback == no ]]; then
        if [[ ${1-} == -- ]]; then
            shift
        elif [[ $# == 0 || $1 == -* ]]; then
            echo "Usage: mola host COMMAND [ARG...]" >&2
            exit 2
        fi
    fi
    # The host has a stream for the request and one each for input, output
    # and error, all on its port 2003.
    exec /usr/bin/kwbox vsock open 3=2003 4=2003 5=2003 6=2003 -- /bin/bash "$0" --streams "$fallback" "$@"
fi
fallback=$2
shift 2

# In the background of a terminal, reading it would stop this command, and
# so would setting it up: the host program then has no input and no terminal.
input=yes terminal=no rows=0 cols=0
if [[ -t 0 ]]; then
    read -r _ _ _ _ group _ _ foreground _ < /proc/self/stat
    if [[ $group != "$foreground" ]]; then
        input=no
    # The host terminal combines stdout and stderr. Use separate streams
    # when either was redirected so diagnostics reach their destination.
    elif [[ -t 1 && -t 2 ]]; then
        terminal=yes
        read -r rows cols < <(stty size) || rows=0 cols=0
    fi
fi
# The host's directory is that of the directory itself, which a link of
# Debian's may lead to.
cd -P . 2>/dev/null
# The variables that MOLAENV names go to the host program, as WSLENV's do.
env=()
IFS=: read -ra specs <<< "${MOLAENV-}"
for spec in "${specs[@]}"; do
    name=${spec%%/*}
    if [[ $name =~ ^[A-Za-z_][A-Za-z0-9_]*$ && -v $name ]]; then env+=("$spec=${!name}"); fi
done

# Each stream names itself to the host, which has other commands' too.
read -r token < /proc/sys/kernel/random/uuid
printf '%s control\n' "$token" >&3
printf '%s in\n' "$token" >&4
printf '%s out\n' "$token" >&5
printf '%s err\n' "$token" >&6
printf '%s\0' 1 "$PWD" "$terminal" "${rows:-0}" "${cols:-0}" "${TERM-}" "${#env[@]}" "${env[@]}" "$#" "$@" >&3
IFS= read -r reply <&3 || reply=
case $reply in
tty | pipes) ;;
missing)
    if [[ $fallback == yes ]]; then
        echo "bash: $1: command not found" >&2
    else
        echo "mola: $1: not found on the host" >&2
    fi
    exit 127 ;;
error\ *)
    echo "mola: $1: ${reply#error }" >&2
    exit 126 ;;
*)
    echo "mola: the host did not answer" >&2
    exit 126 ;;
esac

# However this command ends, its copies end with it, and with them the
# streams: the host then ends its program.
saved=
trap '[[ -z $saved ]] || stty "$saved"; kill $(jobs -p) 2>/dev/null' EXIT
trap 'exit 143' TERM
trap 'exit 129' HUP
if [[ $reply == tty ]]; then
    # The host program has a terminal of its own, which sees every key.
    saved=$(stty -g)
    stty raw -echo
    # A change of the terminal's size ends the wait below.
    trap : WINCH
fi
# Only the copy holds the input's stream, so that the end of this command's
# input is the end of the host program's.
if [[ $input == yes ]]; then
    cat <&0 >&4 3<&- 5<&- 6<&- &
    copy=$!
fi
exec 4>&-
cat <&5 3<&- 6<&- &
cat <&6 >&2 3<&- 5<&- &
exec 5<&- 6<&-

# The host reports when the program has exited, and closes the output's
# streams, which the copies then end with. A child reads the report: Bash
# runs a trap at once while it waits for a child, and not while it reads.
(
    while IFS= read -r reply <&3; do
        if [[ $reply == exit\ * ]]; then exit "${reply#exit }"; fi
    done
    exit 126
) &
report=$!
sent="$rows $cols"
while :; do
    wait "$report"
    status=$?
    # A trap ended the wait if the child is there still: the terminal has
    # another size, which the host program's gets. Bash loses a signal
    # that comes while it handles one, so the size is read until it stays.
    kill -0 "$report" 2>/dev/null || break
    while read -r rows cols < <(stty size) && [[ "$rows $cols" != "$sent" ]]; do
        sent="$rows $cols"
        printf 'size %d %d\n' "$rows" "$cols" >&3
    done
done
if [[ -n ${copy-} ]]; then kill "$copy" 2>/dev/null; fi
trap - WINCH
wait
exit "$status"
