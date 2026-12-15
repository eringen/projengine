package workspace

import (
	"bytes"
	"strings"
	"testing"
)

func TestOptionalMetadata(t *testing.T) {
	for _, eol := range []string{"\n", "\r\n"} {
		raw := []byte(strings.ReplaceAll(fixture("guide"), "\n", eol))
		base, err := Parse(raw, "ready", "guide.md")
		if err != nil {
			t.Fatal(err)
		}
		update := map[string]any{"priority": "high", "blocked_by": []string{"search", "docs"}}
		newRaw, changed, err := PatchTaskMarkdown(raw, update, nil, false, "")
		if err != nil || !changed {
			t.Fatalf("insert metadata: %v", err)
		}
		task, err := Parse(newRaw, "ready", "guide.md")
		if err != nil || task.Priority != "high" || len(task.BlockedBy) != 2 || !taskContentEdited(base, task, raw, newRaw) {
			t.Fatalf("read or authorization: %v", err)
		}
		spaced := bytes.Replace(newRaw, []byte(`["search","docs"]`), []byte(`[ "search", "docs" ]`), 1)
		same, changed, err := PatchTaskMarkdown(spaced, update, nil, false, "2026-12-15")
		if err != nil || changed || !bytes.Equal(same, spaced) {
			t.Fatal("no-op rewrote the file")
		}
		removed, _, err := PatchTaskMarkdown(newRaw, map[string]any{"priority": "", "blocked_by": []string{}}, nil, false, "")
		if err != nil || !bytes.Equal(removed, raw) {
			t.Fatal("clearing optional metadata changed unrelated content")
		}
	}
	for _, line := range []string{`tags: "bad"`, `tags: [null]`, `priority: "other"`, `mode: []`, `blocked_by: ["same","same"]`, `unblock_owner: "alex"`, `unknown: "x"`} {
		raw := strings.Replace(fixture("guide"), "---\n", "---\n"+line+"\n", 1)
		if _, err := Parse([]byte(raw), "ready", "guide.md"); err == nil {
			t.Errorf("accepted %s", line)
		}
	}
}
