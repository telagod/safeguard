import {
  buildProfileFilterOptions,
  formatBucketAxisLabel,
  formatBucketTooltipLabel,
  formatCompactCount,
  formatCompactTokens,
  formatEur,
  formatLatencyMs,
  profileToFilterParam,
  safePct,
  UNNAMED_PROFILE_PARAM,
} from "./token-usage-helpers.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("formatCompactTokens handles k, M, and B ranges cleanly", () => {
  assert.equal(formatCompactTokens(0), "0");
  assert.equal(formatCompactTokens(-5), "0");
  assert.equal(formatCompactTokens(Number.NaN), "0");
  assert.equal(formatCompactTokens(950), "950");
  assert.equal(formatCompactTokens(1_234), "1.2k");
  assert.equal(formatCompactTokens(25_000), "25k");
  assert.equal(formatCompactTokens(999_949), "999.9k");
  assert.equal(formatCompactTokens(999_950), "1M");
  assert.equal(formatCompactTokens(12_500_000), "12.5M");
  assert.equal(formatCompactTokens(999_949_999), "999.9M");
  assert.equal(formatCompactTokens(999_950_000), "1B");
  assert.equal(formatCompactTokens(1_248_530_861), "1.25B");
  assert.equal(formatCompactTokens(1_200_000_000), "1.2B");
});

test("formatCompactCount, formatLatencyMs, and formatEur handle edge values", () => {
  assert.equal(formatCompactCount(151), "151");
  assert.equal(formatCompactCount(29_804), "29.8k");
  assert.equal(formatCompactCount(0), "0");

  assert.equal(formatLatencyMs(0), "—");
  assert.equal(formatLatencyMs(820), "820ms");
  assert.equal(formatLatencyMs(5888), "5.9s");
  assert.equal(formatLatencyMs(6000), "6s");
  assert.equal(formatLatencyMs(72_000), "1m12s");

  assert.equal(formatEur(null), null);
  assert.equal(formatEur(undefined), null);
  assert.equal(formatEur(-1), null);
  assert.equal(formatEur(0), "€0.00");
  assert.equal(formatEur(0.003), "<€0.01");
  assert.equal(formatEur(3.65), "€3.65");
  assert.equal(formatEur(125.44), "€125.4");
});

test("safePct clamps cleanly between 0 and 100", () => {
  assert.equal(safePct(0, 0), 0);
  assert.equal(safePct(-10, 100), 0);
  assert.equal(safePct(50, 200), 25);
  assert.equal(safePct(300, 200), 100);
});

test("bucket label formatters format daily and hourly timestamps", () => {
  assert.equal(formatBucketAxisLabel("2026-12-10", "day"), "12-10");
  assert.equal(formatBucketTooltipLabel("2026-12-10", "day"), "2026-12-10");

  const sampleHour = "2026-12-10T14:00:00Z";
  assert.match(formatBucketAxisLabel(sampleHour, "hour"), /^\d{2}:00$/);
  assert.match(formatBucketTooltipLabel(sampleHour, "hour"), /^\d{2}-\d{2} \d{2}:00$/);
});

test("buildProfileFilterOptions keeps configured, archived, and unnamed profiles distinct", () => {
  assert.equal(profileToFilterParam(""), UNNAMED_PROFILE_PARAM);
  assert.equal(profileToFilterParam("colab"), "colab");

  const opts = buildProfileFilterOptions(
    [
      { name: "colab", is_default: true },
      { name: "backup", is_default: false },
    ],
    [
      { key: "colab", total_tokens: 1_200_000_000 },
      { key: "qwen", total_tokens: 15_000_000 },
      { key: "", total_tokens: 500_000 },
    ],
  );

  assert.deepEqual(
    opts.map((o) => ({
      key: o.key,
      param: o.param,
      isDefault: o.isDefault,
      isArchived: o.isArchived,
      isUnnamed: o.isUnnamed,
      totalTokens: o.totalTokens,
    })),
    [
      {
        key: "colab",
        param: "colab",
        isDefault: true,
        isArchived: false,
        isUnnamed: false,
        totalTokens: 1_200_000_000,
      },
      { key: "backup", param: "backup", isDefault: false, isArchived: false, isUnnamed: false, totalTokens: 0 },
      { key: "qwen", param: "qwen", isDefault: false, isArchived: true, isUnnamed: false, totalTokens: 15_000_000 },
      { key: "", param: "__unnamed__", isDefault: false, isArchived: false, isUnnamed: true, totalTokens: 500_000 },
    ],
  );
});
