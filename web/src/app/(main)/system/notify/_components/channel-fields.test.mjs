import { parseIDs } from "./channel-fields.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("an empty filter is explicit and a non-empty filter preserves all positive IDs", () => {
  assert.deepEqual(parseIDs("   "), []);
  assert.deepEqual(parseIDs(" 1, 2  3\n4 "), [1, 2, 3, 4]);
});

test("malformed, duplicate or imprecise IDs cannot silently broaden the notification scope", () => {
  for (const text of [
    ",",
    "1,,2",
    "1,",
    "-1",
    "0",
    "1, nope",
    "2.3",
    "1e2",
    "0x12",
    "5 5",
    "5,005",
    "9007199254740992",
  ]) {
    assert.equal(parseIDs(text), null, text);
  }
});
