package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCustomArtifactGCSelectivePruning(t *testing.T) {
	t.Setenv("SAFEGUARD_INTENT_CLEANUP_MB", "10")
	dataDir := t.TempDir()
	intentDir := filepath.Join(dataDir, "tasks", "6", "i970")
	subDir := filepath.Join(intentDir, "nested")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	writeSized := func(rel string, mb int64) string {
		p := filepath.Join(intentDir, rel)
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(mb << 20); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()
		return p
	}

	bigBin := writeSized("layer.bin", 12)
	bigTgz := writeSized("nested/pkg.tgz", 15)
	hugeTxt := writeSized("raw_dump.txt", 32)
	script := writeSized("probe.py", 1)
	jsonEvidence := writeSized("hits.json", 12) // >=10MiB but .json and <30MiB -> kept
	smallBin := writeSized("sample.bin", 2)     // <10MiB -> kept

	pruned, freed := cleanupIntentLargeArtifacts(dataDir, "6", 970)
	wantFreed := int64(12+15+32) << 20
	if pruned != 3 || freed != wantFreed {
		t.Fatalf("pruned=%d freed=%d, want 3 / %d", pruned, freed, wantFreed)
	}

	for _, removed := range []string{bigBin, bigTgz, hugeTxt} {
		if _, err := os.Stat(removed); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be pruned, stat err=%v", removed, err)
		}
	}
	for _, kept := range []string{script, jsonEvidence, smallBin} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("expected %s to be preserved, stat err=%v", kept, err)
		}
	}

	// Setting threshold to 0 disables pruning completely.
	t.Setenv("SAFEGUARD_INTENT_CLEANUP_MB", "0")
	anotherBin := writeSized("keep_me.bin", 40)
	p2, f2 := cleanupIntentLargeArtifacts(dataDir, "6", 970)
	if p2 != 0 || f2 != 0 {
		t.Fatalf("expected disabled GC when env=0, got (%d, %d)", p2, f2)
	}
	if _, err := os.Stat(anotherBin); err != nil {
		t.Fatalf("expected %s kept when GC disabled", anotherBin)
	}
}
