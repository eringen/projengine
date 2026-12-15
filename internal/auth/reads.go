package auth

import "context"

func (s *Store) MarkOpened(ctx context.Context, user int64, id, version string) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO task_reads(user_id,task,version) VALUES(?,?,?) ON CONFLICT(user_id,task) DO UPDATE SET version=excluded.version", user, id, version)
	return err
}

func (s *Store) Opened(ctx context.Context, user int64) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT task, version FROM task_reads WHERE user_id=?", user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := map[string]string{}
	for rows.Next() {
		var id, version string
		if err := rows.Scan(&id, &version); err != nil {
			return nil, err
		}
		versions[id] = version
	}
	return versions, rows.Err()
}
