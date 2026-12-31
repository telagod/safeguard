package manager

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/telagod/safeguard/kernel/orch"
	"github.com/telagod/safeguard/next/store"
)

// normalizeHypSig normalizes a hypothesis title + kind into a stable signature so
// near-identical phrasings across runs collapse into one registry row.
func normalizeHypSig(kind, title, target string) string {
	s := strings.ToLower(strings.TrimSpace(kind + "|" + title))
	var b strings.Builder
	for _, r := range s {
		if unicode.IsSpace(r) || strings.ContainsRune("，。、：:；;（）()[]【】-_/\\|\"'`", r) {
			continue
		}
		b.WriteRune(r)
	}
	sum := sha1.Sum([]byte(b.String()))
	return hex.EncodeToString(sum[:6])
}

func clipHyp(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}

func hypStatusLabel(st string) string {
	switch st {
	case "refuted":
		return "已证伪"
	case "exhausted":
		return "多次尝试未突破"
	case "verified":
		return "已出成果（可深化勿重复）"
	case "active":
		return "正在验证"
	default:
		return "待探索"
	}
}

func registryTargetKey(rawTarget string) string {
	ks := store.RegistryTargetKeys(rawTarget)
	if len(ks) == 0 {
		return ""
	}
	return ks[0]
}

// startHypothesisRegistryCollector periodically flushes ledgers of running
// engagements (live in-memory or on-disk ledger.json) into v2_hypothesis_registry
// so cross-run dead-end / duplicate-hypothesis awareness survives restarts and
// crosses Item boundaries for the same target host.
func (m *Manager) startHypothesisRegistryCollector(ctx context.Context) {
	if m.store == nil {
		return
	}
	go func() {
		t := time.NewTimer(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
				m.collectHypothesesOnce(cctx)
				cancel()
				t.Reset(45 * time.Second)
			}
		}
	}()
}

func (m *Manager) collectHypothesesOnce(ctx context.Context) {
	runs, err := m.store.ListRunsByStatus(ctx, store.RunStatusRunning, 100)
	if err != nil {
		return
	}
	for _, r := range runs {
		if ctx.Err() != nil {
			return
		}
		tk := registryTargetKey(r.Target)
		if tk == "" || r.Origin == "verification" {
			continue
		}
		var hyps []*orch.Hypothesis
		var deadEnds []string
		m.mu.Lock()
		ar := m.active[r.ID]
		m.mu.Unlock()
		if ar != nil {
			if o := ar.orch.Load(); o != nil && o.LedgerHandle() != nil {
				hyps, deadEnds = o.LedgerHandle().SnapshotAll()
			}
		}
		if hyps == nil {
			dh, dd := m.readLedgerDisk(r.ID)
			for _, v := range dh {
				cp := *v
				hyps = append(hyps, &cp)
			}
			deadEnds = dd
		}
		rows := make([]store.SharedHypothesis, 0, len(hyps)+len(deadEnds))
		for _, h := range hyps {
			if h == nil || h.Title == "" {
				continue
			}
			note := h.LastError
			if note == "" {
				note = h.BestSignal
			}
			rows = append(rows, store.SharedHypothesis{
				Kind: h.Kind, Title: clipHyp(h.Title, 200), Status: string(h.Status),
				Signature: normalizeHypSig(h.Kind, h.Title, h.Target), OutcomeNote: clipHyp(note, 180),
			})
		}
		for _, de := range deadEnds {
			de = strings.TrimSpace(de)
			if de == "" {
				continue
			}
			rows = append(rows, store.SharedHypothesis{
				Kind: "dead_end", Title: clipHyp(de, 200), Status: "refuted",
				Signature: normalizeHypSig("dead_end", de, ""), OutcomeNote: clipHyp(de, 180),
			})
		}
		if len(rows) > 0 {
			_ = m.store.UpsertSharedHypotheses(ctx, tk, r.ID, rows)
		}
	}
}

// sharedHypothesisBrief builds a compact prompt block of cross-run dedup intel
// (refuted / exhausted dead ends plus directions already active under other runs)
// for a new run targeting one of targetKeys.
func (m *Manager) sharedHypothesisBrief(ctx context.Context, targetKeys []string, selfID string) string {
	if len(targetKeys) == 0 || m.store == nil {
		return ""
	}
	rows, err := m.store.ListSharedHypothesesForTargets(ctx, targetKeys, 80)
	if err != nil || len(rows) == 0 {
		return ""
	}
	var dead, active, verified []string
	seenDead, seenOther := map[string]bool{}, map[string]bool{}
	for _, h := range rows {
		if h.LastRunID == selfID {
			continue
		}
		switch h.Status {
		case "refuted", "exhausted":
			if len(dead) >= 14 || seenDead[h.Signature] {
				continue
			}
			seenDead[h.Signature] = true
			note := h.OutcomeNote
			if note == "" || note == h.Title {
				dead = append(dead, fmt.Sprintf("- [%s] %s", hypStatusLabel(h.Status), clipHyp(h.Title, 110)))
			} else {
				dead = append(dead, fmt.Sprintf("- [%s] %s（原因：%s，%d 个任务记录）", hypStatusLabel(h.Status), clipHyp(h.Title, 90), clipHyp(note, 90), h.RunCount))
			}
		case "active", "open":
			if len(active) >= 8 || seenOther[h.Signature] {
				continue
			}
			seenOther[h.Signature] = true
			active = append(active, fmt.Sprintf("- [%s] %s", hypStatusLabel(h.Status), clipHyp(h.Title, 100)))
		case "verified":
			if len(verified) >= 6 || seenOther["v:"+h.Signature] {
				continue
			}
			seenOther["v:"+h.Signature] = true
			verified = append(verified, fmt.Sprintf("- [已出成果] %s", clipHyp(h.Title, 100)))
		}
	}
	if len(dead) == 0 && len(active) == 0 && len(verified) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("【跨任务假设/死路注册表 · 相同目标历史教训】\n以下情报来自该目标其它任务已落账的账本（含已结束任务），请站在这些结论之上深挖新攻击面/新参数/新链路，避免原样重测已证伪假设；若有强新证据可推翻旧结论，可在 HYPOTHESIS 中写明差异点再测：\n")
	if len(dead) > 0 {
		sb.WriteString("\n■ 已被证伪或多次未突破的方向（默认跳过，除非掌握新证据）：\n")
		sb.WriteString(strings.Join(dead, "\n"))
	}
	if len(active) > 0 {
		sb.WriteString("\n\n■ 兄弟任务正在探索/排队的方向（避免正面撞车，可互补或纵深）：\n")
		sb.WriteString(strings.Join(active, "\n"))
	}
	if len(verified) > 0 {
		sb.WriteString("\n\n■ 已产出战果的方向（优先利用已拿凭据/立足点纵深，而不是从零重做）：\n")
		sb.WriteString(strings.Join(verified, "\n"))
	}
	return clipHyp(sb.String(), 2600)
}
