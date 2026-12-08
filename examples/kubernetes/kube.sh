#!/bin/bash
# A single-node Kubernetes cluster in Mola's Debian guest, set up with kubeadm:
# containerd and runc, the kubelet, kubeadm and kubectl from pkgs.k8s.io, and
# the bridge plugin for the pods' network.
#
#   ./kube.sh up      install what is missing, start containerd and the
#                     kubelet, create the cluster the first time, and run it
#                     until Ctrl-C, ./kube.sh down or the end of the session
#   ./kube.sh down    stop the cluster that ./kube.sh up runs in another session
#   ./kube.sh reset   remove the cluster, its images and its settings
#
# Mola's guest has no systemd: up starts containerd, and the kubelet as
# kubeadm's systemd unit would, as its own children. A session's programs end
# with the session, and the guest with the last session, so the cluster runs
# as long as up does. Its state (etcd, certificates, images) stays on the
# data disk, and the next up starts it again.
set -euo pipefail

# The minor release of Kubernetes that the first up installs from pkgs.k8s.io.
KUBERNETES=${KUBERNETES:-v1.37}
POD_SUBNET=10.244.0.0/16
SERVICE_SUBNET=10.96.0.0/12
# Images and containers on the data disk's ext4 itself: containerd's overlay
# snapshotter cannot have its upper layers on the overlay that is Debian's root.
CONTAINERD_ROOT=/data/kubernetes/containerd
RUN=/run/mola-kubernetes
LOGS=/var/log/kubernetes
CRI=unix:///run/containerd/containerd.sock

# As root, with the session's proxy servers, which containerd pulls through.
if [[ $EUID != 0 ]]; then
    exec sudo --preserve-env=KUBERNETES,http_proxy,https_proxy,no_proxy,all_proxy,HTTP_PROXY,HTTPS_PROXY,NO_PROXY,ALL_PROXY "$0" "$@"
fi
# The cluster's addresses are not the proxy's to reach.
for v in no_proxy NO_PROXY; do
    export "$v=${!v:+${!v},}$POD_SUBNET,$SERVICE_SUBNET,.svc,.cluster.local,localhost,127.0.0.1"
done
user=${SUDO_USER:-user}
home=$(getent passwd "$user" | cut -d: -f6)
kubeconfig=$home/.kube/mola.conf

say() { printf '\033[1m%s\033[0m\n' "$*" >&2; }

# resources: what kubeadm's checks ask for, 2 CPUs and 1700 MB, before
# anything is installed. mola's settings are the guest's: every session
# starts it with the same ones.
check_resources() {
    local cpus mb
    cpus=$(nproc)
    mb=$(awk '/^MemTotal:/ { print int($2 / 1024) }' /proc/meminfo)
    if ((cpus < 2 || mb < 1700)); then
        echo "kubeadm needs 2 CPUs and 1700 MB, and Debian has $cpus and $mb MB." >&2
        echo "Exit every session, put cpus = 2 and memory = 4G in mola's config file, and start again." >&2
        exit 1
    fi
}

# install: containerd 2 and runc from Docker's packages for Debian, as
# Kubernetes' documentation suggests (Debian 13's containerd 1.7 lacks the
# CRI's RuntimeConfig, which kubeadm warns about and Kubernetes 1.38 will
# need), the rest from pkgs.k8s.io. kubernetes-cni brings the CNI plugins
# (bridge, host-local, portmap, loopback) to /opt/cni/bin, cri-tools crictl,
# and Debian's iptables is what the bridge and portmap plugins call.
install_packages() {
    local missing=
    for c in containerd crictl kubeadm kubelet kubectl iptables; do command -v "$c" >/dev/null || missing=1; done
    [[ -n $missing ]] || return 0
    say "Installing containerd and Kubernetes $KUBERNETES"
    install -d -m 755 /etc/apt/keyrings
    curl -fsSL "https://pkgs.k8s.io/core:/stable:/$KUBERNETES/deb/Release.key" -o /etc/apt/keyrings/kubernetes.asc
    echo "deb [signed-by=/etc/apt/keyrings/kubernetes.asc] https://pkgs.k8s.io/core:/stable:/$KUBERNETES/deb/ /" \
        > /etc/apt/sources.list.d/kubernetes.list
    curl -fsSL https://download.docker.com/linux/debian/gpg -o /etc/apt/keyrings/docker.asc
    echo "deb [signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/debian $(sed -n 's/^VERSION_CODENAME=//p' /etc/os-release) stable" \
        > /etc/apt/sources.list.d/docker.list
    apt-get update
    apt-get install -y containerd.io cri-tools kubelet kubeadm kubectl iptables
}

# configure: containerd's settings with its images on the data disk and
# cgroupfs as the cgroup driver (there is no systemd), and the sysctls of
# kubeadm's preflight checks.
configure() {
    if ! grep -q "^root = '$CONTAINERD_ROOT'" /etc/containerd/config.toml 2>/dev/null; then
        mkdir -p /etc/containerd "$CONTAINERD_ROOT"
        containerd config default | sed "s|^root = .*|root = '$CONTAINERD_ROOT'|" > /etc/containerd/config.toml
        grep -q 'SystemdCgroup = false' /etc/containerd/config.toml
    fi
    printf 'runtime-endpoint: %s\nimage-endpoint: %s\n' "$CRI" "$CRI" > /etc/crictl.yaml
    sysctl -q -w net.ipv4.ip_forward=1 net.bridge.bridge-nf-call-iptables=1 net.bridge.bridge-nf-call-ip6tables=1
}

# containerd: started in a session of its own, so that Ctrl-C reaches only
# this script, which then stops the pods before containerd.
start_containerd() {
    mkdir -p "$LOGS"
    setsid containerd >> "$LOGS/containerd.log" 2>&1 &
    containerd=$!
    until crictl info >/dev/null 2>&1; do
        kill -0 "$containerd" 2>/dev/null || { tail "$LOGS/containerd.log" >&2; exit 1; }
        sleep 1
    done
}

# kubelet: what systemd does with kubeadm's unit (kubelet.service and
# 10-kubeadm.conf): the kubelet with the flags that kubeadm wrote, started
# again when it ends. Until kubeadm init has written its configuration there
# is nothing to start.
kubelet_loop() {
    local pid=
    trap '[[ -z $pid ]] || kill $pid 2>/dev/null; wait; exit' TERM
    while :; do
        if [[ -f /var/lib/kubelet/config.yaml ]]; then
            KUBELET_KUBEADM_ARGS='' KUBELET_EXTRA_ARGS=''
            # shellcheck source=/dev/null
            [[ ! -f /var/lib/kubelet/kubeadm-flags.env ]] || . /var/lib/kubelet/kubeadm-flags.env
            # shellcheck source=/dev/null
            [[ ! -f /etc/default/kubelet ]] || . /etc/default/kubelet
            # shellcheck disable=SC2086
            kubelet --bootstrap-kubeconfig=/etc/kubernetes/bootstrap-kubelet.conf \
                --kubeconfig=/etc/kubernetes/kubelet.conf --config=/var/lib/kubelet/config.yaml \
                $KUBELET_KUBEADM_ARGS $KUBELET_EXTRA_ARGS >> "$LOGS/kubelet.log" 2>&1 &
            pid=$!
            wait "$pid" || :
            pid=
        fi
        sleep 2 &
        wait $! || :
    done
}

# stop: the kubelet first, then the pods, then containerd.
stop() {
    say "Stopping the cluster"
    kill "$kubelet" 2>/dev/null || :
    wait "$kubelet" 2>/dev/null || :
    local pods
    pods=$(crictl pods -q 2>/dev/null) || :
    # shellcheck disable=SC2086
    [[ -z $pods ]] || crictl stopp $pods >/dev/null 2>&1 || :
    kill "$containerd" 2>/dev/null || :
    wait "$containerd" 2>/dev/null || :
    rm -rf "$RUN"
}

# init: the cluster, the first time. The guest is slow to start a control
# plane, so kubeadm waits longer than its 4 minutes.
init() {
    [[ ! -f /etc/kubernetes/admin.conf ]] || return 0
    local version started
    version=$(kubeadm version -o short)
    cat > "$RUN/kubeadm.yaml" <<EOF
apiVersion: kubeadm.k8s.io/v1beta4
kind: InitConfiguration
nodeRegistration:
  criSocket: $CRI
timeouts:
  controlPlaneComponentHealthCheck: 20m0s
  kubeletHealthCheck: 20m0s
  kubernetesAPICall: 5m0s
  etcdAPICall: 5m0s
---
apiVersion: kubeadm.k8s.io/v1beta4
kind: ClusterConfiguration
kubernetesVersion: $version
networking:
  podSubnet: $POD_SUBNET
  serviceSubnet: $SERVICE_SUBNET
apiServer:
  # The host reaches the API server on its own localhost.
  certSANs: [127.0.0.1, localhost]
---
apiVersion: kubelet.config.k8s.io/v1beta1
kind: KubeletConfiguration
cgroupDriver: cgroupfs
EOF
    say "Pulling the control plane's images"
    kubeadm config images pull --config "$RUN/kubeadm.yaml"
    say "kubeadm init"
    started=$SECONDS
    kubeadm init --config "$RUN/kubeadm.yaml"
    say "kubeadm init took $((SECONDS - started)) s"
    # One node runs the pods too.
    kubectl --kubeconfig /etc/kubernetes/admin.conf taint nodes --all node-role.kubernetes.io/control-plane- >/dev/null
}

# network: the bridge plugin on the node's pod subnet, with masquerade for
# what leaves it and host ports (portmap). A pod reaches a service whose pod
# is on the same bridge through the kernel's bridge netfilter.
network() {
    local cidr='' conf=/etc/cni/net.d/10-mola.conflist
    [[ ! -f $conf ]] || return 0
    until cidr=$(kubectl --kubeconfig /etc/kubernetes/admin.conf get nodes -o jsonpath='{.items[0].spec.podCIDR}' 2>/dev/null) && [[ -n $cidr ]]; do
        sleep 2
    done
    mkdir -p /etc/cni/net.d
    cat > "$conf" <<EOF
{
  "cniVersion": "1.0.0",
  "name": "mola",
  "plugins": [
    {
      "type": "bridge",
      "bridge": "cni0",
      "isGateway": true,
      "ipMasq": true,
      "hairpinMode": true,
      "ipam": {
        "type": "host-local",
        "ranges": [[{ "subnet": "$cidr" }]],
        "routes": [{ "dst": "0.0.0.0/0" }]
      }
    },
    { "type": "portmap", "capabilities": { "portMappings": true } }
  ]
}
EOF
}

# kubeconfig: the administrator's, for the user in the guest and on the host,
# whose home is the guest's, with the API server on the localhost that both
# share.
write_kubeconfig() {
    install -d -o "$user" -g "$user" "$home/.kube"
    sed 's|server: https://.*|server: https://127.0.0.1:6443|' /etc/kubernetes/admin.conf > "$kubeconfig.new"
    chown "$user:$user" "$kubeconfig.new"
    chmod 600 "$kubeconfig.new"
    mv "$kubeconfig.new" "$kubeconfig"
}

up() {
    if [[ -p $RUN/stop ]]; then
        echo "The cluster runs already" >&2
        exit 1
    fi
    local started=$SECONDS
    check_resources
    install_packages
    configure
    rm -rf "$RUN"
    mkdir -p "$RUN"
    containerd='' kubelet=''
    trap 'trap - INT TERM HUP; stop; exit 0' INT TERM HUP
    start_containerd
    setsid "$0" kubelet-loop &
    kubelet=$!
    init
    # After the first time, the kubelet starts the control plane again.
    until kubectl --kubeconfig /etc/kubernetes/admin.conf get --raw /readyz >/dev/null 2>&1; do
        sleep 1
    done
    network
    write_kubeconfig
    mkfifo "$RUN/stop"
    say "The cluster runs ($((SECONDS - started)) s). In another session, or on the host:"
    echo "  export KUBECONFIG=~/.kube/mola.conf"
    echo "  kubectl get nodes,pods -A"
    say "Ctrl-C or $0 down stops it."
    read -r _ < "$RUN/stop" &
    wait $! || :
    trap - INT TERM HUP
    stop
}

down() {
    [[ -p $RUN/stop ]] || { echo "No cluster runs" >&2; exit 1; }
    echo > "$RUN/stop"
}

reset() {
    [[ ! -p $RUN/stop ]] || { echo "Stop the cluster first: $0 down" >&2; exit 1; }
    if command -v kubeadm >/dev/null; then
        start_containerd
        kubeadm reset -f --cri-socket "$CRI" || :
        kill "$containerd"
        wait "$containerd" || :
    fi
    rm -rf /etc/cni/net.d/10-mola.conflist /var/lib/cni "$CONTAINERD_ROOT" /var/log/pods /var/log/containers \
        "$kubeconfig" "$RUN"
    ip link delete cni0 2>/dev/null || :
    # kube-proxy's and the CNI plugins' rules
    for t in iptables ip6tables; do
        "$t-save" 2>/dev/null | grep -v -e KUBE -e CNI | "$t-restore" 2>/dev/null || :
    done
}

main() {
    case ${1-} in
    up) up ;;
    down) down ;;
    reset) reset ;;
    kubelet-loop) kubelet_loop ;;
    *)
        echo "usage: $0 up|down|reset" >&2
        exit 2
        ;;
    esac
}

# Bash reads a script as it runs it: with the exit on the same line, it has
# read all of this one before up starts, and an edit does not reach it.
main "$@"; exit
