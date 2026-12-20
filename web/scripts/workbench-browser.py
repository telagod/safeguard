"""Browser regressions for an isolated NEXT_PUBLIC_MOCK=1 static export.

Run only against a local test server. The tests use synthetic fixtures and
never approve a request, start a task, or modify a finding.
"""

import os
from urllib.parse import parse_qs, urlsplit

from playwright.sync_api import expect, sync_playwright

BASE = os.environ.get("SAFEGUARD_TEST_URL", "http://127.0.0.1:18791").rstrip("/")
assert urlsplit(BASE).hostname in ("127.0.0.1", "localhost", "::1")
TASK = "/function/tasks/detail?id=t-acme-web"
VIEWS = {
    "findings": ("findings", "retests", "report"),
    "progress": ("overview", "sessions", "intercept", "graph", "broadcast"),
    "resources": ("assets", "coverage", "credentials"),
}
DESTINATIONS = set("""
dashboard tasks findings assets approvals chat workspace briefings sync
traffic browser commands llm-records logs settings llm agents skills tools
mcp intercept asset-intercept notify chat-bridge
""".split())


def visit(page, path):
    page.goto(BASE + path, wait_until="domcontentloaded")
    page.locator("main").first.wait_for()


def named(page, role, name):
    return page.get_by_role(role, name=name, exact=True)


def search(page, hotkey="Control+k"):
    page.keyboard.press(hotkey)
    box = page.get_by_role("dialog").get_by_role("combobox")
    expect(box).to_be_focused()
    return box


def routes(page):
    visit(page, "/dashboard")
    expect(named(page, "heading", "Workbench")).to_be_visible()
    sidebar = page.locator("nav[aria-label='Primary navigation']:visible")
    links = sidebar.locator("a:visible").evaluate_all("(els) => els.map(el => el.pathname.replace(/[/]+$/, ''))")
    assert links[:6] == ["/dashboard", "/function/tasks", "/function/findings",
                         "/function/assets", "/system/intercept/approvals", "/chat"], links
    assert not page.locator("header [role=alert], header [aria-label^='Destination approvals'], header [aria-label='You are offline']").count()
    search(page)
    options = page.get_by_role("dialog").get_by_role("option")
    expect(options).to_have_count(len(DESTINATIONS))
    assert set(options.evaluate_all("(els) => els.map(el => el.dataset.value)")) == DESTINATIONS
    page.keyboard.press("Escape")
    expect(page.get_by_role("dialog")).to_have_count(0)
    for label, count in [("Audit center", 6), ("System Settings", 10)]:
        named(sidebar, "button", label + " · More").click()
        expect(page.get_by_role("menuitem")).to_have_count(count)
        page.keyboard.press("Escape")


def sidebar_columns(rail, collapsed=False):
    # Measure rendered content, not the enclosing grid cells. This also catches
    # a logo clipped by the rail or a separator wider than the menu.
    layout = rail.evaluate("""async root => {
        await document.fonts.ready;
        const panel = root.closest('[data-slot=sidebar-container]') || root;
        await Promise.all(panel.getAnimations().map(a => a.finished));
        const boxes = sel => [...root.querySelectorAll(sel)].filter(el => el.getClientRects().length)
            .map(el => el.getBoundingClientRect());
        const cx = r => r.left + r.width / 2;
        const cy = r => r.top + r.height / 2;
        const icons = boxes('[data-nav-icon] > *');
        const rows = boxes('[data-sidebar=menu-button]');
        const bounds = root.getBoundingClientRect();
        const first = boxes('[data-sidebar=menu-item]')[0];
        return {
            icons: icons.map(r => [cx(r), cy(r)]),
            centered: icons.every((r,i) => Math.abs(cy(r) - cy(rows[i])) < 1 &&
                r.left >= rows[i].left && r.right <= rows[i].right),
            labels: boxes('[data-nav-label]').map(r => r.left),
            actions: boxes('[data-sidebar=menu-action] svg, [data-nav-end] > *').map(cx),
            railCenter: cx(bounds),
            separators: boxes('[data-sidebar=separator]').map(r => [r.left, r.right]),
            edges: [first.left, first.right],
            overflow: root.scrollWidth - root.clientWidth,
        };
    }""")
    icons = layout["icons"]
    assert len(icons) == 11 and layout["centered"], layout
    assert max(abs(x - icons[0][0]) for x, _ in icons) < 1, layout
    assert layout["overflow"] <= 0 and layout["separators"] == [layout["edges"]] * 2, layout
    if collapsed:
        assert abs(icons[0][0] - layout["railCenter"]) < 1, layout
        assert not layout["labels"] and not layout["actions"], layout
    else:
        assert len(layout["labels"]) == 11 and len(layout["actions"]) >= 8, layout
        for column in (layout["labels"], layout["actions"]):
            assert max(column) - min(column) < 1, layout
    return icons


def sidebar_layout(page):
    rail = page.locator("[data-sidebar=sidebar]")
    trigger = page.locator("[data-sidebar=trigger]")
    for variant in ("floating", "inset", "sidebar"):
        page.context.add_cookies([{"name": "sidebar_variant", "value": variant, "url": BASE}])
        visit(page, "/dashboard")
        expect(page.locator("[data-slot=sidebar]")).to_have_attribute("data-variant", variant)
        expect(rail.locator("[data-sidebar=menu-badge]")).to_have_text("1")
        before = sidebar_columns(rail)
        top = trigger.bounding_box()
        assert abs(top["y"] + top["height"] / 2 - before[0][1]) < 1, variant
        tasks = named(rail, "link", "Tasks")
        tasks.focus()
        page.keyboard.press("Control+b")
        expect(trigger).to_have_attribute("aria-expanded", "false")
        expect(tasks).to_be_focused()
        assert sidebar_columns(rail, collapsed=True) == before, variant
        trigger.click()
        expect(trigger).to_have_attribute("aria-expanded", "true")
        assert sidebar_columns(rail) == before, variant

    page.context.add_cookies([{"name": "sidebar_collapsible", "value": "offcanvas", "url": BASE}])
    visit(page, "/dashboard")
    trigger.click()
    expect(page.locator("[data-slot=sidebar-container]")).to_have_attribute("inert", "")
    expect(named(rail, "link", "Tasks")).to_have_count(0)
    expect(rail).not_to_be_in_viewport()
    assert rail.locator("a").first.evaluate("el => { el.focus(); return document.activeElement !== el; }")
    trigger.click()
    expect(named(rail, "link", "Tasks")).to_be_visible()


def sidebar_mobile(page):
    page.set_viewport_size({"width": 320, "height": 568})
    visit(page, "/dashboard")
    trigger = page.locator("[data-sidebar=trigger]")
    rail = page.locator("[data-sidebar=sidebar][data-mobile=true]")
    trigger.click()
    expect(rail.locator("[data-sidebar=menu-badge]")).to_have_text("1")
    sidebar_columns(rail)
    expect(named(rail, "link", "System Settings")).to_be_in_viewport(ratio=1)
    expect(rail.locator("[data-sidebar=menu-action]")).to_have_count(6)
    assert rail.locator("[data-sidebar=menu-action]").evaluate_all("""items => items.every(el => {
        const action = el.getBoundingClientRect();
        const link = el.parentElement.querySelector('a').getBoundingClientRect();
        return action.width >= 44 && action.height >= 44 && action.left >= link.right;
    })""")
    named(rail, "button", "Close").click()
    expect(rail).not_to_be_visible()
    assert urlsplit(page.url).path.rstrip("/") == "/dashboard"
    named(page, "button", "More").click()
    named(rail, "button", "Workspace").click()
    named(rail, "link", "Workspace").click()
    page.wait_for_url("**/function/workspace/**")
    expect(rail).not_to_be_visible()


def object_search(page):
    visit(page, "/dashboard")
    expect(named(page, "heading", "Workbench")).to_be_visible()
    search(page, "Control+j").fill("acme")
    page.locator('[role=option][data-value="task-t-acme-web"]').click()
    expect(page.locator('[data-task-tab=findings]')).to_have_attribute("data-state", "active")
    assert parse_qs(urlsplit(page.url).query)["id"] == ["t-acme-web"]
    search(page).fill("injection")
    page.locator('[role=option][data-value="finding-f-1"]').click()
    expect(named(page, "tab", "Overview")).to_be_visible()
    assert parse_qs(urlsplit(page.url).query)["id"] == ["f-1"]
    search(page).fill("acme")
    asset = page.locator('[role=option][data-value^="asset-"]').first
    expect(asset).to_be_visible()
    selected = asset.get_attribute("data-value").split("-", 1)[1]
    asset.click()
    page.wait_for_url("**/function/assets/**asset_id=*")
    assert parse_qs(urlsplit(page.url).query)["asset_id"] == [selected]
    expect(page.locator("tbody tr")).to_have_count(1)
    page.go_back()
    expect(named(page, "tab", "Overview")).to_be_visible()
    page.go_forward()
    expect(page.locator("tbody tr")).to_have_count(1)
    assert parse_qs(urlsplit(page.url).query)["asset_id"] == [selected]


def workbench(page):
    visit(page, "/dashboard")
    expect(named(page, "heading", "Recent findings")).to_be_visible()
    expect(page.locator('a[href^="/function/findings/detail"][href*="?id="]')).to_have_count(8)
    scoring = named(page, "button", "How priorities are calculated")
    scoring.click()
    expect(named(page, "dialog", "How priorities are calculated")).to_contain_text("Scored automatically")
    page.keyboard.press("Escape")
    expect(scoring).to_be_focused()
    named(page, "link", "New task").first.click()
    expect(named(page, "dialog", "New task")).to_be_visible()
    expect(page.locator("input#name")).to_have_value("")
    assert "create" not in parse_qs(urlsplit(page.url).query)
    page.keyboard.press("Escape")
    expect(page.get_by_role("dialog")).to_have_count(0)
    page.reload()
    expect(named(page, "button", "New task")).to_be_visible()
    expect(page.get_by_role("dialog")).to_have_count(0)
    page.go_back()
    page.locator("a[href*='status=pending']").click()
    rows = page.locator("[data-inbox-row]")
    expect(rows).to_have_count(15)
    assert all("Pending" in text for text in rows.all_inner_texts())
    page.go_back()
    toggle = page.locator('[aria-controls="diagnostics"]')
    expect(toggle).to_have_attribute("aria-expanded", "false")
    toggle.click()
    expect(page.locator("#diagnostics")).to_contain_text("Activity feed")
    expect(page.locator("#diagnostics")).to_contain_text("Token usage")
    toggle.click()
    expect(page.locator("#diagnostics")).to_be_empty()


def approvals(page):
    visit(page, "/dashboard")
    page.locator("a[href$='?review=93']").click()
    row = page.locator('[data-pending] [data-approval-id="93"]')
    expect(row).to_have_attribute("aria-expanded", "true")
    expect(page.locator('[data-pending] [role="checkbox"][aria-checked=true]')).to_have_count(0)
    row.click()
    expect(row).to_have_attribute("aria-expanded", "false")
    visit(page, "/system/intercept/approvals?review=900009")
    expect(page.get_by_text("Request #900009 is no longer in the pending queue.")).to_be_visible()
    expect(page.locator('[data-pending] [data-approval-id][aria-expanded=true]')).to_have_count(0)
    visit(page, TASK)
    named(page, "button", "Pending approvals (1)").click()
    expect(page.locator("[data-task-tab=intercept]")).to_have_attribute("data-state", "active")
    expect(page.locator('[data-pending] [data-approval-id="93"]')).to_be_visible()


def legacy_tabs(page):
    for view, tabs in VIEWS.items():
        for tab in tabs:
            visit(page, TASK + "&tab=" + tab)
            expect(page.locator(f"[data-task-view={view}]")).to_have_attribute("aria-pressed", "true")
            expect(page.locator(f"[data-task-tab={tab}]")).to_have_attribute("data-state", "active")
            panel = page.locator('[role="tabpanel"][data-state=active]').first
            expect(panel).to_be_visible()
            expect(panel.locator(':scope > [aria-busy="true"]')).to_have_count(0)
            expect(panel).not_to_be_empty()
            assert not page.locator('header [aria-label^="Destination approvals"]').count()
    visit(page, TASK + "&approval=93")
    expect(page.locator("[data-task-tab=sessions]")).to_have_attribute("data-state", "active")


def inbox(page):
    visit(page, "/function/findings")
    rows = page.locator("[data-inbox-row]")
    expect(rows).to_have_count(17)
    selected = page.locator('[data-inbox-row][aria-current=true]')
    expect(rows.first).to_have_attribute("aria-current", "true")
    rows.first.focus()
    page.keyboard.press("j")
    expect(rows.nth(1)).to_have_attribute("aria-current", "true")
    page.keyboard.press("k")
    expect(rows.first).to_have_attribute("aria-current", "true")
    page.keyboard.press("ArrowDown")
    expect(rows.nth(1)).to_have_attribute("aria-current", "true")
    named(page, "button", "Next finding").click()
    expect(rows.nth(2)).to_have_attribute("aria-current", "true")
    named(page, "button", "Previous finding").click()
    expect(rows.nth(1)).to_have_attribute("aria-current", "true")
    assert selected.count() == 1
    rows.nth(3).focus()
    page.keyboard.press("ArrowDown")
    expect(rows.nth(4)).to_have_attribute("aria-current", "true")
    named(page, "button", "Next finding").focus()
    page.keyboard.press("Escape")
    expect(rows.nth(4)).to_be_focused()
    expect(page.get_by_role("region", name="View finding details")).to_contain_text("Evidence")
    named(page, "tab", "Table").click()
    expect(page.locator("tbody tr").first).to_be_visible()
    named(page, "tab", "By asset").click()
    expect(named(page, "tab", "By asset")).to_have_attribute("data-state", "active")
    page.go_back()
    expect(named(page, "tab", "Table")).to_have_attribute("data-state", "active")


def task_lists(page):
    visit(page, "/function/tasks")
    task = page.get_by_role("link", name="Acme external web & admin", exact=True)
    expect(task).to_be_visible()
    expect(named(page, "button", "List")).to_have_attribute("aria-pressed", "true")
    trigger = named(page, "button", "More actions · Task #t-vpn-edge")
    expect(named(page, "button", "Delete task")).to_have_count(0)
    for action in ("Archive task #t-vpn-edge", "Delete task"):
        trigger.click()
        popover = named(page, "dialog", "More actions · Task #t-vpn-edge")
        expect(named(popover, "button", "Pin task #t-vpn-edge")).to_be_enabled()
        named(popover, "button", action).click()
        confirm = page.get_by_role("alertdialog")
        expect(confirm).to_contain_text("t-vpn-edge")
        named(confirm, "button", "Cancel").click()
        expect(confirm).to_have_count(0)
        page.keyboard.press("Escape")
        expect(trigger).to_be_focused()
        expect(page.get_by_role("link", name="Perimeter enumeration", exact=True)).to_be_visible()
    named(page, "button", "More actions · Task #t-acme-web").click()
    expect(named(page, "button", "Archive task #t-acme-web")).to_be_disabled()
    page.keyboard.press("Escape")
    named(page, "checkbox", "Select task t-acme-web").click()
    named(page, "button", "Table").click()
    expect(page.locator("table")).to_be_visible()
    expect(named(page, "checkbox", "Select task t-acme-web")).to_be_checked()
    page.go_back()
    expect(named(page, "button", "List")).to_have_attribute("aria-pressed", "true")
    expect(named(page, "checkbox", "Select task t-acme-web")).to_be_checked()
    named(page, "button", "Clear selection").click()
    page.get_by_placeholder("Search description / goal / ID").fill("no-such-task-99123")
    expect(page.get_by_text("No matching tasks.", exact=False)).to_be_visible()
    named(page, "button", "Clear filters").click()
    expect(task).to_be_visible()


def mobile(page):
    visit(page, "/function/findings")
    rows = page.locator("[data-inbox-row]")
    expect(rows).to_have_count(17)
    row = rows.nth(11)
    row.evaluate("el => el.scrollIntoView({block:'center'})")
    before = row.evaluate("el => el.closest('ul').scrollTop")
    assert before > 0
    row.click()
    details = page.get_by_role("region", name="查看发现详情")
    expect(details).to_be_visible()
    expect(details).to_contain_text("证据")
    details.evaluate("el => {for (const n of el.querySelectorAll('*')) if (n.scrollHeight > n.clientHeight) n.scrollTop=n.scrollHeight}")
    back = named(page, "button", "返回发现列表")
    expect(back).to_be_in_viewport()
    back.click()
    expect(row).to_be_focused()
    expect(row).to_be_in_viewport()
    assert abs(before - row.evaluate("el => el.closest('ul').scrollTop")) < 3
    nav = page.locator('nav:visible').filter(has=page.locator('a[href^="/dashboard"]')).last
    nav.locator('a[href^="/function/tasks"]').click()
    task = page.get_by_role("link", name="Acme external web & admin", exact=True)
    expect(task).to_be_visible()
    box = task.bounding_box()
    assert 0 <= box["x"] and box["x"]+box["width"] <= page.viewport_size["width"]
    task.click()
    expect(page.locator('[data-task-view=findings]')).to_have_attribute('aria-pressed', 'true')
    expect(named(page, "button", "待审批（1）")).to_be_visible()
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth")


def settings(page):
    visit(page, "/system/settings")
    expect(named(page, "heading", "System status")).to_be_visible()
    expect(page.get_by_text("Agent isolation", exact=True)).to_be_visible()
    expect(page.get_by_text("Destination approvals are off for 1", exact=False)).to_be_visible()
    named(page, "button", "Traffic capture On").click()
    expect(page.get_by_test_id("dnslog-settings")).to_be_visible()
    assert urlsplit(page.url).fragment == "traffic"
    page.reload()
    expect(page.get_by_test_id("dnslog-settings")).to_be_visible()


def responsive(page):
    page.context.add_cookies([{"name": "theme_mode", "value": "dark", "url": BASE}])
    for width, height in [(320, 640), (812, 375), (1024, 768)]:
        page.set_viewport_size({"width": width, "height": height})
        visit(page, "/function/findings?status=pending")
        rows = page.locator("[data-inbox-row]")
        expect(rows).to_have_count(15)
        expect(rows.first).to_be_in_viewport()
        expect(page.locator("html")).to_have_attribute("data-theme-mode", "dark")
        assert page.evaluate("document.documentElement.scrollWidth <= innerWidth")
        tabs = page.locator('[role="tablist"]').first
        assert tabs.evaluate("el => el.getBoundingClientRect().right <= innerWidth"), (width, "tab overflow")
        toggle = page.locator('button[aria-controls="finding-filters"]')
        expect(toggle).to_be_visible()
        expect(toggle).to_contain_text("1")
        expect(toggle).to_have_attribute("aria-expanded", "false")
        toggle.click()
        advanced = page.locator('button[aria-controls="advanced-finding-filters"]')
        expect(advanced).to_be_visible()
        advanced.click()
        expect(page.locator("#advanced-finding-filters")).to_be_visible()
        toggle.click()
        expect(page.locator("#advanced-finding-filters")).not_to_be_visible()
        expect(rows.first).to_be_in_viewport()
        if width == 1024:
            expect(page.locator('section[aria-label] section[tabindex="-1"]')).to_be_visible()
        if width == 320:
            labels = page.locator("nav:visible a > span:last-child")
            assert labels.count() >= 4
            assert labels.evaluate_all("els => els.every(el => el.scrollWidth <= el.clientWidth + 1)")
        visit(page, TASK)
        views = page.locator("[data-task-view]")
        expect(views).to_have_count(3)
        assert views.evaluate_all("""els => els.every(el => {
            const bounds = el.getBoundingClientRect();
            return bounds.left >= 0 && bounds.right <= innerWidth && el.scrollWidth <= el.clientWidth + 1;
        })"""), (width, "task view overflow")


def main():
    tests = [routes, sidebar_layout, sidebar_mobile, object_search, workbench, approvals, legacy_tabs,
             inbox, task_lists, mobile, settings, responsive]
    failed = []
    with sync_playwright() as runner:
        browser = runner.chromium.launch(headless=True)
        for test in tests:
            if os.environ.get("SAFEGUARD_TEST_FILTER") and test.__name__ not in os.environ["SAFEGUARD_TEST_FILTER"].split(","):
                continue
            phone = test in (mobile, sidebar_mobile)
            language = "fr" if test is responsive else "zh-CN" if test is mobile else "en-US"
            context = browser.new_context(viewport={"width":390,"height":844} if phone else {"width":1440,"height":900},
                                          has_touch=phone, locale=language,
                                          service_workers="block", reduced_motion="reduce")
            context.route("**/*", lambda route: route.continue_() if route.request.url.startswith(BASE + "/") else route.abort())
            page = context.new_page()
            page.set_default_timeout(6000)
            errors = []
            page.on("pageerror", lambda exc: errors.append(str(exc)))
            try:
                test(page)
                assert not errors, errors
                print("OK", test.__name__)
            except Exception as exc:
                print("FAILED", test.__name__, type(exc).__name__, str(exc)[:420])
                print("page", urlsplit(page.url).path, "errors", [line[:115] for line in errors])
                failed.append(test.__name__)
            finally:
                context.close()
        browser.close()
    assert not failed, failed


if __name__ == "__main__":
    main()
