package provider

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeEnv(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }

func fakeLook(available ...string) func(string) (string, error) {
	return func(name string) (string, error) {
		for _, a := range available {
			if a == name {
				return "/fake/bin/" + name, nil
			}
		}
		return "", errors.New("not found")
	}
}

func TestResolveSelectionOrder(t *testing.T) {
	cases := []struct {
		name      string
		env       map[string]string
		available []string
		wantKind  string
		wantCLI   string
		wantErr   string
	}{
		{"有金鑰走 HTTP，即使有 CLI", map[string]string{"LLM_API_KEY": "k"}, []string{"omp"}, KindHTTP, "", ""},
		{"無金鑰且三家都有，先 omp", nil, []string{"codex", "claude", "omp"}, KindCLI, "omp", ""},
		{"無金鑰，omp 缺席用 claude", nil, []string{"codex", "claude"}, KindCLI, "claude", ""},
		{"無金鑰，只有 codex", nil, []string{"codex"}, KindCLI, "codex", ""},
		{"全部缺席", nil, nil, "", "", "尚未偵測到推理後端"},
		{"空白金鑰視為沒有", map[string]string{"LLM_API_KEY": "  "}, []string{"claude"}, KindCLI, "claude", ""},
		{"http 需要金鑰", map[string]string{"LLM_PROVIDER": "http"}, []string{"omp"}, "", "", "未設定模型金鑰"},
		{"openai 有金鑰", map[string]string{"LLM_PROVIDER": " OpenAI ", "LLM_API_KEY": "k"}, nil, KindHTTP, "", ""},
		{"cli 勝過金鑰", map[string]string{"LLM_PROVIDER": "cli", "LLM_API_KEY": "k"}, []string{"claude", "codex"}, KindCLI, "claude", ""},
		{"cli 找不到", map[string]string{"LLM_PROVIDER": "cli"}, nil, "", "", "找不到 omp、claude、codex"},
		{"cli:codex 嚴格指定", map[string]string{"LLM_PROVIDER": "CLI:Codex"}, []string{"omp", "claude", "codex"}, KindCLI, "codex", ""},
		{"cli:omp 缺席不改用別家", map[string]string{"LLM_PROVIDER": "cli:omp"}, []string{"claude", "codex"}, "", "", "找不到 omp"},
		{"未知值 fail-closed", map[string]string{"LLM_PROVIDER": "gemini", "LLM_API_KEY": "k"}, []string{"omp"}, "", "", "http、openai、cli、cli:omp、cli:claude、cli:codex"},
		{"cli: 空名稱", map[string]string{"LLM_PROVIDER": "cli:"}, []string{"omp"}, "", "", "格式無效"},
		{"cli:未知名稱", map[string]string{"LLM_PROVIDER": "cli:gemini"}, []string{"omp"}, "", "", "格式無效"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sel, err := Resolve(fakeEnv(c.env), "", fakeLook(c.available...))
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err = %v，應含 %q", err, c.wantErr)
				}
				if sel.Provider != nil {
					t.Fatal("失敗時不可回傳 Provider")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if sel.Kind != c.wantKind || sel.CLI != c.wantCLI || sel.Provider == nil {
				t.Fatalf("sel = %+v", sel)
			}
		})
	}
}

func TestResolveNoBackendIsDistinguishable(t *testing.T) {
	_, err := Resolve(fakeEnv(nil), "", fakeLook())
	if !errors.Is(err, ErrNoBackend) {
		t.Fatalf("err = %v", err)
	}
	_, err = Resolve(fakeEnv(map[string]string{"LLM_PROVIDER": "http"}), "", fakeLook())
	if !errors.Is(err, ErrNoKey) {
		t.Fatalf("http 缺金鑰應可用 errors.Is(ErrNoKey) 辨識：%v", err)
	}
}

func TestResolveAPIKeyFileCountsAsKey(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "api_key"), []byte("k\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sel, err := Resolve(fakeEnv(nil), dir, fakeLook("omp"))
	if err != nil || sel.Kind != KindHTTP {
		t.Fatalf("%+v %v", sel, err)
	}
}

func TestResolveModelHandling(t *testing.T) {
	sel, _ := Resolve(fakeEnv(nil), "", fakeLook("omp"))
	if m := sel.Provider.(*CLIProvider).model; m != "" {
		t.Errorf("未設 LLM_MODEL 時 CLI 不可帶模型，得到 %q", m)
	}
	sel, _ = Resolve(fakeEnv(map[string]string{"LLM_MODEL": " my-model "}), "", fakeLook("claude"))
	if m := sel.Provider.(*CLIProvider).model; m != "my-model" {
		t.Errorf("LLM_MODEL 應傳給 CLI，得到 %q", m)
	}
	sel, _ = Resolve(fakeEnv(map[string]string{"LLM_API_KEY": "k"}), "", fakeLook())
	if m := sel.Provider.(*Client).model; m != DefaultModel {
		t.Errorf("HTTP 後端預設模型 = %q", m)
	}
}
