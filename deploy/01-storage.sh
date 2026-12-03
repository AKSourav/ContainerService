#!/usr/bin/env bash
# EBS layout: devmapper thin pool for task rootfs, LVM thin pool for task volumes.
# Kata hands a BLOCK DEVICE to each guest, so overlayfs cannot be used.
# The devmapper snapshotter is a hard requirement, not a preference.
set -euo pipefail

ROOTFS_DISK="${ROOTFS_DISK:-/dev/nvme1n1}"   # EBS vol 2 — container rootfs
VOLUME_DISK="${VOLUME_DISK:-/dev/nvme2n1}"   # EBS vol 3 — per-task volumes
VG="${VG:-ecsvg}"
THINPOOL="${THINPOOL:-ecspool}"
DM_POOL="${DM_POOL:-ecs-thinpool}"
DATA_ROOT="${DATA_ROOT:-/var/lib/containerd/io.containerd.snapshotter.v1.devmapper}"

log() { echo "==> $*"; }

check_disk() {
  local disk="$1" role="$2"
  if [[ ! -b "$disk" ]]; then
    echo "missing block device $disk ($role)." >&2
    echo "list what you have with: lsblk -dpno NAME,SIZE" >&2
    exit 1
  fi
}

setup_devmapper_pool() {
  if dmsetup info "$DM_POOL" >/dev/null 2>&1; then
    log "devmapper pool $DM_POOL already exists"
    return
  fi
  check_disk "$ROOTFS_DISK" "container rootfs"
  log "creating devmapper thin pool on $ROOTFS_DISK"

  mkdir -p "$DATA_ROOT"
  if ! pvs "$ROOTFS_DISK" >/dev/null 2>&1; then
    pvcreate -ff -y "$ROOTFS_DISK"
  fi
  vgcreate -y "${VG}rootfs" "$ROOTFS_DISK" 2>/dev/null || true
  lvcreate -y --wipesignatures y -n thinmeta "${VG}rootfs" -L 1G 2>/dev/null || true
  lvcreate -y --wipesignatures y -n thindata "${VG}rootfs" -l 95%VG 2>/dev/null || true
  lvconvert -y --type thin-pool --poolmetadata "${VG}rootfs/thinmeta" "${VG}rootfs/thindata" 2>/dev/null || true

  cat > /etc/lvm/profile/ecs-thinpool.profile <<'EOF'
activation {
  thin_pool_autoextend_threshold=80
  thin_pool_autoextend_percent=20
}
EOF
  lvchange --metadataprofile ecs-thinpool "${VG}rootfs/thindata" || true
  ln -sf "/dev/${VG}rootfs/thindata" "/dev/mapper/${DM_POOL}" || true
}

setup_volume_pool() {
  if vgs "$VG" >/dev/null 2>&1; then
    log "volume group $VG already exists"
  else
    check_disk "$VOLUME_DISK" "task volumes"
    log "creating LVM thin pool on $VOLUME_DISK"
    pvcreate -ff -y "$VOLUME_DISK"
    vgcreate -y "$VG" "$VOLUME_DISK"
  fi

  if lvs "$VG/$THINPOOL" >/dev/null 2>&1; then
    log "thin pool $VG/$THINPOOL already exists"
    return
  fi
  lvcreate -y --type thin-pool -l 95%VG -n "$THINPOOL" "$VG"
}

setup_dirs() {
  log "creating runtime directories"
  mkdir -p /var/lib/ecs/volumes/shared \
           /var/lib/ecs/volumes/blocks \
           /var/lib/ecs/acme \
           /var/log/ecs \
           /etc/cni/net.d
  chmod 750 /var/lib/ecs /var/log/ecs
}

main() {
  setup_devmapper_pool
  setup_volume_pool
  setup_dirs

  log "storage ready"
  lsblk -dpno NAME,SIZE "$ROOTFS_DISK" "$VOLUME_DISK" 2>/dev/null || true
  vgs 2>/dev/null || true
}

main "$@"
