package credvault

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/telagod/safeguard/next/store"
	"github.com/telagod/safeguard/verifier"
)

// CurrentCredentialTaxonomyVersion bumps whenever credential classification
// rules or identity-hint derivation change. Bump to re-run local backfill.
const CurrentCredentialTaxonomyVersion = 2

const taxonomyVersionSettingKey = "credential_taxonomy_version"

type taxonomyMarker struct {
	Version int `json:"version"`
}

// RunTaxonomyBackfillIfNeeded applies local-only re-classification once per
// taxonomy version (never performs network probes). Returns rows updated.
func (s *Service) RunTaxonomyBackfillIfNeeded(ctx context.Context) int {
	if s == nil || s.st == nil {
		return 0
	}
	cur := 0
	if raw, _, found, err := s.st.GetSetting(ctx, taxonomyVersionSettingKey); err == nil && found {
		_ = json.Unmarshal(raw, &cur)
	}
	if cur >= CurrentCredentialTaxonomyVersion {
		return 0
	}
	n := s.BackfillDeepTaxonomy(ctx)
	_ = s.st.SetSetting(ctx, taxonomyVersionSettingKey, taxonomyMarker{Version: CurrentCredentialTaxonomyVersion}, "")
	return n
}

// BackfillDeepTaxonomy re-derives category, identity_hint, normalized kind/provider,
// status_class and model_callable for every stored row locally.
// model_callable is strictly preserved ONLY for rows whose canonical class is
// live_callable AND http_status == 200 (clears the ~1642 false-positive flags).
func (s *Service) BackfillDeepTaxonomy(ctx context.Context) int {
	all, err := s.st.ListAllCredentialsForBackfill(ctx, s.decrypt)
	if err != nil {
		log.Printf("[credvault] deep taxonomy backfill list failed: %v", err)
		return 0
	}
	updated := 0
	start := time.Now()
	for _, c := range all {
		if c == nil {
			continue
		}
		// 1. Normalize placeholder kind/provider via prefix/structure classification.
		NormalizeCredentialIdentity(c)
		// For legacy rows where verifier corrected provider to a URL-like value, keep official id if clean.
		cat := store.DeriveCredentialCategory(c.Provider, c.Kind)
		hint := store.CredentialIdentityHint(c.Secret, c.Provider, c.Kind)

		// 2. Recompute status_class + http_status from stored status_detail (never clears real last_checked_at).
		cls, code := store.InferStatusClass(c.Status, c.StatusDetail)
		if c.StatusClass == store.ClassProxyBlocked || strings.Contains(c.StatusDetail, "强制合规封禁") {
			cls = store.ClassProxyBlocked
		}
		// model_callable is ONLY true for rows whose recorded probe text proves a
		// successful model call (live_callable); never promote from the legacy
		// polluted ModelCallable flag (GCP SA / OAuth rows were wrongly true).
		mc := cls == store.ClassLiveCallable
		if code == 0 && mc {
			code = 200
		}
		coarse, _ := store.CoarseFromClass(cls)
		// Keep category consistent with corrected provider (e.g. out.Provider reported aistudio).
		if strings.HasPrefix(c.Secret, "AIza") || strings.HasPrefix(c.Secret, "AQ.") {
			c.Provider = "aistudio"
			cat = store.CredCatLLMKey
		}
		if err := s.st.ApplyBackfillRow(ctx, c.ID, c.Kind, c.Provider, cat, hint, coarse, cls, code, mc); err == nil {
			updated++
		}
	}
	log.Printf("[credvault] deep taxonomy v%d backfill complete: updated=%d/%d in %s (local-only, no network probes)",
		CurrentCredentialTaxonomyVersion, updated, len(all), time.Since(start).Round(time.Millisecond))
	return updated
}

// Ensure imported packages used (verifier is referenced via NormalizeCredentialIdentity in vault.go).
var _ = fmt.Sprint
var _ = verifier.ClassifySecret
