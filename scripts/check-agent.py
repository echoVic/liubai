"""Agent changes in the open editor: run against -web with its own data directory.

python3 scripts/check-agent.py http://127.0.0.1:<port>
Requires Python Playwright and Chrome (or PLAYWRIGHT_CHANNEL).
"""
from playwright.sync_api import expect, sync_playwright
from checklib import api, base_url, evidence, launch, save_failure, wait_state

BASE = base_url()
ARTIFACTS = evidence("liubai-agent-qa-")
# The user counts as typing for 3 seconds after their last change.
IDLE = 3500


def agent(page, command, args):
    """Ask the page for a change, as Liubai does for the liubai command."""
    return page.evaluate("request => window.liubaiAgentApply(request)", {"agent": "Claude Code", "command": command, "args": args})


def run(page):
    page.goto(BASE)
    editor = page.locator(".cm-content")
    toast = page.locator("#toast")
    expect(editor).to_be_visible()
    current = api(page, "State")["current"]
    # A document for the agent to change beside the open one; a new one is not shown.
    other = agent(page, "new", {"title": "另一篇", "content": "另一篇的正文"})
    assert not other.get("error"), other
    other_id = other["reply"]["id"]
    expect(toast).to_be_hidden()

    # While the user types, the agent has to wait.
    editor.click()
    page.keyboard.type("字")
    refused = agent(page, "append", {"id": current["id"], "content": "追加的内容"})
    assert "过几秒再试" in refused.get("error", {}).get("message", "") and refused["error"]["code"] == "busy", refused
    # Saved, it still counts as typing for 3 seconds.
    expect(page.locator("#save-status")).to_have_text("草稿已保存")
    refused = agent(page, "append", {"id": current["id"], "content": "追加的内容"})
    assert "过几秒再试" in refused.get("error", {}).get("message", "") and refused["error"]["code"] == "busy", refused
    expect(editor).not_to_contain_text("追加的内容")

    # Three seconds later it may append, and the user hears of it.
    page.wait_for_timeout(IDLE)
    appended = agent(page, "append", {"id": current["id"], "content": "追加的内容"})
    assert not appended.get("error") and appended["reply"]["change"], appended
    expect(editor.locator(".cm-line").last).to_have_text("追加的内容")
    expect(toast).to_be_visible()
    expect(toast).to_contain_text("Claude Code")
    expect(toast.get_by_role("button", name="撤回", exact=True)).to_be_visible()
    assert api(page, "State")["current"]["content"].endswith("追加的内容")

    # The append is an undo step of its own, between the user's.
    editor.click()
    page.keyboard.press("Meta+z")
    expect(editor).not_to_contain_text("追加的内容")
    expect(editor).to_contain_text("字")
    page.keyboard.press("Meta+Shift+z")
    expect(editor).to_contain_text("追加的内容")

    # Undo in the toast takes the change back, in the editor and in the document.
    toast.get_by_role("button", name="撤回", exact=True).click()
    expect(toast).to_have_text("已撤回")
    wait_state(page, lambda state: "追加的内容" not in state["current"]["content"] and "字" in state["current"]["content"])
    expect(editor).not_to_contain_text("追加的内容")
    expect(editor).to_contain_text("字")

    # A rewrite needs the revision the document has now.
    page.wait_for_timeout(IDLE)
    text = "# 改写后的文稿\n\n新的内容"
    stale = agent(page, "write", {"id": current["id"], "revision": current["revision"], "content": text})
    assert stale.get("error", {}).get("code") == "stale_revision", stale
    written = agent(page, "write", {"id": current["id"], "revision": api(page, "State")["current"]["revision"], "content": text})
    assert not written.get("error"), written
    expect(editor).to_contain_text("新的内容")
    expect(editor).not_to_contain_text("字")
    expect(page.locator("#doc-title")).to_have_text("改写后的文稿")
    expect(toast).to_contain_text("Claude Code 改写了这篇")

    # Renaming the open draft changes its title, not its text.
    renamed = agent(page, "rename", {"id": current["id"], "title": "周报"})
    assert not renamed.get("error"), renamed
    expect(page.locator("#doc-title")).to_have_text("周报")
    expect(toast).to_contain_text("Claude Code 改了这篇的标题")
    expect(editor).to_contain_text("新的内容")
    assert api(page, "State")["current"]["title"] == "周报"

    # A change to another document moves it to the top of the sidebar, and says nothing.
    expect(toast).to_be_hidden(timeout=6000)
    page.locator("#sidebar-button").click()
    rows = page.locator("#drawer-list .recent-item")
    expect(rows.first).to_have_attribute("data-search-key", current["id"] + ":recent")
    elsewhere = agent(page, "append", {"id": other_id, "content": "给另一篇追加"})
    assert not elsewhere.get("error"), elsewhere
    expect(rows.first).to_have_attribute("data-search-key", other_id + ":recent")
    page.wait_for_timeout(300)
    expect(toast).to_be_hidden()
    expect(editor).not_to_contain_text("给另一篇追加")

    # Deleting the open document opens another, and the sidebar drops it.
    deleted = agent(page, "delete", {"id": current["id"]})
    assert not deleted.get("error"), deleted
    expect(page.locator("#doc-title")).to_have_text("另一篇")
    expect(editor).to_contain_text("给另一篇追加")
    expect(page.locator(f'#drawer-list [data-search-key="{current["id"]}:recent"]')).to_have_count(0)
    expect(toast).to_contain_text("Claude Code 删除了「周报」")
    assert api(page, "State")["current"]["id"] == other_id
    page.screenshot(path=str(ARTIFACTS / "agent-delete.png"))
    print("PASS: typing holds the agent off, append with toast and undo step, Undo, stale write, rename, other document, delete")


with sync_playwright() as p:
    browser = launch(p.chromium)
    context = browser.new_context(locale="zh-CN", viewport={"width": 1120, "height": 820})
    errors = []
    page = context.new_page()
    page.on("pageerror", lambda error: errors.append(str(error)))
    try:
        run(page)
        assert not errors, errors
    except Exception:
        save_failure(ARTIFACTS, page, errors)
        raise
    finally:
        browser.close()
