// Package ledger 是 Detail Card 回饋列的三出口決策帳本：歸檔、我原本就知道、這是誤報、忽略。
// 每個動作都在 SQLite 留一列（專案級決策帳本），並依動作產生各自的出口：
// Markdown 條目、抑噪名單、去識別化回歸候選或動態退避間隔。見 docs/SPEC.md 第 6 節。
package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // 純 Go SQLite，維持 CGO_ENABLED=0

	"github.com/TinyYana/SideEye/internal/lockfile"
	"github.com/TinyYana/SideEye/internal/observer"
)

// Action 是回饋列的內部值，與 docs/SPEC.md 第 6 節一致。
type Action string

const (
	Archive       Action = "archive"        // 歸檔：寫帳本，並匯出 Markdown 到知識庫目錄
	KnewThis      Action = "knew_this"      // 我原本就知道：該 topic_key 之後抑噪
	FalsePositive Action = "false_positive" // 這是誤報：匯出去識別化回歸候選
	Dismiss       Action = "dismiss"        // 忽略：該 session 的 Stage 2 間隔退避
)

// Valid 回報 a 是否為四個已知動作之一。
func (a Action) Valid() bool {
	switch a {
	case Archive, KnewThis, FalsePositive, Dismiss:
		return true
	}
	return false
}

// BackoffSteps 是使用者每按一次「忽略」後該 session 的 Stage 2 步數間隔：6、10、16，停在 16。
var BackoffSteps = [3]int64{6, 10, 16}

// DefaultTimeout 限制單次 Apply 的資料庫與檔案操作。
const DefaultTimeout = 5 * time.Second

// Card 是使用者回饋所針對的一則已通過全部防線的訊號。
type Card struct {
	SessionID string
	CWD       string
	Signal    observer.Stage2
}

// Options 是帳本的設定；空值走預設。
type Options struct {
	// NotesDir 是 archive 匯出 Markdown 的目錄；預設為資料庫所在目錄下的 notes。
	NotesDir string
	// CandidatesDir 是 false_positive 匯出回歸候選的目錄；預設為資料庫所在目錄下的 regressions。
	CandidatesDir string
	// ADRDir 是 Shadow ADR 匯出的預設目錄；預設為資料庫所在目錄下的 adr。
	ADRDir string
	// DraftsDir 是 AGENTS.md 草稿的預設目錄；預設為資料庫所在目錄下的 drafts。
	DraftsDir string
	// Home 用於去識別化：以此為前綴的路徑換成 ~。空值時取 os.UserHomeDir。
	Home    string
	Timeout time.Duration
	Now     func() time.Time
}

// Ledger 是決策帳本。可由多個 goroutine 共用。
type Ledger struct {
	db       *sql.DB // 開啟後唯讀，Close 不改它：sql.DB.Close 本身冪等且執行緒安全
	opts     Options
	lockPath string // 空字串（唯讀開啟）時匯出不取檔鎖，仍靠 O_EXCL 不覆寫
	readOnly bool

	// mu 讓進行中的操作各持讀鎖，Close 持寫鎖：Close 會等進行中的 Apply 做完，
	// 關閉後的呼叫在拿檔鎖與寫檔之前就回傳錯誤，不會留下沒有帳本列的匯出檔。
	mu     sync.RWMutex
	closed bool
}

var errClosed = errors.New("帳本已關閉")

// enter 登記一個進行中的操作。回傳的 release 必須呼叫。
func (l *Ledger) enter() (release func(), err error) {
	if l == nil || l.db == nil {
		return nil, errClosed
	}
	l.mu.RLock()
	if l.closed {
		l.mu.RUnlock()
		return nil, errClosed
	}
	return l.mu.RUnlock, nil
}

// Outcome 是 Apply 的結果。
type Outcome struct {
	EntryID int64
	// Path 是 archive 的 Markdown 條目或 false_positive 的回歸候選；其餘動作為空。
	Path string
	// ReviewEvery 只在 dismiss 有值：該 session 新的 Stage 2 步數間隔。
	ReviewEvery int64
}

var schema = []string{
	`CREATE TABLE IF NOT EXISTS ledger_entries (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		created_at  INTEGER NOT NULL,
		session_id  TEXT    NOT NULL,
		cwd         TEXT    NOT NULL,
		topic_key   TEXT    NOT NULL,
		tag         TEXT    NOT NULL,
		attribution TEXT    NOT NULL,
		severity    TEXT    NOT NULL,
		title       TEXT    NOT NULL,
		action      TEXT    NOT NULL CHECK (action IN ('archive','knew_this','false_positive','dismiss')),
		card        TEXT    NOT NULL,
		export_path TEXT    NOT NULL DEFAULT ''
	)`,
	`CREATE INDEX IF NOT EXISTS ledger_cwd_topic ON ledger_entries (cwd, topic_key, id)`,
	`CREATE TABLE IF NOT EXISTS suppressed_topics (
		topic_key TEXT    PRIMARY KEY,
		since     INTEGER NOT NULL,
		count     INTEGER NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS session_backoff (
		session_id TEXT    PRIMARY KEY,
		level      INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	)`,
}

// sqliteDSN 把檔案路徑轉成 SQLite URI，路徑中的 ?、#、% 一律百分比編碼，
// 避免驅動把檔名當成查詢字串截斷而另建新檔。mode 為空時用預設的讀寫建立。
func sqliteDSN(path, mode string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	abs = filepath.ToSlash(abs)
	if !strings.HasPrefix(abs, "/") { // Windows 的 C:/x 要寫成 /C:/x
		abs = "/" + abs
	}
	dsn := (&url.URL{Scheme: "file", Path: abs}).String()
	if mode != "" {
		dsn += "?mode=" + mode // mode 可帶額外的 URI 參數
	}
	return dsn, nil
}

// withDefaults 補齊 Options 的預設值；匯出目錄預設都在資料庫所在目錄下。
func (o Options) withDefaults(dir string) Options {
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.NotesDir == "" {
		o.NotesDir = filepath.Join(dir, "notes")
	}
	if o.CandidatesDir == "" {
		o.CandidatesDir = filepath.Join(dir, "regressions")
	}
	if o.ADRDir == "" {
		o.ADRDir = filepath.Join(dir, "adr")
	}
	if o.DraftsDir == "" {
		o.DraftsDir = filepath.Join(dir, "drafts")
	}
	if o.Home == "" {
		o.Home, _ = os.UserHomeDir()
	}
	return o
}

// Open 開啟或建立帳本。path 通常與稽核日誌同為 ~/.sideeye/sideeye.db，兩邊各自一條連線，
// 靠 WAL 與 busy_timeout 共存。
func Open(path string, opts Options) (*Ledger, error) {
	if path == "" || path == ":memory:" {
		return nil, errors.New("帳本需要檔案路徑")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("建立資料庫目錄：%w", err)
	}
	opts = opts.withDefaults(dir)
	dsn, err := sqliteDSN(path, "")
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, stmt := range append([]string{`PRAGMA journal_mode=WAL`, `PRAGMA busy_timeout=5000`}, schema...) {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			return nil, fmt.Errorf("初始化帳本：%w", err)
		}
	}
	return &Ledger{db: db, opts: opts, lockPath: filepath.Join(dir, "ledger.lock")}, nil
}

// OpenReadOnly 以 SQLite 的 mode=ro 開啟既有帳本，供 sideeye ledger 的查詢與匯出使用：
// 不建立資料庫、目錄、資料表或 WAL，不寫任何位元組；檔案是 0 位元組或還沒有資料表時查詢回傳空。
// 回傳的帳本拒絕 Apply，匯出不取檔鎖（仍以 O_EXCL 建立新檔）。
func OpenReadOnly(path string, opts Options) (*Ledger, error) {
	if path == "" || path == ":memory:" {
		return nil, errors.New("帳本需要檔案路徑")
	}
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	// 沒有 -wal 檔代表沒有人持有未檢查點的資料（常駐實例關閉時 SQLite 會清掉它），改用 immutable：
	// 完全不碰鎖與 WAL，唯讀 WAL 資料庫不會留下 -shm／-wal。有 -wal 檔（常駐實例正在寫）時用 mode=ro 才讀得到最新資料。
	mode := "ro&immutable=1"
	if _, err := os.Stat(path + "-wal"); err == nil {
		mode = "ro"
	}
	dsn, err := sqliteDSN(path, mode)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA busy_timeout=5000`); err != nil {
		db.Close()
		return nil, fmt.Errorf("開啟帳本：%w", err)
	}
	return &Ledger{db: db, opts: opts.withDefaults(filepath.Dir(path)), readOnly: true}, nil
}

// Close 關閉資料庫。可重複呼叫。
func (l *Ledger) Close() error {
	if l == nil || l.db == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	return l.db.Close()
}

// Apply 套用一次回饋。ctx 到期或 DefaultTimeout 先到者生效；失敗時不留下半個匯出檔。
func (l *Ledger) Apply(ctx context.Context, card Card, act Action) (Outcome, error) {
	release, err := l.enter()
	if err != nil {
		return Outcome{}, err
	}
	defer release()
	if l.readOnly {
		return Outcome{}, errors.New("帳本以唯讀開啟，不能套用回饋")
	}
	if !act.Valid() {
		return Outcome{}, fmt.Errorf("未知的回饋動作 %q", act)
	}
	// 空白 topic_key 正規化後是空字串，寫進抑噪名單會變成萬用空鍵。
	if strings.TrimSpace(card.SessionID) == "" || observer.NormalizeKey(card.Signal.TopicKey) == "" {
		return Outcome{}, errors.New("回饋需要 session_id 與 topic_key")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil { // 拿檔鎖與寫檔之前先擋已取消的呼叫
		return Outcome{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, l.opts.Timeout)
	defer cancel()

	now := l.opts.Now()
	var out Outcome
	var export *exported
	switch act {
	case Archive:
		unlock, err := l.lock(ctx)
		if err != nil {
			return out, err
		}
		defer unlock()
		if export, err = l.exportNote(card, now); err != nil {
			return out, err
		}
	case FalsePositive:
		unlock, err := l.lock(ctx)
		if err != nil {
			return out, err
		}
		defer unlock()
		if export, err = l.exportCandidate(card, now); err != nil {
			return out, err
		}
	}
	if export != nil {
		out.Path = export.path
	}

	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		export.undo()
		return out, err
	}
	defer tx.Rollback()
	raw, err := json.Marshal(card.Signal)
	if err != nil {
		export.undo()
		return out, err
	}
	s := card.Signal
	res, err := tx.ExecContext(ctx, `INSERT INTO ledger_entries
		(created_at, session_id, cwd, topic_key, tag, attribution, severity, title, action, card, export_path)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		now.Unix(), card.SessionID, card.CWD, s.TopicKey, s.Tag, s.Attribution, s.Severity, s.Title, string(act), string(raw), out.Path)
	if err != nil {
		export.undo()
		return out, fmt.Errorf("寫入帳本：%w", err)
	}
	if out.EntryID, err = res.LastInsertId(); err != nil {
		export.undo()
		return out, err
	}
	switch act {
	case KnewThis:
		_, err = tx.ExecContext(ctx, `INSERT INTO suppressed_topics (topic_key, since, count) VALUES (?,?,1)
			ON CONFLICT(topic_key) DO UPDATE SET count = count + 1`, observer.NormalizeKey(s.TopicKey), now.Unix())
	case Dismiss:
		var level int
		_, err = tx.ExecContext(ctx, `INSERT INTO session_backoff (session_id, level, updated_at) VALUES (?,1,?)
			ON CONFLICT(session_id) DO UPDATE SET level = MIN(level + 1, ?), updated_at = excluded.updated_at`,
			card.SessionID, now.Unix(), len(BackoffSteps)-1)
		if err == nil {
			err = tx.QueryRowContext(ctx, `SELECT level FROM session_backoff WHERE session_id = ?`, card.SessionID).Scan(&level)
		}
		if err == nil {
			out.ReviewEvery = BackoffSteps[min(level, len(BackoffSteps)-1)]
		}
	}
	if err != nil {
		export.undo()
		return out, fmt.Errorf("套用 %s：%w", act, err)
	}
	if err := tx.Commit(); err != nil {
		export.undo()
		return out, err
	}
	return out, nil
}

// lock 取得匯出用的跨程序檔案鎖。鎖被其他程序持有時每 20 毫秒重試，直到 ctx 到期。
func (l *Ledger) lock(ctx context.Context) (func(), error) {
	if l.lockPath == "" {
		return func() {}, nil
	}
	for {
		lk, err := lockfile.Acquire(l.lockPath)
		if err == nil {
			return func() { lk.Close() }, nil
		}
		if !errors.Is(err, lockfile.ErrLocked) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("等待匯出鎖逾時：%w", ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// SuppressedTopics 回傳抑噪名單（已正規化的 topic_key），啟動時載入 Layer 2 閘門。
func (l *Ledger) SuppressedTopics(ctx context.Context) ([]string, error) {
	release, err := l.enter()
	if err != nil {
		return nil, err
	}
	defer release()
	rows, err := l.db.QueryContext(ctx, `SELECT topic_key FROM suppressed_topics ORDER BY topic_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// ReviewEvery 回傳某個 session 目前的 Stage 2 步數間隔；沒按過忽略時為預設的 6。
func (l *Ledger) ReviewEvery(ctx context.Context, sessionID string) (int64, error) {
	release, err := l.enter()
	if err != nil {
		return 0, err
	}
	defer release()
	var level int
	err = l.db.QueryRowContext(ctx, `SELECT level FROM session_backoff WHERE session_id = ?`, sessionID).Scan(&level)
	if errors.Is(err, sql.ErrNoRows) {
		return BackoffSteps[0], nil
	}
	if err != nil {
		return 0, err
	}
	return BackoffSteps[min(level, len(BackoffSteps)-1)], nil
}

// Entry 是帳本的一列，供專案級彙整與測試讀取。
type Entry struct {
	ID         int64
	CreatedAt  time.Time
	SessionID  string
	CWD        string
	TopicKey   string
	Title      string
	Action     Action
	ExportPath string
}

// Entries 回傳某個 cwd 的帳本，新的在前。cwd 為空代表全部。
func (l *Ledger) Entries(ctx context.Context, cwd string, limit int) ([]Entry, error) {
	release, err := l.enter()
	if err != nil {
		return nil, err
	}
	defer release()
	if limit <= 0 {
		limit = 50
	}
	rows, err := l.db.QueryContext(ctx, `SELECT id, created_at, session_id, cwd, topic_key, title, action, export_path
		FROM ledger_entries WHERE (? = '' OR cwd = ?) ORDER BY id DESC LIMIT ?`, cwd, cwd, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		var at int64
		var act string
		if err := rows.Scan(&e.ID, &at, &e.SessionID, &e.CWD, &e.TopicKey, &e.Title, &act, &e.ExportPath); err != nil {
			return nil, err
		}
		e.CreatedAt, e.Action = time.Unix(at, 0), Action(act)
		out = append(out, e)
	}
	return out, rows.Err()
}
