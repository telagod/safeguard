package sandbox

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log"
	"net/http"
	"net/netip"
	"strings"
)

// taskNetSubnetBits is the size of one task's internal Docker network. /27
// leaves 27 usable addresses (worker, egress proxy, MCP sidecars) while a
// /10 pool provides 131072 non-overlapping task networks. 100.64.0.0/10 is
// RFC 6598 space that major clouds do not allocate to VPCs, so task bridges
// no longer shadow private VPC target ranges such as Aliyun RDS 172.26.23.147.
const taskNetSubnetBits = 27

type dockerNetworkListEntry struct {
	Name   string `json:"Name"`
	Driver string `json:"Driver"`
	IPAM   struct {
		Config []struct {
			Subnet  string `json:"Subnet"`
			Gateway string `json:"Gateway"`
		} `json:"Config"`
	} `json:"IPAM"`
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
// Returns ok=false (not an error) when the Docker network list cannot be read,
// letting callers keep the legacy behavior instead of blocking task creation
// on an inspect failure; an invalid configured pool fails closed.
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
	resp, err := b.dockerDo(ctx, http.MethodGet, "/networks", nil)
	if err != nil {
		log.Printf("[runner] task network pool inspect failed, using Docker default: %v", err)
		return netip.Prefix{}, netip.Addr{}, false, nil
	}
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	resp.Body.Close()
	if rerr != nil || resp.StatusCode != http.StatusOK {
		log.Printf("[runner] task network pool list HTTP %d failed, using Docker default", resp.StatusCode)
		return netip.Prefix{}, netip.Addr{}, false, nil
	}
	var nets []dockerNetworkListEntry
	if err := json.Unmarshal(body, &nets); err != nil {
		log.Printf("[runner] task network pool list decode failed, using Docker default: %v", err)
		return netip.Prefix{}, netip.Addr{}, false, nil
	}
	used := make([]netip.Prefix, 0, len(nets))
	for _, n := range nets {
		for _, c := range n.IPAM.Config {
			if p, perr := netip.ParsePrefix(strings.TrimSpace(c.Subnet)); perr == nil && p.Addr().Is4() {
				used = append(used, p.Masked())
			}
		}
	}
	slots := uint64(1) << uint(taskNetSubnetBits-pool.Bits())
	start := taskIDHash(taskID) % slots
	for i := uint64(0); i < slots; i++ {
		slot := (start + i) % slots
		base := taskNetSlotBase(pool, slot)
		pfx := netip.PrefixFrom(base, taskNetSubnetBits).Masked()
		if !pool.Contains(pfx.Addr()) {
			continue
		}
		conflict := false
		for _, u := range used {
			if pfx.Overlaps(u) {
				conflict = true
				break
			}
		}
		if conflict {
			continue
		}
		gw := pfx.Addr().Next()
		if !gw.IsValid() || !pfx.Contains(gw) {
			return netip.Prefix{}, netip.Addr{}, false, errors.New("task network gateway calculation failed")
		}
		return pfx, gw, true, nil
	}
	return netip.Prefix{}, netip.Addr{}, false, fmt.Errorf("task network pool %s has no free subnets", pool)
}
