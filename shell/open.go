package shell

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/mola/internal/hostfs"
)

// The guest's xdg-open hands its argument to the host. A relative path has
// already been made absolute. Exit code 2 means a missing file and 4 a
// failed action, as with the freedesktop.org xdg-open.
const xdgOpen = `#!/bin/bash
# mola: open a URL, file or directory with the host's default application.
if [[ $# != 1 || $1 == -* ]]; then
    echo "Usage: xdg-open { file | URL }" >&2
    exit 1
fi
target=$1
case $target in
file://*)
    target=${target#file://}
    target=${target#localhost}
    printf -v target '%b' "${target//%/\\x}" ;;
[A-Za-z]*:*) [[ ${target%%:*} =~ ^[A-Za-z][A-Za-z0-9+.-]*$ ]] || target=$(realpath -m -- "$target") ;;
*) target=$(realpath -m -- "$target") ;;
esac
if [[ $target == /* && ! -e $target ]]; then
    echo "xdg-open: file '$1' does not exist" >&2
    exit 2
fi
# The host answers on a stream to its port 2002.
/usr/bin/kwbox vsock open 3=2002 -- /bin/bash -c '
printf "%s\\0" "$1" >&3
IFS= read -r reply <&3
[[ $reply == ok ]] && exit 0
echo "xdg-open: ${reply:-the host did not answer}" >&2
exit 4' xdg-open "$target" || exit 4
`

// openHost starts the host's default application. Tests replace it.
var openHost = hostOpen

// serveOpen answers xdg-open requests until ctx ends. It opens web and mail
// links and the files and directories that the guest shares with the host.
func serveOpen(ctx context.Context, ln net.Listener, mounts []hostfs.Mount) {
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	var requests sync.WaitGroup
	defer requests.Wait()
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		requests.Go(func() {
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(30 * time.Second))
			target, err := bufio.NewReader(io.LimitReader(c, 8192)).ReadString(0)
			if err != nil {
				return
			}
			reply := "ok"
			if err := openOnHost(mounts, strings.TrimSuffix(target, "\x00")); err != nil {
				reply = strings.ReplaceAll(err.Error(), "\n", " ")
			}
			fmt.Fprintln(c, reply)
		})
	}
}

func openOnHost(mounts []hostfs.Mount, target string) error {
	if !strings.HasPrefix(target, "/") {
		u, err := url.Parse(target)
		if err != nil || u.Scheme == "" {
			return fmt.Errorf("cannot open %q", target)
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https", "mailto":
			return openHost(target)
		}
		return fmt.Errorf("%s: links of this kind do not open on the host", u.Scheme)
	}
	host, ok := hostfs.HostPath(mounts, target)
	if !ok {
		return fmt.Errorf("%s is not in a directory shared with the host", target)
	}
	if _, err := os.Stat(host); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s does not exist on the host", target)
		}
		return err
	}
	return openHost(host)
}
