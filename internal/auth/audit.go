package auth

import (
	"context"
	"time"
)

// Event contains attribution and routing data only. Never store Markdown,
// request parameters, credentials, or commit messages in the audit log.
type Event struct {
	At                                               time.Time
	Actor, OnBehalfOf, Action, Project, Task, Detail string
}

func (s *Store) Record(ctx context.Context, e Event) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO audit(at,actor,principal,action,project,task,detail) VALUES(?,?,?,?,?,?,?)", time.Now().Unix(), e.Actor, e.OnBehalfOf, e.Action, e.Project, e.Task, e.Detail)
	return err
}
func (s *Store) Events(ctx context.Context, perms Permissions) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT at,actor,principal,action,project,task,detail FROM audit ORDER BY id DESC LIMIT 10000")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []Event
	for rows.Next() {
		var e Event
		var stamp int64
		if err := rows.Scan(&stamp, &e.Actor, &e.OnBehalfOf, &e.Action, &e.Project, &e.Task, &e.Detail); err != nil {
			return nil, err
		}
		if e.Project == "" && !perms.User.IsAdmin || e.Project != "" && !perms.CanViewProject(e.Project) {
			continue
		}
		e.At = time.Unix(stamp, 0).UTC()
		events = append(events, e)
	}
	return events, rows.Err()
}
