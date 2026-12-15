package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHistoryUsesBothRevisions(t *testing.T) {
	writer, _, _, published := publishedFixture(t)
	if err := os.Remove(filepath.Join(writer, "tasks/active/live.md")); err != nil {
		t.Fatal(err)
	}
	putFixture(t, writer, "tasks/ready/live.md", fixture("live"))
	first := publishFixture(t, writer, "release")
	putFixture(t, writer, "tasks/ready/live.md", strings.Replace(fixture("live"), "demo", "private", 1))
	putFixture(t, writer, "tasks/inbox/other.md", strings.Replace(fixture("other"), "demo", "private", 1))
	last := publishFixture(t, writer, "restricted transfer")
	w := &Watcher{Published: published}
	changes, err := w.History(t.Context(), last, func(project string) bool { return project == "demo" })
	if err != nil || len(changes) != 2 || changes[0].Hash != first || changes[0].Before != "active" || changes[0].After != "ready" {
		t.Fatal(changes, err)
	}
}

func TestViewStatusTracksCheckoutAndLocalDrafts(t *testing.T) {
	writer, _, checkout, pub := publishedFixture(t)
	w := NewWatcher(checkout)
	w.Published = pub
	d := Documents{Workspace: checkout}
	w.Refresh(t.Context())
	if st := d.ViewStatus(t.Context(), w.Snapshot()); !st.PublishedMode || st.CheckoutBehind || st.PendingCount != 0 {
		t.Fatal(st)
	}
	putFixture(t, checkout, "tasks/inbox/local.md", fixture("local"))
	if st := d.ViewStatus(t.Context(), w.Snapshot()); st.PendingCount != 1 {
		t.Fatal("new draft invisible", st)
	}
	putFixture(t, writer, "tasks/ready/other.md", fixture("other"))
	publishFixture(t, writer, "new task")
	if !d.PublishStatus(t.Context(), pub).CheckoutBehind {
		t.Fatal("publication trusted an older snapshot")
	}
	w.Refresh(t.Context())
	if st := d.ViewStatus(t.Context(), w.Snapshot()); !st.CheckoutBehind || st.PendingCount != 1 {
		t.Fatal(st)
	}
}
