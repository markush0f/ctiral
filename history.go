package main

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const historyDBFile = ".ctiral.db"

type deployRecord struct {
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

type deployStore struct {
	db *sql.DB
}

func openDeployStore(path string) (*deployStore, error) {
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
	return &deployStore{db: db}, nil
}

func (s *deployStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *deployStore) record(repo, branch, commit, source, status string) (int64, error) {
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

func (s *deployStore) markRunning(id int64) error {
	if s == nil || id == 0 {
		return nil
	}
	_, err := s.db.Exec(`UPDATE deploys SET status = 'running' WHERE id = ?`, id)
	return err
}

func (s *deployStore) markFinished(id int64, deployErr error) error {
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

func (s *deployStore) list(repo string, limit int) ([]deployRecord, error) {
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

	deploys := []deployRecord{}
	for rows.Next() {
		var rec deployRecord
		if err := rows.Scan(&rec.ID, &rec.Repo, &rec.Branch, &rec.Commit, &rec.Source, &rec.Status, &rec.Error, &rec.StartedAt, &rec.FinishedAt); err != nil {
			return nil, err
		}
		deploys = append(deploys, rec)
	}
	return deploys, rows.Err()
}

func listDeployHistory(rawRepo string, limit int) ([]deployRecord, error) {
	repo := ""
	if strings.TrimSpace(rawRepo) != "" {
		var err error
		repo, err = parseGitHubRepo(rawRepo)
		if err != nil {
			return nil, err
		}
	}
	store, err := openDeployStore(historyDBFile)
	if err != nil {
		return nil, err
	}
	defer store.Close()
	return store.list(repo, limit)
}

func runHistory(w io.Writer, args []string) error {
	if len(args) > 1 {
		return errors.New("uso: ctiral history [URL_GITHUB]")
	}
	rawRepo := ""
	if len(args) == 1 {
		rawRepo = args[0]
	}
	deploys, err := listDeployHistory(rawRepo, 20)
	if err != nil {
		return err
	}
	if len(deploys) == 0 {
		_, err = fmt.Fprintln(w, "No hay despliegues registrados.")
		return err
	}
	if _, err = fmt.Fprintln(w, "ID\tREPO\tRAMA\tCOMMIT\tORIGEN\tESTADO\tFECHA\tERROR"); err != nil {
		return err
	}
	for _, d := range deploys {
		shortSHA := d.Commit
		if len(shortSHA) > 12 {
			shortSHA = shortSHA[:12]
		}
		errMsg := d.Error
		if errMsg == "" {
			errMsg = "-"
		}
		if _, err = fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", d.ID, d.Repo, d.Branch, shortSHA, d.Source, d.Status, d.StartedAt, errMsg); err != nil {
			return err
		}
	}
	return nil
}
