package workspace

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDirectoryFollowsPublishedTree(t *testing.T) {
	writer, _, _, src := publishedFixture(t)
	raw := `{"version":1,"projects":[{"id":"festival","name":"Summer Festival","systems":["tickets","venue"],"default":"tickets"}],"assignees":[{"id":"mail","name":"Mailer","prefixes":["mail-"]},{"id":"audit","name":"Audit","prefixes":["mail-review-"]}]}`
	putFixture(t, writer, directoryFile, raw)
	local, err := Read(writer)
	if err != nil || local.Directory == nil || local.Directory.Systems["venue"].Default != "tickets" {
		t.Fatal(err, local.Warnings)
	}
	before, err := src.Read(context.Background())
	if err != nil || before.Directory != nil {
		t.Fatal("unpublished changes visible", err)
	}
	publishFixture(t, writer, "group festival work")
	got, err := src.Read(context.Background())
	if err != nil || got.DirectoryRevision() != local.DirectoryRevision() {
		t.Fatal(err, got.Warnings)
	}
	if got.Directory.ResolveOwner("mail-review-1") != nil || got.Directory.ResolveOwner("mail-1").ID != "mail" {
		t.Fatal("owner ambiguity")
	}
	b, _ := json.Marshal(got)
	if strings.Contains(string(b), "Summer Festival") {
		t.Fatal("private configuration exposed")
	}
	if err := os.Rename(filepath.Join(writer, directoryFile), filepath.Join(writer, "other")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other", filepath.Join(writer, directoryFile)); err != nil {
		t.Fatal(err)
	}
	local, _ = Read(writer)
	if local.Directory != nil {
		t.Fatal("read directory symlink")
	}
}
func TestInvalidDirectory(t *testing.T) {
	for _, raw := range []string{`{}`, `{"version":2}`, `{"version":1,"typo":[]}`, `{"version":1,"projects":[{"id":"a","name":"Alpha","systems":["a","a"]}]}`, `{"version":1,"assignees":[{"id":"a","name":"All","prefixes":[""]}]}`} {
		if parseDirectory([]byte(raw)) != nil {
			t.Fatal(raw)
		}
	}
}
