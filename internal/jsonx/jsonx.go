// Package jsonx 是 SideEye 自有 schema 的邊界解碼入口：限制大小、拒絕未知欄位、只接受單一 JSON 值。
// 嚴格拒絕未知欄位只適用於 SideEye 自己定義的型別（protocol.Event、protocol.Runtime、pet.Character、
// observer.Stage1 與 observer.Stage2）。上游 adapter 的原始輸入（Codex hook payload、OMP JSONL）會帶
// 我們沒用到的欄位，必須寬鬆解碼，正規化成自有型別之後再走這裡。
package jsonx

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// DecodeOne 從 r 讀取至多 max bytes 並解碼成 v。
// 超過上限、含未知欄位、或第一個 JSON 值之後還有任何非空白內容，都回傳錯誤。
func DecodeOne(r io.Reader, max int64, v any) error {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return err
	}
	if int64(len(data)) > max {
		return fmt.Errorf("超過上限 %d bytes", max)
	}
	return DecodeBytes(data, v)
}

// DecodeBytes 對已讀入的位元組套用同一組嚴格規則（大小由呼叫端先檢查）。
func DecodeBytes(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("JSON 值之後還有多餘內容")
	}
	return nil
}
