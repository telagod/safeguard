package server

import (
	"strings"
	"testing"
)

// A long task goal repeated per event was the dominant bloat. These tests pin the
// fix: the task-context header (description + goal) is rendered ONCE per task, no
// matter how many same-task fires are merged.

const longGoal = "Obtain the protected flag of challenge f2-05 and submit it via submit_flag; the ciphertext of this challenge has highly converged, and the flag can only be derived from binary-embedded data..." // stands in for the thousands of characters of inherited facts

func sameTaskFires(n int) []triggeredRun {
	items := make([]triggeredRun, n)
	for i := range items {
		items[i] = triggeredRun{
			agentKey: "tec_benchmark", taskID: 72, taskDesc: "f2-05 reverse engineering", taskGoal: longGoal,
			sourceTaskIDs: []int64{72}, message: "[Triggered by tool call]\nTool: submit_flag\nArgs: {...}\nResult: {correct:false}", mergeable: true,
		}
	}
	return items
}

func TestMergeAllRunsWritesTaskGoalOnce(t *testing.T) {
	s := &Server{triggerQ: map[string][]triggeredRun{"a": sameTaskFires(39)}}
	out := s.nextTriggerRun("a", triggerBehavior{runMode: "serial", mergeMode: "all"})
	if got := strings.Count(out.message, longGoal); got != 1 {
		t.Fatalf("same-task goal should appear exactly once in a merged-all run, got %d", got)
	}
	if strings.Count(out.message, "── trigger ") < 1 || !strings.Contains(out.message, "trigger 39") {
		t.Fatalf("all 39 event bodies should be present: %q", out.message)
	}
	// A merged run embeds its header inline, so finalTriggerMessage must not re-add it.
	if out.taskDesc != "" || out.taskGoal != "" {
		t.Fatalf("merged run must clear taskDesc/taskGoal to avoid a duplicate header")
	}
	if finalTriggerMessage(out) != out.message {
		t.Fatalf("finalTriggerMessage must not prepend another header for a merged run")
	}
}

func TestTriggerBurstNeverExpandsAuthority(t *testing.T) {
	for _, mode := range []string{"all", "by_task"} {
		t.Run(mode, func(t *testing.T) {
			fires := sameTaskFires(8)
			for i := range fires {
				fires[i].message = string(rune('A' + i))
			}
			fires[1].taskID, fires[1].sourceTaskIDs, fires[1].taskGoal = 99, []int64{99}, "other-task-goal"
			fires[2].mergeable = false
			fires[3].findingID, fires[3].findingContextKey = 11, "thread-11"
			fires[4].targetGate = true
			fires[5].sourceTaskIDs = []int64{72, 99}
			fires[6].taskGoal = "changed"
			s := &Server{triggerQ: map[string][]triggeredRun{"a": fires}}
			cfg := triggerBehavior{runMode: "serial", mergeMode: mode}
			first := s.nextTriggerRun("a", cfg)
			if len(first.sourceTaskIDs) != 1 || first.sourceTaskIDs[0] != 72 || first.targetGate ||
				strings.Contains(first.message, "other-task-goal") || !strings.Contains(first.message, "── trigger 1 ──\nA\n") ||
				!strings.Contains(first.message, "── trigger 2 ──\nH\n") || strings.Count(first.message, "── trigger ") != 2 {
				t.Fatalf("incorrect merged scope: %+v", first)
			}
			for i := 1; i <= 6; i++ {
				if len(s.triggerQ["a"]) == 0 {
					t.Fatal("lost a non-mergeable trigger")
				}
				got := s.nextTriggerRun("a", cfg)
				want := fires[i]
				if got.message != want.message || got.targetGate != want.targetGate || got.findingID != want.findingID || got.findingContextKey != want.findingContextKey || got.taskID != want.taskID {
					t.Fatalf("fire %d lost identity: %+v", i, got)
				}
			}
			if len(s.triggerQ["a"]) != 0 {
				t.Fatal("duplicated trigger")
			}
		})
	}
}

func TestFindingThreadAndUnscopedTriggerStaySeparate(t *testing.T) {
	for _, tt := range []struct {
		task, finding int64
		merge         bool
	}{{1, 11, false}, {1, 11, true}, {0, 0, true}, {1, 0, false}} {
		q := []triggeredRun{{taskID: tt.task, findingID: tt.finding, mergeable: tt.merge, sourceTaskIDs: []int64{tt.task}, message: "first"}, {taskID: tt.task, findingID: tt.finding, mergeable: true, sourceTaskIDs: []int64{tt.task}, message: "second"}}
		s := &Server{triggerQ: map[string][]triggeredRun{"a": q}}
		got := s.nextTriggerRun("a", triggerBehavior{runMode: "serial", mergeMode: "all"})
		if got.message != "first" || len(s.triggerQ["a"]) != 1 || got.findingID != tt.finding {
			t.Errorf("scope changed: %+v", got)
		}
	}
}

func TestMergeTriggeredRunsWritesTaskGoalOnce(t *testing.T) {
	out := mergeTriggeredRuns(sameTaskFires(5))
	if got := strings.Count(out.message, longGoal); got != 1 {
		t.Fatalf("same-task goal should appear exactly once in a by-task merge, got %d", got)
	}
}

func TestFinalTriggerMessageSingleFirePrependsHeaderOnce(t *testing.T) {
	item := sameTaskFires(1)[0]
	msg := finalTriggerMessage(item)
	if got := strings.Count(msg, longGoal); got != 1 {
		t.Fatalf("single fire should carry the task goal exactly once, got %d", got)
	}
	if !strings.HasPrefix(msg, "[Task #72") {
		t.Fatalf("single fire should be prefixed with the task-context header: %q", msg)
	}
}

func TestTaskContextHeaderEmptyForIntervalFire(t *testing.T) {
	if h := taskContextHeader(0, "", ""); h != "" {
		t.Fatalf("interval/none trigger (no task) must produce no header, got %q", h)
	}
	// An interval fire's message must pass through untouched.
	item := triggeredRun{message: "interval trigger body"}
	if finalTriggerMessage(item) != "interval trigger body" {
		t.Fatalf("interval fire message must pass through unchanged")
	}
}

func TestTaskContextHeaderTruncatesLongGoal(t *testing.T) {
	huge := strings.Repeat("x", 5000)
	h := taskContextHeader(72, "d", huge)
	if len([]rune(h)) > 800 { // 200 desc + 500 goal + truncation marker/decoration, far below 5000
		t.Fatalf("header should be bounded even for a huge goal, got %d runes", len([]rune(h)))
	}
}
