import { snapshotReader } from "./snapshot.ts";
import assert from "node:assert/strict";
import test from "node:test";

const deferred = () => {
  let resolve;
  const promise = new Promise((done) => {
    resolve = done;
  });
  return { promise, resolve };
};

test("slow history shares one read across ticks while the pending list keeps updating", async () => {
  const slow = deferred();
  const attempts = [];
  const actions = [];
  const history = snapshotReader(
    (signal) => {
      attempts.push(signal);
      return slow.promise;
    },
    (s) => actions.push(s),
  );
  let pendingCount = 0;
  let pendingState;
  const pending = snapshotReader(
    async () => ++pendingCount,
    (s) => {
      pendingState = s;
    },
  );
  const initial = history.refresh();
  await pending.refresh();
  for (let i = 0; i < 3; i++) {
    assert.equal(history.refresh(), initial);
    await pending.refresh();
  }
  assert.equal(pendingState.value, 4);
  assert.equal(attempts.length, 1);
  slow.resolve([1, 2]);
  await initial;
  assert.deepEqual(actions.at(-1).value, [1, 2]);
  assert.ok(actions.at(-1).updatedAt);
});

test("an out-of-order company response cannot replace a newer company or revive the old selection", async () => {
  const slow = deferred();
  let aSignal;
  let visible;
  const old = snapshotReader(
    (signal) => {
      aSignal = signal;
      return slow.promise;
    },
    (s) => {
      visible = s.value;
    },
  );
  const waiting = old.refresh();
  await Promise.resolve();
  old.dispose();
  const current = snapshotReader(
    async () => ["B"],
    (s) => {
      visible = s.value;
    },
  );
  await current.refresh();
  assert.equal(aSignal.aborted, true);
  slow.resolve(["A"]);
  await waiting;
  assert.deepEqual(visible, ["B"]);
});

test("mutation invalidates an older read, even when the transport ignores abort", async () => {
  const slow = deferred();
  let attempt = 0;
  let last;
  const reader = snapshotReader(
    () => (++attempt === 1 ? slow.promise : Promise.resolve("new")),
    (s) => {
      last = s;
    },
  );
  const first = reader.refresh();
  await Promise.resolve();
  await reader.refresh(true);
  slow.resolve("old");
  await first;
  assert.equal(last.value, "new");
  assert.equal(last.error, undefined);
});

test("a timeout has no initial value, keeps last success on later failure, then recovers", async () => {
  const none = deferred().promise;
  let attempt = 0;
  let last;
  const reader = snapshotReader(
    () => (++attempt % 2 ? none : Promise.resolve([])),
    (s) => {
      last = s;
    },
    5,
  );
  await reader.refresh();
  assert.equal(last.value, undefined);
  assert.equal(last.error.message, "Timeout");
  assert.equal(last.updatedAt, undefined);
  await reader.refresh();
  assert.deepEqual(last.value, []);
  const time = last.updatedAt;
  await reader.refresh();
  assert.equal(last.updatedAt, time);
  assert.deepEqual(last.value, []);
  assert.equal(last.error.message, "Timeout");
  await reader.refresh();
  assert.equal(last.error, undefined);
});
