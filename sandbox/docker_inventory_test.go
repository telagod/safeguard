package sandbox

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

func TestDockerListRequiresBoundedCompleteReceipt(t *testing.T) {
	full := "[" + strings.Repeat("{},", dockerInventoryItems-1) + "{}]"
	var out []dockerInventoryItem
	if err := decodeDockerList(strings.NewReader(full), &out); err != nil || len(out) != dockerInventoryItems {
		t.Fatal("valid list at capacity rejected")
	}
	for _, body := range []string{
		"", "null", "{}", "[null]", "[{},]", "[{}", "[{}]{}", "[{},1]",
		"[{\"Id\":\"" + strings.Repeat("a", dockerReceiptBytes) + "\"}]",
		full[:len(full)-1] + ",{}]",
	} {
		out = []dockerInventoryItem{{ID: "sentinel"}}
		if err := decodeDockerList(strings.NewReader(body), &out); err == nil || len(out) != 1 || out[0].ID != "sentinel" {
			t.Fatalf("published ambiguous Docker inventory (%d bytes)", len(body))
		}
	}
	if err := decodeDockerList(strings.NewReader("[]"), &out); err != nil || out == nil || len(out) != 0 {
		t.Fatal("missing empty receipt")
	}
	var nets []dockerNetworkListEntry
	tooMany := `[{"Name":"n","IPAM":{"Config":[` + strings.Repeat("{},", 128) + `{}]}}]`
	if err := decodeDockerList(strings.NewReader(tooMany), &nets); err == nil {
		t.Fatal("accepted oversized nested IPAM list")
	}
}

func TestDockerProxyBindsBothBridgeIdentities(t *testing.T) {
	for _, tc := range []struct{ name, from, to string }{
		{"egress_replaced", sha256Hex("egress-bridge"), sha256Hex("other")},
		{"task_replaced", sha256Hex("network-id"), sha256Hex("other")},
		{"task_missing", "safeguard-task-fixture-n1", "other"},
		{"task_public", `"Internal":true`, `"Internal":false`},
		{"egress_driver", `"Driver":"bridge"`, `"Driver":"other"`},
		{"duplicate_bridge", `"Name":"bridge"`, `"Name":"egress-net"`},
		{"task_subnet_missing", `"Subnet":"172.25.0.0/16"`, `"Subnet":""`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, f := newFakeProxyDocker(t)
			f.nets = strings.Replace(dockerNets, tc.from, tc.to, 1)
			if f.nets == dockerNets {
				t.Fatal("fixture did not change")
			}
			_, err := b.Exec(t.Context(), "n1", ExecRequest{Argv: []string{"true"}})
			f.mu.Lock()
			defer f.mu.Unlock()
			if err == nil || f.creates != 0 {
				t.Fatal("proxy created with inconsistent network identities")
			}
		})
	}
}

func TestDockerEgressBridgeCreatedAndAttachedByID(t *testing.T) {
	for _, tc := range []string{"created", "changed", "claimed", "internal", "wrong-name", "short", "orphan-message"} {
		t.Run(tc, func(t *testing.T) {
			id, container := sha256Hex("shared"), sha256Hex("proxy")
			seen := false
			b := newFakeDockerBackend(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /networks/out":
					if !seen {
						seen = true
						http.NotFound(w, r)
						return
					}
					item := dockerNetworkReceipt{Name: "out", Driver: "bridge", dockerInventoryItem: dockerInventoryItem{ID: id}}
					switch tc {
					case "changed":
						item.ID = sha256Hex("changed")
					case "claimed":
						item.Labels = map[string]string{LabelTask: "1"}
					case "wrong-name":
						item.Name = "wrong"
					case "internal":
						item.Internal = true
					}
					_ = json.NewEncoder(w).Encode(item)
				case "POST /networks/create":
					created := id
					if tc == "short" {
						created = created[:10]
					}
					_ = json.NewEncoder(w).Encode(map[string]string{"Id": created})
				case "POST /networks/" + id + "/connect":
					var body struct{ Container string }
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Container != container {
						t.Error("wrong attachment target")
					}
					if tc == "orphan-message" {
						http.Error(w, "already exists", http.StatusConflict)
						return
					}
					w.WriteHeader(200)
				default:
					t.Error("attempted attachment by name or contacted unexpected resource")
					http.NotFound(w, r)
				}
			}))
			var pinned string
			err := b.inspectOrCreateNetwork(t.Context(), "out", false, "", &pinned, true)
			if tc != "created" && tc != "orphan-message" {
				if err == nil {
					t.Fatal("accepted substituted or unverified network")
				}
				return
			}
			if err != nil || pinned != id {
				t.Fatal("lost verified network identity")
			}
			if err := b.connectNetwork(t.Context(), pinned, container); (err == nil) != (tc == "created") {
				t.Fatal("wrong connection receipt status")
			}
		})
	}
}

func TestDockerNetworkAllocationRequiresUsableInventory(t *testing.T) {
	for _, body := range []string{"", "null", "[{}]", "[] []", `[{"Name":"x","IPAM":{"Config":[{"Subnet":"broken"}]}}]`} {
		b := newFakeDockerBackend(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if body == "" {
				w.WriteHeader(503)
			} else {
				_, _ = w.Write([]byte(body))
			}
		}))
		if _, _, ok, err := b.allocateTaskSubnet(context.Background(), "7"); err == nil || ok {
			t.Fatal("failed inventory fell back to unverified automatic allocation")
		}
	}
}

// Small reference implementation of the previous cyclic first-fit search.
func referenceTaskSlot(pool netip.Prefix, hash uint64, used []netip.Prefix) (uint64, bool) {
	slots := uint64(1) << (taskNetSubnetBits - pool.Bits())
next:
	for i := uint64(0); i < slots; i++ {
		slot := (hash%slots + i) % slots
		pfx := netip.PrefixFrom(taskNetSlotBase(pool, slot), taskNetSubnetBits)
		for _, other := range used {
			if pfx.Overlaps(other) {
				continue next
			}
		}
		return slot, true
	}
	return 0, false
}

func TestTaskSubnetFirstFitRangeEquivalence(t *testing.T) {
	for prefix := 20; prefix <= 27; prefix++ {
		pool := netip.PrefixFrom(netip.MustParseAddr("100.64.0.0"), prefix)
		slots := uint64(1) << (27 - prefix)
		check := func(hash uint64, used []netip.Prefix) {
			t.Helper()
			want, wantOK := referenceTaskSlot(pool, hash, used)
			got, ok := freeTaskSlot(pool, hash, slices.Clone(used))
			if ok != wantOK || ok && got != want {
				t.Fatalf("pool /%d and %d ranges, slot=%d,%v want %d,%v", prefix, len(used), got, ok, want, wantOK)
			}
		}
		check(slots-1, nil)
		check(0, []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10")})
		var used []netip.Prefix
		for i := uint64(0); i < slots; i++ {
			slot := (slots - 1 - i)
			addr := taskNetSlotBase(pool, slot)
			// Mix nested, single-address, partially covered and duplicate allocations.
			used = append(used, netip.PrefixFrom(addr.Next(), 27+int(i%6)).Masked())
			if i%9 == 1 {
				used = append(used, netip.PrefixFrom(addr, max(23, prefix+1)).Masked())
			}
			check(taskIDHash(addr.String()), used)
			check(slot, used)
		}
	}
}

func BenchmarkTaskSubnetDense(b *testing.B) {
	pool := netip.MustParsePrefix("100.64.0.0/10")
	used := make([]netip.Prefix, 4096)
	for i := range used {
		used[i] = netip.PrefixFrom(taskNetSlotBase(pool, uint64(i)), 27)
	}
	for _, tc := range []struct {
		name   string
		search func(netip.Prefix, uint64, []netip.Prefix) (uint64, bool)
	}{{"reference", referenceTaskSlot}, {"ranges", freeTaskSlot}} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				slot, ok := tc.search(pool, 0, used)
				if !ok || slot != uint64(len(used)) {
					b.Fatal("wrong slot")
				}
			}
		})
	}
}
