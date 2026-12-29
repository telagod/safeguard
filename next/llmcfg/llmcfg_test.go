package llmcfg

import (
	"context"
	"testing"

	"github.com/telagod/safeguard/next/llmpool"
	"github.com/telagod/safeguard/next/models"
)

type fakeLookup struct {
	all []*models.Config
}

func (f *fakeLookup) Resolve(ctx context.Context, id int64) (*models.Config, error) {
	for _, c := range f.all {
		if c.ID == id {
			return c, nil
		}
	}
	return nil, nil
}

func (f *fakeLookup) ListAll(ctx context.Context) ([]*models.Config, error) {
	return f.all, nil
}

func prof(id int64, name string, isDefault bool, priority int) *models.Config {
	return &models.Config{
		ID: id, Name: name, Format: models.FormatOpenAI,
		BaseURL: "https://example.com", Model: "m-" + name,
		IsDefault: isDefault, Priority: priority, Enabled: true,
	}
}

// TestPoolChainDefaultProfileHeads verifies the active (default) profile heads
// the failover chain even when other profiles sort earlier by id/priority.
func TestPoolChainDefaultProfileHeads(t *testing.T) {
	store := &fakeLookup{all: []*models.Config{
		prof(3, "command-code", false, 0),
		prof(4, "opencode-go", false, 0),
		prof(8, "a6", true, 0),
		prof(9, "colab", false, 5),
	}}
	p := &chainProvider{store: store, poolEnabled: true}
	members, err := p.resolveMembers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 4 {
		t.Fatalf("members = %d, want 4", len(members))
	}
	if members[0].Name != "a6" {
		t.Fatalf("chain head = %q, want default profile a6", members[0].Name)
	}
	if members[0].Rank != llmpool.RankActive {
		t.Fatalf("chain head rank = %d, want RankActive (%d)", members[0].Rank, llmpool.RankActive)
	}
}

// TestChainIDsHeadAndKeepPool verifies an explicit chain (used by auto model
// selection) puts its first id at the head while still including every other
// usable profile as fallback — it must NOT collapse to a single-member chain.
func TestChainIDsHeadAndKeepPool(t *testing.T) {
	store := &fakeLookup{all: []*models.Config{
		prof(3, "command-code", false, 0),
		prof(4, "opencode-go", false, 0),
		prof(8, "a6", true, 0),
		prof(9, "colab", false, 5),
	}}
	p := &chainProvider{store: store, poolEnabled: true, chainIDs: []int64{4, 8, 9, 3}}
	members, err := p.resolveMembers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 4 {
		t.Fatalf("members = %d, want 4 (chain must keep fallbacks)", len(members))
	}
	if members[0].ID != 4 {
		t.Fatalf("chain head = %d, want 4", members[0].ID)
	}
	if members[0].Rank != llmpool.RankActive {
		t.Fatalf("chain head rank = %d, want RankActive", members[0].Rank)
	}
}
