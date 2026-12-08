package observer

import (
	"errors"
	"testing"
	"time"
)

func TestQuoteForMatchKeepsRealCodeUnderGitDiff(t *testing.T) {
	accepted := []string{
		"index := 0",               // 真實程式碼，不是 index metadata
		"index = len(rows) - 1",    // 同上
		"+index := 0",              // 新增行
		"for i := 0; i < n; i++ {", // 一般程式碼
		"+retries: 2",              // 新增行
		"-retries: 1",              // 刪除行
		"return buildIndex(cache)", // 一般程式碼
		"b/util.go\n+index := 0",   // 混合：路徑行剝離後仍有實質內容
		"newFileMode := 0o644",     // 一般程式碼，不是 new file mode metadata
		"similarity := 0.98",       // 一般程式碼，不是 similarity index metadata
		"rename := func(from, to string) string { return from + to }", // 一般程式碼
		"@@ -1 +1 @@\n+new file mode 100644",                          // 混合：hunk 與 metadata 剝離後仍有 payload
	}
	for _, quote := range accepted {
		if _, ok := quoteForMatch(Evidence{Kind: EvidenceGitDiff, Quote: quote}); !ok {
			t.Errorf("real code rejected: %q", quote)
		}
	}
}

func TestQuoteForMatchRejectsDiffHeaderPathsOnly(t *testing.T) {
	rejected := []string{
		"b/internal/http/client.go",
		"a/internal/http/client.go",
		"+++ b/internal/http/client.go",
		"--- a/internal/http/client.go",
		"diff --git a/internal/http/client.go b/internal/http/client.go",
		"@@ -1 +1 @@",
		"index 83c2a55..9b1f2ff 100644",
		"index 0000000..1111111",
		"index abc1..def2 100644",
		"index ABCDEF..123456",
		"new file mode 100644",
		"deleted file mode 100755",
		"rename from old/path.go",
		"rename to new/path.go",
		"copy from old/path.go",
		"similarity index 100%",
		"dissimilarity index 12%",
		"Binary files a/logo.png and b/logo.png differ",
		"b/x\na/y\n+++ b/x",
		"index abc1..def2 100644\nnew file mode 100644\nrename to x.go",
	}
	for _, quote := range rejected {
		if _, ok := quoteForMatch(Evidence{Kind: EvidenceGitDiff, Quote: quote}); ok {
			t.Errorf("header-only quote accepted: %q", quote)
		}
	}
}

func TestGateMatchesIndexAssignmentInDiff(t *testing.T) {
	diffText := "diff --git a/store/index.go b/store/index.go\n" +
		"index 83c2a55..9b1f2ff 100644\n" +
		"--- a/store/index.go\n" +
		"+++ b/store/index.go\n" +
		"@@ -1,3 +1,4 @@\n" +
		"\tindex := 0\n" +
		"+\tlast := len(rows) - 1\n"
	src := fakeSource{texts: map[string]string{
		"git_diff|store/index.go": diffText,
	}}
	gate := NewGate(time.Minute)
	good := testSignal("t1", "store/index.go", "index := 0")
	good.Evidence[0] = Evidence{Kind: EvidenceGitDiff, Ref: "store/index.go", Quote: "index := 0"}
	if err := gate.Check("s1", good, src); err != nil {
		t.Fatalf("real code line rejected: %v", err)
	}
	for _, quote := range []string{"b/store/index.go", "index 83c2a55..9b1f2ff 100644", "index abc1..def2 100644", "new file mode 100644", "rename to store/index.go", "diff --git a/store/index.go b/store/index.go"} {
		sig := testSignal("t2", "store/index.go", quote)
		sig.Evidence[0] = Evidence{Kind: EvidenceGitDiff, Ref: "store/index.go", Quote: quote}
		if err := gate.Check("s", sig, src); !errors.Is(err, ErrEvidence) {
			t.Errorf("header-only quote %q accepted: %v", quote, err)
		}
	}
}
