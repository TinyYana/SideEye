package web

import (
	"bytes"
	"errors"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var sandboxModule = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*(/[A-Za-z0-9_][A-Za-z0-9_.-]*)*$`)
var sandboxVersion = regexp.MustCompile(`^1\.[0-9]+(\.[0-9]+)?$`)

// Prevent a user-declared module such as "net" from authorizing standard packages.
func sandboxModulePath(src []byte) (string, error) {
	var module string
	var version bool
	invalid := errors.New("go.mod 只允許單一 module 與 go 版本")
	for _, line := range strings.Split(string(src), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 2 {
			return "", invalid
		}
		switch f[0] {
		case "module":
			first, _, _ := strings.Cut(f[1], "/")
			if module != "" || !sandboxModule.MatchString(f[1]) || (first != "sandbox" && !strings.Contains(first, ".")) {
				return "", invalid
			}
			module = f[1]
		case "go":
			if version || !sandboxVersion.MatchString(f[1]) {
				return "", invalid
			}
			version = true
		default:
			return "", invalid
		}
	}
	if module == "" {
		return "", invalid
	}
	return module, nil
}

func checkSandboxSource(name string, src []byte, module string) error {
	for _, marker := range []string{"//go:", "/*go:", "//line", "/*line"} {
		if bytes.Contains(src, []byte(marker)) {
			return errors.New("不允許 Go 編譯指令")
		}
	}
	file, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ParseComments)
	if err != nil {
		return errors.New("Go 原始碼語法錯誤")
	}
	for _, imp := range file.Imports {
		pkg, err := strconv.Unquote(imp.Path.Value)
		if err != nil || !fs.ValidPath(pkg) {
			return errors.New("匯入路徑不合法")
		}
		if pkg == module || strings.HasPrefix(pkg, module+"/") {
			continue
		}
		switch pkg {
		case "bufio", "bytes", "cmp", "container/heap", "container/list", "container/ring", "errors", "fmt", "io",
			"maps", "math", "math/bits", "math/cmplx", "math/rand", "reflect", "regexp", "slices", "sort", "strconv",
			"strings", "sync", "sync/atomic", "testing", "time", "unicode", "unicode/utf8":
		default:
			return errors.New("不允許匯入此套件")
		}
	}
	return nil
}

// CheckGoSandbox validates the entire workspace before invoking the Go toolchain.
// Keep error text independent of filenames, source and host paths.
func CheckGoSandbox(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return errors.New("工作區目錄不合法")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return errors.New("無法開啟工作區")
	}
	defer root.Close()
	var count int
	var total int64
	var mod []byte
	sources := map[string][]byte{}
	unreadable := errors.New("無法讀取工作區")
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return unreadable
		}
		if name == "." {
			return nil
		}
		count++
		if count > 300 {
			return errors.New("工作區項目過多")
		}
		if strings.HasPrefix(d.Name(), ".") {
			return errors.New("不允許隱藏項目")
		}
		local := filepath.FromSlash(name)
		st, err := root.Lstat(local)
		if err != nil {
			return unreadable
		}
		if st.IsDir() {
			return nil
		}
		if !st.Mode().IsRegular() {
			return errors.New("不允許符號連結或特殊檔案")
		}
		total += st.Size()
		if st.Size() > 256<<10 || total > 2<<20 {
			return errors.New("超出工作區大小上限")
		}
		switch strings.ToLower(path.Ext(name)) {
		case ".s", ".c", ".cc", ".cpp", ".cxx", ".h", ".hh", ".hpp", ".m", ".mm", ".syso", ".f", ".for", ".f90", ".swig", ".swigcxx":
			return errors.New("不允許原生碼")
		}
		switch strings.ToLower(d.Name()) {
		case "go.work", "go.work.sum":
			return errors.New("不允許 go.work")
		case "go.mod":
			if name != "go.mod" {
				return errors.New("只允許根目錄 go.mod")
			}
		}
		if name != "go.mod" && !strings.EqualFold(path.Ext(name), ".go") {
			return nil
		}
		src, err := root.ReadFile(local)
		if err != nil || int64(len(src)) != st.Size() || bytes.IndexByte(src, 0) >= 0 {
			return unreadable
		}
		if name == "go.mod" {
			mod = src
		} else {
			sources[name] = src
		}
		return nil
	})
	if err != nil {
		return err
	}
	module, err := sandboxModulePath(mod)
	if err != nil {
		return err
	}
	for name, src := range sources {
		if err := checkSandboxSource(name, src, module); err != nil {
			return err
		}
	}
	return nil
}
