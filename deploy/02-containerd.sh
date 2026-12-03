#!/usr/bin/env bash
# containerd config: devmapper snapshotter + the Kata/Cloud Hypervisor runtime handler.
set -euo pipefail

DM_POOL="${DM_POOL:-ecs-thinpool}"
DATA_ROOT="${DATA_ROOT:-/var/lib/containerd/io.containerd.snapshotter.v1.devmapper}"
KATA_CONF="${KATA_CONF:-/opt/kata/share/defaults/kata-containers/configuration-clh.toml}"

log() { echo "==> $*"; }

log "writing /etc/containerd/config.toml"
mkdir -p /etc/containerd
cat > /etc/containerd/config.toml <<EOF
version = 3
root = "/var/lib/containerd"
state = "/run/containerd"

[plugins]
  # Kata hands a block device to each guest; overlayfs cannot be used.
  [plugins.'io.containerd.snapshotter.v1.devmapper']
    pool_name = "${DM_POOL}"
    root_path = "${DATA_ROOT}"
    base_image_size = "16GB"
    discard_blocks = true
    fs_type = "ext4"

  [plugins.'io.containerd.runtime.v2.task']
    platforms = ["linux/\$(uname -m)"]
EOF

log "registering the kata runtime handler"
mkdir -p /etc/containerd/conf.d
cat > /etc/containerd/conf.d/kata.toml <<EOF
# Tenant workloads run here: a Firecracker-class microVM with its own guest
# kernel, so a kernel CVE inside one tenant reaches nothing else.
[plugins.'io.containerd.runtime.v2.task'.runtimes.kata]
  runtime_type = "io.containerd.kata.v2"
  [plugins.'io.containerd.runtime.v2.task'.runtimes.kata.options]
    ConfigPath = "${KATA_CONF}"
EOF

log "starting containerd"
systemctl enable --now containerd
sleep 2
ctr version

log "verifying the devmapper snapshotter is active"
if ctr plugins ls | grep devmapper | grep -q ok; then
  echo "    devmapper OK"
else
  echo "    devmapper NOT ok — check: ctr plugins ls | grep devmapper" >&2
  exit 1
fi

log "containerd ready"
