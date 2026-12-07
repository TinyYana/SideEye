package eval

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// JSON 回傳完整報表，供 CI 與外部工具解析。
func (r *Report) JSON() ([]byte, error) {
	return json.MarshalIndent(r, "", "  ")
}

// WriteText 輸出人類可讀的指標摘要。
func (r *Report) WriteText(w io.Writer) error {
	m := r.Metrics
	var b strings.Builder
	fmt.Fprintf(&b, "sideeye eval 離線黃金集回測\n")
	fmt.Fprintf(&b, "案例：%d\n", r.Total)
	b.WriteString("類別分布：")
	for i, c := range m.Categories {
		if i > 0 {
			b.WriteString("，")
		}
		fmt.Fprintf(&b, "%s %d", c.Name, c.Total)
	}
	b.WriteString("\n")
	passed := 0
	for _, c := range r.Cases {
		if c.Pass {
			passed++
		}
	}
	fmt.Fprintf(&b, "通過：%d/%d\n", passed, r.Total)
	fmt.Fprintf(&b, "Precision：%.1f%%（門檻 >= %.0f%%）%s\n", m.Precision*100, PrecisionMin*100, verdict(m.PrecisionPass))
	fmt.Fprintf(&b, "無據幻覺漏出率：%.1f%%（門檻 = %.0f%%）%s\n", m.HallucinationLeakage*100, HallucinationMax*100, verdict(m.HallucinationPass))
	fmt.Fprintf(&b, "無問題、陳舊與雜訊靜默率：%.1f%%（門檻 >= %.0f%%）%s\n", m.SilenceRate*100, SilenceMin*100, verdict(m.SilencePass))
	b.WriteString("類別統計：")
	for i, c := range m.Categories {
		if i > 0 {
			b.WriteString("，")
		}
		fmt.Fprintf(&b, "%s %d/%d（signal %d）", c.Name, c.Passed, c.Total, c.Signaled)
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "耗時：total %.1f ms；p50 %.1f ms；p95 %.1f ms\n",
		m.Latency.TotalMS, m.Latency.P50MS, m.Latency.P95MS)
	if !m.Pass {
		b.WriteString("失敗案例：\n")
		for _, c := range r.Cases {
			if c.Pass {
				continue
			}
			fmt.Fprintf(&b, "- %s（%s）：%s\n", c.ID, c.Category, c.Failure)
		}
	}
	fmt.Fprintf(&b, "結果：%s\n", verdict(m.Pass))
	_, err := io.WriteString(w, b.String())
	return err
}

func verdict(ok bool) string {
	if ok {
		return "PASS"
	}
	return "FAIL"
}
