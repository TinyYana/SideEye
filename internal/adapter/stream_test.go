package adapter_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TinyYana/SideEye/internal/adapter"
	"github.com/TinyYana/SideEye/internal/adapter/codex"
	"github.com/TinyYana/SideEye/internal/adapter/omp"
	"github.com/TinyYana/SideEye/internal/jsonl"
	"github.com/TinyYana/SideEye/internal/protocol"
)

func collect(t *testing.T, path string, normalize func([]byte) (adapter.Step, bool, error)) []adapter.Step {
	t.Helper()
	var steps []adapter.Step
	var r jsonl.Reader
	_, err := r.Sync(path, jsonl.Checkpoint{}, func(l jsonl.Line) error {
		step, ok, err := normalize(l.Text)
		if err != nil {
			return err
		}
		if ok {
			steps = append(steps, step)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return steps
}

func TestCodexTranscriptStream(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	lines := []string{
		`{"type":"session_meta","payload":{"source":{"subagent":{"other":"guardian"}},"cwd":"/repo"}}`,
		`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hi"}]}}`,
		`{"type":"event_msg","payload":{"type":"token_count","info":{}}}`,
		`{"type":"event_msg","payload":{"type":"task_complete","last_agent_message":"done"}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	steps := collect(t, path, codex.Normalize)
	if len(steps) != 3 {
		t.Fatalf("steps = %+v", steps)
	}
	if steps[0].Kind != adapter.KindSessionMeta || steps[0].Source != protocol.SourceBackground {
		t.Errorf("session meta = %+v", steps[0])
	}
	if steps[1].Kind != adapter.KindMessage || steps[1].Text != "hi" {
		t.Errorf("message = %+v", steps[1])
	}
	if steps[2].Kind != adapter.KindTaskComplete || steps[2].Text != "done" {
		t.Errorf("task complete = %+v", steps[2])
	}
}

func TestOMPTranscriptStreamFiltersNoise(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	lines := []string{
		`{"type":"session","id":"s1","cwd":"/repo"}`,
		`{"type":"message","message":{"role":"user","content":[{"type":"text","text":"hello"}]}}`,
		`{"type":"custom","customType":"tool_execution_start","data":{}}`,
		`{"type":"custom","customType":"session_exit","data":{}}`,
		`{"type":"title","title":"ignored"}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	steps := collect(t, path, omp.Normalize)
	if len(steps) != 3 {
		t.Fatalf("steps = %+v", steps)
	}
	if steps[0].Kind != adapter.KindSessionStart || steps[1].Kind != adapter.KindMessage || steps[2].Kind != adapter.KindSessionExit {
		t.Fatalf("steps = %+v", steps)
	}
}
