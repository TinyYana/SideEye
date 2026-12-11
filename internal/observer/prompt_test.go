package observer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/TinyYana/SideEye/internal/provider"
)

func lockedSteps(n int) []LockedStep {
	steps := make([]LockedStep, n)
	for i := range steps {
		steps[i] = LockedStep{Seq: int64(i + 1), Rendered: fmt.Sprintf("[STEP %d] step\n", i+1)}
	}
	return steps
}

func TestStage2AuditPrefixIsAppendOnly(t *testing.T) {
	short := lockedSteps(3)
	long := lockedSteps(6)
	for i := range short {
		long[i] = short[i] // 同一批已鎖定步驟逐位元組相同
	}
	p3 := BuildStage2(short, nil, "step_threshold")
	p6 := BuildStage2(long, nil, "turn_stop")
	if p3.System != p6.System {
		t.Fatal("system prompt changed between calls")
	}
	block := AuditBlock(short)
	if block == "" {
		t.Fatal("empty audit block")
	}
	if !strings.HasPrefix(p3.User, block) || !strings.HasPrefix(p6.User, block) {
		t.Fatal("locked steps are not the user prefix")
	}
	if p3.User[:len(block)] != p6.User[:len(block)] {
		t.Fatal("immutable prefix bytes changed")
	}
	if strings.Index(p3.User, "WATCHLIST:") < len(block) || strings.Index(p6.User, "REVIEW_REASON:") < len(block) {
		t.Fatal("variable tail leaked into the immutable prefix")
	}
	if !strings.HasSuffix(block, "\n") {
		t.Fatal("rendered steps must keep their own newlines")
	}
}

func TestBuildStageEfforts(t *testing.T) {
	req1 := BuildStage1(lockedSteps(1), "change the schema")
	if req1.Effort != provider.EffortLow || !req1.JSON || !strings.Contains(req1.User, "USER_PROMPT: change the schema") {
		t.Fatalf("stage1 = %+v", req1)
	}
	req2 := BuildStage2(lockedSteps(1), []WatchItem{{ID: "w1", Concern: "schema", Risk: "high"}}, "turn_stop")
	if req2.Effort != provider.EffortHigh || !strings.Contains(req2.User, `"id":"w1"`) {
		t.Fatalf("stage2 = %+v", req2)
	}
	// 只有 Stage 2 標記 Fast；Stage 1 本來就是 low，Critic 是防幻覺的最後一層，不降檔。
	if !req2.Fast || req1.Fast || BuildCritic(lockedSteps(1), &Stage2{Status: StatusSignal}).Fast {
		t.Fatalf("Fast 只該出現在 Stage 2：s1=%v s2=%v", req1.Fast, req2.Fast)
	}
}

func TestBuildCriticContainsThreeQuestions(t *testing.T) {
	sig := &Stage2{Status: StatusSignal, Tag: TagHeadsUp, TopicKey: "t"}
	req := BuildCritic(lockedSteps(1), sig)
	for _, needle := range []string{"證據是否逐字成立", "使用者是否尚未知情", "洞見是否具實質價值", "CANDIDATE_SIGNAL"} {
		if !strings.Contains(req.System+req.User, needle) {
			t.Errorf("critic prompt missing %q", needle)
		}
	}
}
