import { test, expect, type Page } from "@playwright/test";
import { spawn, execFileSync, type ChildProcess } from "node:child_process";
import { mkdtempSync, readFileSync, mkdirSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createServer } from "node:net";
import { createServer as httpServer } from "node:http";
import { randomUUID } from "node:crypto";
import {
  navigateUI,
  confirmActionUI,
  revealNav,
  chooseSelect,
} from "./browser-ui";

const dir = mkdtempSync(join(tmpdir(), "tv-browser-"));
const exe = join(dir, process.platform === "win32" ? "tv.exe" : "tv");
const credential = randomUUID();
let app: ChildProcess, url: string;
const nav = navigateUI;
const button = (p: Page, name: string) =>
  p.getByRole("button", { name, exact: true });

test.beforeAll(() => {
  test.setTimeout(120000);
  execFileSync("go", [
    "build",
    "-ldflags=-X main.version=browser-fixture -X main.revision=1234567890abcdef1234567890abcdef12345678",
    "-o",
    exe,
    "../cmd/televault",
  ]);
});
test.beforeEach(async ({ page }) => {
  const socket = createServer();
  await new Promise<void>((resolve) => socket.listen(0, "127.0.0.1", resolve));
  const address = socket.address();
  if (!address || typeof address === "string") throw Error("port");
  const listen = `127.0.0.1:${address.port}`;
  url = "http://" + listen;
  await new Promise<void>((resolve) => socket.close(() => resolve()));
  const data = mkdtempSync(join(dir, "case-")),
    cfg = join(data, "config.toml");
  if (process.platform === "linux") {
    const stage = join(data, "staging");
    mkdirSync(stage, { mode: 0o700 });
    writeFileSync(
      cfg,
      readFileSync("../config.example.toml", "utf8")
        .replace("Owner = 0", "Owner = 42")
        .replace("Users = []", "Users = [42]")
        .replace("/staging", stage),
    );
  }
  app = spawn(exe, ["-config", cfg, "serve"], {
    env: {
      ...process.env,
      TV_LISTEN: listen,
      TV_DATA: data,
      TV_SETUP_TOKEN: credential,
    },
    stdio: "inherit",
  });
  await expect
    .poll(async () => {
      try {
        return (await fetch(url + "/api/session")).ok;
      } catch {
        return false;
      }
    })
    .toBe(true);
  await page.goto(url);
  await chooseSelect(page, page.getByLabel("Language"), "en");
  if (test.info().title.startsWith("setup, validation"))
    await page.screenshot({
      animations: "disabled",
      path: test.info().outputPath("setup.png"),
    });
  await page.getByLabel(/Setup token/).fill(credential);
  await page.getByLabel(/Admin password/).fill(credential);
  await button(page, "Create administrator").click();
  await expect(page.locator("nav")).toBeVisible();
  if (process.platform === "linux") {
    await nav(page, "Services");
    await button(page, "Stop services").click();
    await confirmActionUI(page);
    await expect(button(page, "Start bot and scheduler")).toBeVisible();
    await nav(page, "Connect v2rayN");
  }
});
test.afterEach(() => {
  app?.kill();
});

test("setup, validation, durable progress and session protection", async ({
  page,
}) => {
  await expect(page.getByTestId("setup-progress")).toBeVisible();
  const icon = page.locator('head link[rel="icon"]');
  await expect(icon).toHaveAttribute("href", "/favicon.svg");
  // Fetch without an administrator cookie, then decode through the actual CSP.
  const iconResponse = await fetch(url + "/favicon.svg");
  expect(iconResponse.status).toBe(200);
  expect(iconResponse.headers.get("content-type")).toContain("image/svg+xml");
  expect(
    await page.evaluate(async () => {
      const link = document.querySelector<HTMLLinkElement>('link[rel="icon"]')!;
      const image = new Image();
      image.src = link.href;
      await image.decode();
      return {
        width: image.naturalWidth,
        height: image.naturalHeight,
        origin: new URL(image.src).origin,
      };
    }),
  ).toEqual({ width: 32, height: 32, origin: url });
  await page.screenshot({
    animations: "disabled",
    path: test.info().outputPath("wizard.png"),
  });
  await page.getByLabel("SOCKS5").fill("http://localhost:9000");
  await button(page, "Save").click();
  await expect(page.getByRole("alert")).toContainText("Check the input");
  await page.getByLabel("SOCKS5").fill("socks5://127.0.0.1:1");
  await page.getByLabel("WebAPI").fill("http://127.0.0.1:1");
  await page.getByLabel("Management Key").fill(randomUUID());
  await button(page, "Save & continue").click();
  await expect(page.locator("h1")).toHaveText("Proxy nodes");
  expect(
    (await page.request.post(url + "/api/config", { data: {} })).status(),
  ).toBe(403);
  await button(page, "Logout").click();
  await page.screenshot({
    animations: "disabled",
    path: test.info().outputPath("login.png"),
  });
  await page.getByLabel(/Admin password/).fill(credential);
  await button(page, "Sign in").click();
  await expect(page.locator("h1")).toHaveText("Proxy nodes");
  await button(page, "Test connection").click();
  await expect(page.getByRole("alert")).toContainText("WebAPI");
  await nav(page, "Telegram account");
  for (const mode of ["Phone sign-in", "QR sign-in"]) {
    await button(page, mode).click();
    await expect(page.getByRole("alert")).toContainText("Account unavailable");
  }
  await nav(page, "Connect v2rayN");
  await expect(page.getByLabel("Management Key")).toHaveValue("");
  await expect(page.getByLabel("SOCKS5")).toHaveValue("socks5://127.0.0.1:1");
  await button(page, "Roll back").click();
  await confirmActionUI(page);
  await expect(page.getByLabel("SOCKS5")).toHaveValue("socks5://v2rayn:10808");
});

test("shared queue and mobile layout", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 760 });
  await nav(page, "Authorized users");
  await page.getByLabel("Owner ID").fill("42");
  await page.getByLabel("Authorized IDs").fill("42");
  await button(page, "Save").click();
  await expect(page.getByRole("status")).toHaveText("Saved");
  await nav(page, "Tasks");
  await page.getByLabel("Telegram URL").fill("https://t.me/abcd/5");
  await button(page, "Add task").click();
  const summary = page.locator("summary");
  await expect(summary).toContainText("Queued");
  await summary.click();
  await button(page, "Pause").click();
  await expect(summary).toContainText("Paused");
  await button(page, "Resume").click();
  await expect(summary).toContainText("Queued");
  await button(page, "Cancel").click();
  await expect(summary).toContainText("Cancelled");
  await button(page, "Retry").click();
  await expect(summary).toContainText("Queued");
  const entry = page.locator("details.task-entry");
  await expect(entry).toHaveAttribute("open", "");
  const scrollY = await page.evaluate(() => window.scrollY);
  await page.evaluate(
    () =>
      new Promise<void>((resolve) => {
        const stream = new EventSource("/api/events");
        let received = 0;
        stream.onmessage = () => {
          if (++received === 2) {
            stream.close();
            resolve();
          }
        };
      }),
  );
  await expect(entry).toHaveAttribute("open", "");
  expect(await page.evaluate(() => window.scrollY)).toBe(scrollY);
  // Capture from the page origin only after asserting preserved scroll position.
  await page.evaluate(() => window.scrollTo({ top: 0, behavior: "instant" }));
  await page.waitForFunction(() => window.scrollY === 0);
  if (await page.locator(".toast-container button").isVisible())
    await page.locator(".toast-container button").click();
  await page.evaluate(() => window.scrollTo({ top: 0, behavior: "instant" }));
  await page.screenshot({
    animations: "disabled",
    path: test.info().outputPath("tasks-mobile.png"),
    fullPage: true,
  });
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.evaluate(() => window.scrollTo({ top: 0, behavior: "instant" }));
  await page.waitForFunction(() => window.scrollY === 0);
  await page.screenshot({
    animations: "disabled",
    path: test.info().outputPath("tasks-desktop.png"),
    fullPage: true,
  });
  await page.setViewportSize({ width: 375, height: 760 });
  for (const name of [
    "Tasks",
    "Overview",
    "Storage targets",
    "Staging",
    "Telegram account",
  ]) {
    await nav(page, name);
    expect(
      await page.evaluate(() => document.documentElement.scrollWidth),
    ).toBeLessThanOrEqual(375);
    if (name === "Overview")
      await page.screenshot({
        animations: "disabled",
        path: test.info().outputPath("overview.png"),
        fullPage: true,
      });
  }
});

test("storage page loads through the action channel", async ({ page }) => {
  const response = page.waitForResponse((r) =>
    r.url().endsWith("/api/storage"),
  );
  await nav(page, "Storage targets");
  await response;
  await expect(page.locator("h1")).toHaveText("Storage targets");
});

test("authenticated proxy list strips server and subscription details", async ({
  page,
}) => {
  const key = randomUUID(),
    secret = randomUUID();
  const proxy = httpServer(async (req, res) => {
    let body = "";
    for await (const chunk of req) body += chunk;
    let data: unknown;
    if (req.url === "/api/auth/login" && body.includes(key))
      data = {
        token: key,
        expiresAt: new Date(Date.now() + 3600000).toISOString(),
      };
    else if (
      req.url === "/api/status" &&
      req.headers.authorization === "Bearer " + key
    )
      data = {
        webVersion: "8.0.6",
        coreRunning: true,
        runningProfileId: "node-7",
        runningProfileName: "Test node",
      };
    else if (
      req.url?.startsWith("/api/profiles?") &&
      req.headers.authorization === "Bearer " + key
    )
      data = [
        { indexId: "node-6", remarks: "Test node", address: secret },
        { indexId: "node-7", remarks: "Test node", address: secret },
        {
          indexId: "node-8",
          remarks: "Long node " + "VeryLongNodeName".repeat(12),
          address: secret,
        },
      ];
    else {
      res.writeHead(404);
      res.end();
      return;
    }
    res.setHeader("content-type", "application/json");
    res.end(JSON.stringify({ success: true, data }));
  });
  await new Promise<void>((resolve) => proxy.listen(0, "127.0.0.1", resolve));
  try {
    const addr = proxy.address();
    if (!addr || typeof addr === "string") throw Error("port");
    await page.getByLabel("WebAPI").fill("http://127.0.0.1:" + addr.port);
    await page.getByLabel("Management Key").fill(key);
    await button(page, "Save & continue").click();
    const response = page.waitForResponse((r) =>
      r.url().endsWith("/api/proxy/nodes"),
    );
    await button(page, "Load nodes").click();
    expect(await (await response).text()).not.toContain(secret);
    const duplicates = page.getByRole("button", {
      name: "Test node",
      exact: true,
    });
    await expect(duplicates).toHaveCount(2);
    await expect(duplicates.first()).toHaveAttribute("aria-pressed", "false");
    await expect(duplicates.last()).toHaveAttribute("aria-pressed", "true");
    await expect(page.locator(".node-tile[aria-pressed=true]")).toHaveCount(1);
    await expect(
      page.getByText(
        "Enabled subscriptions refresh automatically every 24 hours.",
      ),
    ).toBeVisible();
    await page.getByLabel("Search nodes").fill("Long node");
    await expect(page.locator(".node-tile")).toHaveCount(1);
    await page.getByLabel("Search nodes").clear();
    const cardHeight = await page
      .locator(".node-tile")
      .last()
      .evaluate((el) => el.getBoundingClientRect().height);
    expect(cardHeight).toBeLessThan(140);
    await expect(page.locator(".node-tile").last()).toHaveAttribute(
      "title",
      /^Long node /,
    );
    await expect(page.getByText(/^Long node /)).toBeVisible();
    await page.getByLabel("Search nodes").blur();
    if (await page.locator(".toast-container button").isVisible())
      await page.locator(".toast-container button").click();
    await page.evaluate(() => window.scrollTo(0, 0));
    await page.waitForFunction(() => window.scrollY === 0);
    await page.screenshot({
      animations: "disabled",
      path: test.info().outputPath("proxy-nodes.png"),
      fullPage: true,
    });
    await page.setViewportSize({ width: 320, height: 640 });
    expect(
      await page.evaluate(() => document.documentElement.scrollWidth),
    ).toBeLessThanOrEqual(320);
  } finally {
    proxy.close();
  }
});

test("completed setup cursor remains durable while services are stopped", async ({
  page,
}) => {
  // Advance using the production save endpoint through every real wizard page.
  for (let step = 2; step <= 9; step++) {
    await expect(page.getByTestId("setup-progress")).toBeVisible();
    await button(page, "Save & continue").click();
    await expect(page.getByRole("status")).toHaveText("Saved");
  }
  await expect(page.locator("h1")).toHaveText("Services");
  await expect(page.getByTestId("setup-progress")).toHaveCount(0);
  await nav(page, "Staging");
  await expect(button(page, "Save & continue")).toHaveCount(0);
  await page.getByLabel("Capacity (B)").fill("9007199254740993");
  await button(page, "Save").click();
  await expect(page.getByRole("alert")).toContainText("exactly representable");
  await page.getByLabel("Capacity (B)").fill("53687091201");

  await button(page, "Save").click();
  await expect(page.getByRole("status")).toHaveText("Saved");
  await expect(page.locator("h1")).toHaveText("Staging");
  await page.evaluate(() => window.scrollTo(0, 0));
  await page.screenshot({
    path: test.info().outputPath("staging.png"),
    animations: "disabled",
    fullPage: true,
  });
  await page.reload();
  await expect(page.locator("h1")).toHaveText("Services");
  await expect(page.getByTestId("setup-progress")).toHaveCount(0);
  await expect(button(page, "Start bot and scheduler")).toBeVisible();
  await nav(page, "Staging");
  await expect(page.getByLabel("Capacity (B)")).toHaveValue("53687091201");
});

test("responsive design system, local themes, languages and strict CSP", async ({
  page,
}) => {
  test.setTimeout(240000);
  const violations: string[] = [];
  page.on("pageerror", (e) => violations.push(e.message));
  page.on("console", (m) => {
    if (
      /content security policy|violat.*directive|refused to (load|apply|execute)/i.test(
        m.text(),
      )
    )
      violations.push(m.text());
  });
  page.on("request", (r) => {
    if (!r.url().startsWith(url + "/") && !r.url().startsWith("data:"))
      violations.push(r.url());
  });
  await page.reload();
  await expect(page.locator("h1")).toBeVisible();
  for (const [width, height] of [
    [1920, 1080],
    [1280, 800],
    [768, 1024],
    [390, 844],
    [320, 640],
  ]) {
    await page.setViewportSize({ width, height });
    for (const language of ["en", "zh-CN", "zh-TW"]) {
      await chooseSelect(page, page.getByLabel("Language"), language);
      for (const theme of ["light", "dark"]) {
        await chooseSelect(
          page,
          page.locator(".bar-controls .select-control").nth(1),
          theme,
        );
        await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
        if (width === 1920 && language === "en") {
          const ratios = await page.evaluate(() => {
            const css = getComputedStyle(document.documentElement);
            function luminance(role: string) {
              let hex = css
                .getPropertyValue("--" + role)
                .trim()
                .slice(1);
              if (hex.length === 3)
                hex = hex
                  .split("")
                  .map((c) => c + c)
                  .join("");
              const values = [0, 2, 4]
                .map((i) => parseInt(hex.slice(i, i + 2), 16) / 255)
                .map((v) =>
                  v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4,
                );
              return (
                values[0] * 0.2126 + values[1] * 0.7152 + values[2] * 0.0722
              );
            }
            return [
              ["on-surface", "surface"],
              ["on-surface-variant", "surface-container-highest"],
              ["on-primary", "primary"],
              ["on-primary-container", "primary-container"],
              ["on-secondary-container", "secondary-container"],
              ["on-error-container", "error-container"],
              ["success", "success-container"],
              ["warning", "warning-container"],
              ["running", "running-container"],
            ].map(([fg, bg]) => {
              const values = [luminance(fg), luminance(bg)];
              return (
                (Math.max(...values) + 0.05) / (Math.min(...values) + 0.05)
              );
            });
          });
          expect(ratios.every((ratio) => ratio >= 4.5)).toBe(true);
        }

        // Every actual navigation entry, in all viewport/language/theme combinations.
        await revealNav(page);
        const names = await page
          .locator("nav .nav-item")
          .evaluateAll((items) =>
            items.map((e) => e.getAttribute("aria-label")!),
          );
        expect(names).toHaveLength(13);
        for (const name of names) {
          await navigateUI(page, name);
          await expect(page.locator("h1")).toHaveText(name);
          await expect(page.locator("fieldset")).not.toHaveAttribute(
            "aria-busy",
            "true",
          );
          expect(
            await page.evaluate(() => document.documentElement.scrollWidth),
            `${width} ${language} ${theme} ${name}`,
          ).toBeLessThanOrEqual(width);
          if (
            name === names[0] &&
            language === "en" &&
            (width === 1920 || width === 390)
          ) {
            await page.screenshot({
              animations: "disabled",
              path: test.info().outputPath(`overview-${width}-${theme}.png`),
              fullPage: true,
            });
          }
        }
      }
    }
  }
  // Persistent manual choice and live system preference updates.
  await page.reload();
  await expect(page.locator("html")).toHaveAttribute("lang", "zh-TW");
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  await chooseSelect(
    page,
    page.locator(".bar-controls .select-control").nth(1),
    "system",
  );
  await page.emulateMedia({ colorScheme: "light" });
  await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
  await page.emulateMedia({ colorScheme: "dark" });
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  await page.getByRole("button", { name: "Menu", exact: true }).focus();
  await page.keyboard.press("Enter");
  await expect(page.locator("nav")).toBeVisible();
  await page.screenshot({
    path: test.info().outputPath("mobile-drawer.png"),
    animations: "disabled",
  });
  await page.keyboard.press("Escape");
  await expect(page.locator("nav")).not.toBeVisible();
  await expect(
    page.getByRole("button", { name: "Menu", exact: true }),
  ).toBeFocused();
  expect(
    await page
      .getByRole("button", { name: "Menu", exact: true })
      .evaluate((e) => getComputedStyle(e).outlineStyle),
  ).not.toBe("none");
  expect(violations).toEqual([]);
});

test("staging geometry, exact units, overlay loading and toast", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await nav(page, "Staging");
  const capacity = page.getByLabel("Capacity (B)", { exact: true }),
    reserve = page.getByLabel("Reserved (B)", { exact: true });
  const threads = page.getByLabel("Threads", { exact: true }),
    parallel = page.getByLabel("Parallelism", { exact: true });
  await expect(capacity).toBeVisible();
  // Vue applies the enter classes before starting CSS transitions on the
  // next frame. Waiting only for getAnimations() can sample the pre-transition
  // transform. Test stable layout separately from intentional page motion.
  await page.waitForFunction(() => {
    const body = document.querySelector('.page-body[data-page="7"]');
    return (
      body &&
      !body.classList.contains("page-enter-active") &&
      !body.classList.contains("page-enter-from") &&
      getComputedStyle(body).transform === "none" &&
      body.getAnimations().length === 0
    );
  });
  // Measure all controls in one rendering snapshot relative to the form.
  // Browser focus may scroll the viewport while a select is changing;
  // it must not be confused with a change to the form's actual layout.
  const handles = await Promise.all(
    [capacity, reserve, threads, parallel].map((control) =>
      control.elementHandle(),
    ),
  );
  const geometry = () =>
    page.evaluate((elements) => {
      const origin = elements[0]!
        .closest(".form-panel")!
        .getBoundingClientRect();
      // Blink layout units are 1/64 CSS px; remove floating point cancellation
      // from subtracting the shared viewport translation (not visual movement).
      const layoutUnit = (value: number) => Math.round(value * 64) / 64;
      return elements.map((element) => {
        const rect = element!.getBoundingClientRect();
        return {
          x: layoutUnit(rect.x - origin.x),
          y: layoutUnit(rect.y - origin.y),
          width: layoutUnit(rect.width),
          height: layoutUnit(rect.height),
        };
      });
    }, handles);
  const original = await geometry();
  const [a, b, c, d] = original;
  expect(a.y).toBe(b.y);
  expect(a.height).toBe(b.height);
  expect(c.y).toBe(d.y);
  expect(c.height).toBe(d.height);
  await capacity.fill("53687091201");
  await chooseSelect(
    page,
    page.getByLabel("Capacity · Unit", { exact: true }),
    "GiB",
  );
  await expect(page.getByLabel("Capacity (GiB)", { exact: true })).toHaveValue(
    "50.000000000931322574615478515625",
  );
  expect(await geometry()).toEqual(original);
  await chooseSelect(
    page,
    page.getByLabel("Capacity · Unit", { exact: true }),
    "B",
  );
  await expect(capacity).toHaveValue("53687091201");
  expect(await geometry()).toEqual(original);
  const saveButton = button(page, "Save");
  await saveButton.scrollIntoViewIfNeeded();
  const before = await saveButton.boundingBox();
  const bodyBefore = await page
    .locator('.page-body[data-page="7"]')
    .boundingBox();
  await page.screenshot({
    path: test.info().outputPath("staging-idle.png"),
    animations: "disabled",
  });
  let release!: () => void;
  const gate = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route("**/api/save", async (route) => {
    await gate;
    await route.continue();
  });
  try {
    await saveButton.click();
    await expect(page.locator(".global-loading")).toBeVisible();
    await expect(saveButton).toHaveAttribute("aria-busy", "true");
    expect(await saveButton.boundingBox()).toEqual(before);
    expect(
      await page.locator('.page-body[data-page="7"]').boundingBox(),
    ).toEqual(bodyBefore);
    await page.screenshot({
      path: test.info().outputPath("staging-loading.png"),
      fullPage: false,
    });
  } finally {
    release();
  }
  await expect(page.getByRole("status")).toHaveText("Saved");
  await expect(page.locator(".global-loading")).toHaveCount(0);
  expect(await page.locator('.page-body[data-page="7"]').boundingBox()).toEqual(
    bodyBefore,
  );
  await page.screenshot({
    animations: "disabled",
    path: test.info().outputPath("staging-saved.png"),
    fullPage: false,
  });
  await page.unroute("**/api/save");
  await page.evaluate(() => window.scrollTo(0, 0));
  await page.screenshot({
    path: test.info().outputPath("staging-top.png"),
    animations: "disabled",
    fullPage: true,
  });
});

test("lifetime usage and safe system events in the real service", async ({
  page,
}) => {
  await nav(page, "Overview");
  await expect(page.locator(".usage-grid")).toContainText("0 B");
  await nav(page, "System logs");
  const logs = page.locator(".log-scroll");
  await expect(logs).toContainText("Management service started");
  await expect(logs).not.toContainText(credential);
  await page.getByRole("button", { name: "Pause live", exact: true }).click();
  await expect(
    page.getByRole("button", { name: "Resume live", exact: true }),
  ).toBeVisible();
  await chooseSelect(page, page.getByLabel("Level", { exact: true }), "ERROR");
  await button(page, "Apply filters").click();
  await expect(logs).toContainText("No matching events");
  await chooseSelect(page, page.getByLabel("Level", { exact: true }), "");
  await button(page, "Apply filters").click();
  await expect(logs).toContainText("Management service started");
  const download = page.waitForEvent("download");
  await button(page, "Export JSONL").click();
  const exported = await download;
  expect(exported.suggestedFilename()).toBe("televault-events.jsonl");
  await expect(logs.locator(".status-badge").first()).toBeVisible();
  expect(
    await logs.locator(".status-badge").evaluateAll((badges) =>
      badges.every((badge) => {
        const style = getComputedStyle(badge);
        return (
          badge.clientHeight <=
          parseFloat(style.lineHeight) +
            parseFloat(style.paddingTop) +
            parseFloat(style.paddingBottom) +
            1
        );
      }),
    ),
  ).toBe(true);
  await page.evaluate(() => window.scrollTo({ top: 0, behavior: "instant" }));
  await page.screenshot({
    animations: "disabled",
    path: test.info().outputPath("system-logs.png"),
    fullPage: true,
  });
  await page.setViewportSize({ width: 390, height: 844 });
  await expect
    .poll(() => page.evaluate(() => document.documentElement.scrollWidth))
    .toBeLessThanOrEqual(390);
  await page.evaluate(() => window.scrollTo({ top: 0, behavior: "instant" }));
  await page.screenshot({
    animations: "disabled",
    path: test.info().outputPath("system-logs-mobile.png"),
    fullPage: true,
  });
});

test("about shows linked build metadata and local license notices", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1920, height: 1080 });
  await nav(page, "About TeleVault");
  await expect(page.getByTestId("setup-progress")).toHaveCount(0);
  await expect(page.getByTestId("about-version")).toHaveText("browser-fixture");
  await expect(page.getByTestId("about-revision")).toHaveText(
    "1234567890abcdef1234567890abcdef12345678",
  );
  await expect(
    page.getByTestId("about-revision").getByRole("link"),
  ).toHaveAttribute(
    "href",
    "https://github.com/100pangci/TeleVault/commit/1234567890abcdef1234567890abcdef12345678",
  );
  await expect(page.getByRole("link", { name: "Releases" })).toHaveAttribute(
    "href",
    "https://hub.docker.com/r/ywpc05/televault/tags",
  );
  const notices = await page.request.get(url + "/licenses.md");
  // Use the real embedded server rather than an online license service.
  expect(notices.ok()).toBe(true);
  expect(await notices.text()).toContain("beercss - 5.0.3 (MIT)");
  await page.screenshot({
    path: test.info().outputPath("about-desktop.png"),
    animations: "disabled",
    fullPage: true,
  });
  await page.setViewportSize({ width: 390, height: 844 });
  await expect
    .poll(() => page.evaluate(() => document.documentElement.scrollWidth))
    .toBeLessThanOrEqual(390);
  await page.screenshot({
    path: test.info().outputPath("about-mobile.png"),
    animations: "disabled",
    fullPage: true,
  });
});

test("dashboard and about use aligned equal-height grid tracks", async ({
  page,
}) => {
  for (const width of [1920, 1280]) {
    await page.setViewportSize({ width, height: 1080 });
    for (const language of ["en", "zh-CN", "zh-TW"]) {
      await chooseSelect(page, page.getByLabel("Language"), language);
      // The first and last navigation entries are Overview and About.
      const names = await page
        .locator("nav .nav-item")
        .evaluateAll((items) =>
          items.map((item) => item.getAttribute("aria-label")!),
        );
      await nav(page, names[0]);
      const dashboard = page.locator(".dashboard:visible");
      await expect(dashboard.locator(".metric-card")).toHaveCount(4);
      // Wait until the active page's intentional enter transition finishes.
      await page.waitForFunction(() => {
        const body = document.querySelector(".page-body[data-page='0']");
        return (
          body &&
          !body.classList.contains("page-enter-active") &&
          getComputedStyle(body).transform === "none"
        );
      });
      const rects = await dashboard.evaluate((el) => {
        const boxes = (selector: string) =>
          Array.from(el.querySelectorAll(selector), (item) => {
            const r = item.getBoundingClientRect();
            return {
              left: r.left,
              right: r.right,
              top: r.top,
              bottom: r.bottom,
              width: r.width,
            };
          });
        return {
          metrics: boxes(".metric-grid > .metric-card"),
          usage: boxes(".usage-grid > .usage-metric"),
          panels: boxes(".dashboard-columns > .panel"),
        };
      });
      const { metrics, usage, panels } = rects;
      const eq = (a: number, b: number) =>
        expect(Math.abs(a - b)).toBeLessThan(0.1);
      const gap = metrics[1].left - metrics[0].right;
      for (let i = 0; i < metrics.length; i++) {
        eq(metrics[i].width, metrics[0].width);
        eq(metrics[i].top, metrics[0].top);
        eq(metrics[i].bottom, metrics[0].bottom);
        if (i) eq(metrics[i].left - metrics[i - 1].right, gap);
      }
      for (const pair of [usage, panels.slice(0, 2), panels.slice(2, 4)]) {
        eq(pair[0].left, metrics[0].left);
        eq(pair[0].right, metrics[1].right);
        eq(pair[1].left, metrics[2].left);
        eq(pair[1].right, metrics[3].right);
        eq(pair[1].left - pair[0].right, gap);
        eq(pair[0].top, pair[1].top);
        eq(pair[0].bottom, pair[1].bottom);
      }
      eq(panels[2].top - panels[0].bottom, gap);
      eq(panels[4].top - panels[2].bottom, gap);
      if (width === 1920 && language === "zh-CN")
        await page.screenshot({
          path: test.info().outputPath("overview-aligned.png"),
          animations: "disabled",
          fullPage: true,
        });

      await nav(page, names.at(-1)!);
      const about = page.locator(".about-grid:visible");
      await expect(about.locator(".panel")).toHaveCount(3);
      await page.waitForFunction(() => {
        const body = document.querySelector(".page-body[data-page='13']");
        return (
          body &&
          !body.classList.contains("page-enter-active") &&
          getComputedStyle(body).transform === "none"
        );
      });
      const cards = await about.locator(".panel").evaluateAll((items) =>
        items.map((item) => {
          const r = item.getBoundingClientRect();
          return { left: r.left, right: r.right, top: r.top, bottom: r.bottom };
        }),
      );
      eq(cards[0].top, cards[1].top);
      eq(cards[0].bottom, cards[1].bottom);
      eq(cards[1].left - cards[0].right, gap);
      eq(cards[2].top - cards[0].bottom, gap);
      eq(cards[2].left, cards[0].left);
      eq(cards[2].right, cards[1].right);
      if (width === 1920 && language === "zh-CN")
        await page.screenshot({
          path: test.info().outputPath("about-aligned.png"),
          animations: "disabled",
          fullPage: true,
        });
    }
  }
});

test("sidebar width motion never wraps labels or moves navigation icons", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1280, height: 1080 });
  await page.emulateMedia({ reducedMotion: "no-preference" });
  for (const language of ["en", "zh-CN", "zh-TW"]) {
    await chooseSelect(page, page.getByLabel("Language"), language);
    // Measure real render frames, including intermediate widths; do not force
    // CSS animations to finish or replace them with a synthetic transition.
    const transition = async () =>
      page.evaluate(async () => {
        const rail = document.querySelector<HTMLElement>(".sidebar")!;
        const main = document.querySelector<HTMLElement>(".main-content")!;
        const toggle = rail.querySelector<HTMLButtonElement>(
          ".sidebar-top button",
        )!;
        const labels = Array.from(
          rail.querySelectorAll<HTMLElement>(
            ".sidebar-top .eyebrow, .nav-item > span, .nav-group-title, .sidebar-footer-label",
          ),
        );
        const icons = Array.from(rail.querySelectorAll(".nav-item > svg"));
        const items = Array.from(rail.querySelectorAll(".nav-item"));
        const block = (el: Element) => {
          const r = el.getBoundingClientRect();
          return { x: r.x, y: r.y, width: r.width, height: r.height };
        };
        const sample = () => ({
          width: rail.getBoundingClientRect().width,
          mainX: main.getBoundingClientRect().x,
          icons: icons.map(block),
          heights: items.map((item) => item.getBoundingClientRect().height),
          scroll: rail.scrollTop,
          labels: labels.map((label) => ({
            height: label.getBoundingClientRect().height,
            opacity: Number(getComputedStyle(label).opacity),
            nowrap: getComputedStyle(label).whiteSpace === "nowrap",
          })),
        });
        const frames = [sample()];
        toggle.click();
        const start = performance.now();
        while (performance.now() - start < 550) {
          await new Promise<void>((resolve) =>
            requestAnimationFrame(() => resolve()),
          );
          frames.push(sample());
        }
        return frames;
      });
    for (const collapse of [true, false]) {
      const frames = await transition();
      const start = frames[0],
        end = frames.at(-1)!;
      const wide = Math.max(start.width, end.width);
      const narrow = Math.min(start.width, end.width);
      expect(wide - narrow).toBeGreaterThan(80);
      expect(
        frames.some(
          (frame) => frame.width > narrow + 2 && frame.width < wide - 2,
        ),
      ).toBeTruthy();
      for (const frame of frames) {
        expect(Math.abs(frame.mainX - frame.width)).toBeLessThan(1);
        expect(frame.icons).toEqual(start.icons);
        expect(frame.heights).toEqual(start.heights);
        expect(frame.scroll).toEqual(start.scroll);
        for (let i = 0; i < frame.labels.length; i++) {
          const label = frame.labels[i];
          expect(label.nowrap).toBe(true);
          expect(label.height).toBe(start.labels[i].height);
          if (frame.width < wide - 1) expect(label.opacity).toBeLessThan(0.01);
        }
      }
      expect(
        end.labels.every((label) =>
          collapse ? label.opacity === 0 : label.opacity === 1,
        ),
      ).toBe(true);
    }
  }
  // Resizing a collapsed desktop to mobile must restore real drawer labels.
  await page.locator(".sidebar-top button").click();
  await page.setViewportSize({ width: 390, height: 844 });
  await revealNav(page);
  await expect(page.locator(".nav-item > span").first()).toBeVisible();
  expect(
    await page
      .locator(".nav-item > span")
      .first()
      .evaluate((el) => getComputedStyle(el).opacity),
  ).toBe("1");
});

test("themed selects are anchored, keyboard accessible, and capacity has no redundant helper", async ({
  page,
}) => {
  const violations: string[] = [];
  page.on("pageerror", (e) => violations.push(e.message));
  page.on("console", (m) => {
    if (
      /content security policy|violat.*directive|refused to (load|apply|execute)/i.test(
        m.text(),
      )
    )
      violations.push(m.text());
  });
  await page.setViewportSize({ width: 1280, height: 900 });
  await nav(page, "Staging");
  const unit = page.getByRole("combobox", {
    name: "Capacity · Unit",
    exact: true,
  });
  const capacity = page.getByLabel("Capacity (B)", { exact: true });
  const field = page.locator(".staging-capacity .capacity-field").first();
  await expect(capacity).toHaveValue("53687091200");
  await expect(field.locator(".field-support")).toHaveCount(0);
  await chooseSelect(page, unit, "GiB");
  const gib = page.getByLabel("Capacity (GiB)", { exact: true });
  await expect(gib).toHaveValue("50");
  await expect(field.locator(".field-support")).toHaveCount(0);
  await gib.fill("invalid");
  await expect(gib).toHaveAttribute("aria-invalid", "true");
  await expect(field.locator(".field-support")).toContainText(
    "exactly representable",
  );
  await gib.fill("50");
  await expect(field.locator(".field-support")).toHaveCount(0);

  const theme = page.getByRole("combobox", { name: "Theme", exact: true });
  for (const [width, height] of [
    [1280, 900],
    [390, 844],
    [320, 640],
  ]) {
    await page.setViewportSize({ width, height });
    for (const mode of ["light", "dark"]) {
      await chooseSelect(page, theme, mode);
      const toolbar = await page.locator(".app-bar").evaluate((el) => {
        const bar = el.getBoundingClientRect();
        const brand = el.querySelector(".brand")!.getBoundingClientRect();
        return {
          height: bar.height,
          brandRight: brand.right,
          center: bar.top + bar.height / 2,
          controls: [...el.querySelectorAll("button")]
            .filter((button) => button.getBoundingClientRect().width > 0)
            .map((button) => {
              const { left, right, top, width, height } =
                button.getBoundingClientRect();
              return { left, right, top, width, height };
            }),
        };
      });
      expect(toolbar.height).toBeLessThanOrEqual(64);
      expect(toolbar.controls).toHaveLength(width < 760 ? 4 : 3);
      for (const control of toolbar.controls) {
        expect(control.width).toBeGreaterThanOrEqual(44);
        expect(control.height).toBeGreaterThanOrEqual(44);
        expect(control.left).toBeGreaterThanOrEqual(toolbar.brandRight);
        expect(control.right).toBeLessThanOrEqual(width);
        expect(
          Math.abs(control.top + control.height / 2 - toolbar.center),
        ).toBeLessThan(1);
      }
      await expect(theme).toHaveAttribute(
        "aria-description",
        mode === "dark" ? "Dark" : "Light",
      );
      if (mode === "dark" && (width === 1280 || width === 390)) {
        await theme.click();
        await expect(
          page.getByRole("listbox", { name: "Theme" }),
        ).toBeVisible();
        await page.screenshot({
          path: test.info().outputPath(`toolbar-${width}.png`),
          animations: "disabled",
        });
        await theme.press("Escape");
      }
      await unit.scrollIntoViewIfNeeded();
      const before = await gib.boundingBox();
      await unit.click();
      const list = page.getByRole("listbox", { name: "Capacity · Unit" });
      await expect(list).toBeVisible();
      const selected = list.getByRole("option", { name: "GiB", exact: true });
      await expect(selected).toHaveAttribute("aria-selected", "true");
      const geometry = await list.evaluate((el) => {
        const { left, top, right, bottom } = el.getBoundingClientRect();
        const option = el.querySelector('[aria-selected="true"]')!;
        const color = getComputedStyle(option).backgroundColor;
        const token = getComputedStyle(document.documentElement)
          .getPropertyValue("--primary-container")
          .trim();
        const expected =
          "rgb(" +
          [1, 3, 5].map((i) => parseInt(token.slice(i, i + 2), 16)).join(", ") +
          ")";
        return { left, top, right, bottom, color, expected };
      });
      expect(geometry.left).toBeGreaterThanOrEqual(0);
      expect(geometry.top).toBeGreaterThanOrEqual(0);
      expect(geometry.right).toBeLessThanOrEqual(width);
      expect(geometry.bottom).toBeLessThanOrEqual(height);
      expect(geometry.color).toBe(geometry.expected);
      expect(await gib.boundingBox()).toEqual(before);
      if (width === 1280 || (width === 390 && mode === "dark"))
        await page.screenshot({
          path: test.info().outputPath(`select-${width}-${mode}.png`),
          animations: "disabled",
        });
      await unit.press("Escape");
      await expect(list).toHaveCount(0);
      await expect(unit).toBeFocused();
      await expect(gib).toHaveValue("50");
    }
  }
  await unit.press("Enter");
  await unit.press("End");
  await unit.press("Enter");
  await expect(page.getByLabel("Capacity (TiB)", { exact: true })).toHaveValue(
    "0.048828125",
  );
  await unit.press("Enter");
  await unit.press("Home");
  await unit.press("Enter");
  await expect(capacity).toHaveValue("53687091200");
  await unit.press("Enter");
  await unit.press("Tab");
  await expect(page.getByRole("listbox")).toHaveCount(0);
  await expect(unit).not.toBeFocused();
  expect(violations).toEqual([]);
});
