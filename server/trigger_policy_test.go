package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTriggerPolicyReviewHTTP(t *testing.T) {
	g := newGateServer(t)
	key := fmt.Sprintf("policy_%d", time.Now().UnixNano())
	if _, err := g.m.pg.CreateAgent(key, "synthetic", ""); err != nil {
		t.Fatal(err)
	}
	defer g.m.pg.DeleteAgent(key)
	base := "/api/agents/" + key
	request := func(method, path, tag, body string, code int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+g.token)
		if tag != "" {
			req.Header.Set("If-Match", tag)
		}
		out := httptest.NewRecorder()
		g.s.Handler().ServeHTTP(out, req)
		if out.Code != code {
			t.Fatalf("%s: want %d got %d: %s", path, code, out.Code, out.Body.String())
		}
		if code != 200 || !strings.Contains(path, "trigger_policy=1") && tag == "" {
			return ""
		}
		var policy struct {
			Key      string `json:"key"`
			Revision string `json:"revision"`
		}
		if err := json.Unmarshal(out.Body.Bytes(), &policy); err != nil || policy.Revision == "" || policy.Key != key {
			t.Fatal("invalid policy receipt", err)
		}
		if tag := out.Header().Get("ETag"); tag != strconv.Quote(policy.Revision) {
			t.Fatal("mismatched version", tag)
		}
		if !strings.Contains(out.Header().Get("Cache-Control"), "no-store") {
			t.Fatal("cacheable policy")
		}
		return strconv.Quote(policy.Revision)
	}
	get := func() string { return request(http.MethodGet, base+"?trigger_policy=1", "", "", 200) }
	save := func(tag, body string, code int) string {
		return request(http.MethodPut, base+"/config", tag, body, code)
	}
	first := get()
	const fields = `{"trigger_run_mode":"parallel","trigger_merge_mode":"by_task","trigger_max_parallel":`
	valid := fields + "2}"
	save("", valid, 428)
	save("W/"+first, valid, 412)
	save(first+","+first, valid, 412)
	for _, bad := range []string{"-1", "null", "2147483648", "2.5", "0", "0,\"confirm_unlimited\":false", "1,\"max_turns\":99", "1,\"trigger_max_parallel\":2"} {
		save(first, fields+bad+"}", 400)
	}
	save(first, `{"trigger_max_parallel":1}`, 400)
	save(first, strings.Replace(valid, "by_task", "invalid", 1), 400)
	if get() != first {
		t.Fatal("invalid policy modified agent")
	}
	next := save(first, valid, 200)
	if next == first || next != get() {
		t.Fatal("save must return committed revision")
	}
	save(first, fields+`0,"confirm_unlimited":true}`, 412)
	unlimited := save(next, fields+`0,"confirm_unlimited":true}`, 200)
	if get() != unlimited {
		t.Fatal("explicit zero not stored")
	}
	for _, bad := range []string{`{"max_turns":-1}`, `{"max_turns":-0}`, `{"run_seconds":-1}`, `{"max_turns":null}`, `{"max_turns":1.5}`, `{"max_turns":9,"run_seconds":2147483648}`, `{"max_turns":9,"MAX_TURNS":0}`, `{"run_seconds":1,"run_seconds":0}`} {
		save("", bad, 400)
	}
	if get() != unlimited {
		t.Fatal("malformed run limits wrote part of a config")
	}
	save("", `{"max_turns":9,"run_seconds":0}`, 200)
	agent, err := g.m.pg.GetAgentByKey(key)
	if err != nil || agent == nil || agent.TriggerMaxParallel != 0 || agent.TriggerRunMode != "parallel" || agent.MaxTurns != 9 || agent.RunSecs != 0 {
		t.Fatal("ordinary config changed policy", err)
	}
}

func TestTriggerPolicyIntervalHTTP(t *testing.T) {
	g := newGateServer(t)
	key := fmt.Sprintf("interval_%d", time.Now().UnixNano())
	if _, err := g.m.pg.CreateAgent(key, "synthetic", ""); err != nil {
		t.Fatal(err)
	}
	defer g.m.pg.DeleteAgent(key)
	defer g.m.pg.DeleteTriggersForAgent(key)
	path := "/api/agents/" + key + "/triggers"
	bad := []string{`{"interval_sec":-1,"on_finding":true}`, `{"interval_sec":-0,"on_finding":true}`, `{"interval_sec":null,"on_finding":true}`, `{"interval_sec":0.2}`, `{"interval_sec":2147483648}`, `{"interval_sec":-2,"interval_sec":1}`}
	for _, body := range bad {
		if code, _ := g.do(t, http.MethodPost, path, body); code != 400 {
			t.Fatalf("create %s: %d", body, code)
		}
	}
	code, entry := g.do(t, http.MethodPost, path, `{"interval_sec":1,"tool_names":null}`)
	if code != 200 || entry["interval_sec"] != float64(1) {
		t.Fatalf("valid interval rejected: %d %+v", code, entry)
	}
	path = fmt.Sprintf("/api/triggers/%.0f", entry["id"])
	for _, body := range bad {
		if code, _ := g.do(t, http.MethodPatch, path, body); code != 400 {
			t.Fatalf("edit %s: %d", body, code)
		}
	}
}
