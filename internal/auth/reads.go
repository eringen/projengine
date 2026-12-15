package auth

import "context"

func (s *Store) MarkOpened(ctx context.Context, user int64, id, version string) (bool, error) {
	result, err := s.db.ExecContext(ctx, "INSERT INTO task_reads(user_id,task,version) VALUES(?,?,?) ON CONFLICT(user_id,task) DO UPDATE SET version=excluded.version WHERE task_reads.version != excluded.version", user, id, version)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count > 0, err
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

// Follows are private preferences. Never store task contents or display names.
func (s *Store) Follows(ctx context.Context, user int64, scope string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT subject FROM follows WHERE user_id=? AND workspace=?", user, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := map[string]bool{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		values[key] = true
	}
	return values, rows.Err()
}
func (s *Store) SetFollow(ctx context.Context, user int64, scope, key string, on bool) error {
	sql := "DELETE FROM follows WHERE user_id=? AND workspace=? AND subject=?"
	if on {
		sql = "INSERT INTO follows(user_id,workspace,subject) VALUES(?,?,?) ON CONFLICT DO NOTHING"
	}
	_, err := s.db.ExecContext(ctx, sql, user, scope, key)
	return err
}
