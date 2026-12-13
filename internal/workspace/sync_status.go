package workspace

import (
	"encoding/json"
	"io"
	"os"
	"time"
)

// Sync status is produced by the separate, locked Git sync service. The web
// process only reads it and retains its read-only Git metadata permissions.
func readSyncStatus(name string) (string, string) {
	if name == "" {
		return "", ""
	}
	unavailable := "Automatic updates are unavailable. Showing the local workspace; pushed changes may be waiting."
	f, err := os.Open(name)
	if err != nil {
		return "unavailable", unavailable
	}
	defer f.Close()
	var status struct {
		State     string    `json:"state"`
		CheckedAt time.Time `json:"checkedAt"`
	}
	if json.NewDecoder(io.LimitReader(f, 4096)).Decode(&status) != nil || time.Since(status.CheckedAt) > 30*time.Second || time.Until(status.CheckedAt) > time.Minute {
		return "unavailable", unavailable
	}
	messages := map[string]string{
		"current":  "",
		"busy":     "Published updates are waiting for the active workspace edit to finish. Retrying automatically.",
		"dirty":    "Published updates are waiting because the workspace has local edits. Review and sync those edits to continue; your drafts are preserved.",
		"branch":   "Automatic updates are paused because the workspace is not on the configured branch. Local work is preserved.",
		"diverged": "Published and local history need reconciliation. Automatic updates are paused; local commits are preserved.",
		"error":    unavailable,
	}
	message, ok := messages[status.State]
	if !ok {
		return "unavailable", unavailable
	}
	return status.State, message
}
