package storage

import (
	"database/sql"
	"os"
	"strings"
	"time"

	"ctiral/internal/config"

	_ "modernc.org/sqlite"
)

type DeployRecord struct {
	ID         int64  `json:"id"`
	Repo       string `json:"repo"`
	Branch     string `json:"branch"`
	Commit     string `json:"commit"`
	Source     string `json:"source"`
	Status     string `json:"status"`
	Error      string `json:"error,omitempty"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at,omitempty"`
}

type DeployStore struct {
	db *sql.DB
}

func OpenDeployStore(path string) (*DeployStore, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, stmt := range []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA synchronous=NORMAL;",
		"PRAGMA busy_timeout=5000;",
		`CREATE TABLE IF NOT EXISTS deploys (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			repo TEXT NOT NULL,
			branch TEXT NOT NULL,
			commit_sha TEXT NOT NULL,
			source TEXT NOT NULL,
			status TEXT NOT NULL,
			error TEXT NOT NULL DEFAULT '',
			started_at TEXT NOT NULL,
			finished_at TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE INDEX IF NOT EXISTS idx_deploys_repo_id ON deploys(lower(repo), id DESC);`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			return nil, err
		}
	}
	_ = os.Chmod(path, 0o600)
	return &DeployStore{db: db}, nil
}

func (s *DeployStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *DeployStore) Record(repo, branch, commit, source, status string) (int64, error) {
	if s == nil {
		return 0, nil
	}
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := s.db.Exec(
		`INSERT INTO deploys (repo, branch, commit_sha, source, status, started_at) VALUES (?, ?, ?, ?, ?, ?)`,
		repo, branch, commit, source, status, now,
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *DeployStore) MarkRunning(id int64) error {
	if s == nil || id == 0 {
		return nil
	}
	_, err := s.db.Exec(`UPDATE deploys SET status = 'running' WHERE id = ?`, id)
	return err
}

func (s *DeployStore) MarkFinished(id int64, deployErr error) error {
	if s == nil || id == 0 {
		return nil
	}
	status, errText := "ok", ""
	if deployErr != nil {
		status = "failed"
		errText = deployErr.Error()
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.Exec(`UPDATE deploys SET status = ?, error = ?, finished_at = ? WHERE id = ?`, status, errText, now, id)
	return err
}

func (s *DeployStore) List(repo string, limit int) ([]DeployRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	var rows *sql.Rows
	var err error
	if repo == "" {
		rows, err = s.db.Query(
			`SELECT id, repo, branch, commit_sha, source, status, error, started_at, finished_at FROM deploys ORDER BY id DESC LIMIT ?`,
			limit,
		)
	} else {
		rows, err = s.db.Query(
			`SELECT id, repo, branch, commit_sha, source, status, error, started_at, finished_at FROM deploys WHERE lower(repo) = lower(?) ORDER BY id DESC LIMIT ?`,
			repo, limit,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	deploys := []DeployRecord{}
	for rows.Next() {
		var rec DeployRecord
		if err := rows.Scan(&rec.ID, &rec.Repo, &rec.Branch, &rec.Commit, &rec.Source, &rec.Status, &rec.Error, &rec.StartedAt, &rec.FinishedAt); err != nil {
			return nil, err
		}
		deploys = append(deploys, rec)
	}
	return deploys, rows.Err()
}

func ListDeployHistory(rawRepo string, limit int) ([]DeployRecord, error) {
	repo := ""
	if strings.TrimSpace(rawRepo) != "" {
		var err error
		repo, err = config.ParseGitHubRepo(rawRepo)
		if err != nil {
			return nil, err
		}
	}
	store, err := OpenDeployStore(config.HistoryDBFile)
	if err != nil {
		return nil, err
	}
	defer store.Close()
	return store.List(repo, limit)
}
