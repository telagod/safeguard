import ts from "typescript";

import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import test from "node:test";
import vm from "node:vm";

const sourceURL = new URL("../src/i18n/index.ts", import.meta.url);
const require = createRequire(sourceURL);
const code = ts.transpileModule(readFileSync(sourceURL, "utf8"), {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, esModuleInterop: true },
}).outputText;

async function load({
  saved = null,
  languages = ["en-US"],
  language = "en-US",
  blocked = false,
  server = false,
  missing = false,
} = {}) {
  const writes = [];
  let reloads = 0;
  const imports = [];
  const context = {
    exports: {},
    require(name) {
      imports.push(name);
      if (missing) throw new Error("Unavailable translation file");
      return require(name);
    },
  };
  if (!server) {
    context.document = { documentElement: { lang: "en" } };
    context.window = {
      localStorage: {
        getItem(key) {
          assert.equal(key, "safeguard.locale");
          if (blocked) throw new Error("Storage blocked");
          return saved;
        },
        setItem(key, value) {
          if (blocked) throw new Error("Storage blocked");
          writes.push([key, value]);
        },
      },
      navigator: { languages, language },
      location: {
        reload: () => {
          reloads++;
        },
      },
    };
  }
  await vm.runInNewContext(`(async () => {\n${code}\n})()`, context, { filename: "i18n/index.js" });
  return { api: context.exports, document: context.document, imports, writes, reloads: () => reloads };
}

test("static export remains English and unknown keys fall back safely", async () => {
  const { api } = await load({ server: true });
  assert.equal(api.locale, "en");
  assert.equal(api.intlLocale, "en-US");
  assert.equal(api.t("Unknown {value}", { value: 3 }), "Unknown 3");
});

test("saved Chinese preference wins and sets the document and Intl locale", async () => {
  const { api, document } = await load({ saved: "zh-CN", languages: ["tr-TR"] });
  assert.equal(api.locale, "zh-CN");
  assert.equal(api.intlLocale, "zh-CN");
  assert.equal(document.documentElement.lang, "zh-CN");
  assert.equal(api.t("Language"), "语言");
  assert.equal(api.t("{count} tasks", { count: 3 }), "3 个任务");
  assert.equal(api.t("Task #{id}"), "任务 #{id}");
  assert.equal(api.t("constructor"), "constructor");
  assert.equal(api.t("toString"), "toString");
  assert.equal(api.t("__proto__"), "__proto__");
  assert.equal(api.t("{count} tasks", Object.create({ count: 3 })), "{count} 个任务");
});

test("Chinese browser tags, fallback languages, invalid preferences and blocked storage", async () => {
  for (const tag of ["zh", "zh-CN", "zh-SG", "zh-Hans-CN", "ZH-cn"]) {
    assert.equal((await load({ languages: [tag] })).api.locale, "zh-CN");
  }
  assert.equal((await load({ saved: "invalid", languages: ["de-DE", "zh-CN"] })).api.locale, "zh-CN");
  assert.equal((await load({ blocked: true, languages: ["zh-CN"] })).api.locale, "zh-CN");
  assert.equal((await load({ languages: null, language: "zh-CN" })).api.locale, "zh-CN");
  assert.equal((await load({ languages: [], language: "zh-CN" })).api.locale, "en");
  assert.equal((await load({ languages: ["de-DE"] })).api.locale, "en");
});

test("saved Brazilian Portuguese preference wins and sets the document and Intl locale", async () => {
  const { api, document } = await load({ saved: "pt-BR", languages: ["tr-TR"] });
  assert.equal(api.locale, "pt-BR");
  assert.equal(api.intlLocale, "pt-BR");
  assert.equal(document.documentElement.lang, "pt-BR");
  assert.equal(api.t("Language"), "Idioma");
  assert.equal(api.t("{count} tasks", { count: 3 }), "3 tarefas");
  assert.equal(api.t("Task #{id}", { id: 7 }), "Tarefa #7");
  assert.equal(api.t("constructor"), "constructor");
  assert.equal(api.t("__proto__"), "__proto__");
});

test("Portuguese browser tags, fallback languages and blocked storage", async () => {
  for (const tag of ["pt", "pt-BR", "pt-PT", "PT-br"]) {
    assert.equal((await load({ languages: [tag] })).api.locale, "pt-BR");
  }
  assert.equal((await load({ saved: "invalid", languages: ["de-DE", "pt-BR"] })).api.locale, "pt-BR");
  assert.equal((await load({ blocked: true, languages: ["pt-BR"] })).api.locale, "pt-BR");
  assert.equal((await load({ languages: null, language: "pt-BR" })).api.locale, "pt-BR");
  assert.equal((await load({ languages: [], language: "pt-BR" })).api.locale, "en");
});

test("saved French preference wins and sets the document and Intl locale", async () => {
  const { api, document } = await load({ saved: "fr", languages: ["tr-TR"] });
  assert.equal(api.locale, "fr");
  assert.equal(api.intlLocale, "fr-FR");
  assert.equal(document.documentElement.lang, "fr");
  assert.equal(api.t("Language"), "Langue");
  assert.equal(api.t("{count} tasks", { count: 3 }), "3 tâches");
  assert.equal(api.t("Task #{id}", { id: 7 }), "Tâche #7");
  assert.equal(api.t("constructor"), "constructor");
  assert.equal(api.t("__proto__"), "__proto__");
});

test("French browser tags, fallback languages and blocked storage", async () => {
  for (const tag of ["fr", "fr-FR", "fr-CA", "fr-BE", "FR-ch"]) {
    assert.equal((await load({ languages: [tag] })).api.locale, "fr");
  }
  assert.equal((await load({ saved: "invalid", languages: ["de-DE", "fr-FR"] })).api.locale, "fr");
  assert.equal((await load({ blocked: true, languages: ["fr-FR"] })).api.locale, "fr");
  assert.equal((await load({ languages: null, language: "fr-FR" })).api.locale, "fr");
  assert.equal((await load({ languages: [], language: "fr-FR" })).api.locale, "en");
});

test("existing English and Turkish preferences and formatting are preserved", async () => {
  const english = (await load({ saved: "en", languages: ["zh-CN"] })).api;
  const turkish = (await load({ saved: "tr", languages: ["zh-CN"] })).api;
  assert.equal(english.locale, "en");
  assert.equal(english.t("Language"), "Language");
  assert.equal(turkish.locale, "tr");
  assert.equal(turkish.intlLocale, "tr-TR");
  assert.equal(turkish.t("Language"), "Dil");
  assert.equal((await load({ languages: ["tr-TR"] })).api.locale, "tr");
});

test("switching persists the existing storage key and reloads once", async () => {
  const state = await load();
  state.api.setLocale("en");
  assert.equal(state.reloads(), 0);
  state.api.setLocale("zh-CN");
  assert.deepEqual(state.writes, [["safeguard.locale", "zh-CN"]]);
  assert.equal(state.reloads(), 1);
  const blocked = await load({ blocked: true });
  assert.doesNotThrow(() => blocked.api.setLocale("zh-CN"));
  assert.equal(blocked.reloads(), 1);
});

test("switching to Brazilian Portuguese persists the locale and reloads once", async () => {
  const state = await load();
  state.api.setLocale("pt-BR");
  assert.deepEqual(state.writes, [["safeguard.locale", "pt-BR"]]);
  assert.equal(state.reloads(), 1);
});

test("switching to French persists the locale and reloads once", async () => {
  const state = await load();
  state.api.setLocale("fr");
  assert.deepEqual(state.writes, [["safeguard.locale", "fr"]]);
  assert.equal(state.reloads(), 1);
});

test("only the selected dictionary loads and prerendering needs no dictionary", async () => {
  assert.deepEqual((await load({ server: true })).imports, []);
  assert.deepEqual((await load({ saved: "en" })).imports, []);
  for (const saved of ["tr", "zh-CN", "vi", "pt-BR", "fr"]) {
    const { api, imports } = await load({ saved });
    assert.equal(api.locale, saved);
    assert.deepEqual(imports, [`./locales/${saved}.json`]);
    assert.notEqual(api.t("Language"), "Language");
  }
});

test("unavailable translations fall back to English and allow retry without losing the saved language", async () => {
  const state = await load({ saved: "zh-CN", missing: true });
  assert.deepEqual(state.imports, ["./locales/zh-CN.json"]);
  assert.equal(state.api.locale, "en");
  assert.equal(state.document.documentElement.lang, "en");
  assert.equal(state.api.intlLocale, "en-US");
  assert.equal(state.api.t("Task #{id}", { id: 42 }), "Task #42");
  assert.deepEqual(state.writes, []);
  state.api.setLocale("zh-CN");
  assert.equal(state.reloads(), 1);
});
