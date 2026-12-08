package sqliteuri

import (
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestDSNEscapesURISpecials(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "a?b#c%20d.db")
	dsn, err := DSN(in, "mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme != "file" || u.RawQuery != "mode=ro" || u.Fragment != "" {
		t.Fatalf("dsn=%q parsed=%+v err=%v", dsn, u, err)
	}
	if got := filepath.FromSlash(strings.TrimPrefix(u.Path, "/")); !strings.HasSuffix(got, "a?b#c%20d.db") {
		t.Fatalf("解碼後路徑 %q", got)
	}
	if mem, _ := DSN(Memory, "mode=ro"); mem != Memory {
		t.Fatalf("記憶體資料庫應原樣回傳：%q", mem)
	}
}
