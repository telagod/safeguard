package db

import (
	"io/fs"
	"testing"

	"github.com/telagod/safeguard/verifier"
)

// TestResultModelBackfillMigration0068 runs migration 0068 against a database
// holding legacy findings/briefing_cards and verifies the kind and key backfill:
// confirmed/limited cards win over other cards, findings without a usable card
// fall back to the mechanical taxonomy, and credential cards produce cred: keys.
func TestResultModelBackfillMigration0068(t *testing.T) {
	dsn := scratchDSN(t, "results_0068")

	d, err := Open(dsn)
	if err != nil {
		t.Fatalf("initial Open: %v", err)
	}
	// Migration 0069 drops the legacy table on a fresh database; recreate it
	// here so this fixture can seed pre-0068 cards.
	if legacy, rerr := fs.ReadFile(migrationsFS(), "0059_briefing_cards.sql"); rerr != nil {
		t.Fatalf("read legacy briefing_cards schema: %v", rerr)
	} else if _, eerr := d.Exec(string(legacy)); eerr != nil {
		t.Fatalf("recreate legacy briefing_cards: %v", eerr)
	}
	seed := func(vulnclass, fcat, name string, status string) int64 {
		t.Helper()
		var id int64
		if err := d.QueryRow(`INSERT INTO findings(vulnclass, finding_category, name, severity, summary, evidence, worker, status)
			VALUES($1,$2,$3,'high','fixture summary','fixture evidence','w',$4) RETURNING id`,
			vulnclass, fcat, name, status).Scan(&id); err != nil {
			t.Fatalf("insert finding %s: %v", name, err)
		}
		return id
	}
	fCred := seed("ai_key_leak", "ai_llm_keys", "carded credential", FindingConfirmed)
	fLimitedCred := seed("ai_key_leak", "ai_llm_keys", "limited credential", FindingConfirmed)
	fVuln := seed("sqli", "web_api_vulns", "carded vulnerability", FindingPending)
	fNoCardCred := seed("credential_exposure", "secrets_config_leak", "uncarded credential", FindingPending)
	fNoCardVuln := seed("xss", "web_api_vulns", "uncarded vulnerability", FindingPending)
	fNoCardData := seed("info_disclosure", "web_api_vulns", "uncarded data", FindingPending)
	fNoCardAccess := seed("unauth_access", "data_infra_unauth", "uncarded access", FindingPending)
	fOtherCard := seed("misconfiguration", "network_other", "other-carded finding", FindingPending)

	secret := "sk-proj-K9mP4qR8wX2vN7bZ5cY1nT6hJ3fD0sG"
	sha := verifier.SecretSHA16(secret)
	// The credential finding has a rejected card first and a confirmed card
	// second: the confirmed/limited preference must pick the confirmed one.
	if _, err := d.Exec(`INSERT INTO briefing_cards(finding_id,dedup_key,secret_sha16,verdict,kind,title)
		VALUES($1,'r','wrong','rejected','other','rejected card'),
		      ($1,'c',$2,'confirmed','api_key','confirmed card')`, fCred, sha); err != nil {
		t.Fatalf("insert confirmed card: %v", err)
	}
	// Limited credential card with its own secret fingerprint.
	if _, err := d.Exec(`INSERT INTO briefing_cards(finding_id,dedup_key,secret_sha16,verdict,kind,title)
		VALUES($1,'l',$2,'limited','token','limited card')`, fLimitedCred, verifier.SecretSHA16("limited-secret-value")); err != nil {
		t.Fatalf("insert limited card: %v", err)
	}
	if _, err := d.Exec(`INSERT INTO briefing_cards(finding_id,dedup_key,verdict,kind,title)
		VALUES($1,'v','confirmed','vulnerability','vuln card')`, fVuln); err != nil {
		t.Fatalf("insert vuln card: %v", err)
	}
	if _, err := d.Exec(`INSERT INTO briefing_cards(finding_id,dedup_key,verdict,kind,title)
		VALUES($1,'o','confirmed','other','other card')`, fOtherCard); err != nil {
		t.Fatalf("insert other card: %v", err)
	}

	// Rewind migrations 0068/0069 so reopening runs the backfill before the
	// legacy table is dropped.
	if _, err := d.Exec(`DELETE FROM schema_migrations WHERE version >= 68`); err != nil {
		t.Fatalf("rewind migrations: %v", err)
	}
	d.Close()

	d2, err := Open(dsn)
	if err != nil {
		t.Fatalf("re-Open with migration 0068: %v", err)
	}
	defer d2.Close()

	kindOf := func(id int64) (string, string) {
		var kind, key string
		if err := d2.QueryRow(`SELECT result_kind, result_key FROM findings WHERE id=$1`, id).Scan(&kind, &key); err != nil {
			t.Fatalf("read result kind/key for %d: %v", id, err)
		}
		return kind, key
	}

	if kind, key := kindOf(fCred); kind != ResultKindCredential || key != "cred:"+sha {
		t.Errorf("fCred = (%q,%q), want (credential, cred:%s)", kind, key, sha)
	}
	if kind, key := kindOf(fLimitedCred); kind != ResultKindCredential || key != "cred:"+verifier.SecretSHA16("limited-secret-value") {
		t.Errorf("fLimitedCred = (%q,%q)", kind, key)
	}
	if kind, key := kindOf(fVuln); kind != ResultKindVulnerability || key != "finding:"+itoa(int64(fVuln)) {
		t.Errorf("fVuln = (%q,%q)", kind, key)
	}
	if kind, key := kindOf(fNoCardCred); kind != ResultKindCredential || key != "finding:"+itoa(int64(fNoCardCred)) {
		t.Errorf("fNoCardCred = (%q,%q)", kind, key)
	}
	if kind, _ := kindOf(fNoCardVuln); kind != ResultKindVulnerability {
		t.Errorf("fNoCardVuln kind = %q, want vulnerability", kind)
	}
	if kind, _ := kindOf(fNoCardData); kind != ResultKindData {
		t.Errorf("fNoCardData kind = %q, want data", kind)
	}
	if kind, _ := kindOf(fNoCardAccess); kind != ResultKindAccess {
		t.Errorf("fNoCardAccess kind = %q, want access", kind)
	}
	// A card with kind=other maps to "" and does not trigger the taxonomy fallback.
	if kind, key := kindOf(fOtherCard); kind != "" || key != "finding:"+itoa(int64(fOtherCard)) {
		t.Errorf("fOtherCard = (%q,%q)", kind, key)
	}
}
