package db

import "testing"

func TestFindingConversationCRUDAndDeletionSetNull(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}

	tk, err := d.CreateTaskWithOptions("finding conv test task", "chat with single finding", TaskCreateOptions{
		EngagementMode: ModeHunt,
	})
	if err != nil {
		t.Fatalf("CreateTaskWithOptions: %v", err)
	}
	fid, err := d.AddFinding(tk.ID, 0, "ai_key_leak", "Exposed Key", "high", "Gemini key leaked", "AIzaSyK9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG", "w-1", nil)
	if err != nil {
		t.Fatalf("AddFinding: %v", err)
	}

	var convIDs []int64
	t.Cleanup(func() {
		if len(convIDs) > 0 {
			_, _ = d.DeleteConversations(convIDs)
		}
		_, _ = d.DeleteFindingsByTask(tk.ID)
		_ = d.DeleteTask(tk.ID)
		d.Close()
	})

	// Automated verification threads must be ignored when agentKey == "".
	cAutoSys, err := d.CreateFindingConversation(LootVerifierAgentKey, "Auto verify", nil, false, fid, "sha16aaa")
	if err != nil {
		t.Fatalf("CreateFindingConversation(sys): %v", err)
	}
	convIDs = append(convIDs, cAutoSys.ID)

	if got, err := d.FindLatestFindingConversation(fid, "sha16aaa", ""); err != nil || got != nil {
		t.Fatalf("expected automated loot_verifier conv to be excluded, got %+v err=%v", got, err)
	}
	if got, err := d.FindLatestFindingConversation(fid, "sha16aaa", LootVerifierAgentKey); err != nil || got == nil || got.ID != cAutoSys.ID {
		t.Fatalf("expected explicit agent filter to find %d, got %+v err=%v", cAutoSys.ID, got, err)
	}

	// Create interactive finding conversation with context key, and another general one without context key.
	cKey, err := d.CreateFindingConversation("pentest", "Chat · key aaa", nil, true, fid, "sha16aaa")
	if err != nil {
		t.Fatalf("CreateFindingConversation(pentest key): %v", err)
	}
	convIDs = append(convIDs, cKey.ID)
	if cKey.FindingID == nil || *cKey.FindingID != fid || cKey.FindingContextKey != "sha16aaa" || !cKey.TargetGate {
		t.Fatalf("unexpected finding conversation fields: %+v", cKey)
	}

	cGen, err := d.CreateFindingConversation("auto", "Chat · general", nil, false, fid, "")
	if err != nil {
		t.Fatalf("CreateFindingConversation(auto general): %v", err)
	}
	convIDs = append(convIDs, cGen.ID)

	gotKey, err := d.FindLatestFindingConversation(fid, "sha16aaa", "")
	if err != nil || gotKey == nil || gotKey.ID != cKey.ID {
		t.Fatalf("FindLatestFindingConversation(key) got %+v err=%v", gotKey, err)
	}
	gotGen, err := d.FindLatestFindingConversation(fid, "", "")
	if err != nil || gotGen == nil || gotGen.ID != cGen.ID {
		t.Fatalf("FindLatestFindingConversation(general) got %+v err=%v", gotGen, err)
	}
	if gotOther, err := d.FindLatestFindingConversation(fid, "sha16bbb", ""); err != nil || gotOther != nil {
		t.Fatalf("expected nil for uncreated context key, got %+v err=%v", gotOther, err)
	}

	listed, err := d.ListFindingConversations(fid, 10)
	if err != nil || len(listed) != 3 {
		t.Fatalf("expected 3 linked conversations, got %d err=%v", len(listed), err)
	}

	// Deleting the finding must preserve the conversation with finding_id = NULL (ON DELETE SET NULL).
	if _, err := d.Exec(`DELETE FROM findings WHERE id=$1`, fid); err != nil {
		t.Fatalf("delete finding: %v", err)
	}
	reloaded, err := d.GetConversation(cKey.ID)
	if err != nil || reloaded == nil || reloaded.FindingID != nil || reloaded.FindingContextKey != "sha16aaa" {
		t.Fatalf("expected ON DELETE SET NULL to keep conversation with nil FindingID, got %+v err=%v", reloaded, err)
	}
}
