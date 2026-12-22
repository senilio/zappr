package cache

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/senilio/zappr/internal/config"
	"github.com/senilio/zappr/internal/model"
	_ "modernc.org/sqlite"
)

type SQLiteStore struct {
	path string
	db   *sql.DB
}

// PrepareFile ensures SQLite creates its journal beside a private database.
// Only the default cache directory belongs to zappr.
func PrepareFile(path string) error {
	if path == "" {
		return fmt.Errorf("cache path is required")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if def, err := config.DefaultCachePath(); err == nil && dir == filepath.Dir(def) {
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func OpenSQLite(path string) (*SQLiteStore, error) {
	if err := PrepareFile(path); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	store := &SQLiteStore{path: path, db: db}
	if err := store.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	for _, file := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Chmod(file, 0o600); err != nil && !os.IsNotExist(err) {
			db.Close()
			return nil, err
		}
	}
	return store, nil
}

func (s *SQLiteStore) Put(pr model.PullRequest) error {
	// The skipped column is local state. Refreshes only set it on insert.
	data, err := json.Marshal(pr)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
insert into pull_requests (repo, number, title, author, ci_status, skipped, data, updated_at)
values (?, ?, ?, ?, ?, ?, ?, ?)
on conflict(repo, number) do update set
  title = excluded.title,
  author = excluded.author,
  ci_status = excluded.ci_status,
  data = excluded.data,
  updated_at = excluded.updated_at
`, pr.Repo, pr.Number, pr.Title, pr.Author, pr.CIStatus, boolToInt(pr.Skipped), string(data), time.Now().UTC().Format(time.RFC3339))
	return err
}

func (s *SQLiteStore) Delete(repo string, number int) error {
	_, err := s.db.Exec(`delete from pull_requests where repo = ? and number = ?`, repo, number)
	return err
}

func (s *SQLiteStore) List() ([]model.PullRequest, error) {
	rows, err := s.db.Query(`select data, skipped from pull_requests order by updated_at desc`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var prs []model.PullRequest
	for rows.Next() {
		var data string
		var skipped int
		if err := rows.Scan(&data, &skipped); err != nil {
			return nil, err
		}
		var pr model.PullRequest
		if err := json.Unmarshal([]byte(data), &pr); err != nil {
			return nil, err
		}
		pr.Skipped = skipped != 0
		prs = append(prs, pr)
	}
	return prs, rows.Err()
}

func (s *SQLiteStore) ListRepo(repo string) ([]model.PullRequest, error) {
	rows, err := s.db.Query(`select data, skipped from pull_requests where repo = ? order by updated_at desc`, repo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var prs []model.PullRequest
	for rows.Next() {
		var data string
		var skipped int
		if err := rows.Scan(&data, &skipped); err != nil {
			return nil, err
		}
		var pr model.PullRequest
		if err := json.Unmarshal([]byte(data), &pr); err != nil {
			return nil, err
		}
		pr.Skipped = skipped != 0
		prs = append(prs, pr)
	}
	return prs, rows.Err()
}

func (s *SQLiteStore) PruneRepo(repo string, openNumbers map[int]bool) error {
	rows, err := s.db.Query(`select number from pull_requests where repo = ?`, repo)
	if err != nil {
		return err
	}
	defer rows.Close()

	var closed []int
	for rows.Next() {
		var number int
		if err := rows.Scan(&number); err != nil {
			return err
		}
		if !openNumbers[number] {
			closed = append(closed, number)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, number := range closed {
		if _, err := s.db.Exec(`delete from pull_requests where repo = ? and number = ?`, repo, number); err != nil {
			return err
		}
	}
	return nil
}

func (s *SQLiteStore) SetSkip(repo string, number int, skipped bool) error {
	_, err := s.db.Exec(`update pull_requests set skipped = ?, updated_at = ? where repo = ? and number = ?`, boolToInt(skipped), time.Now().UTC().Format(time.RFC3339), repo, number)
	return err
}

func (s *SQLiteStore) Clear() error {
	_, err := s.db.Exec(`delete from pull_requests`)
	return err
}

func (s *SQLiteStore) Path() string {
	return s.path
}

func (s *SQLiteStore) Close() error {
	return s.db.Close()
}

func (s *SQLiteStore) migrate() error {
	_, err := s.db.Exec(`
pragma journal_mode = wal;
create table if not exists pull_requests (
  repo text not null,
  number integer not null,
  title text not null,
  author text not null,
  ci_status text not null,
  skipped integer not null default 0,
  data text not null,
  updated_at text not null,
  primary key (repo, number)
);
create index if not exists idx_pull_requests_updated_at on pull_requests(updated_at);
`)
	if err != nil {
		return err
	}
	// Older caches contain unused automatic-review metadata. Remove its column
	// and index atomically without rebuilding or discarding cached PRs.
	var legacyRiskColumns int
	if err := s.db.QueryRow("select count(*) from pragma_table_info('pull_requests') where name = 'risk'").Scan(&legacyRiskColumns); err != nil {
		return err
	}
	if legacyRiskColumns == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`drop index if exists idx_pull_requests_risk;
alter table pull_requests drop column risk;`); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) Get(repo string, number int) (model.PullRequest, error) {
	var data string
	var skipped int
	err := s.db.QueryRow(`select data, skipped from pull_requests where repo = ? and number = ?`, repo, number).Scan(&data, &skipped)
	if err == sql.ErrNoRows {
		return model.PullRequest{}, ErrNotFound
	}
	if err != nil {
		return model.PullRequest{}, err
	}
	var pr model.PullRequest
	if err := json.Unmarshal([]byte(data), &pr); err != nil {
		return model.PullRequest{}, err
	}
	pr.Skipped = skipped != 0
	return pr, nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
