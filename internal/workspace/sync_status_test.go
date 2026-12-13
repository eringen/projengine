package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSyncFreshness(t *testing.T) {
	file := filepath.Join(t.TempDir(), "status.json")
	for _, test := range []struct {
		state string
		age   time.Duration
		want  string
	}{
		{"current", 0, "current"}, {"dirty", 0, "dirty"}, {"busy", 0, "busy"},
		{"diverged", 0, "diverged"}, {"branch", 0, "branch"}, {"error", 0, "error"},
		{"current", time.Minute, "unavailable"}, {"current", -2 * time.Minute, "unavailable"}, {"unexpected", 0, "unavailable"},
	} {
		data, _ := json.Marshal(map[string]any{"state": test.state, "checkedAt": time.Now().Add(-test.age)})
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		state, message := readSyncStatus(file)
		if state != test.want || (message == "") != (state == "current") {
			t.Fatalf("state %q: got %q %q", test.state, state, message)
		}
	}
	if state, message := readSyncStatus(""); state != "" || message != "" {
		t.Fatal("optional sync status is not disabled")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if state, _ := readSyncStatus(file); state != "unavailable" {
		t.Fatal("missing status looks current")
	}
}
