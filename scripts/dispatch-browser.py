"""Optional paired fixture browser acceptance. Run through TestProjectStartAction."""
import os
import sys
from playwright.sync_api import sync_playwright, expect

url, project = sys.argv[1:]
with sync_playwright() as pw:
    browser = pw.chromium.launch(executable_path=os.getenv("SOL_BROWSER"))
    page = browser.new_page()
    page.set_default_timeout(7000)
    page.on("pageerror", lambda err: print(err))
    page.goto(url)
    page.locator("#text").fill("proposal")
    page.locator("#send").click()
    expect(page.locator("[data-review-coder]")).to_be_visible()
    parent = page.url

    def review():
        page.locator("[data-review-coder]").click()
        expect(page.locator("#dispatch-name")).to_have_value("Patch fixture")
        page.locator("#dispatch-project").fill(project)
        page.locator("#dispatch-submit").click()
        expect(page.locator("#dispatch-submit")).to_have_text("Approve and start")

    review()
    page.locator("#dispatch-close").click()
    expect(page.locator("[data-open-child]")).to_have_count(0)
    review()
    page.locator("#dispatch-submit").click()
    expect(page.locator("[data-open-child]")).to_be_visible()
    expect(page.locator("#coder-bar")).to_contain_text("running")
    assert page.url == parent
    page.locator("#text").fill("progress")
    page.locator("#send").click()
    expect(page.locator("#timeline")).to_contain_text("progress")
    page.reload()
    page.locator("[data-open-child]").click()
    page.locator("#cancel").click()
    page.goto(parent)
    page.reload()
    expect(page.locator("#coder-bar")).to_contain_text("cancelled")
    print("PASS owner dismissal, approval, live Chat, reload, open and cancel")
    browser.close()
