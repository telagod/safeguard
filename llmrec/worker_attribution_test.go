package llmrec

import (
	"context"
	"strconv"
	"testing"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/transcript"
	"github.com/google/uuid"
)

func TestTaskAgentWorkerPrecedence(t *testing.T) {
	r := &Recorder{}
	base := WithTaskAgent(t.Context(), "19", 72, "planner")
	conflict := transcript.WithSessionID(base, "exp19-worker-i1")
	for _, tc := range []struct {
		name            string
		ctx             context.Context
		session, worker string
	}{
		{"missing session", base, "", "planner"},
		{"missing role", transcript.WithSessionID(base, "exp72"), "exp72", "planner"},
		{"specific role", transcript.WithSessionID(base, "exp72-compactor"), "exp72-compactor", "compactor"},
		{"different exploration", conflict, "", "planner"},
		{"noncanonical exploration", transcript.WithSessionID(base, "exp072-worker"), "", "planner"},
		{"override", WithWorker(conflict, "judge"), "", "judge"},
		{"override before binding", WithTaskAgent(WithWorker(t.Context(), "judge"), "19", 72, "planner"), "", "judge"},
		{"default already set", WithDefaultWorker(conflict, "mainagent"), "", "mainagent"},
		{"binding without fallback", WithTaskBinding(conflict, "19", 72), "", ""},
	} {
		sid, task, worker, exp := r.attribution(tc.ctx)
		if sid != tc.session || task != "19" || worker != tc.worker || exp != 72 {
			t.Errorf("%s: got session=%q task=%q worker=%q exp=%d", tc.name, sid, task, worker, exp)
		}
	}
	standalone := transcript.WithSessionID(t.Context(), "exp0-btw-one")
	if sid, task, worker, exp := r.attribution(standalone); sid != "exp0-btw-one" || task != "" || worker != "btw" || exp != 0 {
		t.Fatal("standalone side question acquired task attribution or lost its role")
	}
	if _, task, worker, exp := r.attribution(WithTaskID(base, "20")); task != "20" || worker != "" || exp != 0 {
		t.Fatal("new task inherited the previous task's runtime role")
	}
}

func TestTaskAgentWorkerUsageAndReceipts(t *testing.T) {
	pg := withTraceDB(t)
	t.Setenv(ContextTelemetryEnv, "1")
	task, err := pg.CreateTask("worker attribution", "synthetic fixture", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.DeleteTask(task.ID) })
	owner := strconv.FormatInt(task.ID, 10)
	for _, stream := range []bool{false, true} {
		profile := "runtime-" + uuid.NewString()
		t.Cleanup(func() {
			_, _ = pg.Exec(`DELETE FROM llm_records WHERE profile_name=$1`, profile)
			_, _ = pg.Exec(`DELETE FROM llm_usage WHERE profile_name=$1`, profile)
			_, _ = pg.Exec(`DELETE FROM llm_context WHERE profile=$1`, profile)
		})
		var spent, stored []llm.Usage
		ctx := WithRunUsage(t.Context(), owner, func(u llm.Usage) { spent = append(spent, u) }, func(u llm.Usage) { stored = append(stored, u) })
		ctx = WithTaskAgent(ctx, owner, task.ExplorationID, "worker")
		r := Wrap(meteredStreamProvider{}, pg, "fixture", profile, "", "", nil)
		if stream {
			ctx = transcript.WithSessionID(ctx, "exp"+strconv.FormatInt(task.ExplorationID+1, 10)+"-btw-stale")
			for _, err := range r.Stream(ctx, llm.CompletionRequest{}) {
				if err != nil {
					t.Fatal(err)
				}
			}
		} else if _, _, _, err := r.Complete(ctx, llm.CompletionRequest{}); err != nil {
			t.Fatal(err)
		}
		if len(spent) != 1 || len(stored) != 1 || spent[0] != stored[0] {
			t.Fatalf("stream=%v missing or duplicate receipt: %v %v", stream, spent, stored)
		}
		var matched bool
		if err := pg.QueryRow(`SELECT
			(SELECT count(*) FROM llm_records WHERE profile_name=$1 AND task_id=$2 AND worker='worker' AND session_id='')=1
			AND (SELECT count(*) FROM llm_usage WHERE profile_name=$1 AND task_id=$2 AND worker='worker' AND exploration_id=$3)=1
			AND (SELECT count(*) FROM llm_context WHERE profile=$1 AND task_id=$2 AND worker='worker')=1`,
			profile, owner, task.ExplorationID).Scan(&matched); err != nil || !matched {
			t.Fatalf("stream=%v inconsistent task or worker labels: %v", stream, err)
		}
	}
}
