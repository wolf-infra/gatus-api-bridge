package gatus

import (
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const handWritten = `alerting:
  discord:
    webhook-url: https://example.com/hook
storage:
  type: sqlite
  path: /data/data.db
endpoints:
  - name: manual
    group: core
    url: https://manual.example.com
    body: keep
    client:
      insecure: true
      timeout: 5s
    ui:
      description: written by hand
    dns:
      query-name: example.com
    alerts:
      - type: discord
        provider-override:
          webhook-url: https://example.com/other
`

func newTestManager(t *testing.T, content string) (*Manager, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if content != "" {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return NewManager(path, false, slog.New(slog.NewTextHandler(io.Discard, nil))), path
}

func readYAML(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := yaml.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// Writes must keep everything the bridge doesn't model: other top-level keys,
// unknown endpoint fields and unknown alert fields.
func TestWritesPreserveHandWrittenConfig(t *testing.T) {
	writes := map[string]func(m *Manager) (bool, error){
		"add": func(m *Manager) (bool, error) {
			return m.AddEndpoint(Endpoint{Name: "new", Group: "g", URL: "https://new"})
		},
		"delete": func(m *Manager) (bool, error) { return m.DeleteEndpoint("gone", "g") },
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			m, path := newTestManager(t, handWritten+"  - name: gone\n    group: g\n    url: https://gone\n")
			if ok, err := write(m); err != nil || !ok {
				t.Fatalf("write = %v, %v", ok, err)
			}
			cfg := readYAML(t, path)
			if cfg["storage"].(map[string]any)["type"] != "sqlite" || cfg["alerting"] == nil {
				t.Errorf("top-level keys lost: %v", cfg)
			}
			ep := cfg["endpoints"].([]any)[0].(map[string]any)
			if ep["body"] != "keep" || ep["dns"] == nil {
				t.Errorf("endpoint fields lost: %v", ep)
			}
			if c := ep["client"].(map[string]any); c["insecure"] != true || c["timeout"] != "5s" {
				t.Errorf("client lost: %v", c)
			}
			if ep["ui"].(map[string]any)["description"] != "written by hand" {
				t.Errorf("ui lost: %v", ep["ui"])
			}
			if ep["alerts"].([]any)[0].(map[string]any)["provider-override"] == nil {
				t.Errorf("alert fields lost: %v", ep["alerts"])
			}
		})
	}
}

// What traefik-mesh-companion sends must be stored and listed back.
func TestBodyClientAndUIRoundTrip(t *testing.T) {
	m, path := newTestManager(t, "")
	payload := `{"name":"api","group":"g","url":"https://api","body":"{\"ping\":1}","client":{"insecure":true},"ui":{"description":"API"}}`
	var ep Endpoint
	if err := json.Unmarshal([]byte(payload), &ep); err != nil {
		t.Fatal(err)
	}
	if ok, err := m.AddEndpoint(ep); err != nil || !ok {
		t.Fatalf("add = %v, %v", ok, err)
	}
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), "insecure: true") {
		t.Errorf("client not written:\n%s", data)
	}
	got, err := m.GetEndpoints("g")
	if err != nil || len(got) != 1 {
		t.Fatalf("list = %v, %v", got, err)
	}
	out, _ := json.Marshal(got[0])
	for _, want := range []string{`"body":"{\"ping\":1}"`, `"client":{"insecure":true}`, `"ui":{"description":"API"}`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("listed %s, missing %s", out, want)
		}
	}
}

func TestAddRefusesToOverwriteUnparsableFile(t *testing.T) {
	const broken = "endpoints: [\n  not yaml"
	m, path := newTestManager(t, broken)
	if ok, err := m.AddEndpoint(Endpoint{Name: "x", Group: "g", URL: "https://x"}); err == nil || ok {
		t.Fatalf("add = %v, %v; want an error", ok, err)
	}
	if data, _ := os.ReadFile(path); string(data) != broken {
		t.Errorf("file was rewritten:\n%s", data)
	}
}

func TestAddCreatesMissingFileAndSkipsDuplicates(t *testing.T) {
	m, path := newTestManager(t, "")
	ep := Endpoint{Name: "x", Group: "g", URL: "https://x"}
	if ok, err := m.AddEndpoint(ep); err != nil || !ok {
		t.Fatalf("first add = %v, %v", ok, err)
	}
	if ok, err := m.AddEndpoint(ep); err != nil || ok {
		t.Fatalf("duplicate add = %v, %v; want false, nil", ok, err)
	}
	if n := len(readYAML(t, path)["endpoints"].([]any)); n != 1 {
		t.Errorf("got %d endpoints, want 1", n)
	}
}
