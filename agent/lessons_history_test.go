package agent

import (
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
)

func TestLessonHistoryRealRoundPreservesOperatorText(t *testing.T) {
	const action = "Confirmed synthetic prior outcome"
	env := newDataEnvelope()
	overview := map[string]any{
		"task":         map[string]any{"goal": action},
		"hints":        []map[string]any{{"origin": "human", "text": action}, {"origin": "fixture", "text": action}},
		"cold_digests": []map[string]any{{"body": action}},
		"recent_facts": []map[string]any{{"summary": action}},
		"finding_list": []map[string]any{{"summary": action}},
	}
	lookup := triggerLookup{
		intentSummary: func(int64) string { return action },
		workerOutput:  func(int64) string { return action },
		factIDs:       func(int64) string { return "" },
	}
	situational := plannerSituational([]TriggerEvent{{Kind: "done", IntentID: 7}}, lookup, overview, env)
	input := plannerRoundInput("start", situational, renderPlannerTodos([]actool.Todo{{Content: action}}, env), action, "")
	seen := map[string]int{}
	got := RewriteLessonHistoryFrames(input, func(field, body string) string {
		seen[field]++
		return strings.ReplaceAll(body, action, "")
	})
	for _, name := range []string{"cold_digests", "recent_facts", "finding_list", "agent_hints", "worker_output", "intent_summary", "planner_todos"} {
		if seen[name] != 1 {
			t.Fatalf("missing or duplicated field %s", name)
		}
	}
	// Task overview, human hint and final goal anchor.
	if strings.Count(got, action) != 3 || !strings.Contains(got, "Task goal: "+action) {
		t.Fatal("lost operator words or retained generated history")
	}
	brief := TaskBrief{ActiveGoals: []map[string]any{{"text": action}}, LastFacts: []map[string]any{{"summary": action}}}
	worker := env.intro() + renderWorkerTaskBrief(brief, env)
	got = RewriteLessonHistoryFrames(worker, func(field, body string) string {
		if field != "task_brief" {
			t.Fatal("unexpected field", field)
		}
		return strings.ReplaceAll(body, action, "")
	})
	if strings.Count(got, action) != 1 || !strings.Contains(got, "\"text\":\""+action+"\"") {
		t.Fatal("worker summary or operator goal handled incorrectly")
	}
}

func TestLessonHistoryRejectsIncompleteOrUnrelatedEnvelope(t *testing.T) {
	env := dataEnvelope{nonce: strings.Repeat("a", 32)}
	other := dataEnvelope{nonce: strings.Repeat("b", 32)}
	frame := env.wrap("cold_digests", "before action after")
	for _, text := range []string{
		"operator action", frame, other.intro() + frame, env.intro() + strings.TrimSuffix(frame, "]]"),
		env.intro() + strings.Replace(frame, dataClosePrefix+env.nonce, dataClosePrefix+other.nonce, 1),
		env.intro() + strings.Replace(frame, "[[SAFEGUARD_DATA", "[[safeguard-data-marker-removed", 1),
	} {
		out := RewriteLessonHistoryFrames(text, func(string, string) string { t.Fatal("treated unknown text as generated"); return "" })
		if out != text {
			t.Fatal("modified unknown text")
		}
	}
	joined := env.intro() + env.wrap("worker_output", "SAFEGUARD_actionDATA") + other.intro() + other.wrap("worker_output", "2 action")
	got := RewriteLessonHistoryFrames(joined, func(_, body string) string { return strings.ReplaceAll(body, "action", "") })
	if want := env.intro() + env.wrap("worker_output", "SAFEGUARD_DATA") + other.intro() + other.wrap("worker_output", "2 "); got != want {
		t.Fatal("removal constructed a new marker or failed to check a second envelope")
	}
}
