#!/usr/bin/env bash
# Phase 0 host bootstrap for an EC2 .metal instance.
# Idempotent. Run as root on Ubuntu 24.04. Verify every version against upstream before use.
set -euo pipefail

CONTAINERD_VERSION="${CONTAINERD_VERSION:-2.0.5}"
CNI_VERSION="${CNI_VERSION:-1.6.2}"
KATA_VERSION="${KATA_VERSION:-3.14.0}"
CLH_VERSION="${CLH_VERSION:-v45.0}"
ARCH="$(dpkg --print-architecture)"
case "$ARCH" in
  amd64) GOARCH=amd64; CLH_BIN=cloud-hypervisor-static ;;
  arm64) GOARCH=arm64; CLH_BIN=cloud-hypervisor-static-aarch64 ;;
  *) echo "unsupported architecture: $ARCH" >&2; exit 1 ;;
esac

log() { echo "==> $*"; }

require_kvm() {
  if [[ ! -e /dev/kvm ]]; then
    cat >&2 <<'EOF'
/dev/kvm is missing.

Kata + Cloud Hypervisor needs hardware virtualization. On AWS that means a .metal
instance type — nested virtualization is not available on ordinary EC2 instances.
Without this the platform can only run the `runc` launch type, which gives NO
cross-tenant kernel isolation and must not be used for untrusted workloads.
EOF
    exit 1
  fi
  log "/dev/kvm present"
}

install_packages() {
  log "installing base packages"
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq
  apt-get install -y -qq \
    ca-certificates curl jq lvm2 thin-provisioning-tools \
    nftables iproute2 uidmap socat conntrack postgresql-client
}

install_containerd() {
  if command -v containerd >/dev/null && containerd --version | grep -q "${CONTAINERD_VERSION}"; then
    log "containerd ${CONTAINERD_VERSION} already installed"
    return
  fi
  log "installing containerd ${CONTAINERD_VERSION}"
  tmp=$(mktemp -d)
  curl -fsSL -o "$tmp/containerd.tar.gz" \
    "https://github.com/containerd/containerd/releases/download/v${CONTAINERD_VERSION}/containerd-${CONTAINERD_VERSION}-linux-${GOARCH}.tar.gz"
  tar -C /usr/local -xzf "$tmp/containerd.tar.gz"
  curl -fsSL -o /usr/local/lib/systemd/system/containerd.service --create-dirs \
    https://raw.githubusercontent.com/containerd/containerd/main/containerd.service
  curl -fsSL -o "$tmp/runc" \
    "https://github.com/opencontainers/runc/releases/latest/download/runc.${GOARCH}"
  install -m 755 "$tmp/runc" /usr/local/sbin/runc
  rm -rf "$tmp"
  systemctl daemon-reload
}

install_cni() {
  if [[ -x /opt/cni/bin/bridge ]]; then
    log "cni plugins already installed"
    return
  fi
  log "installing cni plugins ${CNI_VERSION}"
  mkdir -p /opt/cni/bin
  curl -fsSL "https://github.com/containernetworking/plugins/releases/download/v${CNI_VERSION}/cni-plugins-linux-${GOARCH}-v${CNI_VERSION}.tgz" \
    | tar -C /opt/cni/bin -xz
}

install_kata() {
  if [[ -x /opt/kata/bin/kata-runtime ]]; then
    log "kata already installed"
  else
    log "installing kata ${KATA_VERSION}"
    tmp=$(mktemp -d)
    curl -fsSL -o "$tmp/kata.tar.xz" \
      "https://github.com/kata-containers/kata-containers/releases/download/${KATA_VERSION}/kata-static-${KATA_VERSION}-${ARCH}.tar.xz"
    tar -C / -xJf "$tmp/kata.tar.xz"
    rm -rf "$tmp"
  fi
  ln -sf /opt/kata/bin/containerd-shim-kata-v2 /usr/local/bin/containerd-shim-kata-v2
}

install_cloud_hypervisor() {
  if [[ -x /usr/local/bin/cloud-hypervisor ]]; then
    log "cloud-hypervisor already installed"
    return
  fi
  log "installing cloud-hypervisor ${CLH_VERSION}"
  curl -fsSL -o /usr/local/bin/cloud-hypervisor \
    "https://github.com/cloud-hypervisor/cloud-hypervisor/releases/download/${CLH_VERSION}/${CLH_BIN}"
  chmod 755 /usr/local/bin/cloud-hypervisor
}

configure_kata_clh() {
  log "pointing kata at cloud-hypervisor"
  conf=/opt/kata/share/defaults/kata-containers/configuration-clh.toml
  if [[ ! -f "$conf" ]]; then
    echo "missing $conf — the kata tarball layout changed; fix this path" >&2
    exit 1
  fi
  sed -i 's|^path = .*cloud-hypervisor.*|path = "/usr/local/bin/cloud-hypervisor"|' "$conf"
  # virtio-fs is why we chose Cloud Hypervisor over Firecracker: it is the only
  # way to share a filesystem between containers and across replicas.
  sed -i 's|^shared_fs = .*|shared_fs = "virtio-fs"|' "$conf"
  sed -i 's|^virtio_fs_daemon = .*|virtio_fs_daemon = "/opt/kata/libexec/virtiofsd"|' "$conf"
}

main() {
  require_kvm
  install_packages
  install_containerd
  install_cni
  install_kata
  install_cloud_hypervisor
  configure_kata_clh

  log "host setup complete"
  echo
  echo "next:"
  echo "  deploy/01-storage.sh    create the devmapper thin pool and LVM pool"
  echo "  deploy/02-containerd.sh write containerd config and start it"
  echo "  deploy/03-gate.sh       PROVE a microVM boots with its own kernel"
}

main "$@"
