import { chooseSelect } from "./browser-ui";
import { test, expect } from "@playwright/test";
import { spawn, execFileSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createInterface } from "node:readline";

const exe = join(
  mkdtempSync(join(tmpdir(), "tv-prompt-")),
  process.platform === "win32" ? "prompts.exe" : "prompts",
);
test.beforeAll(() => {
  test.setTimeout(120000);
  execFileSync("go", ["test", "-c", "-o", exe, "../internal/vault"]);
});
for (const mode of ["code", "qr"])
  test(`Telegram ${mode}: resume a pending sign-in`, async ({ page }) => {
    const child = spawn(exe, ["-test.run=^TestBrowserPromptServer$"], {
      env: {
        ...process.env,
        TV_TEST_PROMPT: mode,
        TV_SETUP_TOKEN: "test-setup-token-01234567890123456789",
      },
    });
    try {
      const lines = createInterface({ input: child.stdout });
      const url = (await lines[Symbol.asyncIterator]().next()).value as string;
      expect(url).toMatch(/^http:\/\/127\.0\.0\.1:\d+$/);
      await page.goto(url);
      await chooseSelect(page, page.getByLabel("Language"), "en");
      await page
        .getByLabel(/Setup token/)
        .fill("test-setup-token-01234567890123456789");
      await page.getByLabel(/Admin password/).fill(randomUUID());
      await page.locator(".access button").click();
      if (mode === "qr") {
        const qr = page.getByAltText("Telegram QR");
        await expect(qr).toBeVisible();
        // A visible <img> can still be broken. Verify the actual embedded
        // PNG decodes, then exercise the upstream token refresh through SSE.
        const loaded = () =>
          qr.evaluate(
            (el: HTMLImageElement) =>
              el.complete &&
              el.naturalWidth === 328 &&
              el.naturalHeight === 328,
          );
        await expect.poll(loaded).toBe(true);
        const first = await qr.getAttribute("src");
        await page.reload();
        await expect(qr).toHaveAttribute("src", first!);
        await expect.poll(loaded).toBe(true);
        child.stdin.write("r");
        await expect(qr).not.toHaveAttribute("src", first!);
        await expect.poll(loaded).toBe(true);
        await page.screenshot({
          animations: "disabled",
          path: test.info().outputPath("telegram-qr.png"),
          fullPage: true,
        });
        await page.getByRole("button", { name: "Cancel", exact: true }).click();
        await expect(page.getByAltText("Telegram QR")).not.toBeVisible();
        return;
      }
      for (const [name, value] of [
        ["Phone with country code", "+15551234567"],
        ["Verification code", "193641"],
        ["Two-step verification", randomUUID()],
      ]) {
        await expect(page.getByLabel(name)).toBeVisible();
        if (name === "Phone with country code")
          await page.screenshot({
            animations: "disabled",
            path: test.info().outputPath("telegram-phone.png"),
            fullPage: true,
          });
        await page.getByLabel(name).fill(value);
        await page
          .getByRole("button", { name: "Confirm", exact: true })
          .click();
      }
      await expect(page.locator("section")).toContainText("browser_test");
      await page.getByRole("button", { name: "Authorized users" }).click();
      await page.getByRole("button", { name: "Detect account" }).click();
      await expect(page.getByLabel("Owner ID")).toHaveValue("4242");
    } finally {
      await page.close();
      child.stdin.end();
    }
  });
