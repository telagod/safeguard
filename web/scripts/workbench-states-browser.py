"""Integration checks for an isolated, non-mock static web build.

All API responses below are synthetic. The browser is restricted to a local
static server, and no API requests leave Playwright.
"""
import os
from collections import Counter
from urllib.parse import parse_qs, urlsplit

from playwright.sync_api import expect, sync_playwright

BASE = os.environ.get("SAFEGUARD_TEST_URL", "http://127.0.0.1:18791").rstrip("/")
assert urlsplit(BASE).hostname in ("127.0.0.1", "localhost", "::1")
NOW = "2026-12-09T08:00:00Z"


def named(page, role, name):
    return page.get_by_role(role, name=name, exact=True)


class Fixture:
    def __init__(self):
        self.responses = {
            "auth/status": {"initialized": True},
            "companies": [{"id": 1, "name": "Sample A"}, {"id": 2, "name": "Sample B"}],
            "settings": {"workers": 3, "traffic_capture": True, "noise_profile": "off"},
            "health": {"ok": True, "service": "test", "version": "test",
                       "isolation": {"mode": "degraded", "reason": "synthetic check"}},
            "target-gate/posture": {"ungated_unfinished_tasks": 2, "explicit_opt_out_tasks": 1, "observed_at": NOW},
            "task-categories": {"categories": []},
            "tasks": {"tasks": [], "active": ""},
            "assets/categories": {"high_priority_count": 0, "high_priority_assets": [], "total_all": 4, "categories": []},
            "exploration/findings/stats": {"total": 0, "pending": 0, "submitted": 0, "accepted": 0, "critical": 0,
                                           "high": 0, "medium": 0, "low": 0, "tasks": [], "vulnclasses": []},
            "exploration/findings": {"items": [], "total": 0, "page": 1, "page_size": 20},
            "intercept/history": {"items": [], "total": 0},
            "intercept/pending": {"pending": []},
            "intercept/pending-summary": {"total": 0},
            "navigation/search": {"items": []},
        }
        self.preview = {"total": 0, "pending": []}
        self.status = {}
        self.calls = []
        self.errors = []
        self.writes = []

    def respond(self, route):
        request = route.request
        url = urlsplit(request.url)
        if not request.url.startswith(BASE + "/"):
            route.abort()
            return
        if not url.path.startswith("/api/"):
            route.continue_()
            return
        path = url.path[5:]
        params = parse_qs(url.query)
        self.calls.append((path, params))
        response = self.responses.get(path, {})
        if path == "intercept/pending-summary" and params.get("preview") == ["1"]:
            response = self.preview
        if request.method != "GET":
            self.writes.append(path)
            assert path in ("auth/init", "auth/login")
            response = {"token": "browser-only"}
        code = self.status.get(path, 200)
        if code >= 400:
            response = {"error": "Simulated unavailable"}
        route.fulfill(status=code, json=response)

    def counts(self):
        return Counter(path for path, _ in self.calls)


def open_page(browser, authenticated=True, width=1366, lang="en-US"):
    fixture = Fixture()
    ctx = browser.new_context(locale=lang, viewport={"width": width, "height": 864},
                              service_workers="block", reduced_motion="reduce")
    if authenticated:
        ctx.add_init_script("localStorage.setItem('safeguard_token', 'browser-only')")
    ctx.route("**/*", fixture.respond)
    page = ctx.new_page()
    page.set_default_timeout(7500)
    page.on("pageerror", lambda exc: fixture.errors.append(str(exc)))
    return page, fixture


def visit(page, path):
    page.goto(BASE + path, wait_until="domcontentloaded")


def complete(page, fixture, writes=None):
    assert fixture.writes == (writes or []), fixture.writes
    assert not fixture.errors, fixture.errors
    page.context.close()


def setup(browser):
    page, fixture = open_page(browser, authenticated=False, width=390)
    fixture.status["auth/status"] = 503
    visit(page, "/setup")
    expect(named(page, "heading", "Cannot confirm initialization state")).to_be_visible()
    expect(page.locator("form")).to_have_count(0)
    del fixture.status["auth/status"]
    fixture.responses["auth/status"] = {}
    with page.expect_response(lambda r: urlsplit(r.url).path == "/api/auth/status" and r.status == 200):
        named(page, "button", "Retry").click()
    expect(named(page, "heading", "Cannot confirm initialization state")).to_be_visible()
    expect(page.locator("form")).to_have_count(0)
    fixture.responses["auth/status"] = {"initialized": False}
    visit(page, "/setup")
    expect(page.locator("#setup-token")).to_have_attribute("type", "password")
    page.locator("#setup-token").fill("setup-fixture")
    page.locator("#password").fill("example-only-123")
    page.locator("#confirm").fill("example-only-456")
    page.locator("button[type=submit]").click()
    expect(page.locator("form").get_by_role("alert")).to_contain_text("do not match")
    assert not fixture.writes
    page.locator("#confirm").fill("example-only-123")
    page.locator("button[type=submit]").click()
    expect(named(page, "heading", "Workbench")).to_be_visible()
    expect(page.get_by_text("Before your first task")).to_be_visible()
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth")
    complete(page, fixture, ["auth/init"])


def login(browser):
    page, fixture = open_page(browser, authenticated=False)
    visit(page, "/setup")
    expect(named(page, "heading", "Sign in")).to_be_visible()
    expect(page.locator("#setup-token")).to_have_count(0)
    page.locator("#password").fill("example-only-123")
    expect(page.locator("button[type=submit]")).to_be_disabled()
    named(page, "button", "Terms of Use").click()
    expect(page.get_by_role("dialog")).to_be_visible()
    page.keyboard.press("Escape")
    page.locator("#agree-terms").click()
    page.locator("button[type=submit]").click()
    expect(named(page, "heading", "Workbench")).to_be_visible()
    complete(page, fixture, ["auth/login"])


def queue(browser):
    page, fixture = open_page(browser)
    visit(page, "/dashboard")
    expect(named(page, "heading", "Workbench")).to_be_visible()
    expect(page.get_by_text("No pending interception approvals")).to_be_visible()
    assert fixture.counts()["intercept/pending-summary"] == 1
    assert ("intercept/pending-summary", {"preview": ["1"]}) in fixture.calls
    assert ("assets/categories", {"view": ["summary"]}) in fixture.calls
    assert ("exploration/findings", {"view": ["summary"]}) in fixture.calls
    assert ("tasks", {"view": ["summary"]}) in fixture.calls
    # The workbench health column intentionally loads activity/system metrics.
    # The full pending list and target-gate posture remain off the dashboard.
    for endpoint in ["intercept/pending", "target-gate/posture"]:
        assert not fixture.counts()[endpoint], endpoint
    visit(page, "/system/intercept/approvals")
    expect(page.locator("h1")).to_contain_text("Approval records")
    page.wait_for_load_state("networkidle")
    assert fixture.counts()["intercept/pending-summary"] == 1
    assert fixture.counts()["intercept/pending"] == 1
    visit(page, "/function/tasks")
    expect(named(page, "button", "New task")).to_be_visible()
    page.wait_for_load_state("networkidle")
    assert ("intercept/pending-summary", {}) in fixture.calls
    assert fixture.counts()["intercept/pending"] == 1
    complete(page, fixture)


def task_queue(browser):
    page, fixture = open_page(browser)
    fixture.responses.update({
        "tasks/26": {"id": "26", "name": "Local review", "status": "paused", "created_at": NOW,
                     "description": "Example", "goal": "", "llm_profile_ids": [], "source_task_ids": []},
        "tasks/26/scope": {"scope": []},
        "stats": {"active_task": {"id": "26", "engine_mode": "paused"}},
        "llm/profiles": {"profiles": []},
        "intercept/task/26": {"items": [], "total": 0},
        "intercept/task/26/pending-summary": {"total": 1, "agents": [{"agent_name": "review", "count": 1}]},
        "intercept/pending": {"pending": [{"id": 8, "task_id": "26", "tool_name": "Preview", "agent_name": "review",
                                            "status": "pending", "created_at": NOW, "tool_input": {}, "reason": "sample"}]},
    })
    fixture.status["intercept/pending-summary"] = 503
    visit(page, "/function/tasks/detail?id=26&tab=intercept")
    expect(page.locator('[data-pending] [data-approval-id="8"]')).to_be_visible()
    expect(named(page, "button", "Pending approvals (1)")).to_be_visible()
    assert fixture.counts()["intercept/pending-summary"] >= 1
    assert all(q == {"task_id": ["26"]} for path, q in fixture.calls if path == "intercept/pending")
    assert fixture.counts()["intercept/pending"] >= 1
    assert not fixture.counts()["intercept/history"]
    complete(page, fixture)


def session_change(browser):
    page, fixture = open_page(browser, authenticated=False)
    visit(page, "/login")
    expect(named(page, "heading", "Sign in")).to_be_visible()
    page.evaluate("localStorage.setItem('safeguard_token', 'first-test-session')")
    visit(page, "/system/intercept/approvals")
    expect(page.locator("h1")).to_contain_text("Approval records")
    other = page.context.new_page()
    other.route(BASE + "/session-fixture", lambda route: route.fulfill(content_type="text/html", body="<title>Test</title>"))
    other.goto(BASE + "/session-fixture")
    other.evaluate("localStorage.setItem('safeguard_token', 'next-test-session')")
    expect(named(page, "heading", "Workbench")).to_be_visible()
    expect(page.locator("h1")).not_to_contain_text("Approval records")
    other.evaluate("localStorage.removeItem('safeguard_token')")
    expect(named(page, "heading", "Sign in")).to_be_visible()
    complete(page, fixture)


def recover(browser):
    page, fixture = open_page(browser)
    fixture.status = {"assets/categories": 503, "intercept/pending-summary": 503, "tasks": 503}
    visit(page, "/dashboard")
    expect(page.get_by_text("Some data could not be refreshed.", exact=False)).to_be_visible()
    expect(page.get_by_text("No pending P0/P1 exposure surfaces")).to_have_count(0)
    expect(page.get_by_text("No pending interception approvals")).to_have_count(0)
    expect(page.get_by_text("Before your first task")).to_have_count(0)
    fixture.status.clear()
    named(page, "button", "Retry").first.click()
    expect(page.get_by_text("No pending P0/P1 exposure surfaces")).to_be_visible()
    expect(page.get_by_text("Before your first task")).to_be_visible()
    expect(page.get_by_text("No pending interception approvals")).to_be_visible()
    fixture.status["settings"] = 503
    visit(page, "/system/settings/#traffic")
    expect(page.get_by_text("Failed to load settings.")).to_be_visible()
    expect(page.get_by_role("switch")).to_have_count(0)
    fixture.status.clear()
    named(page, "button", "Retry").click()
    expect(page.get_by_test_id("dnslog-settings")).to_be_visible()
    visit(page, "/system/settings")
    expect(page.get_by_text("Degraded", exact=True)).to_be_visible()
    expect(page.get_by_text("Destination approvals are off for 2", exact=False)).to_be_visible()
    assert not page.locator("header [role=alert], header [aria-label^='Destination approvals']").count()
    complete(page, fixture)


def search(browser):
    page, fixture = open_page(browser)
    visit(page, "/dashboard")
    named(page, "button", "Switch company").click()
    page.get_by_role("option").filter(has_text="Sample A").click()
    page.wait_for_load_state("networkidle")
    for path, key in [("exploration/findings", "company"), ("tasks", "company"), ("assets/categories", "company_id")]:
        assert any(p == path and query.get(key) == ["1"] for p, query in fixture.calls), path
    fixture.status["navigation/search"] = 403
    named(page, "button", "Search").click()
    box = page.get_by_role("dialog").get_by_role("combobox")
    box.fill("example")
    expect(page.get_by_text("You do not have permission to search records.")).to_be_visible()
    assert ("navigation/search", {"q": ["example"], "company": ["1"]}) in fixture.calls
    fixture.status.clear()
    fixture.responses["navigation/search"] = {"items": [{"kind": "task", "id": "123", "label": "Example task"}]}
    named(page, "button", "Retry").click()
    expect(page.get_by_text("Example task")).to_be_visible()
    box.fill("e")
    expect(page.get_by_text("Example task")).to_have_count(0)
    page.keyboard.press("Escape")
    complete(page, fixture)


def languages(browser):
    page, fixture = open_page(browser, lang="vi-VN")
    visit(page, "/dashboard")
    expect(named(page, "heading", "Bàn làm việc")).to_be_visible()
    for locale, title in [
        ("zh-CN", "工作台"), ("en", "Workbench"), ("fr", "Espace de travail"),
        ("pt-BR", "Painel de trabalho"), ("tr", "Çalışma paneli"), ("vi", "Bàn làm việc"),
    ]:
        page.evaluate("code => localStorage.setItem('safeguard.locale', code)", locale)
        page.reload()
        expect(named(page, "heading", title)).to_be_visible()
        expect(page.locator("html")).to_have_attribute("lang", locale)
        expect(page.locator("nav:visible").get_by_role("link", name=title, exact=True)).to_be_visible()
        rail = page.locator("[data-sidebar=sidebar]")
        toggles = rail.locator('nav [data-sidebar=menu-action][aria-expanded]:not([aria-haspopup])')
        expect(toggles).to_have_count(3)
        for toggle in toggles.all():
            if toggle.get_attribute("aria-expanded") != "true":
                toggle.click()
        labels = rail.locator("[data-nav-label], [data-sidebar=menu-sub-button] span")
        expect(labels).to_have_count(14)
        assert labels.evaluate_all("els => els.every(el => el.scrollWidth <= el.clientWidth + 1)"), locale
    complete(page, fixture)


def main():
    failed = []
    with sync_playwright() as p:
        browser = p.chromium.launch(headless=True)
        for case in (setup, login, queue, task_queue, session_change, recover, search, languages):
            try:
                case(browser)
                print("OK", case.__name__)
            except Exception as exc:
                print("FAILED", case.__name__, type(exc).__name__, str(exc)[:380])
                failed.append(case.__name__)
        browser.close()
    assert not failed, failed


if __name__ == "__main__":
    main()
