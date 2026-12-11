package shell

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/adrianliechti/mola/internal/hostfs"
	"github.com/adrianliechti/mola/internal/size"
	"github.com/adrianliechti/mola/internal/worker"
	"github.com/gofrs/flock"
	"golang.org/x/crypto/ssh"
)

const sessionChannel = "mola-session-v1"

type workerEndpoint struct {
	Port       int
	HostKey    []byte
	ClientSeed []byte
}

type workerStartup struct {
	Busy  bool
	Error string
}

type sessionResult struct {
	Code  int
	Error string
}

func writeStartup(w io.Writer, reply workerStartup) {
	_ = json.NewEncoder(w).Encode(reply)
}

func workerLock(state string) *flock.Flock {
	return flock.New(filepath.Join(state, "session.lock"))
}

const endpointFile = "session.json"

func endpointPath(state string) string {
	return filepath.Join(state, endpointFile)
}

func connectWorker(parent context.Context, mode worker.Mode, state string, settings guestSettings) (*ssh.Client, error) {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	for {
		if client, err := dialWorker(ctx, state); err == nil {
			return client, nil
		}
		// Only the worker holds this lock while its guest owns data.ext4.
		// A probe avoids spawning repeatedly while a guest is shutting down.
		lock := workerLock(state)
		free, err := lock.TryLock()
		if err != nil {
			return nil, err
		}
		if free {
			if err := lock.Unlock(); err != nil {
				return nil, err
			}
			if err := launchWorker(ctx, mode, state, settings); err != nil {
				return nil, err
			}
			continue
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("no %s guest available in %s: %w", settings.system(), state, context.Cause(ctx))
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func readWorkerEndpoint(state string) (workerEndpoint, error) {
	// Root opens files with delete sharing on Windows, so the worker can
	// remove its endpoint while clients are trying to connect.
	root, err := os.OpenRoot(state)
	if err != nil {
		return workerEndpoint{}, err
	}
	defer root.Close()
	f, err := root.Open(endpointFile)
	if err != nil {
		return workerEndpoint{}, err
	}
	defer f.Close()
	var ep workerEndpoint
	if err := json.NewDecoder(io.LimitReader(f, 8192)).Decode(&ep); err != nil {
		return workerEndpoint{}, err
	}
	if ep.Port <= 0 || ep.Port > 65535 || len(ep.ClientSeed) != ed25519.SeedSize {
		return workerEndpoint{}, errors.New("invalid guest endpoint")
	}
	return ep, nil
}

func dialWorker(ctx context.Context, state string) (*ssh.Client, error) {
	ep, err := readWorkerEndpoint(state)
	if err != nil {
		return nil, err
	}
	hostKey, err := ssh.ParsePublicKey(ep.HostKey)
	if err != nil {
		return nil, err
	}
	key, err := ssh.NewSignerFromKey(ed25519.NewKeyFromSeed(ep.ClientSeed))
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(ep.Port))
	dialer := net.Dialer{Timeout: time.Second}
	conn, err := dialer.DialContext(ctx, "tcp4", addr)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	sc, channels, requests, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{
		User:            "mola",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(key)},
		HostKeyCallback: ssh.FixedHostKey(hostKey),
	})
	if err != nil {
		conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return ssh.NewClient(sc, channels, requests), nil
}

func launchWorker(ctx context.Context, mode worker.Mode, state string, settings guestSettings) error {
	if err := ctx.Err(); err != nil {
		return context.Cause(ctx)
	}
	var reply workerStartup
	if mode == worker.Subprocess {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		args := []string{worker.Argument, "--home", settings.Home}
		if settings.DisableDrives {
			args = append(args, "--no-drives")
		}
		if settings.DisableHost {
			args = append(args, "--no-host-commands")
		}
		r, w, err := os.Pipe()
		if err != nil {
			return err
		}
		defer r.Close()
		cmd := exec.Command(exe, args...)
		// The worker resolves its settings as this process did.
		cmd.Env = append(os.Environ(), "MOLA_HOME="+state, settingEnv(settingDistro)+"="+settings.Distro, roometteDistro+"=",
			"ROOMETTE_KERNEL="+settings.Kernel, "ROOMETTE_DIR=",
			fmt.Sprintf("%s=%d", settingEnv(settingCPUs), settings.CPUs),
			fmt.Sprintf("%s=%dK", settingEnv(settingMemory), settings.Memory>>10),
			fmt.Sprintf("%s=%dK", settingEnv(settingDisk), settings.Disk>>10))
		cmd.Stdout = w
		detachWorker(cmd)
		err = cmd.Start()
		w.Close()
		if err != nil {
			return err
		}
		go cmd.Wait()
		stop := context.AfterFunc(ctx, func() { r.Close() })
		defer stop()
		if err := json.NewDecoder(r).Decode(&reply); err != nil {
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			return fmt.Errorf("start %s guest process: %w", settings.system(), err)
		}
	} else {
		ready := make(chan workerStartup, 1)
		go serveWorker(context.WithoutCancel(ctx), state, settings, func(reply workerStartup) { ready <- reply })
		select {
		case reply = <-ready:
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
	if reply.Error != "" {
		return errors.New(reply.Error)
	}
	return nil
}

type workerServer struct {
	listener net.Listener
	guest    *guest
	settings guestSettings
	ssh      *ssh.ServerConfig
	done     chan struct{}
	exitErr  error
	wg       sync.WaitGroup

	mu      sync.Mutex
	active  int
	closing bool
}

func serveWorker(ctx context.Context, state string, settings guestSettings, notify func(workerStartup)) error {
	return serveMountedWorker(ctx, state, settings, hostMounts(settings), notify)
}

func serveMountedWorker(ctx context.Context, state string, settings guestSettings, mounts []hostfs.Mount, notify func(workerStartup)) (err error) {
	notified := false
	defer func() {
		if !notified && err != nil {
			notify(workerStartup{Error: err.Error()})
		}
	}()
	lock := workerLock(state)
	ok, err := lock.TryLock()
	if err != nil {
		return err
	}
	if !ok {
		notified = true
		notify(workerStartup{Busy: true})
		return nil
	}
	defer lock.Unlock()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer ln.Close()
	ep, config, err := workerIdentity(ln.Addr().(*net.TCPAddr).Port)
	if err != nil {
		return err
	}
	path := endpointPath(state)
	if err := atomicFile(path, func(f *os.File) error {
		if err := restrictWorkerEndpoint(f); err != nil {
			return err
		}
		return json.NewEncoder(f).Encode(ep)
	}); err != nil {
		return err
	}
	shares, err := openShares(mounts)
	if err != nil {
		os.Remove(path)
		return err
	}
	s := workerServer{
		listener: ln, guest: startGuest(ctx, state, settings, shares), settings: settings,
		ssh: config, done: make(chan struct{}),
	}
	notified = true
	notify(workerStartup{})
	stop := context.AfterFunc(ctx, s.stop)
	defer stop()
	// A launcher can be interrupted before it attaches.
	idle := time.AfterFunc(10*time.Second, s.stopIfIdle)
	defer idle.Stop()
	for {
		conn, err := ln.Accept()
		if err != nil {
			break
		}
		s.mu.Lock()
		if s.closing {
			s.mu.Unlock()
			conn.Close()
			break
		}
		s.active++
		s.mu.Unlock()
		s.wg.Go(func() { s.handle(conn) })
	}
	s.exitErr = s.guest.shutdown()
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) && s.exitErr == nil {
		s.exitErr = err
	}
	if err := lock.Unlock(); s.exitErr == nil {
		s.exitErr = err
	}
	close(s.done)
	s.wg.Wait()
	return s.exitErr
}

func workerIdentity(port int) (workerEndpoint, *ssh.ServerConfig, error) {
	_, host, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return workerEndpoint{}, nil, err
	}
	hostKey, err := ssh.NewSignerFromKey(host)
	if err != nil {
		return workerEndpoint{}, nil, err
	}
	_, client, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return workerEndpoint{}, nil, err
	}
	clientKey, err := ssh.NewSignerFromKey(client)
	if err != nil {
		return workerEndpoint{}, nil, err
	}
	config := &ssh.ServerConfig{
		PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if meta.User() != "mola" || !bytes.Equal(clientKey.PublicKey().Marshal(), key.Marshal()) {
				return nil, errors.New("invalid session key")
			}
			return nil, nil
		},
	}
	config.AddHostKey(hostKey)
	return workerEndpoint{Port: port, HostKey: hostKey.PublicKey().Marshal(), ClientSeed: client.Seed()}, config, nil
}

func (s *workerServer) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closing = true
	s.listener.Close()
}

func (s *workerServer) stopIfIdle() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == 0 {
		s.closing = true
		s.listener.Close()
	}
}

func (s *workerServer) release() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active--
	if s.active != 0 {
		return false
	}
	s.closing = true
	s.listener.Close()
	return true
}

func (s *workerServer) handle(conn net.Conn) {
	defer conn.Close()
	released := false
	defer func() {
		if !released {
			s.release()
		}
	}()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, channels, globalRequests, err := ssh.NewServerConn(conn, s.ssh)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(globalRequests)
	next, ok := <-channels
	if !ok {
		return
	}
	if next.ChannelType() != sessionChannel {
		_ = next.Reject(ssh.UnknownChannelType, "invalid session request")
		return
	}
	ch, requests, err := next.Accept()
	if err != nil {
		return
	}
	defer ch.Close()
	code := 1
	var req sessionRequest
	decoder := json.NewDecoder(io.LimitReader(ch, 8<<20))
	switch {
	case decoder.Decode(&req) != nil:
		err = errors.New("invalid session request")
	case req.Guest != s.settings.identity():
		err = s.settings.mismatch(req.Settings)
	default:
		_ = conn.SetDeadline(time.Time{})
		// A session may let the disk grow larger than the guest's settings
		// do. It grows now, and the guest sees that from its next start.
		if req.Settings.Disk > s.settings.Disk {
			if n := s.guest.growDisk(req.Settings.Disk); n > 0 {
				eol := "\n"
				if req.Terminal {
					eol = "\r\n"
				}
				_, _ = fmt.Fprintf(ch.Stderr(), "mola: the disk grew to %s, which %s sees from its next start%s",
					size.Format(n), s.settings.system(), eol)
			}
		}
		// The request is the first value on stdin. Preserve any input
		// bytes that the decoder read along with it.
		in := io.MultiReader(decoder.Buffered(), ch)
		code, err = s.guest.session(req, in, ch, requests)
	}
	released = true
	if s.release() {
		// The last session waits for a clean unmount and lock release.
		<-s.done
		if err == nil && s.exitErr != nil {
			code, err = 1, s.exitErr
		}
	}
	// A client which stopped reading must not keep the worker alive.
	_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	res := sessionResult{Code: code}
	if err != nil {
		res.Error = err.Error()
	}
	body, _ := json.Marshal(res)
	_, _ = ch.SendRequest("mola-result", false, body)
}
