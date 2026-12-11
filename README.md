# mola

Mola runs Debian Bash on macOS, Linux, or Windows with an ARM64 or x86-64 processor. The Go executable boots an ARM64 Debian guest using the Roomette runtime, or another distro's image from a file, such as [Rocky Linux 10](#rocky-linux). Your host home is mounted read-write at `/home/user`. On Windows, local drives are also mounted read-write at `/mnt/c`, `/mnt/d`, and so on. Files you create, edit, rename, or delete there change immediately on the host.

## Build and run

Use Go 1.26 or later. The build fetches the pinned `github.com/adrianliechti/roomette` module.

```sh
go build -trimpath -ldflags=-s .
./mola
```

On Windows, run `.\mola.exe` from PowerShell. The executable contains both the kernel and the read-only Debian filesystem. You can copy it to another machine with the same OS and CPU and start Bash offline on the first launch. The guest reads Debian directly from the executable.

Run `sudo apt update` before looking up or installing new packages in a fresh guest. The bundled image starts with empty APT package lists and disables APT's generated binary caches. Package lists fetched with `apt update` are kept on the writable guest disk.

Debian trusts the certificate authorities that the host trusts, such as a company's root for a proxy that inspects TLS: macOS's keychains, Windows' certificate stores, or on Linux the files that `SSL_CERT_FILE` and `SSL_CERT_DIR` name or the distribution's bundle. They are in `/usr/local/share/ca-certificates`, and `update-ca-certificates` runs at a start when they changed. Programs that bring a bundle of their own, such as Node.js and Python's `certifi`, read Debian's only when told: `NODE_EXTRA_CA_CERTS` and `REQUESTS_CA_BUNDLE` set to `/etc/ssl/certs/ca-certificates.crt`.

Each session gets the host's `LANG`, `LANGUAGE`, and `LC_*` settings. A locale that Debian lacks, such as `de_CH.UTF-8` or macOS's `LC_CTYPE=UTF-8`, becomes `C.UTF-8`, which keeps UTF-8 text. Without a host setting, `LANG` is `C.UTF-8`. Sessions also get the host's proxy servers as `http_proxy`, `https_proxy`, `ftp_proxy`, and `all_proxy`, in lower and upper case: the host's variables, or where it sets none, the proxy servers of macOS's or Windows' network settings (an automatic configuration, PAC, is not read). A proxy on the host's loopback is reached through the host address, and `no_proxy` adds `localhost` and the guest's and the host's addresses to the host's list. `XDG_RUNTIME_DIR` is `/run/user/1000`, a directory in guest memory, so sockets that programs such as `gpg-agent` create stay out of the shared home.

If you launch from inside your host home, Bash opens in the matching directory. For example, starting in `C:\Users\Adrian\src` on Windows opens `/home/user/src`. On Windows, starting elsewhere on a local drive opens the matching drive directory, so `D:\src` opens `/mnt/d/src`. Starting anywhere else opens `/home/user`. Bash runs as Debian's `user` account with passwordless `sudo`. Type `exit` or press Ctrl-D to close the session.

## Embed in a Go CLI

Import `github.com/adrianliechti/mola/cli` to add a shell subcommand with the same flags and terminal behavior as the standalone executable. After your CLI has consumed the subcommand name, pass the remaining arguments to `Run`.

```go
import (
    "context"

    "github.com/adrianliechti/mola/cli"
)

func runShell(ctx context.Context, args []string) (int, error) {
    return (cli.Command{Name: "mytool shell"}).Run(ctx, args)
}
```

For example, `mytool shell` opens Bash and `mytool shell -c 'exit 7'` returns exit code 7 with a nil error. The caller handles signals, errors, and process exit. The kernel and Debian image are linked into the calling binary.

To run a specific command or capture output, import `github.com/adrianliechti/mola/shell` and call `shell.Run` directly.

```go
import (
    "bytes"
    "context"

    "github.com/adrianliechti/mola/shell"
)

func debianVersion(ctx context.Context) (string, int, error) {
    var out bytes.Buffer
    code, err := shell.Run(ctx, shell.Config{Stdout: &out}, "cat", "/etc/debian_version")
    return out.String(), code, err
}
```

`Config.HomeDir` selects the host share, `Config.DisableDrives` leaves out the Windows drives, `Config.Dir` sets the Linux working directory, and `Config.StateDir` selects a persistent disk directory for your application. `Config.CPUs`, `Config.Memory`, and `Config.DiskSize` override the guest's resources, described below. Pass `os.Stdin`, `os.Stdout`, and `os.Stderr` for an interactive session. The command adapter supplies these by default. If an embedding application starts the shared guest, that application process owns the guest. The standalone executable starts its guest in a separate background process.

## Commands and storage

```sh
./mola -- uname -m
./mola -c 'printf "%s\n" "$HOME" "$PWD"'
printf 'hello\n' | ./mola -- tr a-z A-Z
./mola --cd /tmp
./mola --home .
./mola --cpus 4 --memory 8G --disk 256G
./mola --distro shell/assets/rhel.erofs.zst
```

Use `--distro IMAGE` to boot an image file in place of the embedded Debian, such as [Rocky Linux](#rocky-linux)'s. Use `--home DIR` to mount a specific host directory as the guest home. Use `--no-drives` to keep Windows drives out of `/mnt`, and `--no-host-commands` to keep Debian from [running the host's commands](#run-the-hosts-commands). Use `--cpus`, `--memory`, and `--disk` to size the guest. Terminal sessions support Bash history, job control, and window resizing. Piped commands preserve stdin, stdout, stderr, and the guest exit code.

The home and drive mounts are virtio-fs shares that access files with the host account's permissions. Debian asks the host about a file again after a second, so a change that a host program makes shows up within that time, and it keeps what it has read of a file until the file's modification time or size changes. Directory listings skip protected Windows profile junctions such as `Application Data`. Filename case and available permission bits follow the host filesystem. Mola mounts fixed, removable, and RAM drives that are readable when the guest boots. It skips network and optical drives. Absolute symlinks between the home and the drives are translated in both directions.

`flock` and `fcntl` record locks work in the mounts, so SQLite databases and lock files there behave as on a Linux disk. The locks coordinate guest processes only, and host programs do not see them. FIFOs and Unix sockets also work. Data passes through the guest kernel, so a host program cannot connect to them. While the guest runs, the host shows an empty file in place of each FIFO or socket. Mola removes these files when the guest shuts down. Files in the mounts belong to the Debian user. One that `root` creates, or that `chown` gives to another user, keeps that owner until the guest shuts down, because the host stores none.

Debian files outside the mounted home and temporary filesystems persist on a disk at `~/.mola/data.ext4` (`%USERPROFILE%\.mola\data.ext4` on Windows). It is a sparse file, which takes the host's space for what Debian keeps there, and a file deleted in Debian gives its space back at once. At each start the disk grows, in steps of 4 GiB, to what it holds and what the host's drive has free, up to 128 GiB (`--disk`, below), so that Debian finds its disk full before the host's drive is. It never shrinks. Growing a disk takes a fraction of a second at that start, for Debian to grow its file system, and a few MiB on the host. A disk of an earlier version, 4 GiB, grows too. On a drive without sparse files, such as exFAT or HFS+, the disk stays at 4 GiB.

To start Debian over from the image, run `sudo kw-overlay discard debian` and exit every session. The next start sets the changes aside in `/data/distros/debian/discarded-TIME`, and deleting that directory gives its space back to the host. Deleting `data.ext4` while no session runs starts over with an empty disk.

Run `mola` in two terminals to open two shells in the same Debian guest. They see each other's filesystem changes immediately, including installed packages. Closing either terminal leaves the other shell running. The guest shuts down after the last session exits and reuses the same disk on the next launch. Sessions that share a state directory use the same home mount, drive settings, host command setting, image, CPUs, and memory. Set `MOLA_HOME` to a different directory for a separate guest.

| Setting | Purpose |
| --- | --- |
| `MOLA_HOME` | Override the default `.mola` directory in your user profile for the writable guest disk and session state. |
| `MOLA_DISTRO` | An image file to boot in place of the embedded Debian, such as `rhel.erofs.zst`: compressed as `build.sh` makes it, or an uncompressed erofs. |
| `MOLA_CPUS` | The guest's CPUs, from 1 to 16. |
| `MOLA_MEMORY` | The guest's memory, such as `8G`, from 64 MiB to 128 GiB. |
| `MOLA_DISK` | The most that the disk grows to, such as `256G`, at least 4 GiB. |
| `ROOMETTE_DISTRO` | Roomette's name for `MOLA_DISTRO`, which comes first. |
| `ROOMETTE_KERNEL` | Override the embedded kernel bundle. |
| `ROOMETTE_DIR` | Load the kernel from a Roomette checkout's `bundle/roomette.wasm`. |

## CPUs, memory, and disk

The guest has half of the host's logical processors, at least 1 and at most 8, and half of the host's memory, at least 2 GiB and at most 8 GiB. On Windows it has a quarter of the memory. Debian's programs run on all of its CPUs at once, on ARM64 and x86-64 hosts alike, but each CPU translates the code that it runs for itself, and the guest's kernel keeps its CPUs in step, so the same work takes more of the host on more CPUs. On a 4-core x86-64 host, a guest with 4 CPUs ran its first command 0.54 s after `mola` started instead of 0.39 s with one, and held 380 MiB of the host's memory when idle instead of 286 MiB, and 700 MiB instead of 380 MiB after `xz -T0` and 64 `gzip` pipelines through `xargs -P`. That work took from 6 % more processor time, for the pipelines, to 50 % more, for `xz`, and half as long when the host had processors to spare. Half of the processors leaves the rest to the host's own programs, and on Apple silicon is about its performance cores.

Only the memory that Debian uses takes the host's, and what it frees goes back within seconds. The kernel's record of every page stays, about 2 % of the guest's memory: with 4 CPUs, a guest of 3 GiB held 370 MiB when idle, one of 8 GiB 490 MiB, and one of 32 GiB 860 MiB. On Windows, all of the guest's memory counts against what the system can commit, its memory and page file, from the start, used or not, which is why the guest has less of it there.

Set `--cpus`, `--memory`, and `--disk` for one guest, `MOLA_CPUS`, `MOLA_MEMORY`, and `MOLA_DISK` for every guest that a shell starts, or keep them in a file `config` in the state directory (`~/.mola/config`, or `%USERPROFILE%\.mola\config`), one setting a line. The disk's setting is the most that it grows to. A flag comes before a variable, and a variable before the file. Sizes take K, M, G, or T, for KiB, MiB, GiB, or TiB.

```
# ~/.mola/config
cpus = 4
memory = 8G
disk = 256G
```

A guest keeps its CPUs and memory until its last session exits. A session that asks for others fails, and says how they differ. A session that lets the disk grow more joins the guest: the disk grows at once, the session says so, and Debian sees the new size from its next start. A lower limit changes nothing, as the disk does not shrink.

## One localhost

Debian and the host share `localhost`, in both directions, for TCP and UDP, over `127.0.0.1` and `::1`. A port belongs to the side that listens on it.

For an HTTP server on host port 8080, run the following from your host shell.

```sh
./mola -- curl http://localhost:8080/
```

For a server started in Debian on port 3000, open `http://localhost:3000/` on the host. This includes services bound only to Debian's own loopback, which many development servers use by default. A port appears on the host within about a second of the service listening, and goes when the service stops or the guest shuts down.

- Where both sides listen on a port, each side reaches its own. A port that the host already serves is not opened for the guest.
- A port that neither side has is refused at once, as on one machine.
- UDP works the same way for the ports that a program chose itself (below 32768).
- A container with a network of its own, such as one on Docker's default bridge inside Debian, keeps its own `localhost`. Its published ports (`-p`) are Debian's, and so the host's too. A container with `--network host` shares the host's `localhost` with Debian.
- The host is also at `192.168.127.254` from Debian and from containers inside it, for anything that listens on the host's loopback.

## Run the host's commands

A command that Debian does not have runs on the host, if the host has it on its `PATH`. This works in Bash, in Bash scripts, and for a command given to `mola` itself. Debian's own commands always come first.

```sh
explorer.exe .                 # Windows: this directory in Explorer
ipconfig.exe | grep IPv4       # a host program's output in a Debian pipe
pbpaste | jq . | pbcopy        # macOS: format the clipboard's JSON
mola host docker ps            # the host's command by name, whatever Debian has
```

The host program is the command, as a Windows program is in WSL:

- Its input, output, and error are the command's, so pipes and redirections work, and its exit status is the command's.
- It starts in the host's directory for the current one: `/home/user/src` is `src` in the host home, and `/mnt/d/src` is `D:\src`. From a directory that the host does not have, such as `/tmp`, it starts in the shared home.
- Arguments pass as they are. A relative path works because of the directory. An absolute Debian path, such as `/home/user/notes.txt`, is not a path of the host's: [`mola path`](#translate-paths) gives the host's.
- It has the host's environment, as it was when the guest started, and not Debian's. To pass variables, name them in `MOLAENV`, separated by colons. The syntax is `WSLENV`'s: `/p` after a name translates a path to the host's, and `/l` a list of paths.
- At a terminal, the host program gets the terminal's size, keystrokes, and Ctrl-C. On Windows 10 version 1809 and later, Mola uses ConPTY, so interactive programs such as the Node.js REPL and Wingman can use the console. Redirecting input or output, or running on an older Windows version, uses pipes.
- The host program ends when the command does: when you interrupt it, or when the session closes.

For example, on Windows with the home `C:\Users\me` and drive `D:`:

```sh
export PROJECT=~/src/app EXTRA=~/bin:/mnt/d/tools
cmd.exe /c echo %PROJECT%                     # %PROJECT%: the host does not have it
MOLAENV=PROJECT cmd.exe /c echo %PROJECT%     # /home/user/src/app
MOLAENV=PROJECT/p cmd.exe /c echo %PROJECT%   # C:\Users\me\src\app
MOLAENV=EXTRA/l cmd.exe /c echo %EXTRA%       # C:\Users\me\bin;D:\tools
export MOLAENV=GOFLAGS:PROJECT/p:EXTRA/l      # for every host command after it
```

A variable must be exported, or set on the command's line, as `MOLAENV` is above. A path outside the shared directories stays as it is. `/u` leaves a variable out, as in WSL, where it is for the other direction, and `/w` changes nothing. A variable of `MOLAENV` replaces the host's of that name.

On Windows the `.exe` is optional: `notepad` finds `notepad.exe`, and `code` finds `code.cmd`. Only Bash looks on the host, and only for a name without a slash. Other shells and programs such as `make` do not, which also keeps a build from finding the host's compiler: use `mola host` there. `mola host COMMAND` runs the host's command even where Debian has one of that name.

A program in Debian can run any program of the host's this way, as you. Debian already writes to your home, so this adds little, but `--no-host-commands` turns it off for a guest: Bash then reports such a command as not found, and `mola host` refuses.

### Translate paths

`mola path` prints the host's path of a Debian path, and `mola path -g` Debian's path of a host path, as `wslpath` does in WSL. A path outside the shared directories has none.

```sh
mola path ~/src/app            # /Users/me/src/app, or C:\Users\me\src\app
mola path -m .                 # Windows, with forward slashes: C:/Users/me/src
mola path -g 'D:\data\in.csv'  # /mnt/d/data/in.csv
notepad.exe "$(mola path ~/notes.txt)"
```

A relative path is made absolute first, and a link of Debian's is followed. With `-g`, a relative path stays relative, with Debian's slashes.

## Open files and links on the host

`xdg-open` in Debian opens an `http`, `https`, or `mailto` link in the host's default application. It opens files and directories in the shared home and drives the same way, so `xdg-open .` shows the current directory in Finder or Explorer. `BROWSER` is set to `xdg-open` for programs that read it, such as Python's `webbrowser`. Files outside the shared directories and other kinds of links are refused.

## Rocky Linux

Mola can boot [Rocky Linux 10](https://rockylinux.org), a rebuild of Red Hat Enterprise Linux 10, from an image file. The executable embeds only Debian. The repository has the Rocky image, `shell/assets/rhel.erofs.zst` (about 75 MB), so point Mola at it:

```sh
./mola --distro shell/assets/rhel.erofs.zst
```

To use the image outside the repository, copy that one file. Docker rebuilds it, as [below](#rebuild-the-bundled-assets).

`MOLA_DISTRO` names the image for every guest that a shell starts, and `distro` in the state directory's [config file](#cpus-memory-and-disk) for that directory's guest, relative to it or with `~` to your home: `distro = ~/images/rhel.erofs.zst`. A flag comes before the variable, and the variable before the file. Mola's messages call an image file's system Linux. The home, the drives, the shared `localhost`, the host's commands, `mola path` and `xdg-open` work as they do with Debian.

The image is Rocky's `rockylinux:10-minimal` with `dnf` and the command-line tools that the Debian image has, Perl among them, less `htop`. It differs from Debian where RHEL does:

- `sudo dnf install PACKAGE` installs from Rocky's BaseOS and AppStream repositories. The image keeps no package metadata, so the first `dnf` command downloads it to the data disk. Weak dependencies and documentation are left out, as recommends and documentation are in Debian. `microdnf` is there too.
- EPEL has what RHEL leaves out, such as `htop`: `sudo dnf config-manager --set-enabled crb` and `sudo dnf install epel-release`.
- The `user` account is in the `wheel` group, with passwordless `sudo`.
- The host's certificate authorities are in `/etc/pki/ca-trust/source/anchors`, and `update-ca-trust` runs at a start when they changed. The bundle for Node.js and Python's `certifi` is `/etc/pki/tls/certs/ca-bundle.crt`.
- Nothing runs systemd, and RHEL's packages start their services only through it: start an installed service's daemon yourself.
- RHEL's Bash reads `/etc/bashrc` only when `~/.bashrc` does, and the home is the host's. A session's Bash reads it first, then `~/.bashrc`, as Debian's reads `/etc/bash.bashrc`, so it has Mola's prompt.

The data disk keeps Rocky Linux's changes apart from Debian's, in `/data/distros/rocky`: `sudo kw-overlay discard rocky` starts Rocky Linux over. A state directory has one guest at a time, which keeps its image until its last session exits, so to switch between Debian and Rocky Linux, exit every session first, or give each its own `MOLA_HOME`.

## Kubernetes

[`examples/kubernetes/kube.sh`](examples/kubernetes/kube.sh) runs a Kubernetes cluster of one node in Debian (not Rocky Linux), set up with kubeadm: containerd and runc, the kubelet, and the bridge plugin for the pods' network. Debian has no systemd here, so the script starts containerd and the kubelet itself, and the cluster runs for as long as the script does.

kubeadm needs 2 CPUs and 1700 MB of memory, more than a small host's defaults may give the guest. Ask for them in the config file ([CPUs, memory, and disk](#cpus-memory-and-disk)), which every session of the guest reads, rather than with flags, which each session would need:

```
# ~/.mola/config
cpus = 2
memory = 4G
```

Then start the cluster from a checkout of mola in your home:

```sh
./mola -- examples/kubernetes/kube.sh up
```

The first `up` installs containerd 2 with runc from Docker's packages for Debian, as Kubernetes' documentation suggests (Debian's own containerd 1.7 lacks what kubeadm checks for), and kubeadm, the kubelet, kubectl, crictl and the CNI plugins from pkgs.k8s.io, Kubernetes 1.37 unless `KUBERNETES` names another minor release such as `v1.36`. It pulls the control plane's images, runs `kubeadm init`, lets the node run pods too, and writes `~/.kube/mola.conf`, which reaches the API server on the shared `localhost`: `kubectl` works with it in Debian and on the host alike. In another terminal, with kubectl on the host or in a second session of Debian:

```sh
export KUBECONFIG=~/.kube/mola.conf
kubectl get nodes,pods -A
kubectl apply -f examples/kubernetes/demo.yaml
kubectl get pods
kubectl exec cpu-hog -- cat /sys/fs/cgroup/cpu.max /sys/fs/cgroup/cpu.stat
kubectl port-forward service/hello 8080:80
```

On a 4-core x86-64 host, with 2 CPUs and 4 GiB, the first `up` in a new guest took 103 s: 33 s for the packages, 25 s for the images and 40 s for `kubeadm init`, and the node was Ready then. CoreDNS and kube-proxy ran 9 s later, and the demo's web server 10 s after `kubectl apply`. Its `memory-hog` ended `OOMKilled` at its limit of 64 MiB, and its `cpu-hog`, which would take a whole CPU, got the fifth of one that its limit of `200m` allows: `cpu.max` was `20000 100000`, and it ran for 7.2 s in 36 s. Debian used 1 GiB of its memory for the cluster and the demo, and the host's process held 2.9 GiB. A later `up` had the cluster back in 26 to 45 s, and stopping it took 5 to 10 s.

- Ctrl-C, or `examples/kubernetes/kube.sh down` in another session, stops the cluster: the kubelet, then the pods, then containerd. The guest shuts down after its last session as always, so closing the terminal of `up` stops the cluster too. To keep it in the background, run `./mola -- examples/kubernetes/kube.sh up > kube.log 2>&1 &`. The next `up` starts the same cluster again, and `kube.sh reset` removes it, with its images and settings, and keeps the packages.
- The cluster's state lives on the data disk: etcd, the certificates and the kubelet's files where kubeadm puts them, and containerd's images and containers in `/data/kubernetes/containerd`, because containerd's overlay snapshotter cannot put its layers on the overlay that is Debian's root. containerd and the kubelet log to `/var/log/kubernetes`.
- The kubelet uses the `cgroupfs` driver, as nothing runs systemd, and pods get Debian's cgroup2 controllers for memory, CPU, cpusets and processes. kubeadm warns that the `hugetlb` and `io` controllers are missing: huge pages and limits of disk I/O are not available.
- kube-proxy runs in its default `iptables` mode, through Debian's `iptables-nft`. The pods' addresses (`10.244.0.0/16`) and the services' (`10.96.0.0/12`) are Debian's alone, so on the host `kubectl port-forward` reaches a service. Port 6443 must be free on the host, because a port that the host already serves is not opened for the guest.
- Images are pulled through the session's proxy servers. The script adds the cluster's networks to `no_proxy`.

## Tests

`go test ./...` checks that the Debian image matches the checksum in `shell/assets/debian.erofs.zst.sha256`. It boots the image to test the live home mount, streamed commands, concurrent shells, persistence across two boots, the CPUs and memory of the settings, a 4 GiB disk that grows at the next start, a session refused for other CPUs, one that joins with a higher disk limit, and the host integration: locks, FIFOs, and sockets in the home, the forwarded environment, the shared `localhost` in both directions, `xdg-open`, and the host's commands. On macOS and Linux this also tests interactive Bash, its prompt, and a host command in a real pseudoterminal. Use `go test -short ./...` to skip the guest boots. `MOLA_TEST_DISTRO`, an absolute path, has the tests boot an image file instead, and check the Rocky Linux image as they check Debian's:

```sh
MOLA_TEST_DISTRO=$PWD/shell/assets/rhel.erofs.zst go test ./...
```

### Continuous integration

[CI](.github/workflows/ci.yml) runs for pull requests, for pushes to main and by hand, but not for a change of Markdown or the license alone. It checks the formatting and the syntax of the shell scripts, and vets and builds for Linux, macOS and Windows on x86-64 and ARM64. Then it runs `go test -short ./...` and `go test ./...` on five of GitHub's hosted runners: Linux on x86-64 (`ubuntu-24.04`) and ARM64 (`ubuntu-24.04-arm`), Windows on x86-64 (`windows-2025`), and macOS on ARM64 (`macos-15`) and x86-64 (`macos-15-intel`). Roomette needs no hypervisor, so each of them boots the guest.

The host's side of each system is also tested without a guest: the host's commands are served as the guest asks for them, and the test binary stands in for the host's program, to check the arguments, the exit codes, the directory, the environment, the end of a command whose guest is gone, and the pseudoterminal and its size. Other tests cover the drives of Windows, links from one mount to another, the endpoint's private permissions, `xdg-open` and `open`, input that a command's end cancels, and sparse disks. The Compatibility job puts the hosts' results side by side with Roomette's [tools/ci](https://github.com/adrianliechti/roomette/tree/main/tools/ci) and compares them with the last run on main: a test that fails where it passed before is annotated on the run.

## Rebuild the bundled assets

`shell/assets/debian.Dockerfile` builds the Debian image from the official `debian:trixie-slim` image for ARM64 and the newest packages from Debian's mirrors. The slim image leaves out documentation, man pages, and translations. On top of it the build adds the command-line tools, the `user` account with passwordless `sudo`, and the APT settings described above. To add a package, put its name in `PACKAGES`.

`build.sh` runs the build with Docker, compresses the image with Roomette's `zdisk`, and writes `debian.erofs.zst` and its checksum. Each build pulls the newest base image and skips Docker's cache, so it picks up the newest packages, security updates included, and two builds differ. To update the image, rebuild it and commit it with its checksum. The image itself is an erofs without compression: Mola decompresses what the guest reads, and `zstd -d` gives the image back. The kernel is the one embedded in the pinned Roomette module, so updating Roomette with `go get` updates it too. Docker must be able to run ARM64 Linux programs, which it does natively on Apple silicon and ARM64 Linux and through emulation elsewhere.

```sh
shell/assets/build.sh
go test ./...
```

`shell/assets/rhel.Dockerfile` builds the Rocky Linux image in the same way, from the newest official `rockylinux/rockylinux:10-minimal` image for ARM64 and the newest packages from Rocky's mirrors. A rebuild after Rocky publishes a new minor release, such as 10.4, moves the image to it. To add a package, put its name in `PACKAGES`. Commit the rebuilt image with its checksum, `rhel.erofs.zst.sha256`.

```sh
shell/assets/build.sh rhel
MOLA_TEST_DISTRO=$PWD/shell/assets/rhel.erofs.zst go test ./...
```
