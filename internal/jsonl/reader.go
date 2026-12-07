// Package jsonl 以偏移量增量讀取 JSONL，絕不整檔讀入記憶體。
// Checkpoint 同時記錄檔案身分、檔頭與檔尾錨點，用來偵測原子換檔、截斷與輪替。
package jsonl

import (
	"bufio"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
)

// AnchorBytes 是檔頭與尾端錨點的最大長度，見 docs/SPEC.md 5.2。
const AnchorBytes = 4096

// DefaultMaxLineBytes 是單列上限。超過的列略過但 offset 照樣前進，避免卡死。
// 刻意不用 bufio.Scanner 的 64 KB 預設上限。
const DefaultMaxLineBytes = 4 << 20

// FileID 是檔案身分。Unix 為 dev 與 inode，Windows 為 volume 序號與 file index。
type FileID struct {
	Dev uint64 `json:"dev"`
	Ino uint64 `json:"ino"`
}

// Checkpoint 是「最後一個完整列結尾」的位置與驗證資料。
// Offset 只會停在新行之後；未寫完的尾列不會推進它。
// Replaying 表示上一輪換檔重讀還沒完成，下一輪要繼續用 Locked 去重。
type Checkpoint struct {
	Initialized bool     `json:"initialized"`
	Offset      int64    `json:"offset"`
	Lines       int64    `json:"lines"`
	FileSize    int64    `json:"file_size"`
	ID          FileID   `json:"file_id"`
	Head        [32]byte `json:"head"`
	Tail        [32]byte `json:"tail"`
	Replaying   bool     `json:"replaying,omitempty"`
}

// Line 是一列完整 JSON。Text 不含結尾換行。
type Line struct {
	Number int64 // 1-based，跨增量掃描連續
	Offset int64 // 本列起始 byte offset
	Bytes  int64 // 含換行的長度
	Text   []byte
}

// SyncResult 是一輪增量掃描的結果。
type SyncResult struct {
	Checkpoint Checkpoint
	Lines      int  // 本輪交付的列數
	Skipped    int  // 本輪因超過 MaxLineBytes 而略過的列數
	Deduped    int  // 本輪因 Locked 判定已鎖定而略過的列數
	Resynced   bool // 是否因換檔、截斷、錨點不符或掃描中改寫而從 0 重讀
	// Modified 表示掃描期間檔案被改寫，回傳的 checkpoint 已作廢（Offset=0、Replaying=true）。
	// 呼叫端不可把它當成穩定進度提交，下一輪會從 0 重掃並用 Locked 去重。
	Modified bool
}

// Reader 執行增量掃描。零值可用。
type Reader struct {
	MaxLineBytes int64 // <= 0 時使用 DefaultMaxLineBytes
	// Locked 在重新同步後回報某列是否已提交過。回傳 true 的列不再交付，
	// 讓 5.2「重新同步後已鎖定的稽核步驟不重複」由呼叫端用內容指紋實作。
	Locked func(text []byte) bool
}

// Sync 從 cp.Offset 讀到 EOF，對每個完整列呼叫 fn，最後回傳新的 Checkpoint。
// fn 回傳錯誤時，Checkpoint 停在該列之前，下次會重讀同一列。
// 呼叫端必須在同一個交易內提交回傳的 Checkpoint 與這批列產生的稽核步驟，避免重複或遺漏。
func (r Reader) Sync(path string, cp Checkpoint, fn func(Line) error) (SyncResult, error) {
	maxLine := r.MaxLineBytes
	if maxLine <= 0 {
		maxLine = DefaultMaxLineBytes
	}
	f, err := os.Open(path)
	if err != nil {
		return SyncResult{Checkpoint: cp}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return SyncResult{Checkpoint: cp}, err
	}
	id, err := fileID(f, st)
	if err != nil {
		return SyncResult{Checkpoint: cp}, err
	}

	res := SyncResult{}
	replay := cp.Replaying
	if cp.Initialized {
		ok, err := unchanged(f, st, cp, id)
		if err != nil {
			return res, err
		}
		if !ok {
			cp = Checkpoint{Replaying: true}
			replay = true
			res.Resynced = true
		}
	}
	if replay {
		res.Resynced = true
	}

	reset := func() error {
		cp = Checkpoint{Replaying: true}
		replay = true
		res.Resynced = true
		_, err := f.Seek(0, io.SeekStart)
		return err
	}
	if _, err := f.Seek(cp.Offset, io.SeekStart); err != nil {
		return SyncResult{Checkpoint: cp}, err
	}

	var headBuf []byte
	var tailBuf []byte
	var headHash [32]byte
	headDone := cp.Offset >= AnchorBytes
	if headDone {
		headHash = cp.Head
	} else if cp.Offset > 0 {
		headBuf = make([]byte, cp.Offset)
		if _, err := f.ReadAt(headBuf, 0); err != nil {
			return res, err
		}
		if sha256.Sum256(headBuf) != cp.Head {
			if err := reset(); err != nil {
				return res, err
			}
			headBuf = nil
			tailBuf = nil
			headDone = false
		}
	}
	if cp.Offset > 0 {
		n := min(cp.Offset, AnchorBytes)
		tailBuf = make([]byte, n)
		if _, err := f.ReadAt(tailBuf, cp.Offset-n); err != nil {
			return res, err
		}
		if sha256.Sum256(tailBuf) != cp.Tail {
			if err := reset(); err != nil {
				return res, err
			}
			headBuf = nil
			tailBuf = nil
			headHash = [32]byte{}
			headDone = false
		}
	}

	br := bufio.NewReaderSize(f, 64<<10)
	offset := cp.Offset
	lines := cp.Lines
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return res, err
	}
	partial := false

	for {
		lineStart := offset
		headLenBefore := len(headBuf)
		tailLenBefore := len(tailBuf)
		var buf []byte
		var lineTail []byte
		skip := false
		complete := false
		for {
			frag, readErr := br.ReadSlice('\n')
			if len(frag) > 0 {
				offset += int64(len(frag))
				if !skip {
					if int64(len(buf))+int64(len(frag)) > maxLine {
						skip, buf = true, nil
					} else {
						buf = append(buf, frag...)
					}
				}
				if !headDone {
					n := min(len(frag), AnchorBytes-len(headBuf))
					headBuf = append(headBuf, frag[:n]...)
					headDone = len(headBuf) >= AnchorBytes
				}
				lineTail = appendCapped(lineTail, frag)
			}
			switch {
			case readErr == nil:
				complete = true
			case errors.Is(readErr, bufio.ErrBufferFull):
				continue
			case errors.Is(readErr, io.EOF):
				// 尾端半列：不推進 offset，下次補讀。空 EOF 不算半列。
				if offset > lineStart {
					partial = true
				}
				offset = lineStart
				headBuf = headBuf[:headLenBefore]
				lineTail = nil
			default:
				return res, readErr
			}
			break
		}
		if !complete {
			break
		}
		if skip {
			res.Skipped++
			tailBuf = appendCapped(tailBuf, lineTail)
			lines++
			continue
		}
		text := buf[:len(buf)-1]
		if n := len(text); n > 0 && text[n-1] == '\r' {
			text = text[:n-1]
		}
		if replay && r.Locked != nil && r.Locked(text) {
			res.Deduped++
			tailBuf = appendCapped(tailBuf, lineTail)
			lines++
			continue
		}
		line := Line{Number: lines + 1, Offset: lineStart, Bytes: offset - lineStart, Text: text}
		if err := fn(line); err != nil {
			offset = lineStart
			headBuf = headBuf[:headLenBefore]
			tailBuf = tailBuf[:tailLenBefore]
			cp = checkpointFromBuffers(headHash, headBuf, tailBuf, offset, lines, id, st)
			cp.Replaying = replay
			ok, verifyErr := verifyBuffers(f, st, path, offset, headHash, headBuf, tailBuf)
			if verifyErr != nil || !ok {
				res.Checkpoint = invalidCheckpoint(st, id)
				res.Modified = true
				res.Resynced = true
				return res, err
			}
			res.Checkpoint = cp
			return res, err
		}
		res.Lines++
		tailBuf = appendCapped(tailBuf, lineTail)
		lines++
	}

	ok, err := verifyBuffers(f, st, path, offset, headHash, headBuf, tailBuf)
	if err != nil {
		return res, err
	}
	if !ok {
		// 掃描期間檔案被換掉或就地改寫：錨點與交付的位元組不一致，丟棄 checkpoint。
		res.Checkpoint = invalidCheckpoint(st, id)
		res.Modified = true
		res.Resynced = true
		return res, nil
	}

	cp = checkpointFromBuffers(headHash, headBuf, tailBuf, offset, lines, id, st)
	if replay && partial {
		// 半列尚未處理完；下一輪補齊時仍要對已鎖定列去重。
		cp.Replaying = true
	}
	res.Checkpoint = cp
	return res, nil
}

// verifyBuffers 用本輪交付的位元組所算出的錨點，回頭比對磁碟上的同一個範圍。
// 所有可能提交或推進 checkpoint 的返回路徑都必須先經過這裡。
func verifyBuffers(f *os.File, st os.FileInfo, path string, offset int64, headHash [32]byte, headBuf, tailBuf []byte) (bool, error) {
	if offset <= 0 {
		return true, nil
	}
	n := min(offset, AnchorBytes)
	head := headHash
	if len(headBuf) > 0 {
		head = sha256.Sum256(headBuf[:min(int64(len(headBuf)), n)])
	}
	tail := sha256.Sum256(tailBuf)
	diskHead, err := hashRange(f, 0, n)
	if err != nil {
		return false, err
	}
	diskTail, err := hashRange(f, offset-n, n)
	if err != nil {
		return false, err
	}
	pathInfo, err := os.Stat(path)
	if err != nil {
		return false, nil
	}
	if !os.SameFile(st, pathInfo) || diskHead != head || diskTail != tail {
		return false, nil
	}
	// 同 inode、同長度但 mtime 變了，代表掃描期間有就地改寫；錨點只能涵蓋頭尾，直接重掃。
	if pathInfo.Size() == st.Size() && !pathInfo.ModTime().Equal(st.ModTime()) {
		return false, nil
	}
	return true, nil
}

func invalidCheckpoint(st os.FileInfo, id FileID) Checkpoint {
	return Checkpoint{Initialized: true, Replaying: true, FileSize: st.Size(), ID: id}
}

// unchanged 用舊 checkpoint 的範圍比對新檔：身分、截斷、檔頭與檔尾錨點。
// 錨點長度固定取自舊 Offset，不取新檔長度，所以純 append 不會誤判。
func unchanged(f *os.File, st os.FileInfo, cp Checkpoint, id FileID) (bool, error) {
	if cp.ID != id {
		return false, nil
	}
	if st.Size() < cp.Offset {
		return false, nil
	}
	if cp.Offset == 0 {
		return true, nil
	}
	n := min(cp.Offset, AnchorBytes)
	head, err := hashRange(f, 0, n)
	if err != nil {
		return false, err
	}
	tail, err := hashRange(f, cp.Offset-n, n)
	if err != nil {
		return false, err
	}
	return head == cp.Head && tail == cp.Tail, nil
}

// checkpointFromBuffers 只用本輪實際讀到的位元組計算錨點，不重讀磁碟。
func checkpointFromBuffers(headHash [32]byte, headBuf, tailBuf []byte, offset, lines int64, id FileID, st os.FileInfo) Checkpoint {
	cp := Checkpoint{
		Initialized: true,
		Offset:      offset,
		Lines:       lines,
		FileSize:    max(st.Size(), offset),
		ID:          id,
	}
	if offset <= 0 {
		return cp
	}
	if len(headBuf) > 0 {
		cp.Head = sha256.Sum256(headBuf[:min(int64(len(headBuf)), AnchorBytes)])
	} else {
		cp.Head = headHash
	}
	cp.Tail = sha256.Sum256(tailBuf)
	cp.Replaying = false
	return cp
}

// appendCapped 追加 src 到 dst，只保留最後 AnchorBytes bytes。
func appendCapped(dst, src []byte) []byte {
	if len(src) >= AnchorBytes {
		return append(dst[:0], src[len(src)-AnchorBytes:]...)
	}
	if overflow := len(dst) + len(src) - AnchorBytes; overflow > 0 {
		copy(dst, dst[overflow:])
		dst = dst[:len(dst)-overflow]
	}
	return append(dst, src...)
}

// Fingerprint 回傳列內容的雜湊。重新同步後用它比對已鎖定的稽核步驟，避免重複。
func Fingerprint(text []byte) [32]byte { return sha256.Sum256(text) }

func hashRange(f *os.File, offset, n int64) ([32]byte, error) {
	h := sha256.New()
	if _, err := io.Copy(h, io.NewSectionReader(f, offset, n)); err != nil {
		return [32]byte{}, fmt.Errorf("讀取錨點 %d-%d：%w", offset, offset+n, err)
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out, nil
}
