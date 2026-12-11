#!/bin/bash
# mola: what the host does for the guest by name: it runs its commands, and
# tells its paths.
usage() {
    cat <<'END'
Usage: mola host COMMAND [ARG...]
       mola path [-g | -m] PATH...

  host   Run the host's command as this one: with this command's input,
         output and exit status, in the host's directory for this one.
  path   Print the host's path of each guest path.
           -g, --guest   Print the guest's path of each host path.
           -m, --mixed   Print a Windows path with forward slashes.
END
}
case ${1-} in
host)
    shift
    # A guest that may not run the host's commands has no bridge to them.
    if [[ ! -x /usr/local/lib/mola/host ]]; then
        echo "mola: this guest does not run the host's commands" >&2
        exit 126
    fi
    exec /usr/local/lib/mola/host "$@" ;;
path) shift ;;
-h | --help)
    usage
    exit 0 ;;
*)
    usage >&2
    exit 2 ;;
esac

if [[ ${1-} != --stream ]]; then
    mode=host
    while [[ $# -gt 0 ]]; do
        case $1 in
        -g | --guest) mode=guest ;;
        -m | --mixed) mode=mixed ;;
        --)
            shift
            break ;;
        -*)
            usage >&2
            exit 2 ;;
        *) break ;;
        esac
        shift
    done
    if [[ $# == 0 ]]; then
        usage >&2
        exit 2
    fi
    # The host answers on a stream to its port 2004.
    exec /usr/bin/kwbox vsock open 3=2004 -- /bin/bash "$0" path --stream "$mode" "$@"
fi
mode=$2
shift 2
paths=()
for path; do
    # The host has what a link of Debian's leads to, and not always the
    # link. A host path is the host's to read.
    if [[ $mode != guest ]]; then path=$(realpath -m -- "$path" 2>/dev/null) || path=; fi
    paths+=("$path")
done
printf '%s\0' 1 "$mode" "$#" "${paths[@]}" >&3
status=0
for path; do
    IFS= read -r -d '' reply <&3 || reply="-the host did not answer"
    if [[ $reply == +* ]]; then
        printf '%s\n' "${reply#+}"
    else
        echo "mola: $path: ${reply#-}" >&2
        status=1
    fi
done
exit "$status"
