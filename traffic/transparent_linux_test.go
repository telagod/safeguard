//go:build linux

package traffic

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/telagod/safeguard/egress"
)

const transparentRedirectChildEnv = "SAFEGUARD_TRANSPARENT_REDIRECT_CHILD"

var redirectNamespaceKinds = [...]string{"user", "net"}

func redirectNamespacesChanged(parent, child [2]string) bool {
	for i, kind := range redirectNamespaceKinds {
		if !strings.HasPrefix(parent[i], kind+":[") || !strings.HasPrefix(child[i], kind+":[") || parent[i] == child[i] {
			return false
		}
	}
	return true
}

func TestSyntheticTransparentRedirectNamespaceGuard(t *testing.T) {
	parent := [2]string{"user:[11]", "net:[12]"}
	for _, tc := range []struct {
		name string
		ns   [2]string
		want bool
	}{
		{"missing_handles", [2]string{}, false},
		{"inherited", parent, false},
		{"only_net", [2]string{"user:[11]", "net:[22]"}, false},
		{"only_user", [2]string{"user:[21]", "net:[12]"}, false},
		{"wrong_handles", [2]string{"net:[22]", "user:[21]"}, false},
		{"isolated", [2]string{"user:[21]", "net:[22]"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if redirectNamespacesChanged(parent, tc.ns) != tc.want {
				t.Fatalf("unexpected isolation check for %v", tc.ns)
			}
		})
	}
}

// TestTransparentTCPLinuxRealIptablesRedirect exercises real Linux kernel
// iptables REDIRECT + getsockopt(SOL_IP, SO_ORIGINAL_DST) inside an isolated
// user+network namespace (unshare -rn) so the host firewall is never touched.
// Skips cleanly when unshare/ip/iptables are unavailable in the environment.
func TestTransparentTCPLinuxRealIptablesRedirect(t *testing.T) {
	phase := os.Getenv(transparentRedirectChildEnv)
	if phase == "" {
		for _, bin := range []string{"unshare", "ip", "iptables"} {
			if _, err := exec.LookPath(bin); err != nil {
				t.Skipf("skipping real iptables REDIRECT test: %s not found: %v", bin, err)
			}
		}
		var parents []*os.File
		for _, kind := range redirectNamespaceKinds {
			ns, err := os.Open("/proc/self/ns/" + kind)
			if err != nil {
				t.Skipf("cannot check %s namespace isolation: %v", kind, err)
			}
			defer ns.Close()
			parents = append(parents, ns)
		}
		dir := t.TempDir()
		run := func(phase string) ([]byte, error) {
			cmd := exec.CommandContext(t.Context(), "unshare", "-rn", os.Args[0], "-test.v", "-test.run", "^TestTransparentTCPLinuxRealIptablesRedirect$")
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "TMPDIR=" + dir, transparentRedirectChildEnv + "=" + phase}
			cmd.ExtraFiles = parents
			return cmd.CombinedOutput()
		}
		if out, err := run("probe"); err != nil {
			t.Skipf("skipping real iptables REDIRECT test: isolated netns/iptables unavailable: %v (%s)", err, bytes.TrimSpace(out))
		}

		out, err := run("1")
		if err != nil {
			t.Fatalf("isolated netns iptables REDIRECT test failed: %v\n%s", err, string(out))
		}
		return
	}

	// An inherited environment marker alone must never authorize a change to
	// loopback or the firewall. Check both inherited namespace handles before
	// the availability probe and again before the integration test.
	if (phase != "probe" && phase != "1") || os.Geteuid() != 0 {
		t.Fatal("invalid isolated child")
	}
	var parent, child [2]string
	for i, kind := range redirectNamespaceKinds {
		var err error
		parent[i], err = os.Readlink(fmt.Sprintf("/proc/self/fd/%d", 3+i))
		if err != nil {
			t.Fatalf("missing parent %s namespace handle", kind)
		}
		child[i], err = os.Readlink("/proc/self/ns/" + kind)
		if err != nil {
			t.Fatalf("cannot verify %s namespace", kind)
		}
	}
	if !redirectNamespacesChanged(parent, child) {
		t.Fatal("refusing network operations without new user and network namespaces")
	}
	for i, kind := range redirectNamespaceKinds {
		if err := os.NewFile(uintptr(3+i), kind).Close(); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("ip", "link", "set", "lo", "up").CombinedOutput(); err != nil {
		t.Fatalf("ip link set lo up: %v (%s)", err, string(out))
	}
	if phase == "probe" {
		if out, err := exec.Command("iptables", "-t", "nat", "-L", "OUTPUT", "-n").CombinedOutput(); err != nil {
			t.Fatalf("isolated iptables unavailable: %v (%s)", err, bytes.TrimSpace(out))
		}
		return
	}

	prev := egress.CurrentProfile()
	t.Cleanup(func() { egress.SetProfile(prev) })
	egress.SetProfile(egress.Profile{Name: "off"})

	// Upstream destination echo server listening on 127.0.0.2:<echoPort>.
	echoLn, err := net.Listen("tcp4", "127.0.0.2:0")
	if err != nil {
		t.Fatalf("listen echo on 127.0.0.2:0: %v", err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				req, _ := io.ReadAll(conn)
				_, _ = conn.Write(append([]byte("NETNS-ECHO:"), req...))
			}(c)
		}
	}()
	echoPort := echoLn.Addr().(*net.TCPAddr).Port

	// Start transparent TCP listener on 127.0.0.1:0 with NO origDst hook (uses real SO_ORIGINAL_DST).
	tr, err := Open(t.TempDir(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()

	bound, err := tr.StartTransparentTCP(TransparentTCPConfig{
		Addr: "127.0.0.1:0",
	})
	if err != nil {
		t.Fatalf("StartTransparentTCP: %v", err)
	}
	transPort := func() int {
		_, p, err := net.SplitHostPort(bound)
		if err != nil {
			t.Fatal(err)
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}()

	// Redirect ONLY packets sourced from 127.0.0.3 destined to 127.0.0.2:<echoPort>
	// into the transparent listener on <transPort>. SAFEGUARD's own outbound dial uses
	// default loopback source 127.0.0.1 and therefore bypasses REDIRECT cleanly.
	iptArgs := []string{
		"-t", "nat", "-A", "OUTPUT",
		"-p", "tcp",
		"-s", "127.0.0.3",
		"-d", "127.0.0.2",
		"--dport", strconv.Itoa(echoPort),
		"-j", "REDIRECT", "--to-ports", strconv.Itoa(transPort),
	}
	if out, err := exec.Command("iptables", iptArgs...).CombinedOutput(); err != nil {
		t.Fatalf("iptables %v: %v (%s)", iptArgs, err, string(out))
	}

	// 1. Real redirected client connection to 127.0.0.2:<echoPort> from 127.0.0.3.
	dialer := net.Dialer{
		Timeout:   2 * time.Second,
		LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 3)},
	}
	client, err := dialer.Dial("tcp4", fmt.Sprintf("127.0.0.2:%d", echoPort))
	if err != nil {
		t.Fatalf("dial redirected target: %v", err)
	}
	msg := []byte("real-so-original-dst-payload")
	if _, err := client.Write(msg); err != nil {
		t.Fatal(err)
	}
	if err := client.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	reply, err := io.ReadAll(client)
	if err != nil {
		t.Fatal(err)
	}
	_ = client.Close()
	want := append([]byte("NETNS-ECHO:"), msg...)
	if !bytes.Equal(reply, want) {
		t.Fatalf("redirected reply = %q, want %q", reply, want)
	}

	// Verify real SO_ORIGINAL_DST recovered 127.0.0.2:<echoPort> and stored raw_tcp_streams row.
	streams := waitForRawStreams(t, tr, 1)
	st := streams[0]
	if st.Protocol != "tcp" || st.Host != "127.0.0.2" || st.Port != echoPort {
		t.Fatalf("recorded stream = %+v, want host=127.0.0.2 port=%d", st, echoPort)
	}
	if st.C2SBytes != int64(len(msg)) || st.S2CBytes != int64(len(want)) {
		t.Fatalf("recorded bytes = (%d, %d), want (%d, %d)", st.C2SBytes, st.S2CBytes, len(msg), len(want))
	}
	var httpCount int
	if err := tr.DB().QueryRow(`SELECT COUNT(*) FROM exchanges`).Scan(&httpCount); err != nil || httpCount != 0 {
		t.Fatalf("HTTP exchanges = (%d, %v), want 0", httpCount, err)
	}

	// 2. Direct non-redirected connection to the transparent port must be refused as a self-loop.
	direct, err := net.DialTimeout("tcp4", bound, 2*time.Second)
	if err != nil {
		t.Fatalf("dial direct: %v", err)
	}
	_ = direct.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1)
	if _, rerr := direct.Read(buf); rerr == nil {
		t.Fatal("expected direct non-redirected connection to transparent port to be refused")
	}
	_ = direct.Close()
}
