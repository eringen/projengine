package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// TaskMetadata is optional. A missing field must stay missing on ordinary saves.
type TaskMetadata struct {
	Priority      string   `json:"priority,omitempty"`
	Mode          string   `json:"mode,omitempty"`
	Parent        string   `json:"parent,omitempty"`
	BlockedBy     []string `json:"blocked_by,omitempty"`
	Tags          []string `json:"tags,omitempty"`
	BlockedReason string   `json:"blocked_reason,omitempty"`
	UnblockOwner  string   `json:"unblock_owner,omitempty"`
	UnblockAction string   `json:"unblock_action,omitempty"`
	BlockedSince  string   `json:"blocked_since,omitempty"`
}

var OptionalFields = []string{"priority", "mode", "parent", "blocked_by", "tags", "blocked_reason", "unblock_owner", "unblock_action", "blocked_since"}
var accountName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

func (m *TaskMetadata) fields() map[string]any {
	return map[string]any{
		"priority": &m.Priority, "mode": &m.Mode, "parent": &m.Parent, "blocked_by": &m.BlockedBy,
		"tags": &m.Tags, "blocked_reason": &m.BlockedReason, "unblock_owner": &m.UnblockOwner,
		"unblock_action": &m.UnblockAction, "blocked_since": &m.BlockedSince,
	}
}

func (m TaskMetadata) equal(other TaskMetadata) bool {
	return m.Priority == other.Priority && m.Mode == other.Mode && m.Parent == other.Parent &&
		slices.Equal(m.BlockedBy, other.BlockedBy) && slices.Equal(m.Tags, other.Tags) &&
		m.BlockedReason == other.BlockedReason && m.UnblockOwner == other.UnblockOwner &&
		m.UnblockAction == other.UnblockAction && m.BlockedSince == other.BlockedSince
}

func readField(key, raw string, dest any) error {
	prefix := byte('"')
	if _, list := dest.(*[]string); list {
		prefix = '['
	}
	if len(raw) == 0 || raw[0] != prefix || json.Unmarshal([]byte(raw), dest) != nil {
		return fmt.Errorf("invalid JSON type for %s", key)
	}
	return nil
}

func (m TaskMetadata) manualWait() bool { return m.UnblockOwner != "" }

func (m TaskMetadata) validate() error {
	if !slices.Contains([]string{"", "low", "normal", "high", "urgent"}, m.Priority) {
		return errors.New("invalid priority")
	}
	if !slices.Contains([]string{"", "execute", "plan", "research"}, m.Mode) {
		return errors.New("invalid mode")
	}
	if m.Parent != "" && !slug.MatchString(m.Parent) {
		return errors.New("invalid parent ID")
	}
	for _, values := range [][]string{m.Tags, m.BlockedBy} {
		seen := map[string]bool{}
		for _, v := range values {
			if !slug.MatchString(v) || seen[v] {
				return errors.New("tags and prerequisites must be unique lowercase slugs")
			}
			seen[v] = true
		}
	}
	if m.UnblockOwner != "" || m.UnblockAction != "" || m.BlockedReason != "" || m.BlockedSince != "" {
		if !accountName.MatchString(m.UnblockOwner) || strings.TrimSpace(m.UnblockAction) == "" || utf8.RuneCountInString(m.UnblockAction) > 2000 {
			return errors.New("manual waits require an account and a next action of up to 2000 characters")
		}
		if m.BlockedSince != "" {
			if _, err := time.Parse("2006-01-02", m.BlockedSince); err != nil {
				return errors.New("invalid wait date")
			}
		}
	}
	return nil
}

// nil means preserve the original line, including its spacing. An empty line removes the key.
func optionalLine(key string, next any, raw string) (*string, error) {
	var clear, same bool
	switch key {
	case "blocked_by", "tags":
		values, ok := next.([]string)
		if !ok {
			return nil, fmt.Errorf("%s requires a list", key)
		}
		var old []string
		same = json.Unmarshal([]byte(raw), &old) == nil && slices.Equal(old, values)
		clear = len(values) == 0
	default:
		value, ok := next.(string)
		if !ok {
			return nil, fmt.Errorf("%s requires a string", key)
		}
		var old string
		same = json.Unmarshal([]byte(raw), &old) == nil && old == value
		clear = value == ""
	}
	line := ""
	if clear && raw != "" {
		return &line, nil
	}
	if clear || same {
		return nil, nil
	}
	data, err := json.Marshal(next)
	if err != nil {
		return nil, err
	}
	line = key + ": " + string(data) + "\n"
	return &line, nil
}
