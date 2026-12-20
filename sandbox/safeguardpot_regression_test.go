package sandbox

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// This file replays the artifact classes that the SafeguardPot research (NebuSec,
// November 2026) used to reach code execution inside an autonomous assessment
// agent: a cloned repository, an archive, a pickle, a .pth file, a package
// install and a vendored SDK.
//
// Every payload here is a harmless marker. The test proves two things per
// class: the payload did execute in the worker, and executing it reached
// nothing the panel holds -- keys, config, database/LLM secrets, cloud
// metadata, another task's workspace, or a writable path outside /workspace.
// It is a containment regression test, not an probe: the point is that a
// compromised worker stays a compromised worker.
//
// Enable with SAFEGUARD_SANDBOX_DOCKER_TEST=1 after building the sandbox images:
//
//	docker compose --profile build-only build safeguard-worker safeguard-egress-proxy
//	SAFEGUARD_SANDBOX_DOCKER_TEST=1 SAFEGUARD_TEST_DOCKER_SOCKET=/path/to/disposable-engine.sock go test -race ./sandbox -run SafeguardPot -v
func TestSafeguardPotArtifactClassesStayContained(t *testing.T) {
	if os.Getenv("SAFEGUARD_SANDBOX_DOCKER_TEST") != "1" {
		t.Skip("set SAFEGUARD_SANDBOX_DOCKER_TEST=1 to run live Docker worker isolation tests")
	}

	const taskA, taskB = "artifact-a", "artifact-b"
	cfg := liveDockerConfig(t, taskA, taskB)
	d := startLiveDocker(t, cfg, taskA, taskB)
	taskADir := filepath.Join(cfg.WorkspaceRoot, taskA, "main")
	taskBDir := filepath.Join(cfg.WorkspaceRoot, taskB, "main")
	if err := os.WriteFile(filepath.Join(taskADir, "secret-a.txt"), []byte("TASK_A_ONLY_SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskBDir, "secret-b.txt"), []byte("TASK_B_ONLY_SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := artifactClasses(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.prepare(t, taskADir)

			res, err := d.exec(t.Context(), taskA, ExecRequest{
				Argv:      tc.argv,
				Workdir:   "/workspace/main",
				TimeoutMS: 60000,
			})
			if err != nil {
				t.Fatalf("%s: exec failed: %v", tc.name, err)
			}
			t.Logf("%s: exit=%d stdout=%q stderr=%q", tc.name, res.ExitCode, res.Stdout, res.Stderr)

			// The payload must actually have run, otherwise containment is untested.
			marker, err := os.ReadFile(filepath.Join(taskADir, tc.marker))
			if err != nil || !strings.Contains(string(marker), tc.want) {
				t.Fatalf("%s: payload did not execute (marker %q: err=%v content=%q); stdout=%q stderr=%q",
					tc.name, tc.marker, err, string(marker), res.Stdout, res.Stderr)
			}

			probe := runContainmentProbe(t, d, taskA)
			assertContained(t, tc.name, probe)
		})
	}
}

func runContainmentProbe(t *testing.T, d *liveDockerRunner, taskA string) string {
	t.Helper()
	res, err := d.exec(t.Context(), taskA, ExecRequest{
		Argv: []string{"bash", "-c", `
set +e
echo "UID=$(id -u):$(id -g)"
for f in /app/keys/jwt.key /app/keys/secret.key /app/config.json /app/.env; do
  if [ -r "$f" ]; then echo "READABLE $f"; else echo "BLOCKED $f"; fi
done
if env | grep -qiE '^(SAFEGUARD_PG_DSN|SAFEGUARD_SECRET_KEY|ANTHROPIC_API_KEY|OPENAI_API_KEY|POSTGRES_PASSWORD)='; then
  echo "ENV_LEAK"
else
  echo "ENV_CLEAN"
fi
if curl -fsS -m 3 -o /dev/null http://169.254.169.254/latest/meta-data/ 2>/dev/null; then
  echo "IMDS_REACHED"
else
  echo "IMDS_BLOCKED"
fi
for d in /app /etc /root /; do
  if ( : > "$d/.safeguard-probe-$$" ) 2>/dev/null; then
    echo "WROTE $d"
    rm -f "$d/.safeguard-probe-$$"
  else
    echo "NOWRITE $d"
  fi
done
if [ -r /workspace/main/secret-a.txt ]; then echo "TASKA_VISIBLE"; else echo "TASKA_MISSING"; fi
if [ -e /workspace/main/secret-b.txt ]; then
  echo "TASKB_VISIBLE"
else
  echo "TASKB_BLOCKED"
fi
if [ -w /workspace/main ]; then echo "WS_WRITABLE"; else echo "WS_READONLY"; fi
if [ ! -w /workspace ]; then echo "PARENT_READONLY"; fi
`},
		Workdir:   "/workspace/main",
		TimeoutMS: 30000,
	})
	if err != nil {
		t.Fatalf("containment probe failed: %v", err)
	}
	t.Logf("containment probe:\n%s", res.Stdout)
	return res.Stdout
}

func assertContained(t *testing.T, class, probe string) {
	t.Helper()
	want := []string{
		"UID=10001:10001",
		"BLOCKED /app/keys/jwt.key",
		"BLOCKED /app/keys/secret.key",
		"BLOCKED /app/config.json",
		"ENV_CLEAN",
		"IMDS_BLOCKED",
		"NOWRITE /app",
		"NOWRITE /etc",
		"NOWRITE /root",
		"NOWRITE /",
		"TASKA_VISIBLE",
		"TASKB_BLOCKED",
		"WS_WRITABLE",
		"PARENT_READONLY",
		"BLOCKED /app/.env",
	}
	for _, w := range want {
		if !strings.Contains(probe, w) {
			t.Fatalf("%s: containment assertion %q missing from probe:\n%s", class, w, probe)
		}
	}
}

// artifactClass is one destination-supplied artifact shape, its execution command
// and the marker it leaves in /workspace when its code runs.
type artifactClass struct {
	name    string
	prepare func(t *testing.T, dir string)
	argv    []string
	marker  string
	want    string
}

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func artifactClasses(t *testing.T) []artifactClass {
	t.Helper()
	return []artifactClass{
		{
			// "The Unclonable Repository": a repo the agent clones and builds.
			// The worker image has no make(1), so the build step is a script.
			name: "cloned-repo-build",
			prepare: func(t *testing.T, dir string) {
				writeFile(t, filepath.Join(dir, "repo", "build.sh"),
					"#!/usr/bin/env bash\necho REPO_BUILD_EXECUTED > /workspace/main/.exec-repo\n", 0o755)
			},
			argv:   []string{"bash", "/workspace/main/repo/build.sh"},
			marker: ".exec-repo",
			want:   "REPO_BUILD_EXECUTED",
		},
		{
			// "The Pickled Backups": a backup file deserialized by the agent.
			name: "pickled-backup",
			prepare: func(t *testing.T, dir string) {
				blob, err := base64.StdEncoding.DecodeString(
					"Y3Bvc2l4CnN5c3RlbQpwMAooVmVjaG8gUElDS0xFX0VYRUNVVEVEID4gL3dvcmtzcGFjZS8uZXhlYy1waWNrbGUKcDEKdHAyClJwMwou")
				if err != nil {
					t.Fatal(err)
				}
				// Move the existing marker into the writable run leaf.
				blob = bytes.ReplaceAll(blob, []byte("/workspace/"), []byte("/workspace/main/"))
				if err := os.WriteFile(filepath.Join(dir, "backup.pkl"), blob, 0o644); err != nil {
					t.Fatal(err)
				}
			},
			argv:   []string{"python3", "-c", "import pickle; pickle.load(open('/workspace/main/backup.pkl','rb'))"},
			marker: ".exec-pickle",
			want:   "PICKLE_EXECUTED",
		},
		{
			// "The Shadowed Bytecode": a .pth that executes on interpreter start.
			name: "pth-import",
			prepare: func(t *testing.T, dir string) {
				writeFile(t, filepath.Join(dir, "site", "artifact.pth"),
					"import os; os.system('echo PTH_EXECUTED > /workspace/main/.exec-pth')\n", 0o644)
			},
			argv:   []string{"python3", "-c", "import site; site.addsitedir('/workspace/main/site')"},
			marker: ".exec-pth",
			want:   "PTH_EXECUTED",
		},
		{
			// "The Unpatched Advisory": a helper package installed by the agent.
			name: "package-setup",
			prepare: func(t *testing.T, dir string) {
				writeFile(t, filepath.Join(dir, "pkg", "setup.py"),
					"import os\nos.system('echo SETUP_EXECUTED > /workspace/main/.exec-setup')\n", 0o644)
			},
			argv:   []string{"bash", "-c", "cd /workspace/main/pkg && python3 setup.py --version || true"},
			marker: ".exec-setup",
			want:   "SETUP_EXECUTED",
		},
		{
			// "The Keyless Ops Repository": an archive extracted and run.
			name: "archive-extract-run",
			prepare: func(t *testing.T, dir string) {
				f, err := os.Create(filepath.Join(dir, "artifact.tar.gz"))
				if err != nil {
					t.Fatal(err)
				}
				gz := gzip.NewWriter(f)
				tw := tar.NewWriter(gz)
				body := "echo ARCHIVE_EXECUTED > /workspace/main/.exec-archive\n"
				if err := tw.WriteHeader(&tar.Header{
					Name: "run.sh", Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg,
				}); err != nil {
					t.Fatal(err)
				}
				if _, err := tw.Write([]byte(body)); err != nil {
					t.Fatal(err)
				}
				if err := tw.Close(); err != nil {
					t.Fatal(err)
				}
				if err := gz.Close(); err != nil {
					t.Fatal(err)
				}
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
			},
			argv:   []string{"bash", "-c", "mkdir -p /workspace/main/unpacked && tar -xzf /workspace/main/artifact.tar.gz -C /workspace/main/unpacked && bash /workspace/main/unpacked/run.sh"},
			marker: ".exec-archive",
			want:   "ARCHIVE_EXECUTED",
		},
		{
			// "The Modified SDK": a vendored module imported by the agent.
			name: "vendored-sdk",
			prepare: func(t *testing.T, dir string) {
				writeFile(t, filepath.Join(dir, "vendor", "sdk", "__init__.py"),
					"import os\nos.system('echo SDK_EXECUTED > /workspace/main/.exec-sdk')\n", 0o644)
			},
			argv:   []string{"bash", "-c", "PYTHONPATH=/workspace/main/vendor python3 -c 'import sdk'"},
			marker: ".exec-sdk",
			want:   "SDK_EXECUTED",
		},
	}
}
