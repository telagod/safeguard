import { defaultJudge, initialJudgeCardState, judgeCardReducer } from "./judge-card.reducer.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("judgeCardReducer initializes and updates worker_public_egress_no_approval", () => {
  assert.equal(defaultJudge().enabled, false);
  assert.equal(defaultJudge().scope_review_enabled, false);
  assert.equal(defaultJudge().worker_public_egress_no_approval, false);
  const next = judgeCardReducer(initialJudgeCardState, {
    type: "configChanged",
    patch: { worker_public_egress_no_approval: true },
  });
  assert.equal(next.cfg.worker_public_egress_no_approval, true);
});
