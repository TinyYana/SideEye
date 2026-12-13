package provider

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestExtraSearchDirsCoversCommonUserLocations(t *testing.T) {
	mac := ExtraSearchDirs("darwin", func(string) string { return "" }, "/tmp/u")
	for _, want := range []string{"/tmp/u/.local/bin", "/opt/homebrew/bin", "/usr/local/bin"} {
		if !slices.Contains(mac, filepath.Clean(want)) {
			t.Errorf("darwin 缺少常見路徑 %q：%v", want, mac)
		}
	}

	winEnv := map[string]string{
		"USERPROFILE":  `C:\Profile\demo`,
		"APPDATA":      `C:\Profile\demo\AppData\Roaming`,
		"LOCALAPPDATA": `C:\Profile\demo\AppData\Local`,
	}
	win := ExtraSearchDirs("windows", func(k string) string { return winEnv[k] }, "")
	hasLocal := false
	hasNPM := false
	for _, d := range win {
		if d == filepath.Clean(filepath.Join(winEnv["USERPROFILE"], ".local", "bin")) {
			hasLocal = true
		}
		if d == filepath.Clean(filepath.Join(winEnv["APPDATA"], "npm")) {
			hasNPM = true
		}
	}
	if !hasLocal || !hasNPM {
		t.Errorf("windows 缺少常見路徑：%v", win)
	}
}

func TestLookupCLIRespectsSearchPathOverride(t *testing.T) {
	t.Setenv(CLISearchPathEnv, "")
	if _, err := LookupCLI("omp"); err == nil {
		t.Fatal("空白 SIDEEYE_CLI_SEARCH_PATH 應回報找不到")
	}

	binDir := t.TempDir()
	name := "omp"
	if runtime.GOOS == "windows" {
		name = "omp.exe"
	}
	binPath := filepath.Join(binDir, name)
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(CLISearchPathEnv, binDir)
	got, err := LookupCLI("omp")
	if err != nil {
		t.Fatalf("LookupCLI 應找到隔離目錄內的假 omp：%v", err)
	}
	if got != binPath {
		t.Errorf("LookupCLI = %q, want %q", got, binPath)
	}
}

func TestRejectRelativeSearchDirs(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("sub", 0700); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{".", "sub"} {
		if err := os.WriteFile(filepath.Join(dir, "fake.exe"), nil, 0700); err != nil {
			t.Fatal(err)
		}
		if path, err := lookupInDirs("fake", []string{dir}, "windows", nil); err == nil {
			t.Fatal(path)
		}
	}
}
