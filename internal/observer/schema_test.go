package observer

import (
	"strings"
	"testing"
)

const goodSignal = `{
 "status":"signal","tag":"heads_up","attribution":"main_agent","severity":"high","mood":"side_eye",
 "topic_key":"skipped-migration-test","hook_line":"它沒跑 migration 測試","title":"跳過了 migration 測試",
 "explain_md":"主 Agent 直接改了 schema。","verify_action":"跑 go test ./db/...",
 "evidence":[{"kind":"transcript","ref":"STEP 7","quote":"skip db tests"}],
 "resolved_watchlist_ids":["w1"]}`

func TestParseStage2(t *testing.T) {
	s, err := ParseStage2([]byte(goodSignal))
	if err != nil {
		t.Fatal(err)
	}
	if s.Tag != TagHeadsUp || s.ResolvedWatchlistIDs[0] != "w1" {
		t.Fatalf("unexpected: %+v", s)
	}
	if s, err := ParseStage2([]byte(`{"status":"silent"}`)); err != nil || s.Status != StatusSilent || s.Murmur != "" {
		t.Fatalf("silent: %v %+v", err, s)
	}
	// 向後相容的 silent + murmur：去除句尾句號、過濾萬用空話與過長句子，且不升級非告警 mood。
	if s, err := ParseStage2([]byte(`{"status":"silent","murmur":"只順了結構沒偷改行為，過關。","mood":"calm"}`)); err != nil || s.Murmur != "只順了結構沒偷改行為，過關" || s.Mood != "calm" {
		t.Fatalf("silent murmur: %v %+v", err, s)
	}
	if s, err := ParseStage2([]byte(`{"status":"silent","murmur":"辛苦了！","mood":"alert"}`)); err != nil || s.Murmur != "" || s.Mood != "" {
		t.Fatalf("canned murmur and alert mood must be stripped on silent: %v %+v", err, s)
	}
	if s, err := ParseStage2([]byte(`{"status":"silent","murmur":"` + strings.Repeat("長", MaxMurmurRunes+1) + `"}`)); err != nil || s.Murmur != "" {
		t.Fatalf("overlong murmur must be dropped cleanly: %v %+v", err, s)
	}
}

func TestParseStage2Rejects(t *testing.T) {
	sub := func(old, new string) string { return strings.Replace(goodSignal, old, new, 1) }
	cases := map[string]string{
		"unknown status": `{"status":"maybe"}`,
		"unknown field":  sub(`"status"`, `"extra":1,"status"`),
		"bad tag":        sub(`heads_up`, `fyi`),
		"bad attr":       sub(`main_agent`, `nobody`),
		"bad severity":   sub(`"high"`, `"urgent"`),
		"bad mood":       sub(`side_eye`, `angry`),
		"no evidence":    sub(`[{"kind":"transcript","ref":"STEP 7","quote":"skip db tests"}]`, `[]`),
		"blank quote":    sub(`skip db tests`, `  `),
		"short quote":    sub(`skip db tests`, `e`),
		"template word":  sub(`skip db tests`, `STEP`),
		"prefix only":    sub(`skip db tests`, `[STEP 7] Developer requested`),
		"actor only":     sub(`skip db tests`, `[STEP 7] MainAgent said`),
		"bad kind":       sub(`"transcript"`, `"vibes"`),
		"no verify":      sub(`"verify_action":"跑 go test ./db/...",`, ``),
		"long hook":      sub(`它沒跑 migration 測試`, strings.Repeat("長", MaxHookRunes+1)),
		"no title":       sub(`"title":"跳過了 migration 測試"`, `"title":""`),
	}
	for name, body := range cases {
		if _, err := ParseStage2([]byte(body)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestParseRejectsExtraJSONAndOversize(t *testing.T) {
	for name, in := range map[string]string{
		"second value":  `{"status":"silent"}{"status":"silent"}`,
		"trailing junk": `{"status":"silent"} oops`,
		"oversize":      `{"status":"silent"}` + strings.Repeat(" ", MaxOutputBytes),
	} {
		if _, err := ParseStage2([]byte(in)); err == nil {
			t.Errorf("stage2 %s accepted", name)
		}
	}
	if _, err := ParseStage1([]byte(`{"watchlist":[]} {}`)); err == nil {
		t.Error("stage1 extra JSON accepted")
	}
}

func TestParseStage2AcceptsTemplatePlusPayload(t *testing.T) {
	body := strings.Replace(goodSignal, `"quote":"skip db tests"`, `"quote":"[STEP 7] MainAgent said: skip db tests"`, 1)
	if _, err := ParseStage2([]byte(body)); err != nil {
		t.Fatalf("template plus payload rejected: %v", err)
	}
}

func TestParseStage2RejectsGitDiffTemplate(t *testing.T) {
	body := strings.Replace(goodSignal, `"kind":"transcript","ref":"STEP 7","quote":"skip db tests"`,
		`"kind":"git_diff","ref":"db/schema.sql","quote":"diff --git"`, 1)
	if _, err := ParseStage2([]byte(body)); err == nil {
		t.Fatal("git diff template quote accepted")
	}
	body = strings.Replace(goodSignal, `"kind":"transcript","ref":"STEP 7","quote":"skip db tests"`,
		`"kind":"git_diff","ref":"db/schema.sql","quote":"@@ -1 +1 @@\n--- a/f\n+++ b/f"`, 1)
	if _, err := ParseStage2([]byte(body)); err == nil {
		t.Fatal("git diff hunk header accepted")
	}
}

func TestYouShouldKnowNeedsNoVerifyAction(t *testing.T) {
	body := strings.Replace(strings.Replace(goodSignal, `heads_up`, `you_should_know`, 1), `"verify_action":"跑 go test ./db/...",`, ``, 1)
	if _, err := ParseStage2([]byte(body)); err != nil {
		t.Fatal(err)
	}
}

func TestParseStage1(t *testing.T) {
	ok := `{"watchlist":[{"id":"w1","concern":"會不會動到 auth","risk":"high"}],"high_risk":true}`
	s, err := ParseStage1([]byte(ok))
	if err != nil || !s.HighRisk || len(s.Watchlist) != 1 {
		t.Fatalf("ok case: %v %+v", err, s)
	}
	four := `{"watchlist":[` + strings.Repeat(`{"id":"a","concern":"c","risk":"low"},`, 3) + `{"id":"d","concern":"c","risk":"low"}]}`
	bad := map[string]string{
		"too many":   four,
		"dup id":     `{"watchlist":[{"id":"a","concern":"c","risk":"low"},{"id":"a","concern":"c","risk":"low"}]}`,
		"risk":       `{"watchlist":[{"id":"a","concern":"c","risk":"mid"}]}`,
		"no concern": `{"watchlist":[{"id":"a","concern":" ","risk":"low"}]}`,
	}
	for name, body := range bad {
		if _, err := ParseStage1([]byte(body)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}
