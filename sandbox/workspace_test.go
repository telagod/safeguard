package sandbox

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDockerTaskMountIdentity(t *testing.T) {
	type mount struct {
		Source, Destination, Type string
		RW                        bool
	}
	workspace := mount{"/volume/work/_data", "/w", "volume", true}
	audit := mount{"/host/audit", "/a", "bind", true}
	for _, tc := range []struct {
		name   string
		mounts []mount
		ok     bool
	}{
		{"volume and bind", []mount{workspace, audit}, true},
		{"missing", []mount{workspace}, false},
		{"duplicate", []mount{workspace, workspace, audit}, false},
		{"readonly", []mount{workspace, {"/host/audit", "/a", "bind", false}}, false},
		{"tmpfs", []mount{workspace, {"/host/audit", "/a", "tmpfs", true}}, false},
		{"missing source", []mount{workspace, {"", "/a", "bind", true}}, false},
		{"relative", []mount{workspace, {"data/audit", "/a", "bind", true}}, false},
		{"overlap", []mount{workspace, {workspace.Source + "/audit", "/a", "bind", true}}, false},
		{"alias", []mount{workspace, {workspace.Source, "/a", "bind", true}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newFakeDockerBackend(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || !strings.HasPrefix(r.URL.Path, "/containers/") || !strings.HasSuffix(r.URL.Path, "/json") {
					t.Errorf("unexpected request %s", r.URL.Path)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"Mounts": tc.mounts})
			}))
			b.cfg.WorkspaceRoot, b.cfg.AuditRoot = "/w", "/a"
			b.cfg.RequireMountInspection = true
			ws, au, err := b.taskMounts(t.Context(), "9")
			if (err == nil) != tc.ok {
				t.Fatalf("accepted=%v err=%v", err == nil, err)
			}
			if tc.ok && (ws != workspace.Source+"/9" || au != audit.Source+"/9") {
				t.Fatal("mounts do not refer to the inspected host paths")
			}
		})
	}
}

func TestDockerTaskMountNoLocalFallback(t *testing.T) {
	b := newFakeDockerBackend(t, http.NotFoundHandler())
	b.cfg.HostAuditRoot = "./data/audit"
	if _, _, err := b.taskMounts(t.Context(), "3"); err == nil {
		t.Fatal("relative bind without inspect")
	}
	if _, err := b.Recover(t.Context()); err == nil || !strings.Contains(err.Error(), "runner mounts") {
		t.Fatalf("relative root became ready: %v", err)
	}
	b.cfg.HostAuditRoot = "/a"
	b.cfg.RequireMountInspection = true
	if _, err := b.Recover(t.Context()); err == nil || !strings.Contains(err.Error(), "runner mounts") {
		t.Fatalf("runner became ready: %v", err)
	}
}

func TestTaskDirectoriesRequireTrustedParents(t *testing.T) {
	ws, au := t.TempDir(), t.TempDir()
	if err := prepareTaskDirectories(ws, au, "7"); err != nil {
		t.Fatal(err)
	}
	st, err := os.Lstat(filepath.Join(ws, "7"))
	if err != nil || !st.IsDir() || st.Mode().Perm()&0022 != 0 || !trustedOwner(st) {
		t.Fatal("task parent exposed")
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(ws, "8")); err != nil {
		t.Fatal(err)
	}
	if err := prepareTaskDirectories(ws, au, "8"); err == nil {
		t.Fatal("followed a symlink")
	}
	if err := os.Chmod(ws, 0775); err != nil {
		t.Fatal(err)
	}
	if err := prepareTaskDirectories(ws, au, "9"); err == nil {
		t.Fatal("accepted group-writable parent")
	}
}

func TestDockerNetworkConflictRechecksWinner(t *testing.T) {
	for _, tc := range []struct {
		name, owner, task string
		internal, ok      bool
	}{
		{"ours", "fixture", "6", true, true}, {"foreign", "other", "6", true, false},
		{"another task", "fixture", "8", true, false}, {"public", "fixture", "6", false, false},
		{"vanished", "", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gets, creates atomic.Int32
			b := newFakeDockerBackend(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /networks/task6":
					if gets.Add(1) == 1 || tc.owner == "" {
						http.NotFound(w, r)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"Name": r.URL.Path[len("/networks/"):], "Id": sha256Hex("network-id"), "Driver": "bridge", "Internal": tc.internal, "Labels": map[string]string{LabelManagedBy: ManagedByRunner, LabelDeployment: tc.owner, LabelTask: tc.task}})
				case "GET /networks":
					_, _ = w.Write([]byte("[]"))
				case "POST /networks/create":
					creates.Add(1)
					w.WriteHeader(http.StatusConflict)
				default:
					t.Errorf("unexpected %s", r.URL.Path)
				}
			}))
			err := b.ensureNetwork(t.Context(), "task6", true, "6")
			if (err == nil) != tc.ok || creates.Load() != 1 || gets.Load() != 2 {
				t.Fatalf("winner err=%v creates=%d inspect=%d", err, creates.Load(), gets.Load())
			}
		})
	}
}

func TestDockerFailedStartRetainsContainerUntilConfirmed(t *testing.T) {
	for _, stage := range []string{"proxy", "worker", "attach"} {
		t.Run(stage, func(t *testing.T) {
			var refuse atomic.Bool
			refuse.Store(true)
			b := newFakeDockerBackend(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /networks/safeguard-task-fixture-n1":
					_ = json.NewEncoder(w).Encode(map[string]any{"Name": r.URL.Path[len("/networks/"):], "Id": sha256Hex("network-id"), "Driver": "bridge", "Internal": true, "Labels": map[string]string{LabelManagedBy: ManagedByRunner, LabelDeployment: "fixture", LabelTask: "n1"}})
				case "GET /networks/egress-net":
					_, _ = w.Write([]byte(fixtureEgress))
				case "GET /networks":
					_, _ = w.Write([]byte(dockerNets))
				case "POST /containers/create":
					id := "p"
					if strings.Contains(r.URL.Query().Get("name"), "worker") {
						id = "w"
					}
					_ = json.NewEncoder(w).Encode(map[string]string{"Id": sha256Hex(id)})
				case "POST /networks/" + sha256Hex("egress-bridge") + "/connect":
					if stage == "attach" {
						w.WriteHeader(500)
					}
				case "POST /containers/" + sha256Hex("p") + "/start":
					if stage == "proxy" {
						w.WriteHeader(500)
					}
				case "POST /containers/" + sha256Hex("w") + "/start":
					if stage == "worker" {
						w.WriteHeader(500)
					}
				case "DELETE /containers/" + sha256Hex("w"), "DELETE /containers/" + sha256Hex("p"):
					if refuse.Load() {
						w.WriteHeader(500)
					} else {
						w.WriteHeader(204)
					}
				default:
					http.NotFound(w, r)
				}
			}))
			b.cfg.WorkspaceRoot, b.cfg.AuditRoot = t.TempDir(), t.TempDir()
			b.cfg.HostWorkspaceRoot, b.cfg.HostAuditRoot = b.cfg.WorkspaceRoot, b.cfg.AuditRoot
			if _, err := b.ensureTask(t.Context(), "n1", nil, nil); err == nil {
				t.Fatal("reported successful start")
			}
			tc := b.tasks["n1"]
			if tc == nil || tc.proxyID != sha256Hex("p") || stage == "worker" && tc.workerID != sha256Hex("w") || !tc.verifiedAt.IsZero() {
				t.Fatal("forgot uncertain container")
			}
			refuse.Store(false)
			tc.netName = ""
			if err := b.Delete(t.Context(), "n1"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDockerMissingCreateReceipt(t *testing.T) {
	valid, _ := json.Marshal(map[string]string{"Id": sha256Hex("worker")})
	for _, receipt := range []string{"", "null", "{}", "{\"Warnings\":[]}", string(valid) + "{}", string(valid) + "["} {
		if _, err := createdDockerID(strings.NewReader(receipt)); err == nil {
			t.Fatalf("accepted missing or ambiguous container identity: %q", receipt)
		}
	}
}

func TestTaskDirectoriesVerifyBothRootsBeforeMutation(t *testing.T) {
	parent := t.TempDir()
	ws, au := filepath.Join(parent, "workspace"), filepath.Join(parent, "audit")
	if err := os.Mkdir(ws, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(au, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(au, 0777); err != nil {
		t.Fatal(err)
	}
	if err := prepareTaskDirectories(ws, au, "51"); err == nil {
		t.Fatal("accepted unsafe audit root")
	}
	if _, err := DockerDeploymentID(au, "panel"); err == nil {
		t.Fatal("published deployment identity under unsafe root")
	}
	if err := os.Symlink(parent, filepath.Join(parent, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := prepareTaskDirectories(ws, filepath.Join(parent, "alias", "workspace"), "51"); err == nil {
		t.Fatal("accepted the same volume as workspace and audit")
	}
	if _, err := os.Stat(filepath.Join(ws, "51")); !os.IsNotExist(err) {
		t.Fatalf("workspace was changed before root checks: %v", err)
	}
	if err := os.Symlink(ws, filepath.Join(parent, "linked-audit")); err != nil {
		t.Fatal(err)
	}
	if _, err := DockerDeploymentID(filepath.Join(parent, "linked-audit"), "panel"); err == nil {
		t.Fatal("accepted deployment identity in a linked directory")
	}
	if _, err := os.Stat(filepath.Join(ws, deploymentFile)); !os.IsNotExist(err) {
		t.Fatalf("identity appeared in workspace: %v", err)
	}
	if _, err := DockerDeploymentID(ws, "panel"); err != nil {
		t.Fatal(err)
	}
	if got := TaskProxyHost(filepath.Join(parent, "linked-audit"), "51"); got != "" {
		t.Fatalf("accepted proxy from untrusted root: %s", got)
	}
}
