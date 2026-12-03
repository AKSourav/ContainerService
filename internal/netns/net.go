package netns

import (
	"context"
	"fmt"
	"net"
	"sync"
)

type Allocation struct {
	NetNSPath string
	IP        string
	Bridge    string
}

type Network interface {
	Setup(ctx context.Context, taskID, tenantID string, ports []int) (Allocation, error)
	Teardown(ctx context.Context, taskID, tenantID string) error
	Close() error
}

type Fake struct {
	mu       sync.Mutex
	next     int
	assigned map[string]Allocation
	base     net.IP
}

func NewFake() *Fake {
	return &Fake{assigned: map[string]Allocation{}, base: net.IPv4(10, 80, 0, 0).To4(), next: 2}
}

func (f *Fake) Setup(ctx context.Context, taskID, tenantID string, ports []int) (Allocation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if a, ok := f.assigned[taskID]; ok {
		return a, nil
	}
	if f.next > 250 {
		return Allocation{}, fmt.Errorf("fake network pool exhausted")
	}
	ip := net.IPv4(10, 80, 1, byte(f.next)).To4()
	f.next++

	a := Allocation{
		NetNSPath: "/var/run/netns/ecs-" + taskID,
		IP:        ip.String(),
		Bridge:    BridgeName(tenantID),
	}
	f.assigned[taskID] = a
	return a, nil
}

func (f *Fake) Teardown(ctx context.Context, taskID, tenantID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.assigned, taskID)
	return nil
}

func (f *Fake) Close() error { return nil }

var _ Network = (*Fake)(nil)

func BridgeName(tenantID string) string {
	short := tenantID
	if len(short) > 10 {
		short = short[len(short)-10:]
	}
	return "ecsbr" + short
}

func ChainName(tenantID string) string {
	short := tenantID
	if len(short) > 10 {
		short = short[len(short)-10:]
	}
	return "ecs_" + short
}
