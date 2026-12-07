package protocol

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// SaveRuntime 以暫存檔加原子 rename 寫入 runtime.json，權限固定 0600。
// 目錄不存在時以 0700 建立。檔內含 Bearer Token，絕不以更寬權限寫出。
func SaveRuntime(path string, rt Runtime) error {
	if err := rt.Validate(); err != nil {
		return err
	}
	data, err := json.Marshal(rt)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("建立 %s：%w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".runtime-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // rename 成功後為 no-op
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
