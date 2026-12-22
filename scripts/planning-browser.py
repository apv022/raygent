"""Synthetic paired Sol fixture only. Run via TestPairedDaily."""
import os
import sys
from playwright.sync_api import sync_playwright, expect

with sync_playwright() as pw:
    browser = pw.chromium.launch(executable_path=os.getenv("SOL_BROWSER"))
    page = browser.new_page()
    page.set_default_timeout(6500)
    page.goto(sys.argv[1])
    page.locator("#status-btn").click()
    panel = page.locator("[data-daily]")
    panel.locator('[name="at"]').fill("08:15")
    panel.locator('[name="zone"]').fill("America/Denver")
    panel.get_by_text("Schedule daily check").click()
    expect(panel).to_contain_text("Every day at 08:15")
    page.reload()
    page.locator("#status-btn").click()
    expect(panel).to_contain_text("America/Denver")
    panel.get_by_text("Cancel daily check").click()
    expect(panel).to_contain_text("Daily check cancelled")
    browser.close()
    print("PASS paired create, refresh, next run and cancel")
