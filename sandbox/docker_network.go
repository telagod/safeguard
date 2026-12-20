package sandbox

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

// taskNetSubnetBits is the size of one task's internal Docker network. /27
// leaves 27 usable addresses (worker, egress proxy, MCP sidecars) while a
// /10 pool provides 131072 non-overlapping task networks. 100.64.0.0/10 is
// RFC 6598 space that major clouds do not allocate to VPCs, so task bridges
// no longer shadow private VPC target ranges such as Aliyun RDS 172.26.23.147.
const taskNetSubnetBits = 27

type dockerNetworkListEntry struct {
	ID       string `json:"Id"`
	Name     string `json:"Name"`
	Driver   string `json:"Driver"`
	Internal bool   `json:"Internal"`
	IPAM     struct {
		Config dockerIPAMConfig `json:"Config"`
	} `json:"IPAM"`
}

type dockerSubnet struct {
	Subnet  string `json:"Subnet"`
	Gateway string `json:"Gateway"`
}
type dockerIPAMConfig []dockerSubnet

func (c *dockerIPAMConfig) UnmarshalJSON(raw []byte) error {
	if bytes.Equal(raw, []byte("null")) {
		*c = nil // host and null networks need no IPAM
		return nil
	}
	if len(raw) > 64<<10 {
		return errors.New("oversized Docker network configuration")
	}
	var subnets []dockerSubnet
	if err := json.Unmarshal(raw, &subnets); err != nil || len(subnets) > 128 {
		return errors.New("invalid Docker network configuration")
	}
	*c = subnets
	return nil
}

func (b *DockerBackend) networkList(ctx context.Context) ([]dockerNetworkListEntry, error) {
	resp, err := b.dockerDo(ctx, http.MethodGet, "/networks", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("list networks: HTTP %d", resp.StatusCode)
	}
	var nets []dockerNetworkListEntry
	if err := decodeDockerList(resp.Body, &nets); err != nil {
		return nil, fmt.Errorf("list networks: %w", err)
	}
	return nets, nil
}

func taskNetSlotBase(pool netip.Prefix, slot uint64) netip.Addr {
	base := pool.Addr().As4()
	v := uint64(binary.BigEndian.Uint32(base[:]))
	v += slot * (uint64(1) << (32 - taskNetSubnetBits))
	var out [4]byte
	binary.BigEndian.PutUint32(out[:], uint32(v))
	return netip.AddrFrom4(out)
}

func taskIDHash(taskID string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(taskID))
	return h.Sum64()
}

// allocateTaskSubnet picks a free /27 from TaskNetPool for a new task network.
// An unavailable inventory cannot establish that a subnet is safe.
func (b *DockerBackend) allocateTaskSubnet(ctx context.Context, taskID string) (netip.Prefix, netip.Addr, bool, error) {
	rawPool := strings.TrimSpace(b.cfg.TaskNetPool)
	if rawPool == "" {
		rawPool = DefaultTaskNetPool
	}
	pool, err := netip.ParsePrefix(rawPool)
	if err != nil || !pool.Addr().Is4() || pool.Addr().Is4In6() || pool.Bits() > taskNetSubnetBits || pool.Bits() < 8 {
		return netip.Prefix{}, netip.Addr{}, false, fmt.Errorf("invalid task network pool %q", rawPool)
	}
	pool = pool.Masked()
	nets, err := b.networkList(ctx)
	if err != nil {
		return netip.Prefix{}, netip.Addr{}, false, err
	}
	used := make([]netip.Prefix, 0, len(nets))
	for _, n := range nets {
		if n.Name == "" {
			return netip.Prefix{}, netip.Addr{}, false, errors.New("missing network name")
		}
		for _, c := range n.IPAM.Config {
			if c.Subnet == "" {
				continue
			}
			p, err := netip.ParsePrefix(c.Subnet)
			if err != nil {
				return netip.Prefix{}, netip.Addr{}, false, errors.New("invalid existing Docker subnet")
			}
			if p.Addr().Is4() && pool.Overlaps(p) {
				used = append(used, p.Masked())
			}
		}
	}
	if slot, ok := freeTaskSlot(pool, taskIDHash(taskID), used); ok {
		pfx := netip.PrefixFrom(taskNetSlotBase(pool, slot), taskNetSubnetBits)
		return pfx, pfx.Addr().Next(), true, nil
	}
	return netip.Prefix{}, netip.Addr{}, false, fmt.Errorf("task network pool %s has no free subnets", pool)
}

// Search in the same cyclic order as the original first-fit allocator.
// Skip whole occupied ranges instead of checking every slot against every
// subnet. A narrower-than-/27 allocation still occupies its enclosing slot.
func freeTaskSlot(pool netip.Prefix, hash uint64, used []netip.Prefix) (uint64, bool) {
	slots := uint64(1) << (taskNetSubnetBits - pool.Bits())
	start := hash % slots
	slices.SortFunc(used, func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) })
	base := pool.Addr().As4()
	find := func(slot, limit uint64) (uint64, bool) {
		for _, p := range used {
			if p.Bits() <= pool.Bits() {
				return 0, false
			}
			addr := p.Addr().As4()
			first := uint64(binary.BigEndian.Uint32(addr[:])-binary.BigEndian.Uint32(base[:])) >> (32 - taskNetSubnetBits)
			if first > slot {
				break
			}
			count := uint64(1) << max(0, taskNetSubnetBits-p.Bits())
			slot = max(slot, first+count)
			if slot >= limit {
				return 0, false
			}
		}
		return slot, slot < limit
	}
	if slot, ok := find(start, slots); ok {
		return slot, true
	}
	return find(0, start)
}
