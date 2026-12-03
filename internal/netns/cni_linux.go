//go:build linux

package netns

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

type CNIConfig struct {
	ConfigDir string
	BinDir    string
	Subnet    string
	NetNSDir  string
}

type CNI struct {
	cfg CNIConfig
	log *slog.Logger

	mu    sync.Mutex
	nets  map[string]bool
	alloc map[string]Allocation
}

func NewCNI(cfg CNIConfig, log *slog.Logger) (*CNI, error) {
	if cfg.ConfigDir == "" {
		cfg.ConfigDir = "/etc/cni/net.d"
	}
	if cfg.BinDir == "" {
		cfg.BinDir = "/opt/cni/bin"
	}
	if cfg.NetNSDir == "" {
		cfg.NetNSDir = "/var/run/netns"
	}
	if cfg.Subnet == "" {
		cfg.Subnet = "10.80.%d.0/24"
	}
	for _, tool := range []string{"ip", "nft"} {
		if _, err := exec.LookPath(tool); err != nil {
			return nil, fmt.Errorf("%s is required for task networking: %w", tool, err)
		}
	}
	if err := os.MkdirAll(cfg.NetNSDir, 0o755); err != nil {
		return nil, err
	}
	return &CNI{cfg: cfg, log: log, nets: map[string]bool{}, alloc: map[string]Allocation{}}, nil
}

func (c *CNI) Setup(ctx context.Context, taskID, tenantID string, ports []int) (Allocation, error) {
	if err := c.ensureTenantNetwork(ctx, tenantID); err != nil {
		return Allocation{}, err
	}

	nsName := "ecs-" + taskID
	nsPath := filepath.Join(c.cfg.NetNSDir, nsName)

	if _, err := os.Stat(nsPath); err != nil {
		if err := c.run(ctx, "ip", "netns", "add", nsName); err != nil {
			return Allocation{}, fmt.Errorf("create netns: %w", err)
		}
	}

	result, err := c.invoke(ctx, "ADD", tenantID, taskID, nsPath)
	if err != nil {
		c.run(ctx, "ip", "netns", "delete", nsName)
		return Allocation{}, err
	}

	ip := firstIP(result)
	if ip == "" {
		c.invoke(ctx, "DEL", tenantID, taskID, nsPath)
		c.run(ctx, "ip", "netns", "delete", nsName)
		return Allocation{}, fmt.Errorf("cni returned no address for task %s", taskID)
	}

	if err := c.applyRules(ctx, tenantID, ip, ports); err != nil {
		c.log.Warn("nftables rules failed", "task", taskID, "err", err)
	}

	a := Allocation{NetNSPath: nsPath, IP: ip, Bridge: BridgeName(tenantID)}
	c.mu.Lock()
	c.alloc[taskID] = a
	c.mu.Unlock()

	c.log.Info("task network ready", "task", taskID, "ip", ip, "bridge", a.Bridge)
	return a, nil
}

func (c *CNI) Teardown(ctx context.Context, taskID, tenantID string) error {
	nsName := "ecs-" + taskID
	nsPath := filepath.Join(c.cfg.NetNSDir, nsName)

	c.mu.Lock()
	a, known := c.alloc[taskID]
	delete(c.alloc, taskID)
	c.mu.Unlock()

	if known {
		c.removeRules(ctx, tenantID, a.IP)
	}
	c.invoke(ctx, "DEL", tenantID, taskID, nsPath)
	if _, err := os.Stat(nsPath); err == nil {
		return c.run(ctx, "ip", "netns", "delete", nsName)
	}
	return nil
}

func (c *CNI) Close() error { return nil }

func (c *CNI) ensureTenantNetwork(ctx context.Context, tenantID string) error {
	c.mu.Lock()
	done := c.nets[tenantID]
	c.mu.Unlock()
	if done {
		return nil
	}

	bridge := BridgeName(tenantID)
	subnet := fmt.Sprintf("10.80.%d.0/24", subnetOctet(tenantID))
	conf := map[string]any{
		"cniVersion": "1.0.0",
		"name":       bridge,
		"type":       "bridge",
		"bridge":     bridge,
		"isGateway":  true,
		"ipMasq":     true,
		"hairpinMode": true,
		"ipam": map[string]any{
			"type":   "host-local",
			"subnet": subnet,
			"routes": []map[string]string{{"dst": "0.0.0.0/0"}},
		},
	}
	body, err := json.MarshalIndent(conf, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(c.cfg.ConfigDir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(c.cfg.ConfigDir, "10-"+bridge+".conflist")
	list := map[string]any{"cniVersion": "1.0.0", "name": bridge, "plugins": []any{conf}}
	body, err = json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		return fmt.Errorf("write cni config: %w", err)
	}

	if err := c.ensureTenantChain(ctx, tenantID, subnet); err != nil {
		return err
	}

	c.mu.Lock()
	c.nets[tenantID] = true
	c.mu.Unlock()
	return nil
}

func (c *CNI) ensureTenantChain(ctx context.Context, tenantID, subnet string) error {
	chain := ChainName(tenantID)
	c.run(ctx, "nft", "add", "table", "inet", "ecs")
	c.run(ctx, "nft", "add", "chain", "inet", "ecs", "forward",
		"{ type filter hook forward priority 0 ; policy accept ; }")
	if err := c.run(ctx, "nft", "add", "chain", "inet", "ecs", chain); err != nil {
		return err
	}
	c.run(ctx, "nft", "add", "rule", "inet", "ecs", "forward",
		"ip", "saddr", subnet, "jump", chain)
	c.run(ctx, "nft", "add", "rule", "inet", "ecs", chain,
		"ip", "daddr", subnet, "accept")
	return c.run(ctx, "nft", "add", "rule", "inet", "ecs", chain,
		"ip", "daddr", "10.80.0.0/16", "drop")
}

func (c *CNI) applyRules(ctx context.Context, tenantID, ip string, ports []int) error {
	chain := ChainName(tenantID)
	for _, p := range ports {
		if err := c.run(ctx, "nft", "add", "rule", "inet", "ecs", chain,
			"ip", "daddr", ip, "tcp", "dport", fmt.Sprint(p), "accept"); err != nil {
			return err
		}
	}
	return nil
}

func (c *CNI) removeRules(ctx context.Context, tenantID, ip string) {
	chain := ChainName(tenantID)
	out, err := exec.CommandContext(ctx, "nft", "-a", "list", "chain", "inet", "ecs", chain).Output()
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.Contains(line, ip) {
			continue
		}
		idx := strings.LastIndex(line, "# handle ")
		if idx < 0 {
			continue
		}
		handle := strings.TrimSpace(line[idx+len("# handle "):])
		c.run(ctx, "nft", "delete", "rule", "inet", "ecs", chain, "handle", handle)
	}
}

func (c *CNI) invoke(ctx context.Context, command, tenantID, taskID, nsPath string) ([]byte, error) {
	bridge := BridgeName(tenantID)
	plugin := filepath.Join(c.cfg.BinDir, "bridge")
	confPath := filepath.Join(c.cfg.ConfigDir, "10-"+bridge+".conflist")

	conf, err := os.ReadFile(confPath)
	if err != nil {
		return nil, fmt.Errorf("read cni config: %w", err)
	}
	var list struct {
		Plugins []json.RawMessage `json:"plugins"`
	}
	if err := json.Unmarshal(conf, &list); err != nil || len(list.Plugins) == 0 {
		return nil, fmt.Errorf("invalid cni config at %s", confPath)
	}

	cmd := exec.CommandContext(ctx, plugin)
	cmd.Env = append(os.Environ(),
		"CNI_COMMAND="+command,
		"CNI_CONTAINERID="+taskID,
		"CNI_NETNS="+nsPath,
		"CNI_IFNAME=eth0",
		"CNI_PATH="+c.cfg.BinDir,
	)
	cmd.Stdin = strings.NewReader(string(list.Plugins[0]))
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("cni %s: %w: %s", command, err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

func firstIP(result []byte) string {
	var r struct {
		IPs []struct {
			Address string `json:"address"`
		} `json:"ips"`
	}
	if err := json.Unmarshal(result, &r); err != nil || len(r.IPs) == 0 {
		return ""
	}
	addr, _, found := strings.Cut(r.IPs[0].Address, "/")
	if !found {
		return r.IPs[0].Address
	}
	return addr
}

func subnetOctet(tenantID string) int {
	sum := 0
	for _, b := range []byte(tenantID) {
		sum = (sum*31 + int(b)) % 250
	}
	return sum + 1
}

func (c *CNI) run(ctx context.Context, name string, args ...string) error {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

var _ Network = (*CNI)(nil)
