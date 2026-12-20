import { copyText } from "@/lib/utils";

import assert from "node:assert/strict";
import test from "node:test";

for (const outcome of ["success", "denied", "threw"]) {
  test(`fallback clipboard clears temporary plaintext and restores focus on ${outcome}`, async (t) => {
    const saved = ["document", "window", "HTMLElement", "navigator"].map((key) => [
      key,
      Object.getOwnPropertyDescriptor(globalThis, key),
    ]);
    t.after(() => {
      for (const [key, descriptor] of saved) {
        if (descriptor) Object.defineProperty(globalThis, key, descriptor);
        else delete globalThis[key];
      }
    });

    class Element {
      isConnected = true;
      focus() {
        document.activeElement = this;
      }
    }
    const trigger = new Element();
    const area = Object.assign(new Element(), {
      isConnected: false,
      style: {},
      select() {
        this.selected = true;
      },
      remove() {
        this.isConnected = false;
      },
    });
    let copied = "";
    Object.defineProperty(globalThis, "navigator", { configurable: true, value: {} });
    globalThis.HTMLElement = Element;
    globalThis.window = { isSecureContext: false };
    globalThis.document = {
      activeElement: trigger,
      createElement: () => area,
      body: {
        appendChild(element) {
          element.isConnected = true;
        },
      },
      execCommand(command) {
        if (command === "copy") copied = area.value;
        if (outcome === "threw") throw new Error("copy unavailable");
        return outcome === "success";
      },
    };

    assert.equal(await copyText("local fixture"), outcome === "success");
    assert.equal(copied, "local fixture");
    assert.equal(area.selected, true);
    assert.equal(area.isConnected, false);
    assert.equal(area.value, "");
    assert.equal(document.activeElement, trigger);
  });
}
