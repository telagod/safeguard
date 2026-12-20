package sandbox

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Read only the checked-in templates. Neither the Docker CLI nor the user's
// Compose environment is involved in these tests.
type desktopTemplate struct {
	Services map[string]struct {
		Image       string
		Volumes     []yaml.Node
		DependsOn   map[string]struct{ Condition string } `yaml:"depends_on"`
		Environment map[string]string
		NetworkMode string `yaml:"network_mode"`
		ReadOnly    bool   `yaml:"read_only"`
		Command     []string
		CapDrop     []string `yaml:"cap_drop"`
	} `yaml:"services"`
	Volumes map[string]any
}

func desktopReadTemplate(t *testing.T, name string) desktopTemplate {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", name))
	if err != nil {
		t.Fatal(err)
	}
	var doc desktopTemplate
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

type desktopMount struct {
	Type, Source, Target string
	ReadOnly             bool `yaml:"read_only"`
	Volume               struct {
		NoCopy bool `yaml:"nocopy"`
	}
}

// Compose uses the destination path as its merge key. Split short mount
// declarations from the right to leave variable default expressions intact.
func desktopServiceMounts(t *testing.T, service string, docs ...desktopTemplate) map[string]desktopMount {
	t.Helper()
	mounts := make(map[string]desktopMount)
	for _, doc := range docs {
		for _, item := range doc.Services[service].Volumes {
			var m desktopMount
			if item.Kind == yaml.ScalarNode {
				value := item.Value
				m.ReadOnly = strings.HasSuffix(value, ":ro")
				value = strings.TrimSuffix(value, ":ro")
				i := strings.LastIndexByte(value, ':')
				if i < 1 {
					t.Fatal("unexpected short volume declaration")
				}
				m.Source, m.Target = value[:i], value[i+1:]
				m.Type = "bind"
				if _, ok := doc.Volumes[m.Source]; ok {
					m.Type = "volume"
				}
			} else if err := item.Decode(&m); err != nil {
				t.Fatal(err)
			}
			if m.Source == "" || m.Target == "" {
				t.Fatalf("%s has an unresolved mount", service)
			}
			mounts[m.Target] = m
		}
	}
	return mounts
}

func TestDesktopComposeSharedVolumes(t *testing.T) {
	desktop := desktopReadTemplate(t, "docker-compose.desktop.yml")
	for _, name := range []string{"docker-compose.yml", "docker-compose.ghcr.yml"} {
		t.Run(name, func(t *testing.T) {
			base := desktopReadTemplate(t, name)
			for _, service := range []string{"safeguard", "safeguard-runner", "safeguard-egress-router"} {
				mounts := desktopServiceMounts(t, service, base, desktop)
				legacy := desktopServiceMounts(t, service, base)
				if desktop.Services[service].DependsOn["desktop-storage-check"].Condition != "service_completed_successfully" {
					t.Fatalf("%s must wait for a successful storage check", service)
				}
				for _, part := range []string{"tasks", "egress-audit", "egress-router"} {
					target := "/app/data/" + part
					if service == "safeguard-egress-router" && part == "tasks" {
						continue
					}
					if service != "safeguard" && legacy[target].Source != "./data/"+part {
						t.Fatalf("unexpected legacy %s mount for %s", service, part)
					}
					m := mounts[target]
					readOnly := service == "safeguard-egress-router" && part == "egress-audit"
					_, declared := desktop.Volumes[m.Source]
					if !declared || m.Type != "volume" || m.Source != "desktop-"+part || !m.Volume.NoCopy || m.ReadOnly != readOnly {
						t.Fatalf("%s does not share the correct %s volume", service, part)
					}
					delete(mounts, target)
				}
				switch service {
				case "safeguard":
					for _, volume := range []string{"data", "skills", "keys"} {
						target := "/app/" + volume
						if mounts[target].Source != volume || mounts[target].Type != "volume" {
							t.Fatalf("lost original %s volume", volume)
						}
						delete(mounts, target)
					}
				case "safeguard-runner":
					const socket = "/var/run/docker.sock"
					if mounts[socket] != legacy[socket] || mounts[socket].Source == "" {
						t.Fatal("runner socket was changed")
					}
					delete(mounts, socket)
					env := desktop.Services[service].Environment
					if env["SAFEGUARD_REQUIRE_MOUNT_INSPECTION"] != "true" || env["SAFEGUARD_HOST_WORKSPACE_ROOT"] != "/app/data/tasks" || env["SAFEGUARD_HOST_AUDIT_ROOT"] != "/app/data/egress-audit" {
						t.Fatal("desktop runner must require mount discovery")
					}
				}
				if len(mounts) != 0 {
					t.Fatalf("%s inherits an unchecked mount", service)
				}
			}
		})
	}
}

func TestDesktopComposeChecksBothLegacyLocations(t *testing.T) {
	desktop := desktopReadTemplate(t, "docker-compose.desktop.yml")
	const check = "desktop-storage-check"
	svc := desktop.Services[check]
	if !strings.Contains(svc.Image, "@sha256:") || svc.NetworkMode != "none" || !svc.ReadOnly || !slices.Contains(svc.CapDrop, "ALL") {
		t.Fatal("storage check must run offline with a pinned image and read-only filesystem")
	}
	mounts := desktopServiceMounts(t, check, desktop)
	for target, source := range map[string]string{"/legacy-volume": "data", "/legacy-host/tasks": "./data/tasks", "/legacy-host/egress-audit": "./data/egress-audit", "/legacy-host/egress-router": "./data/egress-router"} {
		if m := mounts[target]; !m.ReadOnly || m.Source != source {
			t.Fatalf("storage check cannot safely inspect %s", target)
		}
	}
	if len(mounts) != 4 || len(svc.Command) != 1 {
		t.Fatal("unexpected storage check inputs")
	}
	for _, guard := range []string{"for root in /legacy-volume /legacy-host", "for part in tasks egress-audit egress-router", "find \"$$dir\" -mindepth 1", "[ -z \"$$occupied\" ] || refuse", "exit 1"} {
		if !strings.Contains(svc.Command[0], guard) {
			t.Fatalf("missing storage check %q", guard)
		}
	}
}
