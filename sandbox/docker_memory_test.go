package sandbox

import "testing"

func TestDockerWorkerMemoryConfig(t *testing.T) {
	cases := []struct {
		name string
		inMB int64
		want int64
	}{
		{"zero uses default 2GiB", 0, DefaultWorkerMemoryMB << 20},
		{"negative uses default 2GiB", -512, DefaultWorkerMemoryMB << 20},
		{"custom 3GiB", 3072, 3072 << 20},
		{"below min clamps to MinWorkerMemoryMB", 64, MinWorkerMemoryMB << 20},
		{"above max clamps to MaxWorkerMemoryMB", 131072, MaxWorkerMemoryMB << 20},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := NewDockerBackend(DockerConfig{WorkerMemoryMB: tc.inMB})
			if got := b.workerMemoryBytes(); got != tc.want {
				t.Fatalf("WorkerMemoryMB=%d: got %d bytes, want %d", tc.inMB, got, tc.want)
			}
		})
	}
}
