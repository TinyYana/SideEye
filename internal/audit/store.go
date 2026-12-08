package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // 純 Go SQLite，維持 CGO_ENABLED=0

	"github.com/TinyYana/SideEye/internal/adapter"
	"github.com/TinyYana/SideEye/internal/jsonl"
	"github.com/TinyYana/SideEye/internal/sqliteuri"
)

// Step 是已鎖定的稽核日誌列。Rendered 一旦寫入就不再重算。
type Step struct {
	SessionID   string
	Seq         int64
	Kind        adapter.Kind
	Role        string
	Tool        string
	Text        string
	Rendered    string
	Fingerprint [32]byte
	LockedAt    time.Time
}

// Store 是 append-only 的稽核日誌與 JSONL checkpoint 儲存。
// SQLite trigger 拒絕 UPDATE 與 DELETE，渲染結果永久鎖死。
type Store struct {
	db  *sql.DB
	now func() time.Time
}

var schema = []string{
	`CREATE TABLE IF NOT EXISTS steps (
		session_id  TEXT    NOT NULL,
		seq         INTEGER NOT NULL,
		fingerprint BLOB    NOT NULL,
		kind        TEXT    NOT NULL,
		role        TEXT    NOT NULL,
		tool        TEXT    NOT NULL,
		text        TEXT    NOT NULL,
		rendered    TEXT    NOT NULL,
		locked_at   INTEGER NOT NULL,
		PRIMARY KEY (session_id, seq),
		UNIQUE (session_id, fingerprint)
	)`,
	`CREATE INDEX IF NOT EXISTS steps_session_seq ON steps (session_id, seq)`,
	`CREATE TABLE IF NOT EXISTS checkpoints (
		session_id TEXT    NOT NULL,
		path       TEXT    NOT NULL,
		checkpoint BLOB    NOT NULL,
		updated_at INTEGER NOT NULL,
		PRIMARY KEY (session_id, path)
	)`,
	`CREATE TRIGGER IF NOT EXISTS steps_no_update BEFORE UPDATE ON steps
		BEGIN SELECT RAISE(ABORT, 'steps are append-only'); END`,
	`CREATE TRIGGER IF NOT EXISTS steps_no_delete BEFORE DELETE ON steps
		BEGIN SELECT RAISE(ABORT, 'steps are append-only'); END`,
}

// Open 開啟或建立 SQLite 資料庫並套用 schema。路徑只接受檔案或 ":memory:"。
func Open(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("資料庫路徑不可為空")
	}
	if path != sqliteuri.Memory {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("建立資料庫目錄：%w", err)
		}
	}
	dsn, err := sqliteuri.DSN(path, "")
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// 單一連線讓 ":memory:" 全程共用同一個資料庫，也避免同程序內的寫入競爭。
	db.SetMaxOpenConns(1)
	if path != sqliteuri.Memory {
		if _, err := db.Exec(`PRAGMA journal_mode=WAL`); err != nil {
			db.Close()
			return nil, fmt.Errorf("啟用 WAL：%w", err)
		}
	}
	if _, err := db.Exec(`PRAGMA busy_timeout=5000`); err != nil {
		db.Close()
		return nil, err
	}
	for _, stmt := range schema {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			return nil, fmt.Errorf("初始化資料庫：%w", err)
		}
	}
	return &Store{db: db, now: time.Now}, nil
}

// Close 關閉底層資料庫。
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Commit 在同一個交易內鎖定新步驟並更新 transcript checkpoint。
// 已存在相同內容指紋的列會跳過，回傳實際新增的步驟。
func (s *Store) Commit(ctx context.Context, sessionID, path string, cp *jsonl.Checkpoint, pending []PendingStep) ([]Step, error) {
	if sessionID == "" {
		return nil, errors.New("session_id 不可為空")
	}
	if cp != nil && path == "" {
		return nil, errors.New("有 checkpoint 但沒有 transcript 路徑")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := s.now().UTC()
	var next int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(seq), 0) + 1 FROM steps WHERE session_id = ?`, sessionID).Scan(&next); err != nil {
		return nil, err
	}
	added := make([]Step, 0, len(pending))
	for _, p := range pending {
		step := Step{
			SessionID:   sessionID,
			Seq:         next,
			Kind:        p.Step.Kind,
			Role:        p.Step.Role,
			Tool:        p.Step.Tool,
			Text:        clipText(p.Step.Text),
			Rendered:    Render(next, p.Step),
			Fingerprint: p.Fingerprint,
			LockedAt:    now,
		}
		res, err := tx.ExecContext(ctx,
			`INSERT INTO steps (session_id, seq, fingerprint, kind, role, tool, text, rendered, locked_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(session_id, fingerprint) DO NOTHING`,
			step.SessionID, step.Seq, step.Fingerprint[:], string(step.Kind),
			step.Role, step.Tool, step.Text, step.Rendered, step.LockedAt.UnixNano())
		if err != nil {
			return nil, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return nil, err
		}
		if n == 0 {
			continue // 內容指紋已鎖定，保留舊渲染位元組
		}
		added = append(added, step)
		next++
	}
	if cp != nil {
		data, err := json.Marshal(cp)
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO checkpoints (session_id, path, checkpoint, updated_at) VALUES (?, ?, ?, ?)
			 ON CONFLICT(session_id, path) DO UPDATE SET checkpoint = excluded.checkpoint, updated_at = excluded.updated_at`,
			sessionID, path, data, now.UnixNano()); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return added, nil
}

// Steps 依 seq 回傳某個 session 已鎖定的全部步驟。
func (s *Store) Steps(ctx context.Context, sessionID string) ([]Step, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT session_id, seq, fingerprint, kind, role, tool, text, rendered, locked_at
		 FROM steps WHERE session_id = ? ORDER BY seq`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Step
	for rows.Next() {
		var (
			step Step
			kind string
			fp   []byte
			at   int64
		)
		if err := rows.Scan(&step.SessionID, &step.Seq, &fp, &kind, &step.Role,
			&step.Tool, &step.Text, &step.Rendered, &at); err != nil {
			return nil, err
		}
		step.Kind = adapter.Kind(kind)
		copy(step.Fingerprint[:], fp)
		step.LockedAt = time.Unix(0, at).UTC()
		out = append(out, step)
	}
	return out, rows.Err()
}

// Checkpoint 讀取某個 session 與 transcript 路徑的最後進度。
func (s *Store) Checkpoint(ctx context.Context, sessionID, path string) (jsonl.Checkpoint, bool, error) {
	var data []byte
	err := s.db.QueryRowContext(ctx,
		`SELECT checkpoint FROM checkpoints WHERE session_id = ? AND path = ?`, sessionID, path).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return jsonl.Checkpoint{}, false, nil
	}
	if err != nil {
		return jsonl.Checkpoint{}, false, err
	}
	var cp jsonl.Checkpoint
	if err := json.Unmarshal(data, &cp); err != nil {
		return jsonl.Checkpoint{}, false, fmt.Errorf("checkpoint 不合法：%w", err)
	}
	return cp, true, nil
}
