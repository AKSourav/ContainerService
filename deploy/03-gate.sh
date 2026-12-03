#!/usr/bin/env bash
# PHASE 0 GATE. Nothing downstream is worth running until this passes.
#
# It proves one thing: a Kata task boots a REAL guest kernel, separate from the
# host's. If the kernel versions match, you have a namespace, not a microVM, and
# the entire multi-tenant isolation story is false.
set -euo pipefail

IMAGE="${IMAGE:-docker.io/library/alpine:3.20}"
ID="ecs-gate-$$"

pass() { echo "  PASS  $*"; }
fail() { echo "  FAIL  $*" >&2; exit 1; }
cleanup() { ctr -n ecs-gate task kill "$ID" 2>/dev/null || true
            ctr -n ecs-gate container rm "$ID" 2>/dev/null || true; }
trap cleanup EXIT

echo "== Phase 0 gate =="
[[ -e /dev/kvm ]] || fail "/dev/kvm missing — this is not a .metal instance"
pass "/dev/kvm present"

HOST_KERNEL="$(uname -r)"
echo "  host kernel: $HOST_KERNEL"

echo
echo "-- pulling $IMAGE into the devmapper snapshotter"
ctr -n ecs-gate image pull --snapshotter devmapper "$IMAGE" >/dev/null
pass "image pulled and unpacked to a block device"

echo
echo "-- booting a Kata microVM"
GUEST_KERNEL="$(ctr -n ecs-gate run --rm \
  --snapshotter devmapper \
  --runtime io.containerd.kata.v2 \
  "$IMAGE" "$ID" uname -r)"
echo "  guest kernel: $GUEST_KERNEL"

if [[ "$GUEST_KERNEL" == "$HOST_KERNEL" ]]; then
  fail "guest and host report the same kernel ($HOST_KERNEL).
        The task did NOT run in a microVM. Tenants would share a kernel.
        Check: containerd runtime handler, /dev/kvm access, kata config path."
fi
pass "guest kernel differs from host — this is a real VM"

echo
echo "-- exec into a running microVM over vsock"
ctr -n ecs-gate run -d --snapshotter devmapper \
  --runtime io.containerd.kata.v2 "$IMAGE" "$ID" sleep 60 >/dev/null
sleep 3
ctr -n ecs-gate task exec --exec-id probe "$ID" echo "exec works" | grep -q "exec works" \
  || fail "exec through kata-agent failed"
pass "exec works through kata-agent"

echo
echo "-- teardown leaves nothing behind"
cleanup
sleep 1
if ctr -n ecs-gate snapshot --snapshotter devmapper ls 2>/dev/null | grep -q "$ID"; then
  fail "snapshot leaked after teardown"
fi
pass "no leaked snapshots or devices"

echo
echo "GATE PASSED — host:$HOST_KERNEL guest:$GUEST_KERNEL"
echo "You may now run the agent with -runtime containerd."
