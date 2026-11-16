package archtest_test

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const module = "github.com/CePseudoBE/gemel"

var ports = []string{"store", "cache", "objectstore", "bus"}

func rel(importPath string) string {
	return strings.TrimPrefix(strings.TrimPrefix(importPath, module), "/")
}

func portOf(path string) string {
	parts := strings.Split(path, "/")
	if len(parts) >= 3 && parts[0] == "internal" && slices.Contains(ports, parts[1]) {
		return parts[1]
	}
	return ""
}

func violation(from, to string) string {
	if from == "core" || strings.HasPrefix(from, "core/") {
		return "core must import only the standard library"
	}
	if from == "internal/web" || strings.HasPrefix(from, "internal/web/") {
		return "internal/web may use Gemel only over HTTP"
	}
	if slices.Contains(ports, from) && to != "core" {
		return "ports may import only core"
	}
	if port := portOf(from); port != "" {
		if to != "core" && to != port && !strings.HasPrefix(to, from+"/") {
			return "adapters may import only core and their own port"
		}
		return ""
	}
	// The root package is "" after rel(), and it is the composition root.
	if portOf(to) != "" && from != "" && !strings.HasPrefix(from, "cmd/") {
		return "only the root gemel package and cmd/ may import adapters"
	}
	return ""
}

func TestArchitecture(t *testing.T) {
	out, err := exec.Command("go", "list", "-e", "-f", `{{.ImportPath}} {{join .Imports " "}}`, module+"/...").Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		from := rel(fields[0])
		for _, imp := range fields[1:] {
			if !strings.HasPrefix(imp, module) {
				continue
			}
			if msg := violation(from, rel(imp)); msg != "" {
				t.Errorf("%s imports %s: %s", fields[0], imp, msg)
			}
		}
	}
}

func TestViolationRules(t *testing.T) {
	tests := []struct {
		name    string
		from    string
		to      string
		allowed bool
	}{
		{"core imports a port", "core", "store", false},
		{"port imports core", "store", "core", true},
		{"port imports another port", "store", "bus", false},
		{"adapter imports its port", "internal/store/sqlite", "store", true},
		{"adapter imports core", "internal/store/sqlite", "core", true},
		{"adapter imports another adapter", "internal/store/sqlite", "internal/bus/memory", false},
		{"adapter imports api", "internal/store/sqlite", "internal/api", false},
		{"service imports a port", "internal/api", "store", true},
		{"service imports an adapter", "internal/api", "internal/store/sqlite", false},
		{"root wires an adapter", "", "internal/store/sqlite", true},
		{"binary wires an adapter", "cmd/gemel", "internal/store/memory", true},
		{"web imports core", "internal/web", "core", false},
		{"web imports api", "internal/web", "internal/api", false},
		{"root wires web", "", "internal/web", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := violation(tt.from, tt.to) == ""
			if got != tt.allowed {
				t.Errorf("violation(%q, %q) allowed = %v, want %v", tt.from, tt.to, got, tt.allowed)
			}
		})
	}
}
