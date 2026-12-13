package shell

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adrianliechti/mola/internal/hostfs"
	"github.com/adrianliechti/mola/internal/size"
	"github.com/adrianliechti/roomette"
	"github.com/adrianliechti/roomette/vsock"
)

//go:embed guest-init.sh
var initScript []byte

//go:embed guest-session.sh
var sessionScript []byte

//go:embed launch.sh
var launchScript []byte

// The host and the guest talk over AF_VSOCK streams. The guest scripts use
// the same port numbers.
const (
	// The guest serves this.
	guestSessionPort = 1024 // one stream per session

	// The host serves these.
	hostReadyPort = 2000 // open from the guest's start to its shutdown
	hostOpenPort  = 2002 // xdg-open requests
	hostExecPort  = 2003 // commands for the host (mola host)
	hostPathPort  = 2004 // paths to translate (mola path)
)

// The guest's kernel trusts a file's attributes for this long before it asks
// the host again, and keeps file data until the modification time or size
// changes.
const shareTimeout = time.Second

type guestSettings struct {
	Home          string
	DisableDrives bool
	// DisableHost keeps the guest from running the host's commands.
	DisableHost   bool
	NetworkPolicy roomette.NetworkPolicy
	Distro        string
	Kernel        string
	resources
}

func guestSettingsFor(cfg Config) (guestSettings, error) {
	res, err := resourcesFor(cfg, cfg.StateDir)
	if err != nil {
		return guestSettings{}, err
	}
	g := guestSettings{Home: cfg.HomeDir, DisableDrives: runtime.GOOS == "windows" && cfg.DisableDrives,
		DisableHost: cfg.DisableHostCommands, NetworkPolicy: cfg.NetworkPolicy,
		Distro: os.Getenv("ROOMETTE_DISTRO"), Kernel: os.Getenv("ROOMETTE_KERNEL"), resources: res}
	if g.networkMode() == "" {
		return guestSettings{}, fmt.Errorf("unknown network policy %d", g.NetworkPolicy)
	}
	if dir := os.Getenv("ROOMETTE_DIR"); g.Kernel == "" && dir != "" {
		g.Kernel = filepath.Join(dir, "bundle", "roomette.wasm")
	}
	for _, p := range []*string{&g.Distro, &g.Kernel} {
		if *p != "" {
			abs, err := filepath.Abs(*p)
			if err != nil {
				return guestSettings{}, err
			}
			*p = abs
		}
	}
	return g, nil
}

// networkMode names the policy for the worker's command line and for
// sessions that cannot share the same guest.
func (g guestSettings) networkMode() string {
	switch g.NetworkPolicy {
	case roomette.NetworkDefault:
		return "host"
	case roomette.NetworkPublicOnly:
		return "public-only"
	case roomette.NetworkIsolated:
		return "isolated"
	}
	return ""
}

func (g guestSettings) identity() [sha256.Size]byte {
	// Not the disk's limit, which a session may change for the next start
	// (guest.growDisk).
	settings := fmt.Sprintf("%s\x00%t\x00%t\x00%s\x00%s\x00%d\x00%d", g.Home, g.DisableDrives, g.DisableHost, g.Distro, g.Kernel,
		g.CPUs, g.Memory)
	// Preserve the identity of a default guest started by an older worker.
	if g.NetworkPolicy != roomette.NetworkDefault {
		settings += "\x00" + g.networkMode()
	}
	return sha256.Sum256([]byte(settings))
}

// mismatch is the error for a session that asks for other settings than
// the running guest's, g's.
func (g guestSettings) mismatch(want guestSettings) error {
	var diff []string
	if g.Home != want.Home {
		diff = append(diff, fmt.Sprintf("the home %s, not %s", g.Home, want.Home))
	}
	if g.DisableDrives != want.DisableDrives {
		diff = append(diff, map[bool]string{false: "the drives mounted", true: "no drives mounted"}[g.DisableDrives])
	}
	if g.DisableHost != want.DisableHost {
		diff = append(diff, map[bool]string{false: "the host's commands run", true: "no host commands"}[g.DisableHost])
	}
	if g.NetworkPolicy != want.NetworkPolicy {
		diff = append(diff, fmt.Sprintf("network mode %s (requested %s)", g.networkMode(), want.networkMode()))
	}
	if g.Distro != want.Distro || g.Kernel != want.Kernel {
		diff = append(diff, "another Debian image or kernel")
	}
	if g.CPUs != want.CPUs {
		diff = append(diff, fmt.Sprintf("%d CPUs, not %d", g.CPUs, want.CPUs))
	}
	if g.Memory != want.Memory {
		diff = append(diff, fmt.Sprintf("%s of memory, not %s", size.Format(g.Memory), size.Format(want.Memory)))
	}
	what := "other settings"
	// A session of another version of mola may differ in none of these.
	if len(diff) > 0 {
		what += ": " + strings.Join(diff, "; ")
	}
	return fmt.Errorf("the running Debian guest has %s. It keeps them until its last session exits. "+
		"Match them, or set MOLA_HOME to another directory for a separate guest", what)
}

type guest struct {
	ctx     context.Context
	cancel  context.CancelCauseFunc
	sockets *vsock.Device
	// ready closes when the guest's services listen.
	ready chan struct{}
	// stop closes to shut the guest down.
	stop chan struct{}
	done chan struct{}
	err  error

	// disk is the data disk's file, which grows while diskMu is held, to
	// diskLimit at the latest.
	disk      string
	diskMu    sync.Mutex
	diskLimit int64
}

// startGuest boots Debian with the shares, which it closes when the guest
// has stopped.
func startGuest(ctx context.Context, state string, settings guestSettings, shares []*hostfs.Share) *guest {
	ctx, cancel := context.WithCancelCause(ctx)
	g := &guest{ctx: ctx, cancel: cancel, sockets: vsock.New(), ready: make(chan struct{}),
		stop: make(chan struct{}), done: make(chan struct{}),
		disk: filepath.Join(state, "data.ext4"), diskLimit: settings.Disk}
	go func() {
		g.err = g.run(state, settings, shares)
		cause := g.err
		if cause == nil {
			cause = errors.New("Debian stopped before the session completed")
		}
		cancel(cause)
		close(g.done)
	}()
	return g
}

// growDisk grows the data disk to limit, for a session that asks for a
// larger one than the guest started with. The guest sees the disk's new
// size from its next start, whatever limit that has, as a disk does not
// shrink. growDisk returns the new size, or 0 if the disk did not grow.
func (g *guest) growDisk(limit int64) int64 {
	g.diskMu.Lock()
	defer g.diskMu.Unlock()
	// A guest that has yet to make its disk makes it this large.
	g.diskLimit = max(g.diskLimit, limit)
	size, err := growDisk(g.disk, limit)
	if err != nil {
		return 0
	}
	return size
}

// shutdown stops the guest and waits for it. It is called once.
func (g *guest) shutdown() error {
	close(g.stop)
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	select {
	case <-g.done:
		return g.err
	case <-timer.C:
	}
	g.cancel(errors.New("timed out shutting down Debian"))
	<-g.done
	return context.Cause(g.ctx)
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }

// shareTag names a mount for the guest, which mounts the home first.
func shareTag(i int) string {
	if i == 0 {
		return "home"
	}
	return fmt.Sprintf("drive%d", i)
}

func (g *guest) run(state string, settings guestSettings, shares []*hostfs.Share) error {
	// Closing a share removes the files that stood for the guest's FIFOs
	// and sockets, so it comes after the guest has stopped.
	defer func() {
		for _, s := range shares {
			s.Close()
		}
	}()
	image, err := openDebianDisk(settings.Distro)
	if err != nil {
		return fmt.Errorf("open Debian image: %w", err)
	}
	if image.File != nil {
		defer image.File.Close()
	}
	kernel, err := roomette.KernelBytes(settings.Kernel)
	if err != nil {
		return err
	}
	g.diskMu.Lock()
	err = dataDisk(g.disk, kernel, g.diskLimit)
	g.diskMu.Unlock()
	if err != nil {
		return err
	}
	dataFile, err := os.OpenFile(g.disk, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer dataFile.Close()
	stat, err := dataFile.Stat()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(g.ctx)
	// Shell sessions use vsock, including when the guest is isolated.
	network, err := roomette.NewNetworkWithPolicy(ctx, settings.NetworkPolicy)
	if err != nil {
		cancel(nil)
		return err
	}
	var services sync.WaitGroup
	defer func() {
		cancel(nil)
		network.Close()
		g.sockets.Close()
		services.Wait()
	}()
	var stopping atomic.Bool
	mounts := make([]hostfs.Mount, len(shares))
	for i, s := range shares {
		mounts[i] = s.Mount()
	}
	if err := g.serve(ctx, &services, mounts, &stopping, !settings.DisableHost); err != nil {
		return err
	}

	var config strings.Builder
	var guestShares []roomette.Share
	config.WriteString("drives=(")
	for i, s := range shares {
		guestShares = append(guestShares, roomette.Share{Tag: shareTag(i), FS: s, Timeout: shareTimeout})
		if i > 0 {
			fmt.Fprintf(&config, " [%d]=%s", i, quote(s.Mount().Guest))
		}
	}
	config.WriteString(" )\n")
	// The host's certificate authorities, such as a company's, which Debian
	// then trusts too. Without them it trusts its own.
	certs, _ := roomette.HostCertificates()
	files := map[string][]byte{
		"kw/layer/usr/local/bin/":         nil,
		"kw/layer/usr/local/bin/mola":     molaScript,
		"kw/layer/usr/local/bin/xdg-open": []byte(xdgOpen),
		"kw/layer/usr/local/sbin/":        nil,
		"kw/layer/usr/local/sbin/kw-init": initScript,
		"mola-config":                     []byte(config.String()),
		"mola-session":                    sessionScript,
		"mola-launch":                     launchScript,
		"etc/inittab":                     []byte("::sysinit:/bin/sh /mola-rescue\n"),
		"mola-rescue":                     []byte("echo 'Could not mount Debian' >&2\n/bin/busybox cat /run/kw-base >&2\nexec /bin/busybox halt -f\n"),
	}
	if !settings.DisableHost {
		// With it, mola host runs the host's commands, and a session's
		// Bash looks for a missing command on the host.
		files["kw/layer/usr/local/lib/"] = nil
		files["kw/layer/usr/local/lib/mola/"] = nil
		files["kw/layer/usr/local/lib/mola/host"] = hostCommandScript
	}
	var log bytes.Buffer
	err = roomette.Run(ctx, roomette.Config{
		Kernel:       kernel,
		CPUs:         settings.CPUs,
		Memory:       settings.Memory,
		Network:      network,
		Loopback:     settings.NetworkPolicy == roomette.NetworkDefault,
		Certificates: certs,
		Sockets:      g.sockets,
		Shares:       guestShares,
		Disks: []roomette.Disk{
			image,
			// Ordered flushes preserve file system consistency without waiting
			// for the physical disk cache on each guest flush.
			{File: dataFile, Size: stat.Size(), Sync: roomette.SyncOrdered},
		},
		InitFiles: files,
		Console:   &log,
	})
	if cause := context.Cause(ctx); cause != nil {
		err = cause
	}
	if err == nil && !stopping.Load() {
		err = errors.New("Debian stopped unexpectedly")
	}
	if err != nil {
		return fmt.Errorf("%w\n%s", err, strings.TrimSpace(log.String()))
	}
	return nil
}

// serve starts what the host provides to the guest until ctx ends.
func (g *guest) serve(ctx context.Context, services *sync.WaitGroup, mounts []hostfs.Mount, stopping *atomic.Bool, hostCommands bool) error {
	ready, err := g.sockets.Listen(hostReadyPort)
	if err != nil {
		return err
	}
	opener, err := g.sockets.Listen(hostOpenPort)
	if err != nil {
		return err
	}
	context.AfterFunc(ctx, func() { ready.Close() })
	// The guest opens this stream when its services listen, and shuts
	// down when the host closes it.
	services.Go(func() {
		c, err := ready.Accept()
		ready.Close()
		if err != nil {
			return
		}
		defer c.Close()
		close(g.ready)
		select {
		case <-g.stop:
			stopping.Store(true)
		case <-ctx.Done():
		}
	})
	paths, err := g.sockets.Listen(hostPathPort)
	if err != nil {
		return err
	}
	services.Go(func() { serveOpen(ctx, opener, mounts) })
	services.Go(func() { servePaths(ctx, paths, mounts) })
	if hostCommands {
		commands, err := g.sockets.Listen(hostExecPort)
		if err != nil {
			return err
		}
		services.Go(func() { serveHostCommands(ctx, commands, mounts) })
	}
	return nil
}
