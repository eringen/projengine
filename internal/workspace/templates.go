package workspace

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

// Task templates are tracked, workspace-wide guidance for task creators.
// They supply section text only. Never import ownership, state or identity.
func (d *Documents) TaskTemplates(ctx context.Context) (map[string]map[string]string, error) {
	list, err := d.List(ctx)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(d.Workspace)
	if err != nil {
		return nil, ErrDocument
	}
	defer root.Close()
	out := map[string]map[string]string{}
	total := 0
	for _, doc := range list {
		const prefix = "templates/tasks/"
		name := strings.TrimSuffix(strings.TrimPrefix(doc.Path, prefix), ".md")
		if !strings.HasPrefix(doc.Path, prefix) || !slug.MatchString(name) {
			continue
		}
		if _, err := regularPath(root, doc.Path); err != nil {
			continue
		}
		file, err := root.Open(doc.Path)
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(file, 65537))
		file.Close()
		if err != nil || len(data) > 65536 || !utf8.Valid(data) {
			continue
		}
		total += len(data)
		if total > 1<<20 || len(out) >= 100 {
			return nil, errors.New("task template limit exceeded")
		}
		sections := map[string]string{}
		for _, seg := range splitBodySegments(string(data)) {
			for _, key := range SectionNames {
				if key == seg.heading {
					sections[key] = strings.TrimSpace(seg.content)
				}
			}
		}
		if len(sections) > 0 {
			out[name] = sections
		}
	}
	return out, nil
}
