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

func TestHistoryCacheFiltersEveryViewerAndRevision(t *testing.T) {
	writer, _, _, pub := publishedFixture(t)
	w := &Watcher{Published: pub}
	first := fixtureGit(t, writer, "rev-parse", "HEAD")
	allow := func(string) bool { return true }
	visible, err := w.History(t.Context(), first, allow)
	if err != nil || len(visible) != 1 {
		t.Fatal(visible, err)
	}
	visible[0].ID = "caller-edit"
	hidden, err := w.History(t.Context(), first, func(string) bool { return false })
	if err != nil || len(hidden) > 0 {
		t.Fatal("viewer inherited cached access", hidden, err)
	}
	visible, err = w.History(t.Context(), first, allow)
	if err != nil || visible[0].ID != "live" {
		t.Fatal("cached history changed", visible, err)
	}
	putFixture(t, writer, "tasks/inbox/second.md", fixture("second"))
	next := publishFixture(t, writer, "add task")
	visible, err = w.History(t.Context(), next, allow)
	if err != nil || len(visible) != 2 || visible[0].ID != "second" {
		t.Fatal("stale history", visible, err)
	}
}
