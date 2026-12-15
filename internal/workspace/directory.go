package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

const directoryFile = "projengine.json"
const maxDirectoryBytes = 128 << 10

// Directory is optional display and discovery metadata. It must never be used
// as a permission, claim, or dependency key. Snapshots own immutable copies.
type Directory struct {
	Version      int                      `json:"version"`
	Projects     []ProjectGroup           `json:"projects,omitempty"`
	Assignees    []AssigneeGroup          `json:"assignees,omitempty"`
	Repositories map[string]string        `json:"repositories,omitempty"`
	Systems      map[string]*ProjectGroup `json:"-"`
	Revision     string                   `json:"-"`
}
type ProjectGroup struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Systems []string `json:"systems"`
	Default string   `json:"default,omitempty"`
	Aliases []string `json:"aliases,omitempty"`
}
type AssigneeGroup struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Owners   []string `json:"owners,omitempty"`
	Prefixes []string `json:"prefixes,omitempty"`
}

// An exact alias wins over prefixes. Ambiguity never folds unrelated owners
// together. Callers must give actual account usernames priority over rules.
func (d *Directory) ResolveOwner(owner string) *AssigneeGroup {
	if d == nil || owner == "" {
		return nil
	}
	var match *AssigneeGroup
	ambiguous := false
	for i := range d.Assignees {
		a := &d.Assignees[i]
		for _, v := range a.Owners {
			if owner == v {
				return a
			}
		}
		for _, v := range a.Prefixes {
			if strings.HasPrefix(owner, v) {
				if match != nil && match != a {
					ambiguous = true
				}
				match = a
			}
		}
	}
	if ambiguous {
		return nil
	}
	return match
}

func directoryText(s string) bool {
	return len(s) > 0 && len(s) <= 160 && strings.TrimSpace(s) == s && !strings.ContainsAny(s, "\x00\r\n\t")
}
func parseDirectory(data []byte) *Directory {
	if len(data) > maxDirectoryBytes || !utf8.Valid(data) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	d := &Directory{Systems: map[string]*ProjectGroup{}}
	if dec.Decode(d) != nil || dec.Decode(new(any)) != io.EOF || d.Version != 1 {
		return nil
	}
	projects := map[string]bool{}
	for i := range d.Projects {
		p := &d.Projects[i]
		if !slug.MatchString(p.ID) || projects[p.ID] || !directoryText(p.Name) || len(p.Systems) == 0 {
			return nil
		}
		projects[p.ID] = true
		for _, s := range p.Systems {
			if !slug.MatchString(s) || d.Systems[s] != nil {
				return nil
			}
			d.Systems[s] = p
		}
		if p.Default != "" && d.Systems[p.Default] != p {
			return nil
		}
		for _, s := range p.Aliases {
			if !directoryText(s) {
				return nil
			}
		}
	}
	for repo, system := range d.Repositories {
		if !directoryText(repo) || d.Systems[system] == nil {
			return nil
		}
	}
	agents, owners := map[string]bool{}, map[string]bool{}
	for _, a := range d.Assignees {
		if !slug.MatchString(a.ID) || agents[a.ID] || !directoryText(a.Name) || len(a.Owners)+len(a.Prefixes) == 0 {
			return nil
		}
		agents[a.ID] = true
		for _, owner := range a.Owners {
			if !directoryText(owner) || owners[owner] {
				return nil
			}
			owners[owner] = true
		}
		for _, v := range a.Prefixes {
			if !directoryText(v) {
				return nil
			}
		}
	}
	d.Revision = revision(data)
	return d
}

func (s *Snapshot) setDirectory(raw []byte) {
	s.Directory = parseDirectory(raw)
	if s.Directory == nil {
		s.Warnings = append(s.Warnings, "Invalid projengine.json. Using exact project and owner IDs.")
	}
}

func (s *Snapshot) loadDirectory(root *os.Root) {
	info, err := root.Lstat(directoryFile)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var raw []byte
	if err == nil && info.Mode().IsRegular() && info.Size() <= maxDirectoryBytes {
		raw, _ = readRootFile(root, directoryFile)
	}
	s.setDirectory(raw)
}
func (s Snapshot) DirectoryRevision() string {
	if s.Directory == nil {
		return ""
	}
	return s.Directory.Revision
}
