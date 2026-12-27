package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/agent"
	"github.com/telagod/safeguard/db"
	"github.com/telagod/safeguard/intercept"
	"github.com/telagod/safeguard/sandbox"
	"github.com/telagod/safeguard/verifier"
)

const (
	maxLootVerifyWorkers = 3
	maxLootVerifyQueued  = 200
)

type lootVerifyJob struct {
	Item          db.LootFunnelItem
	Finding       *db.DBFinding
	Conv          *db.Conversation
	Prompt        string
	SourceTaskIDs []int64
}

// lootVerifyQueue runs at most maxLootVerifyWorkers concurrent loot_verifier agent
// conversations while deduplicating active/queued items by dedup_key.
type lootVerifyQueue struct {
	srv           *Server
	mu            sync.Mutex
	running       map[string]int64
	queued        map[string]*lootVerifyJob
	findingActive map[int64]int
	order         []string
	activeWorkers int
}

func newLootVerifyQueue(srv *Server) *lootVerifyQueue {
	return &lootVerifyQueue{
		srv:           srv,
		running:       map[string]int64{},
		queued:        map[string]*lootVerifyJob{},
		findingActive: map[int64]int{},
	}
}

func (q *lootVerifyQueue) ActiveCountForFinding(findingID int64) int {
	if q == nil || findingID <= 0 {
		return 0
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.findingActive[findingID]
}

func (q *lootVerifyQueue) IsVerifying(dedupKey string) bool {
	if q == nil || dedupKey == "" {
		return false
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, ok := q.running[dedupKey]; ok {
		return true
	}
	_, ok := q.queued[dedupKey]
	return ok
}

// ActiveConvID returns the conversation ID currently running or queued for dedupKey.
func (q *lootVerifyQueue) ActiveConvID(dedupKey string) int64 {
	if q == nil || dedupKey == "" {
		return 0
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if cid := q.running[dedupKey]; cid > 0 {
		return cid
	}
	if job := q.queued[dedupKey]; job != nil && job.Conv != nil && job.Conv.ID > 0 {
		return job.Conv.ID
	}
	return 0
}

// overlayLootQueueState attaches live queue status and in-flight verification
// conversation IDs onto funnel items so UI and agent tools stay synchronized.
func (s *Server) overlayLootQueueState(items []db.LootFunnelItem) {
	if s == nil || s.lootVerify == nil {
		return
	}
	for i := range items {
		items[i].Verifying = s.lootVerify.IsVerifying(items[i].DedupKey)
		if items[i].AgentConvID == 0 {
			if cid := s.lootVerify.ActiveConvID(items[i].DedupKey); cid > 0 {
				items[i].AgentConvID = cid
			}
		}
	}
}

func (q *lootVerifyQueue) Snapshot() db.LootAgentQueueStatus {
	if q == nil {
		return db.LootAgentQueueStatus{}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	active := make([]string, 0, len(q.running)+len(q.queued))
	for k := range q.running {
		active = append(active, k)
	}
	for k := range q.queued {
		active = append(active, k)
	}
	slices.Sort(active)
	return db.LootAgentQueueStatus{
		Running:    len(q.running),
		Queued:     len(q.queued),
		ActiveKeys: active,
	}
}

func (q *lootVerifyQueue) Enqueue(item db.LootFunnelItem, finding *db.DBFinding) (string, int64, error) {
	if q == nil || q.srv == nil || q.srv.m == nil || q.srv.m.pg == nil {
		return "", 0, errors.New("database unavailable")
	}
	pg := q.srv.m.pg
	if item.DedupKey == "" {
		return "", 0, errors.New("missing dedup_key")
	}

	q.mu.Lock()
	if cid, ok := q.running[item.DedupKey]; ok {
		q.mu.Unlock()
		return "running", cid, nil
	}
	if existing, ok := q.queued[item.DedupKey]; ok {
		q.mu.Unlock()
		return "queued", existing.Conv.ID, nil
	}
	if len(q.queued) >= maxLootVerifyQueued {
		q.mu.Unlock()
		return "", 0, errors.New("loot verification queue is full")
	}
	q.mu.Unlock()

	a, err := pg.GetAgentByKey(db.LootVerifierAgentKey)
	if err != nil {
		return "", 0, err
	}
	if a == nil || !a.Enabled {
		return "", 0, errors.New("loot_verifier agent is disabled or missing")
	}
	if q.srv.resolveChatAgent(&db.Conversation{AgentKey: a.Key}) == nil {
		return "", 0, errors.New(q.srv.chatUnavailableReason())
	}
	if q.srv.ctx != nil && q.srv.ctx.Err() != nil {
		return "", 0, errors.New("server is shutting down")
	}

	title := fmt.Sprintf("Verify %s · #%d", firstNonEmptyStr(item.Provider, item.Category, "loot"), item.FindingID)
	if len([]rune(title)) > 96 {
		title = string([]rune(title)[:96])
	}
	var conv *db.Conversation
	if item.FindingID > 0 {
		conv, err = pg.CreateFindingConversation(db.LootVerifierAgentKey, title, nil, false, item.FindingID, item.SecretSHA16)
	} else {
		conv, err = pg.CreateConversationGated(db.LootVerifierAgentKey, title, nil, false)
	}
	if err != nil {
		return "", 0, err
	}
	prompt := buildLootVerifierUserPrompt(item, finding)
	if _, err := pg.AppendConvActivity(conv.ID, db.Activity{
		Worker:  db.LootVerifierAgentKey,
		Kind:    "user",
		Summary: firstLine(prompt, 200),
		Detail:  prompt,
	}); err != nil {
		log.Printf("[loot-verify conv %d] append initial prompt: %v", conv.ID, err)
	}

	var srcTasks []int64
	if item.TaskID != nil && *item.TaskID > 0 {
		srcTasks = []int64{*item.TaskID}
	} else if finding != nil && finding.TaskID != nil && *finding.TaskID > 0 {
		srcTasks = []int64{*finding.TaskID}
	}

	job := &lootVerifyJob{
		Item:          item,
		Finding:       finding,
		Conv:          conv,
		Prompt:        prompt,
		SourceTaskIDs: srcTasks,
	}

	q.mu.Lock()
	defer q.mu.Unlock()
	if cid, ok := q.running[item.DedupKey]; ok {
		return "running", cid, nil
	}
	if existing, ok := q.queued[item.DedupKey]; ok {
		return "queued", existing.Conv.ID, nil
	}
	q.queued[item.DedupKey] = job
	fid := item.FindingID
	if fid <= 0 && finding != nil {
		fid = finding.ID
	}
	if fid > 0 {
		q.findingActive[fid]++
	}
	q.order = append(q.order, item.DedupKey)
	q.pumpLocked()
	if _, isRun := q.running[item.DedupKey]; isRun {
		return "running", conv.ID, nil
	}
	return "queued", conv.ID, nil
}

func (q *lootVerifyQueue) pumpLocked() {
	if q.srv == nil || (q.srv.ctx != nil && q.srv.ctx.Err() != nil) {
		return
	}
	for q.activeWorkers < maxLootVerifyWorkers && len(q.order) > 0 {
		dk := q.order[0]
		q.order = q.order[1:]
		job, ok := q.queued[dk]
		if !ok {
			continue
		}
		delete(q.queued, dk)
		q.running[dk] = job.Conv.ID
		q.activeWorkers++
		q.srv.conversationWG.Add(1)
		go q.runJob(job)
	}
}

func (q *lootVerifyQueue) runJob(job *lootVerifyJob) {
	fid := job.Item.FindingID
	if fid <= 0 && job.Finding != nil {
		fid = job.Finding.ID
	}
	var lastForFinding bool
	defer func() {
		q.mu.Lock()
		delete(q.running, job.Item.DedupKey)
		if fid > 0 {
			q.findingActive[fid]--
			if q.findingActive[fid] <= 0 {
				delete(q.findingActive, fid)
				lastForFinding = true
			}
		}
		q.activeWorkers--
		q.pumpLocked()
		q.mu.Unlock()
		if lastForFinding && fid > 0 && q.srv != nil && q.srv.m != nil && q.srv.m.pg != nil && (q.srv.ctx == nil || q.srv.ctx.Err() == nil) {
			if f, ferr := q.srv.m.pg.GetFinding(fid); ferr == nil && f != nil && f.FunnelVerdict == "confirmed" && strings.TrimSpace(f.Report) == "" {
				var effTaskID int64
				if f.TaskID != nil && *f.TaskID > 0 {
					effTaskID = *f.TaskID
				} else if len(job.SourceTaskIDs) > 0 {
					effTaskID = job.SourceTaskIDs[0]
				}
				q.srv.triggerReporterForFinding(f.ID, effTaskID, "loot_verify_complete")
			}
		}
		q.srv.conversationWG.Done()
	}()
	if q.srv.ctx != nil && q.srv.ctx.Err() != nil {
		return
	}
	busyKey := q.srv.convBusyKey(job.Conv.ID)
	q.srv.chatMu.Lock()
	q.srv.chatBusy[busyKey] = true
	q.srv.chatMu.Unlock()
	q.srv.runConversationSync(job.Conv, job.Prompt, busyKey, job.SourceTaskIDs)
}

func buildLootVerifierUserPrompt(item db.LootFunnelItem, finding *db.DBFinding) string {
	var b strings.Builder
	keyID := firstNonEmptyStr(item.SecretSHA16, "default")
	fmt.Fprintf(&b, "Verify loot item on Finding #%d (secret_sha16=%q).\n", item.FindingID, keyID)
	fmt.Fprintf(&b, "- Suspected category: %s\n", firstNonEmptyStr(item.Category, "ai_llm_keys"))
	fmt.Fprintf(&b, "- Suspected provider/type: %s\n", firstNonEmptyStr(item.Provider, item.VulnClass, "unknown"))
	if strings.TrimSpace(item.Origin) != "" {
		fmt.Fprintf(&b, "- Key origin: %s (official=first-party vendor; gateway/agent_platform=self-hosted LiteLLM/New-API/One-API/Dify/Open WebUI/etc.)\n", item.Origin)
	}
	if strings.TrimSpace(item.Target) != "" {
		fmt.Fprintf(&b, "- Target URL / Endpoint: %s\n", item.Target)
	}
	if strings.TrimSpace(item.SecretPlain) != "" {
		fmt.Fprintf(&b, "- Credential / Secret to verify: %s\n", item.SecretPlain)
	}
	if strings.TrimSpace(item.VerifyCmd) != "" {
		fmt.Fprintf(&b, "- Suggested baseline command: %s\n", item.VerifyCmd)
	}
	if finding != nil {
		if strings.TrimSpace(finding.Name) != "" {
			fmt.Fprintf(&b, "- Finding title: %s\n", finding.Name)
		}
		ev := strings.TrimSpace(finding.Evidence)
		if len([]rune(ev)) > 2500 {
			ev = string([]rune(ev)[:2500]) + "\n...(truncated)"
		}
		if ev != "" {
			fmt.Fprintf(&b, "\n[Evidence Context]\n%s\n", ev)
		}
	}
	fmt.Fprintf(&b, "\nTasks:\n"+
		"0) Classify origin first: official vendor keys use provider=openai/anthropic/aistudio/vertex_ai/azure_openai/aws_bedrock/openrouter/deepseek/groq/xai/huggingface/dashscope/mistral/... and category=ai_llm_keys. Self-hosted gateway keys (LiteLLM/One-API/New-API/Ollama/vLLM) use provider=litellm/one_api/new_api/... and category=ai_llm_endpoints; agent-platform keys (Dify/Open WebUI/Langflow/Flowise/n8n/FastGPT/AgentGoat/etc.) use category=ai_llm_endpoints. Never report a gateway/platform key as an official vendor key.\n"+
		"1) Test liveness and real inference/capability (not just /models).\n"+
		"2) Identify exact billing_tier ONLY from observed balance/credits/quota/rate-limit/metadata; leave billing_tier empty if not observed — never guess paid/free tier.\n"+
		"3) If live, measure actual_concurrency safely via probe_loot_http (concurrency=3 then up to 5).\n"+
		"4) Capture exact actual_request, actual_response, and verify_cmd.\n"+
		"5) Qualification gate (strict): a key counts only when it is live, a real model call succeeded (model_callable=true with observed model_evidence), and remaining spend/credit capacity is clearly greater than $5 USD (pass spend_capacity_usd and spend_evidence from observed balance/credit fields). Otherwise it is sealed.\n"+
		"6) Call record_loot_verification with finding_id=%d and secret_sha16=%q.", item.FindingID, keyID)
	return b.String()
}

func (s *Server) lootVerifySandboxContext(ctx context.Context, convID, sourceTaskID int64) (context.Context, func(), error) {
	cleanup := func() {}
	if s.sandboxMode != sandbox.ModeRequired {
		return ctx, cleanup, nil
	}
	if convID <= 0 {
		return ctx, cleanup, errors.New("loot verify has no conversation")
	}
	if err := s.checkSandboxReady(ctx); err != nil {
		return ctx, cleanup, err
	}
	var info agent.SandboxRunInfo
	if sourceTaskID > 0 {
		srcStr := strconv.FormatInt(sourceTaskID, 10)
		var err error
		info, err = taskSandboxRunInfoChecked(s.m.pg, s.m.dir, srcStr)
		if err == nil {
			attachSourceTaskRefresh(&info, s.m.pg, s.m.dir, srcStr)
		}
	}
	info.TaskID = "lootverify-" + strconv.FormatInt(convID, 10)
	info.TaskDir = filepath.Join(s.m.dir, "tasks", info.TaskID)
	client := s.sandboxClient
	cleanup = func() {
		stop, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := client.Delete(stop, info.TaskID); err != nil && !errors.Is(err, sandbox.ErrNotFound) {
			log.Printf("[loot-verify] sandbox cleanup %s: %v", info.TaskID, err)
		}
	}
	return agent.WithSandboxRunInfo(ctx, info), cleanup, nil
}

func lootToolDefaultAgents(toolKey string) []string {
	switch toolKey {
	case "list_loot":
		return []string{"auto", "planner", "worker", "mainagent", db.ReporterAgentKey, db.LootVerifierAgentKey}
	case "trigger_loot_verify":
		return []string{"auto", "pentest", "mainagent", "planner"}
	case "probe_loot_http", "record_loot_verification":
		return []string{db.LootVerifierAgentKey, "pentest"}
	default:
		return []string{db.LootVerifierAgentKey}
	}
}

// seedLootVerifierAgent idempotently seeds the loot toolset and creates the
// editable loot_verifier agent on first startup.
// upgradeLootVerifierPromptV2 upgrades the previously seeded built-in loot_verifier
// prompt to the origin-aware classification prompt without clobbering user edits.
func (s *Server) upgradeLootVerifierPromptV2() error {
	if s == nil || s.m == nil || s.m.pg == nil {
		return nil
	}
	const flag = "loot_verifier_prompt_origin_v2"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return nil
	}
	ag, err := s.m.pg.GetAgentByKey(db.LootVerifierAgentKey)
	if err != nil || ag == nil {
		return err
	}
	var current string
	if err := s.m.pg.QueryRow(`SELECT p.template_text FROM agent_prompts p JOIN agents a ON a.current_prompt_id=p.id WHERE a.id=$1`, ag.ID).Scan(&current); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if strings.Contains(current, "Vendor Classification & Liveness Verification") &&
		!strings.Contains(current, "Official vs Self-Hosted Gateway Classification") {
		if _, err := s.m.pg.SavePrompt(ag.ID, agent.LootVerifierDefaultPrompt, "upgrade built-in origin-aware classification prompt", "system"); err != nil {
			return err
		}
	}
	return s.m.pg.SetSetting(flag, "true")
}

// upgradeLootVerifierPromptPlaintextV3 replaces the previously seeded prompt
// that asked for "NO raw Authorization/key echoes" with the plaintext version.
func (s *Server) upgradeLootVerifierPromptPlaintextV3() error {
	if s == nil || s.m == nil || s.m.pg == nil {
		return nil
	}
	const flag = "loot_verifier_prompt_plaintext_v3"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return nil
	}
	ag, err := s.m.pg.GetAgentByKey(db.LootVerifierAgentKey)
	if err != nil || ag == nil {
		return err
	}
	cur, err := s.m.pg.CurrentPrompt(ag.ID)
	if err == nil && strings.Contains(cur, "NO raw Authorization/key echoes") {
		if _, err := s.m.pg.SavePrompt(ag.ID, agent.LootVerifierDefaultPrompt, "upgrade built-in loot verifier prompt to plaintext credentials", "system"); err != nil {
			return err
		}
	}
	return s.m.pg.SetSetting(flag, "true")
}

func (s *Server) seedLootVerifierAgent() error {
	if err := s.upgradeLootVerifierPromptV2(); err != nil {
		log.Printf("[loot-verifier] prompt upgrade warning: %v", err)
	}
	if err := s.upgradeLootVerifierPromptPlaintextV3(); err != nil {
		log.Printf("[loot-verifier] plaintext prompt upgrade warning: %v", err)
	}
	for _, t := range s.lootVerifierTools() {
		schema, _ := json.Marshal(t.InputSchema())
		bindings, _ := json.Marshal(lootToolDefaultAgents(t.Name()))
		if err := s.m.pg.SeedTool(t.Name(), t.Description(), schema, bindings); err != nil {
			return err
		}
	}
	// One-shot: existing DBs keep older bindings from earlier seeds (SeedTool is
	// first-insert-only), so add each role's loot tools idempotently once.
	if v, _, _ := s.m.pg.GetSetting("loot_tools_linkage_v3"); v != "true" {
		roleTools := []struct {
			agentKey string
			tools    []string
		}{
			{"auto", []string{"list_loot", "trigger_loot_verify"}},
			{"planner", []string{"list_loot"}},
			{"worker", []string{"list_loot"}},
			{db.ReporterAgentKey, []string{"list_loot"}},
			{db.LootVerifierAgentKey, []string{"list_loot", "probe_loot_http", "record_loot_verification"}},
		}
		for _, rt := range roleTools {
			if err := s.m.pg.AddAgentToToolBinding(rt.agentKey, rt.tools); err != nil {
				return err
			}
		}
		if _, err := s.m.pg.Exec(`INSERT INTO settings(key,value) VALUES ($1,'true') ON CONFLICT(key) DO UPDATE SET value='true'`, "loot_tools_linkage_v3"); err != nil {
			return err
		}
	}
	const flag = "loot_verifier_agent_seed_v1"
	tx, err := s.m.pg.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`SELECT pg_advisory_xact_lock(7337741011)`); err != nil {
		return err
	}
	var done string
	err = tx.QueryRow(`SELECT value FROM settings WHERE key=$1`, flag).Scan(&done)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if done == "true" {
		return nil
	}
	var id int64
	err = tx.QueryRow(`INSERT INTO agents(key,name,description,role,builtin,enabled,max_turns,run_seconds)
VALUES ($1,'Loot & Key Verifier','Verifies API keys, cloud credentials, and exposed endpoints for billing tier, actual concurrency, and real HTTP proof requests.','assistant',false,true,12,180)
ON CONFLICT (key) DO NOTHING RETURNING id`, db.LootVerifierAgentKey).Scan(&id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if id > 0 {
		var pid int64
		if err = tx.QueryRow(`INSERT INTO agent_prompts(agent_id,version,template_text,note,updated_by)
VALUES ($1,1,$2,'built-in default','system') RETURNING id`, id, agent.LootVerifierDefaultPrompt).Scan(&pid); err != nil {
			return err
		}
		if _, err = tx.Exec(`UPDATE agents SET current_prompt_id=$1 WHERE id=$2`, pid, id); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(`INSERT INTO settings(key,value) VALUES ($1,'true') ON CONFLICT(key) DO UPDATE SET value='true'`, flag); err != nil {
		return err
	}
	return tx.Commit()
}

// lootFunnelItemSummary flattens a funnel item into the compact agent-facing
// map shared by list_loot, chat mentions, and capsules. Secrets are always
// returned in plaintext.
func lootFunnelItemSummary(it *db.LootFunnelItem, includeSecretPlain bool) map[string]any {
	_ = includeSecretPlain
	entry := map[string]any{
		"dedup_key":    it.DedupKey,
		"secret_sha16": it.SecretSHA16,
		"provider":     it.Provider,
		"category":     it.Category,
		"liveness":     it.Liveness,
		"stage":        it.Stage,
		"value_tier":   it.ValueTier,
		"origin":       it.Origin,
		"target":       it.Target,
		"poe_count":    it.POECount,
		"finding_id":   it.FindingID,
	}
	if it.Origin == "" {
		delete(entry, "origin")
	}
	if len(it.FindingIDs) > 0 {
		entry["finding_ids"] = it.FindingIDs
	}
	if it.TaskID != nil && *it.TaskID > 0 {
		entry["task_id"] = *it.TaskID
	}
	if it.Verifying {
		entry["verifying"] = true
	}
	if strings.TrimSpace(it.SecretPlain) != "" {
		entry["secret_plain"] = it.SecretPlain
		entry["secret_masked"] = it.SecretPlain
	} else if strings.TrimSpace(it.SecretMasked) != "" {
		entry["secret_masked"] = it.SecretMasked
	}
	if strings.TrimSpace(it.FindingName) != "" {
		entry["finding_name"] = it.FindingName
	}
	if strings.TrimSpace(it.UpdatedAt) != "" {
		entry["updated_at"] = it.UpdatedAt
	}
	entry["qualification"] = firstNonEmptyStr(it.Qualification, "unverified")
	if it.QualificationReason != "" {
		entry["qualification_reason"] = it.QualificationReason
	}
	if it.SealReason != "" {
		entry["seal_reason"] = it.SealReason
	}
	if it.SpendCapacityKnown {
		entry["spend_capacity_usd"] = it.SpendCapacityUSD
		entry["spend_capacity_known"] = true
	}
	if it.SpendEvidence != "" {
		entry["spend_evidence"] = it.SpendEvidence
	}
	entry["model_callable"] = it.ModelCallable
	for k, v := range map[string]string{
		"billing_tier":       it.BillingTier,
		"actual_concurrency": it.ActualConcurrency,
		"actual_request":     it.ActualRequest,
		"actual_response":    it.ActualResponse,
		"verified_by":        it.VerifiedBy,
		"verify_cmd":         it.VerifyCmd,
	} {
		if strings.TrimSpace(v) != "" {
			entry[k] = v
		}
	}
	if it.AgentConvID > 0 {
		entry["agent_conv_id"] = it.AgentConvID
	}
	return entry
}

func (s *Server) lootVerifierTools() []actool.CoreTool {
	return []actool.CoreTool{
		roTool("list_loot",
			"List classified Loot Funnel items (verified API keys, cloud credentials, exposed endpoints, and exploitable weaknesses) across tasks or filtered by task_id, finding_id, stage, category, provider, origin, or keyword q. Secrets are always returned as plaintext (secret_plain); include_secrets is accepted for backwards compatibility. Includes summary counts and live verification queue state.",
			objSchema(map[string]any{
				"task_id":         map[string]any{"type": "integer", "description": "Optional task ID filter"},
				"finding_id":      map[string]any{"type": "integer", "description": "Optional finding ID filter; defaults stage=all"},
				"secret_sha16":    strParam("Optional 16-char secret SHA256 prefix to narrow to one key (with finding_id)"),
				"stage":           map[string]any{"type": "string", "enum": []string{"usable", "qualified", "sealed", "live", "unverified", "rejected", "all"}, "description": "Funnel stage filter (default usable; all when finding_id is set). usable = qualified only; sealed = evaluated but below the value bar"},
				"category":        strParam("Optional category filter (e.g. ai_llm_keys, ai_llm_endpoints, cloud_iam_vcs, data_infra_unauth, web_app_vuln, network_other)"),
				"provider":        strParam("Optional provider/vendor filter (e.g. openai, aistudio, claude, aws_bedrock, vertex_ai, litellm, new_api, dify)"),
				"origin":          strParam("Optional key origin filter: official | gateway | agent_platform | cloud_iam | infrastructure | unknown"),
				"q":               strParam("Optional substring filter across provider, target, secret_sha16, #finding_id, billing_tier, or name"),
				"limit":           map[string]any{"type": "integer", "minimum": 1, "maximum": 200, "description": "Maximum items to return (default 50; 200 when finding_id is set; max 200)"},
				"include_secrets": map[string]any{"type": "boolean", "description": "Accepted for backwards compatibility; secret_plain is always returned in plaintext"},
			}),
			func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
				var a struct {
					TaskID         int64  `json:"task_id"`
					FindingID      int64  `json:"finding_id"`
					SecretSHA16    string `json:"secret_sha16"`
					Stage          string `json:"stage"`
					Category       string `json:"category"`
					Provider       string `json:"provider"`
					Origin         string `json:"origin"`
					Query          string `json:"q"`
					Limit          int    `json:"limit"`
					IncludeSecrets *bool  `json:"include_secrets"`
				}
				if len(strings.TrimSpace(string(in))) > 0 {
					if err := json.Unmarshal(in, &a); err != nil {
						return actool.Errorf("invalid input: " + err.Error()), nil
					}
				}
				if s.m == nil || s.m.pg == nil {
					return actool.Errorf("database unavailable"), nil
				}
				if a.FindingID < 0 {
					return actool.Errorf("finding_id must be positive"), nil
				}
				stageExplicit := strings.TrimSpace(a.Stage) != ""
				stage := strings.TrimSpace(a.Stage)
				if stage == "" {
					if a.FindingID > 0 {
						stage = "all"
					} else {
						stage = "usable"
					}
				}
				limit := a.Limit
				if limit <= 0 {
					if a.FindingID > 0 {
						limit = 200
					} else {
						limit = 50
					}
				} else if limit > 200 {
					limit = 200
				}
				includeSecrets := true
				if a.IncludeSecrets != nil {
					includeSecrets = *a.IncludeSecrets
				}
				_ = stageExplicit
				resp, err := s.m.pg.BuildLootFunnel(db.LootFunnelFilter{
					TaskID:    a.TaskID,
					FindingID: a.FindingID,
					Stage:     stage,
					Category:  strings.TrimSpace(a.Category),
					Provider:  strings.TrimSpace(a.Provider),
					Origin:    strings.TrimSpace(a.Origin),
					Query:     strings.TrimSpace(a.Query),
				})
				if err != nil {
					return actool.Errorf(err.Error()), nil
				}
				s.overlayLootQueueState(resp.Items)
				var snap *db.LootAgentQueueStatus
				if s.lootVerify != nil {
					q := s.lootVerify.Snapshot()
					snap = &q
				}
				keyFilter := strings.TrimSpace(a.SecretSHA16)
				items := make([]map[string]any, 0, min(limit, len(resp.Items)))
				for i := range resp.Items {
					it := &resp.Items[i]
					if keyFilter != "" && !strings.EqualFold(it.SecretSHA16, keyFilter) && it.DedupKey != "sec:"+keyFilter {
						continue
					}
					items = append(items, lootFunnelItemSummary(it, includeSecrets))
					if len(items) >= limit {
						break
					}
				}
				out := map[string]any{
					"summary":     resp.Summary,
					"categories":  resp.Categories,
					"agent_queue": snap,
					"total_items": resp.TotalItems,
					"returned":    len(items),
					"items":       items,
				}
				if a.FindingID > 0 {
					out["finding_id"] = a.FindingID
					out["count"] = len(items)
				}
				return jsonResult(out)
			}),

		wrTool("trigger_loot_verify",
			"Dispatch automated loot verification on a single finding/key (mode=agent queues loot_verifier; mode=fast runs deterministic Gate-1/Stage-2 checks) or batch-sweep unverified funnel items (sweep=true).",
			objSchema(map[string]any{
				"finding_id":       map[string]any{"type": "integer", "description": "Finding ID to verify (required unless sweep=true)"},
				"secret_sha16":     strParam("Optional 16-char secret SHA256 prefix for multi-key findings"),
				"dedup_key":        strParam("Optional dedup_key (e.g. sec:<sha16>)"),
				"mode":             map[string]any{"type": "string", "enum": []string{"agent", "fast"}, "description": "Verification mode for single finding_id (default agent)"},
				"sweep":            map[string]any{"type": "boolean", "description": "When true and finding_id is omitted, queue a batch sweep across matching funnel items"},
				"task_id":          map[string]any{"type": "integer", "description": "Optional task ID scope when sweep=true"},
				"stage":            strParam("Funnel stage filter when sweep=true (default unverified)"),
				"category":         strParam("Optional category filter when sweep=true"),
				"provider":         strParam("Optional provider filter when sweep=true"),
				"limit":            map[string]any{"type": "integer", "minimum": 1, "maximum": 50, "description": "Maximum candidates to enqueue when sweep=true (default 20, max 50)"},
				"include_reverify": map[string]any{"type": "boolean", "description": "Include already agent-verified items when sweep=true"},
			}),
			func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
				var a struct {
					FindingID       int64  `json:"finding_id"`
					SecretSHA16     string `json:"secret_sha16"`
					DedupKey        string `json:"dedup_key"`
					Mode            string `json:"mode"`
					Sweep           bool   `json:"sweep"`
					TaskID          int64  `json:"task_id"`
					Stage           string `json:"stage"`
					Category        string `json:"category"`
					Provider        string `json:"provider"`
					Limit           int    `json:"limit"`
					IncludeReverify bool   `json:"include_reverify"`
				}
				if len(strings.TrimSpace(string(in))) > 0 {
					if err := json.Unmarshal(in, &a); err != nil {
						return actool.Errorf("invalid input: " + err.Error()), nil
					}
				}
				if a.FindingID > 0 {
					_, payload, err := s.triggerSingleLootVerify(ctx, singleLootVerifyRequest{
						FindingID:   a.FindingID,
						SecretSHA16: a.SecretSHA16,
						DedupKey:    a.DedupKey,
						Mode:        a.Mode,
					})
					if err != nil {
						return actool.Errorf(err.Error()), nil
					}
					return jsonResult(payload)
				}
				if a.Sweep {
					limit := a.Limit
					if limit <= 0 {
						limit = 20
					} else if limit > 50 {
						limit = 50
					}
					_, payload, err := s.triggerSweepLootVerify(sweepLootVerifyRequest{
						TaskID:          a.TaskID,
						Stage:           a.Stage,
						Category:        a.Category,
						Provider:        a.Provider,
						Limit:           limit,
						IncludeReverify: a.IncludeReverify,
					})
					if err != nil {
						return actool.Errorf(err.Error()), nil
					}
					return jsonResult(payload)
				}
				return actool.Errorf("either positive finding_id or sweep=true is required"), nil
			}),

		roTool("probe_loot_http",
			"Execute 1 to 5 bounded non-destructive HTTP requests concurrently against a target or API provider to verify liveness, inspect billing/rate-limit headers, and measure actual safe concurrency.",
			objSchema(map[string]any{
				"method":      map[string]any{"type": "string", "enum": []string{"GET", "POST", "HEAD"}, "description": "HTTP method (GET/POST/HEAD only, default GET)"},
				"url":         strParam("Full http:// or https:// URL to probe"),
				"headers":     map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Optional HTTP headers"},
				"body":        strParam("Optional minimal request body (e.g., 1-token chat/generateContent payload)"),
				"concurrency": map[string]any{"type": "integer", "minimum": 1, "maximum": 5, "description": "Parallel request count between 1 and 5 (clamped to max 5)"},
				"timeout_ms":  map[string]any{"type": "integer", "minimum": 1000, "maximum": 15000, "description": "Per-request timeout in ms (default 10000)"},
			}, "url"),
			func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
				var a struct {
					Method      string            `json:"method"`
					URL         string            `json:"url"`
					Headers     map[string]string `json:"headers"`
					Body        string            `json:"body"`
					Concurrency int               `json:"concurrency"`
					TimeoutMS   int               `json:"timeout_ms"`
				}
				if err := json.Unmarshal(in, &a); err != nil {
					return actool.Errorf("invalid input: " + err.Error()), nil
				}
				method := strings.ToUpper(strings.TrimSpace(a.Method))
				if method == "" {
					method = http.MethodGet
				}
				if method != http.MethodGet && method != http.MethodPost && method != http.MethodHead {
					return actool.Errorf(fmt.Sprintf("unsupported method %q; allowed: GET, POST, HEAD", method)), nil
				}
				rawURL := strings.TrimSpace(a.URL)
				if rawURL == "" {
					return actool.Errorf("url is required"), nil
				}
				conc := a.Concurrency
				if conc < 1 {
					conc = 1
				} else if conc > 5 {
					conc = 5
				}
				timeoutMS := a.TimeoutMS
				if timeoutMS < 1000 {
					timeoutMS = 10000
				} else if timeoutMS > 15000 {
					timeoutMS = 15000
				}
				var ct string
				for k, v := range a.Headers {
					if strings.EqualFold(k, "Content-Type") {
						ct = v
						break
					}
				}
				var bodyBytes []byte
				if a.Body != "" {
					bodyBytes = []byte(a.Body)
					if ct == "" {
						trimmed := strings.TrimSpace(a.Body)
						if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
							ct = "application/json"
						}
					}
				}

				type probeSample struct {
					status  int
					body    string
					headers map[string]string
					durMS   int64
					err     error
				}
				samples := make([]probeSample, conc)
				var wg sync.WaitGroup
				for i := 0; i < conc; i++ {
					wg.Add(1)
					go func(idx int) {
						defer wg.Done()
						t0 := time.Now()
						st, b, rh, _, err := verifier.ExecuteHTTPProbe(
							ctx, s.verifierHTTPClient, method, rawURL, a.Headers, bodyBytes, ct, timeoutMS, s.allowVerifierLoopback,
						)
						samples[idx] = probeSample{
							status:  st,
							body:    b,
							headers: rh,
							durMS:   time.Since(t0).Milliseconds(),
							err:     err,
						}
					}(i)
				}
				wg.Wait()

				statusCounts := map[string]int{}
				succeeded := 0
				rateLimited := 0
				var totalDur, maxDur int64
				var errMsgs []string
				var chosenSample probeSample
				rateHeaders := map[string]string{}

				for _, sp := range samples {
					totalDur += sp.durMS
					if sp.durMS > maxDur {
						maxDur = sp.durMS
					}
					if sp.err != nil {
						statusCounts["error"]++
						if len(errMsgs) < 2 {
							errMsgs = append(errMsgs, sp.err.Error())
						}
						continue
					}
					statusCounts[strconv.Itoa(sp.status)]++
					if sp.status >= 200 && sp.status < 300 {
						succeeded++
					}
					if sp.status == 429 {
						rateLimited++
					}
					for hk, hv := range sp.headers {
						if strings.Contains(hk, "ratelimit") || hk == "retry-after" || strings.HasPrefix(hk, "openai-") {
							rateHeaders[hk] = hv
						}
					}
					if chosenSample.status == 0 || (sp.status >= 200 && sp.status < 300 && chosenSample.status >= 400) {
						chosenSample = sp
					}
				}

				avgDur := totalDur / int64(conc)
				excerpt := truncateLootProbeStr(chosenSample.body, 500)
				reqSummary := fmt.Sprintf("%s %s", method, strings.TrimSpace(rawURL))
				if chosenSample.status > 0 {
					reqSummary = fmt.Sprintf("%s -> HTTP %d", reqSummary, chosenSample.status)
				}
				return jsonResult(map[string]any{
					"concurrency_requested": conc,
					"succeeded":             succeeded,
					"rate_limited_429":      rateLimited,
					"status_counts":         statusCounts,
					"avg_latency_ms":        avgDur,
					"max_latency_ms":        maxDur,
					"rate_limit_headers":    rateHeaders,
					"sample_status":         chosenSample.status,
					"sample_body_excerpt":   excerpt,
					"errors":                errMsgs,
					"request_summary":       reqSummary,
				})
			}),

		wrTool("record_loot_verification",
			"Persist per-key verification results (provider, origin, category, liveness, value_tier, billing_tier, actual_concurrency, actual_request, actual_response, verify_cmd) onto a finding. Gateway/agent-platform keys must use category=ai_llm_endpoints and their gateway provider; official vendor keys use ai_llm_keys. Billing tier only from observed evidence.",
			objSchema(map[string]any{
				"finding_id":         map[string]any{"type": "integer", "description": "Finding ID"},
				"secret_sha16":       strParam("16-char secret SHA256 prefix, or 'default'"),
				"provider":           strParam("Normalized vendor key (aistudio|vertex_ai|claude|openai|azure_openai|aws_bedrock|openrouter|deepseek|groq|xai|huggingface|dashscope|perplexity|fireworks|cerebras|nvidia|replicate|tavily|pinecone|aws_iam|gcp_iam|google_oauth|cloudflare|digitalocean|alibaba_cloud|github|gitlab|redis|...)"),
				"category":           map[string]any{"type": "string", "enum": db.OrderedFindingCategories, "description": "Optional top-level category override"},
				"liveness":           map[string]any{"type": "string", "enum": []string{"live", "limited", "observed", "exhausted", "revoked", "unreachable", "unverified"}, "description": "Observed liveness state"},
				"value_tier":         map[string]any{"type": "string", "enum": []string{"P0", "P1", "P2", "P3"}, "description": "Assessed value tier"},
				"billing_tier":       strParam("Observed plan/credit status (e.g. Pay-as-you-go Tier 2 · $42.50, Free Tier 429 quota-locked)"),
				"actual_concurrency": strParam("Measured safe concurrency result (e.g. 5/5 OK · 210ms (RPM=500))"),
				"actual_request":     strParam("HTTP method, URL, and status executed"),
				"actual_response":    strParam("Concise response excerpt proving liveness and tier"),
				"verify_cmd":         strParam("Deterministic curl reproduction command"),
				"models_summary":     strParam("Accessible models/roles summary"),
				"secret_plain":       strParam("Confirmed live secret for CapabilityHandle reuse"),
				"target_scope":       strParam("Optional endpoint/domain scope"),
				"spend_capacity_usd": map[string]any{"type": "number", "description": "Observed remaining spend/credit capacity in USD (e.g. OpenRouter limit_remaining or DeepSeek total_balance converted). Only from observed provider responses; omit if not observed."},
				"spend_evidence":     strParam("The exact observed field/value proving spend capacity (e.g. limit_remaining=42.50, total_balance=120 CNY, max_budget-spend=80)"),
				"model_callable":     map[string]any{"type": "boolean", "description": "True only when a real minimal inference request succeeded (chat/generateContent/converse/messages 200), not /models listing alone"},
				"model_evidence":     strParam("Observed request/response proving the model call succeeded"),
			}, "finding_id", "provider", "liveness", "value_tier", "billing_tier", "actual_concurrency", "actual_request"),
			func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
				if s.m == nil || s.m.pg == nil {
					return actool.Errorf("database unavailable"), nil
				}
				var a struct {
					FindingID         int64    `json:"finding_id"`
					SecretSHA16       string   `json:"secret_sha16"`
					Provider          string   `json:"provider"`
					Category          string   `json:"category"`
					Liveness          string   `json:"liveness"`
					ValueTier         string   `json:"value_tier"`
					BillingTier       string   `json:"billing_tier"`
					ActualConcurrency string   `json:"actual_concurrency"`
					ActualRequest     string   `json:"actual_request"`
					ActualResponse    string   `json:"actual_response"`
					VerifyCmd         string   `json:"verify_cmd"`
					ModelsSummary     string   `json:"models_summary"`
					SecretPlain       string   `json:"secret_plain"`
					TargetScope       string   `json:"target_scope"`
					SpendCapacityUSD  *float64 `json:"spend_capacity_usd"`
					SpendEvidence     string   `json:"spend_evidence"`
					ModelCallable     *bool    `json:"model_callable"`
					ModelEvidence     string   `json:"model_evidence"`
				}
				if err := json.Unmarshal(in, &a); err != nil {
					return actool.Errorf("invalid input: " + err.Error()), nil
				}
				if a.FindingID <= 0 {
					return actool.Errorf("finding_id must be positive"), nil
				}
				if strings.TrimSpace(a.SecretSHA16) == "" && strings.TrimSpace(a.SecretPlain) != "" {
					a.SecretSHA16 = verifier.SecretSHA16(a.SecretPlain)
				}
				convID := intercept.ConvIDFromContext(ctx)
				existingFinding, _ := s.m.pg.GetFinding(a.FindingID)
				provider := strings.TrimSpace(a.Provider)
				category := strings.TrimSpace(a.Category)
				origin := ""
				classHay := strings.ToLower(strings.Join([]string{a.TargetScope, a.ActualRequest, a.ActualResponse}, " "))
				if existingFinding != nil {
					hay := strings.ToLower(strings.Join([]string{
						existingFinding.Name, existingFinding.VulnClass, existingFinding.Summary,
						existingFinding.Evidence, a.TargetScope, a.ActualRequest,
					}, " "))
					classHay = hay
					// An unqualified input used to invoke its own 1-token chat
					// probe; let it report model_callable from evidence without
					// a second agent turn.
					if strings.TrimSpace(a.SecretPlain) != "" {
						cls := verifier.ClassifySecret(a.SecretPlain, "", a.TargetScope, hay)
						if cls.Origin == verifier.KeyOriginGateway || cls.Origin == verifier.KeyOriginAgentPlatform {
							origin = cls.Origin
							if cls.Provider != "" {
								provider = cls.Provider
							}
							category = db.FindingCatAILLMEndpoints
						} else if cls.Origin == verifier.KeyOriginOfficial {
							origin = verifier.KeyOriginOfficial
							if provider == "" && cls.Provider != "" {
								provider = cls.Provider
							}
						} else if cls.Origin == verifier.KeyOriginCloudIAM {
							origin = verifier.KeyOriginCloudIAM
							if provider == "" && cls.Provider != "" {
								provider = cls.Provider
							}
						}
					}
					if origin == "" && (provider == "" || strings.EqualFold(provider, "openai")) {
						if gp, goOrigin := verifier.DetectGatewayContext(hay); gp != "" {
							provider = gp
							origin = goOrigin
							category = db.FindingCatAILLMEndpoints
						}
					}
				}
				rec := db.KeyVerificationRecord{
					KeyID:             firstNonEmptyStr(a.SecretSHA16, "default"),
					Provider:          provider,
					Category:          category,
					Origin:            origin,
					Liveness:          strings.ToLower(strings.TrimSpace(a.Liveness)),
					ValueTier:         strings.ToUpper(strings.TrimSpace(a.ValueTier)),
					BillingTier:       a.BillingTier,
					ActualConcurrency: a.ActualConcurrency,
					ActualRequest:     a.ActualRequest,
					ActualResponse:    a.ActualResponse,
					VerifyCmd:         a.VerifyCmd,
					ModelsSummary:     a.ModelsSummary,
					VerifiedBy:        "agent",
					ConversationID:    convID,
					SpendEvidence:     strings.TrimSpace(a.SpendEvidence),
					ModelEvidence:     strings.TrimSpace(a.ModelEvidence),
				}
				if a.SpendCapacityUSD != nil {
					rec.SpendCapacityUSD = *a.SpendCapacityUSD
					rec.SpendCapacityKnown = true
				}
				if a.ModelCallable != nil {
					rec.ModelCallable = *a.ModelCallable
				}
				if nc, np, no := db.NormalizeLootProviderDetailed(rec.Provider, "", "", classHay); np != "" {
					rec.Provider = np
					if rec.Origin == "" {
						rec.Origin = no
					}
					if rec.Category == "" {
						rec.Category = nc
					}
				}
				if rec.Origin == verifier.KeyOriginGateway || rec.Origin == verifier.KeyOriginAgentPlatform {
					rec.Category = db.FindingCatAILLMEndpoints
				}
				updated, err := s.m.pg.RecordLootKeyVerification(a.FindingID, rec)
				if err != nil {
					return actool.Errorf(err.Error()), nil
				}
				if persisted := db.LookupKeyVerification(updated.IntelMeta, rec.KeyID); persisted != nil {
					rec = *persisted
				} else {
					rec.Qualification = updated.Qualification
					rec.QualificationReason = updated.QualificationReason
				}
				effTaskID := int64(0)
				if updated.TaskID != nil {
					effTaskID = *updated.TaskID
				}
				var handleIDPtr *int64
				if rec.Qualification == verifier.QualificationQualified &&
					(strings.TrimSpace(a.SecretPlain) != "" || strings.TrimSpace(a.TargetScope) != "") {
					var tidPtr *int64
					if effTaskID > 0 {
						tid := effTaskID
						tidPtr = &tid
					}
					caps := map[string]any{
						"provider":           rec.Provider,
						"origin":             rec.Origin,
						"billing_tier":       rec.BillingTier,
						"actual_concurrency": rec.ActualConcurrency,
						"actual_request":     rec.ActualRequest,
						"verify_cmd":         rec.VerifyCmd,
					}
					lvHandle := "verified_live"
					if rec.Liveness == "limited" {
						lvHandle = "quota_limited"
					} else if rec.Liveness == "observed" {
						lvHandle = "observed_usable"
					}
					if h, herr := s.m.pg.UpsertCapabilityHandle(db.CapabilityHandleInput{
						TaskID:          tidPtr,
						SourceFindingID: &updated.ID,
						Kind:            "api_key",
						Label:           firstNonEmptyStr(updated.Name, rec.Provider),
						TargetScope:     firstNonEmptyStr(a.TargetScope, s.resolveFindingTargetURL(updated)),
						SecretPlain:     strings.TrimSpace(a.SecretPlain),
						Capabilities:    caps,
						Liveness:        lvHandle,
					}); herr == nil && h != nil {
						hid := h.ID
						handleIDPtr = &hid
					}
				}
				if rec.Qualification == verifier.QualificationQualified {
					if effTaskID > 0 {
						if t, ok := s.m.Task(i64s(effTaskID)); ok && t != nil {
							if mode := db.NormalizeEngagementMode(t.EngagementMode); mode == db.ModeHunt || mode == db.ModeDeepen {
								var assetPtr *int64
								if len(updated.AssetIDs) > 0 && updated.AssetIDs[0] > 0 {
									aid := updated.AssetIDs[0]
									assetPtr = &aid
								}
								evScore := 85
								if strings.EqualFold(rec.ValueTier, "P0") {
									evScore = 95
								} else if strings.EqualFold(rec.ValueTier, "P1") {
									evScore = 90
								}
								_, _ = s.m.pg.InsertExplorationLead(db.ExplorationLeadInput{
									TaskID:         effTaskID,
									AssetID:        assetPtr,
									TargetURL:      firstNonEmptyStr(a.TargetScope, s.resolveFindingTargetURL(updated), updated.Name),
									VulnClass:      db.CanonicalVulnClassOrLower(updated.VulnClass),
									Hypothesis:     fmt.Sprintf("Loot verified [%s/%s] on finding #%d (%s · tier=%s · conc=%s): pivot to high-value models, billing/admin APIs, or sibling tenant surfaces", rec.ValueTier, rec.Liveness, updated.ID, rec.Provider, rec.BillingTier, rec.ActualConcurrency),
									EVScore:        evScore,
									UnlockHandleID: handleIDPtr,
								})
							}
							t.NotifyFinding(0, fmt.Sprintf("[Loot Verified %s/%s] finding #%d (%s): tier=%s concurrency=%s", rec.ValueTier, rec.Liveness, updated.ID, rec.Provider, rec.BillingTier, rec.ActualConcurrency))
						}
					}
					if strings.TrimSpace(updated.Report) == "" && (s.lootVerify == nil || s.lootVerify.ActiveCountForFinding(updated.ID) == 0) {
						s.triggerReporterForFinding(updated.ID, effTaskID, "loot_verified")
					}
				} else if (rec.Liveness == "revoked" || rec.Liveness == "exhausted") && effTaskID > 0 {
					surface := firstNonEmptyStr(a.TargetScope, s.resolveFindingTargetURL(updated), updated.Name)
					if surface != "" {
						_, _ = s.m.pg.RecordDeadEndStrike(effTaskID, surface, updated.VulnClass, "agent_loot_rejected", rec.BillingTier, "")
						_ = s.m.pg.DismissLeadsForSurface(effTaskID, surface, updated.VulnClass)
					}
					if t, ok := s.m.Task(i64s(effTaskID)); ok && t != nil {
						t.Notify()
					}
				} else if rec.Qualification == verifier.QualificationSealed && effTaskID > 0 {
					if t, ok := s.m.Task(i64s(effTaskID)); ok && t != nil {
						t.NotifyFinding(0, fmt.Sprintf("[Loot Sealed] finding #%d (%s/%s · %s): %s", updated.ID, rec.Provider, rec.ValueTier, firstNonEmptyStr(rec.QualificationReason, "below value bar"), firstNonEmptyStr(rec.BillingTier, rec.ActualRequest)))
					}
				}
				if (rec.Origin == verifier.KeyOriginOfficial || rec.Origin == verifier.KeyOriginCloudIAM) &&
					rec.Qualification == verifier.QualificationQualified && effTaskID > 0 {
					s.scheduleAutoBriefingSync(effTaskID)
				}
				s.onFindingIntelUpdated(effTaskID, a.FindingID)
				return jsonResult(map[string]any{
					"saved":                 true,
					"finding_id":            a.FindingID,
					"secret_sha16":          rec.KeyID,
					"provider":              rec.Provider,
					"origin":                rec.Origin,
					"category":              rec.Category,
					"liveness":              updated.FunnelVerdict,
					"value_tier":            updated.ValueTier,
					"billing_tier":          rec.BillingTier,
					"actual_concurrency":    rec.ActualConcurrency,
					"actual_request":        rec.ActualRequest,
					"qualification":         rec.Qualification,
					"qualification_reason":  rec.QualificationReason,
					"spend_capacity_usd":    rec.SpendCapacityUSD,
					"spend_capacity_known":  rec.SpendCapacityKnown,
					"model_callable":        rec.ModelCallable,
					"finding_qualification": updated.Qualification,
					"finding_status":        updated.Status,
				})
			}),
	}
}

func truncateLootProbeStr(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}
