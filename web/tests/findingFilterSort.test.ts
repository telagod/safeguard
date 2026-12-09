import { describe, expect, it } from "bun:test";
import { Finding } from "../src/types";
import {
  ClassifiedFinding,
  computeFacetCounts,
  filterClassifiedFindings,
  groupFindings,
  parseCsvList,
  sortFindings,
} from "../src/lib/findingFilterSort";
import { classifyFinding, findingFunnelBucket } from "../src/lib/findingTaxonomy";

const NOW = 1_800_000_000;

function makeFinding(overrides: Partial<Finding>): Finding {
  return {
    id: 1,
    task_id: 10,
    node_id: null,
    asset_id: null,
    title: "Sample finding",
    severity: "medium",
    vuln_type: "api_key_leak",
    status: "open",
    summary: "Default summary",
    evidence: {},
    report_md: "",
    stage: "needs_review",
    liveness: "unverified",
    value_tier: "P2",
    domain: "ai-llm",
    verifier_id: "",
    proof_traffic_id: null,
    valuation: {},
    lineage: {},
    verified_at: null,
    created_at: NOW - 3600,
    updated_at: NOW - 3600,
    ...overrides,
  };
}

function classifyAll(items: Finding[]): ClassifiedFinding[] {
  return items.map((f) => ({
    finding: f,
    category: classifyFinding(f),
    bucket: findingFunnelBucket(f),
  }));
}

describe("findingFilterSort", () => {
  const fCritOld = makeFinding({
    id: 101,
    task_id: 6,
    title: "Critical Auth Bypass on gateway",
    severity: "critical",
    vuln_type: "auth_bypass",
    domain: "web-api",
    liveness: "live",
    stage: "verified",
    value_tier: "P0",
    status: "confirmed",
    proof_traffic_id: 9001,
    valuation: { balance_usd: 15 },
    created_at: NOW - 4 * 86400,
    updated_at: NOW - 4 * 86400,
  });

  const fHighNewest = makeFinding({
    id: 102,
    task_id: 10,
    title: "Hanwha OpenAI key from appsettings",
    severity: "high",
    domain: "ai-llm",
    summary: "Contains Hanwha org openai secret",
    liveness: "live",
    stage: "verified",
    value_tier: "P1",
    status: "open",
    proof_traffic_id: 34665,
    valuation: { balance_cny: 360 }, // ~50 USD
    created_at: NOW - 600,
    updated_at: NOW - 600,
  });

  const fInfoRecentUpdated = makeFinding({
    id: 103,
    task_id: 10,
    title: "Low endpoint fingerprint",
    severity: "info",
    domain: "general",
    status: "ignored",
    liveness: "unverified",
    value_tier: "P3",
    created_at: NOW - 2 * 86400,
    updated_at: NOW - 30,
    verified_at: NOW - 10,
  });

  const all = [fCritOld, fHighNewest, fInfoRecentUpdated];

  it("sorts by newest, updated, severity_recent, tier_live, balance, and asc direction", () => {
    expect(sortFindings(all, "newest", "desc", NOW).map((f) => f.id)).toEqual([
      102, 103, 101,
    ]);
    expect(sortFindings(all, "newest", "asc", NOW).map((f) => f.id)).toEqual([
      101, 103, 102,
    ]);
    expect(sortFindings(all, "updated", "desc", NOW).map((f) => f.id)).toEqual([
      103, 102, 101,
    ]);
    expect(
      sortFindings(all, "severity_recent", "desc", NOW).map((f) => f.id)
    ).toEqual([101, 102, 103]);
    expect(
      sortFindings(all, "severity_recent", "asc", NOW).map((f) => f.id)
    ).toEqual([103, 102, 101]);
    expect(sortFindings(all, "tier_live", "desc", NOW).map((f) => f.id)).toEqual([
      101, 102, 103,
    ]);
    // balance: fHighNewest (~50 USD) > fCritOld (15 USD) > fInfoRecentUpdated (-1)
    expect(sortFindings(all, "balance", "desc", NOW).map((f) => f.id)).toEqual([
      102, 101, 103,
    ]);
  });

  it("filters multi-select severities, tiers, ignored status, time window, proof, hideInfo/hideClosed, and multi-token search", () => {
    const classified = classifyAll(all);
    const base = {
      liveness: "all" as const,
      severities: [],
      tiers: [],
      statuses: [],
      categories: [],
      domains: [],
      taskId: null,
      timeRange: "all" as const,
      hasProofOnly: false,
      hasValuationOnly: false,
      hideInfo: false,
      hideClosed: false,
      search: "",
    };

    expect(
      filterClassifiedFindings(
        classified,
        { ...base, severities: ["critical", "high"] },
        NOW
      ).map((x) => x.finding.id)
    ).toEqual([101, 102]);

    expect(
      filterClassifiedFindings(
        classified,
        { ...base, statuses: ["ignored"] },
        NOW
      ).map((x) => x.finding.id)
    ).toEqual([103]);

    expect(
      filterClassifiedFindings(
        classified,
        { ...base, timeRange: "1h" },
        NOW
      ).map((x) => x.finding.id)
    ).toEqual([102]);

    expect(
      filterClassifiedFindings(
        classified,
        { ...base, hideInfo: true, hideClosed: true },
        NOW
      ).map((x) => x.finding.id)
    ).toEqual([101, 102]);

    expect(
      filterClassifiedFindings(
        classified,
        { ...base, search: "hanwha #102 openai" },
        NOW
      ).map((x) => x.finding.id)
    ).toEqual([102]);
  });

  it("groups findings by severity, time, and task while preserving order", () => {
    const taskMap = new Map<number, string>([
      [6, "cliproxy"],
      [10, "key打野"],
    ]);
    const sorted = sortFindings(all, "newest", "desc", NOW);

    const bySev = groupFindings(sorted, "severity", taskMap, NOW);
    expect(bySev.map((g) => g.label)).toEqual(["严重", "高危", "信息"]);

    const byTime = groupFindings(sorted, "time", taskMap, NOW);
    expect(byTime.map((g) => g.key)).toEqual(["t-1h", "t-48h", "t-7d"]);

    const byTask = groupFindings(sorted, "task", taskMap, NOW);
    expect(byTask.map((g) => g.key)).toEqual(["task-10", "task-6"]);
    expect(byTask[0].label).toContain("任务 #10 · key打野");

    const counts = computeFacetCounts(classifyAll(all));
    expect(counts.statuses.ignored).toBe(1);
    expect(counts.hasProof).toBe(2);
    expect(parseCsvList("critical,high,critical")).toEqual(["critical", "high"]);
  });
});
