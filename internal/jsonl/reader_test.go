package jsonl

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func scan(t *testing.T, r Reader, path string, cp Checkpoint) ([]string, SyncResult) {
	t.Helper()
	var got []string
	res, err := r.Sync(path, cp, func(l Line) error {
		got = append(got, string(l.Text))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return got, res
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReadsOnlyCompleteLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.jsonl")
	write(t, path, "{\"a\":1}")
	var r Reader
	got, res := scan(t, r, path, Checkpoint{})
	if len(got) != 0 || res.Checkpoint.Offset != 0 {
		t.Fatalf("partial line consumed: got=%v offset=%d", got, res.Checkpoint.Offset)
	}
	write(t, path, "{\"a\":1}\n{\"b\":2}")
	got, res = scan(t, r, path, res.Checkpoint)
	if len(got) != 1 || got[0] != `{"a":1}` {
		t.Fatalf("got %v", got)
	}
	write(t, path, "{\"a\":1}\n{\"b\":2}\n")
	got, res = scan(t, r, path, res.Checkpoint)
	if len(got) != 1 || got[0] != `{"b":2}` || res.Resynced {
		t.Fatalf("got %v resynced=%v", got, res.Resynced)
	}
}

func TestPureAppendDoesNotResyncShortFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.jsonl")
	write(t, path, "a\nb\n")
	var r Reader
	got, res := scan(t, r, path, Checkpoint{})
	if strings.Join(got, ",") != "a,b" {
		t.Fatalf("got %v", got)
	}
	write(t, path, "a\nb\nc\n")
	got, res = scan(t, r, path, res.Checkpoint)
	if res.Resynced || len(got) != 1 || got[0] != "c" {
		t.Fatalf("append: got=%v resynced=%v", got, res.Resynced)
	}
}

func TestOversizedLineSkippedAndOffsetAdvances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.jsonl")
	big := strings.Repeat("x", 100)
	write(t, path, big+"\nshort\n")
	r := Reader{MaxLineBytes: 16}
	got, res := scan(t, r, path, Checkpoint{})
	if res.Skipped != 1 || len(got) != 1 || got[0] != "short" {
		t.Fatalf("skipped=%d got=%v", res.Skipped, got)
	}
	if res.Checkpoint.Offset != int64(len(big)+1+len("short\n")) {
		t.Fatalf("offset = %d", res.Checkpoint.Offset)
	}
	write(t, path, big+"\nshort\nafter\n")
	got, res = scan(t, r, path, res.Checkpoint)
	if res.Resynced || len(got) != 1 || got[0] != "after" {
		t.Fatalf("after skip: got=%v resynced=%v", got, res.Resynced)
	}
}

func TestAtomicRenameResyncs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "log.jsonl")
	write(t, path, "old1\nold2\n")
	var r Reader
	_, res := scan(t, r, path, Checkpoint{})

	tmp := filepath.Join(dir, "new.jsonl")
	write(t, tmp, "new1\nnew2\nnew3\n")
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	got, res := scan(t, r, path, res.Checkpoint)
	if !res.Resynced || strings.Join(got, ",") != "new1,new2,new3" {
		t.Fatalf("resynced=%v got=%v", res.Resynced, got)
	}
	if res.Checkpoint.Lines != 3 {
		t.Fatalf("lines = %d", res.Checkpoint.Lines)
	}
}

func TestTruncationResyncs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.jsonl")
	write(t, path, "aaa\nbbb\nccc\n")
	var r Reader
	_, res := scan(t, r, path, Checkpoint{})
	write(t, path, "zzz\n")
	got, res := scan(t, r, path, res.Checkpoint)
	if !res.Resynced || len(got) != 1 || got[0] != "zzz" {
		t.Fatalf("resynced=%v got=%v", res.Resynced, got)
	}
}

func TestSameSizeRewriteResyncs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.jsonl")
	write(t, path, "aaaa\nbbbb\n")
	var r Reader
	_, res := scan(t, r, path, Checkpoint{})
	write(t, path, "cccc\ndddd\n") // 同 inode、同大小、前段內容不同
	got, res := scan(t, r, path, res.Checkpoint)
	if !res.Resynced || strings.Join(got, ",") != "cccc,dddd" {
		t.Fatalf("resynced=%v got=%v", res.Resynced, got)
	}
}

func TestLongerRewriteWithDifferentPrefixResyncs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.jsonl")
	write(t, path, "aaa\n")
	var r Reader
	_, res := scan(t, r, path, Checkpoint{})
	write(t, path, "zzz\naaa\nbbb\n") // 變長且前段不同
	got, res := scan(t, r, path, res.Checkpoint)
	if !res.Resynced || strings.Join(got, ",") != "zzz,aaa,bbb" {
		t.Fatalf("resynced=%v got=%v", res.Resynced, got)
	}
}

func TestCallbackErrorDoesNotAdvance(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.jsonl")
	write(t, path, "a\nb\n")
	var r Reader
	boom := errors.New("boom")
	var seen []string
	res, err := r.Sync(path, Checkpoint{}, func(l Line) error {
		if l.Number == 2 {
			return boom
		}
		seen = append(seen, string(l.Text))
		return nil
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if res.Checkpoint.Offset != 2 || res.Modified {
		t.Fatalf("offset = %d modified=%v, want 2/false", res.Checkpoint.Offset, res.Modified)
	}
	got, res := scan(t, r, path, res.Checkpoint)
	if len(got) != 1 || got[0] != "b" || res.Resynced {
		t.Fatalf("retry got=%v resynced=%v", got, res.Resynced)
	}
}

func TestIncremental30MBScan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.jsonl")
	line := strings.Repeat("x", 1023) + "\n"
	const lines = 30 * 1024 // 30 MiB
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	buf.Grow(len(line) * 64)
	for range 64 {
		buf.WriteString(line)
	}
	for range lines / 64 {
		if _, err := f.Write(buf.Bytes()); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	var r Reader
	var first int64
	res, err := r.Sync(path, Checkpoint{}, func(Line) error {
		first++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if first != lines || res.Resynced || res.Modified {
		t.Fatalf("first scan lines=%d resynced=%v modified=%v", first, res.Resynced, res.Modified)
	}
	wantOffset := int64(lines * len(line))
	if res.Checkpoint.Offset != wantOffset {
		t.Fatalf("offset = %d, want %d", res.Checkpoint.Offset, wantOffset)
	}

	f, err = os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	for range 10 {
		if _, err := f.WriteString(strings.Repeat("y", 10) + "\n"); err != nil {
			t.Fatal(err)
		}
	}
	f.Close()

	var second int64
	res, err = r.Sync(path, res.Checkpoint, func(Line) error {
		second++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Resynced || res.Modified || second != 10 {
		t.Fatalf("second scan lines=%d resynced=%v modified=%v", second, res.Resynced, res.Modified)
	}
}

func TestResyncSkipsAlreadyLockedLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.jsonl")
	write(t, path, "a\nb\n")
	var r Reader
	first, res := scan(t, r, path, Checkpoint{})
	locked := map[[32]byte]bool{}
	for _, text := range first {
		locked[Fingerprint([]byte(text))] = true
	}
	// 原子換檔成同樣內容加一列：reader 從 0 重讀，已鎖定的兩列不再交付。
	tmp := path + ".new"
	write(t, tmp, "a\nb\nc\n")
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	r.Locked = func(text []byte) bool { return locked[Fingerprint(text)] }
	again, res := scan(t, r, path, res.Checkpoint)
	if !res.Resynced || res.Deduped != 2 || len(again) != 1 || again[0] != "c" {
		t.Fatalf("resynced=%v deduped=%d got=%v", res.Resynced, res.Deduped, again)
	}
}

func TestEmptyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.jsonl")
	write(t, path, "")
	var r Reader
	got, res := scan(t, r, path, Checkpoint{})
	if len(got) != 0 || res.Checkpoint.Offset != 0 || !res.Checkpoint.Initialized {
		t.Fatalf("got=%v cp=%+v", got, res.Checkpoint)
	}
	write(t, path, "a\n")
	got, _ = scan(t, r, path, res.Checkpoint)
	if len(got) != 1 || got[0] != "a" {
		t.Fatalf("got %v", got)
	}
}

func TestCRLFStripped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.jsonl")
	write(t, path, "{\"a\":1}\r\n")
	var r Reader
	got, _ := scan(t, r, path, Checkpoint{})
	if len(got) != 1 || got[0] != `{"a":1}` {
		t.Fatalf("got %q", got)
	}
}

func TestReplayStateSurvivesCallbackFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.jsonl")
	write(t, path, "a\nb\n")
	var r Reader
	_, res := scan(t, r, path, Checkpoint{})

	locked := map[string]bool{"a": true}
	r.Locked = func(text []byte) bool { return locked[string(text)] }

	tmp := path + ".new"
	write(t, tmp, "a\nb\nc\n")
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	res, err := r.Sync(path, res.Checkpoint, func(l Line) error {
		if string(l.Text) == "b" {
			return boom
		}
		return nil
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if !res.Resynced || !res.Checkpoint.Replaying {
		t.Fatalf("replay state lost: resynced=%v cp=%+v", res.Resynced, res.Checkpoint)
	}
	got, res := scan(t, r, path, res.Checkpoint)
	if !res.Resynced || strings.Join(got, ",") != "b,c" {
		t.Fatalf("retry resynced=%v got=%v", res.Resynced, got)
	}
}

func TestRewriteDuringScanDiscardsCheckpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.jsonl")
	write(t, path, "a\nb\nc\n")
	var r Reader
	rewritten := false
	res, err := r.Sync(path, Checkpoint{}, func(Line) error {
		if !rewritten {
			rewritten = true
			return os.WriteFile(path, []byte("x\ny\nz\n"), 0o600)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Modified || !res.Resynced || !res.Checkpoint.Replaying || res.Checkpoint.Offset != 0 {
		t.Fatalf("rewrite not detected: modified=%v resynced=%v cp=%+v", res.Modified, res.Resynced, res.Checkpoint)
	}
	got, res := scan(t, r, path, res.Checkpoint)
	if res.Modified || strings.Join(got, ",") != "x,y,z" {
		t.Fatalf("rescan modified=%v got=%v", res.Modified, got)
	}
}

func TestAppendDuringScanKeepsCheckpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.jsonl")
	write(t, path, "a\nb\n")
	var r Reader
	appended := false
	var first []string
	res, err := r.Sync(path, Checkpoint{}, func(l Line) error {
		first = append(first, string(l.Text))
		if !appended {
			appended = true
			f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				return err
			}
			defer f.Close()
			_, err = f.WriteString("c\n")
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Modified || res.Resynced {
		t.Fatalf("append falsely discarded checkpoint: modified=%v resynced=%v", res.Modified, res.Resynced)
	}
	got, res := scan(t, r, path, res.Checkpoint)
	if res.Modified || res.Resynced {
		t.Fatalf("after append resynced=%v modified=%v", res.Resynced, res.Modified)
	}
	all := strings.Join(append(first, got...), ",")
	if all != "a,b,c" {
		t.Fatalf("append during scan lost or duplicated lines: %q first=%v second=%v", all, first, got)
	}
}

func TestReplayPartialLineKeepsReplaying(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.jsonl")
	write(t, path, "a\nb\nc\n")
	var r Reader
	_, res := scan(t, r, path, Checkpoint{})
	locked := map[string]bool{"a": true, "b": true, "c": true}
	r.Locked = func(text []byte) bool { return locked[string(text)] }

	tmp := path + ".new"
	write(t, tmp, "a\nb\nc") // 尾端半列
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	res, err := r.Sync(path, res.Checkpoint, func(Line) error {
		t.Fatal("locked lines must not be delivered")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Resynced || res.Deduped != 2 || res.Checkpoint.Offset != 4 || !res.Checkpoint.Replaying {
		t.Fatalf("partial replay state: resynced=%v deduped=%d cp=%+v", res.Resynced, res.Deduped, res.Checkpoint)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	var delivered []string
	res, err = r.Sync(path, res.Checkpoint, func(l Line) error {
		delivered = append(delivered, string(l.Text))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(delivered) != 0 || res.Deduped != 1 || !res.Checkpoint.Initialized || res.Checkpoint.Replaying {
		t.Fatalf("completed replay: delivered=%v deduped=%d cp=%+v", delivered, res.Deduped, res.Checkpoint)
	}
}

func TestCallbackErrorDetectsRewrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.jsonl")
	write(t, path, "a\nb\nc\n")
	var r Reader
	boom := errors.New("boom")
	lines := 0
	res, err := r.Sync(path, Checkpoint{}, func(Line) error {
		lines++
		if lines == 2 {
			if err := os.WriteFile(path, []byte("x\ny\nz\n"), 0o600); err != nil {
				return err
			}
			return boom
		}
		return nil
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want callback error", err)
	}
	if !res.Modified || !res.Resynced || res.Checkpoint.Offset != 0 || !res.Checkpoint.Replaying {
		t.Fatalf("rewrite on error path not detected: modified=%v resynced=%v cp=%+v", res.Modified, res.Resynced, res.Checkpoint)
	}
}
