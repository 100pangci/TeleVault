import { test, expect, type Page } from "@playwright/test";
import { spawn, execFileSync, type ChildProcess } from "node:child_process";
import { mkdtempSync, readFileSync, mkdirSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createServer } from "node:net";
import { createServer as httpServer } from "node:http";
import { randomUUID } from "node:crypto";

const dir = mkdtempSync(join(tmpdir(), "tv-browser-"));
const exe = join(dir, process.platform === "win32" ? "tv.exe" : "tv");
const credential = randomUUID();
let app: ChildProcess, agent: ChildProcess | undefined, url: string;
const nav = (p: Page, name: string) =>
  p.locator("nav").getByRole("button", { name, exact: true }).click();
const button = (p: Page, name: string) =>
  p.getByRole("button", { name, exact: true });

test.beforeAll(() => {
  test.setTimeout(120000);
  execFileSync("go", ["build", "-o", exe, "../cmd/televault"]);
  if (process.platform === "linux")
    execFileSync("go", [
      "build",
      "-o",
      join(dir, "agent"),
      "../cmd/storage-agent",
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
    const stage = join(data, "staging"),
      target = join(data, "target"),
      sock = join(data, "agent.sock");
    mkdirSync(stage, { mode: 0o700 });
    mkdirSync(target, { mode: 0o700 });
    const file = join(data, "agent.toml");
    writeFileSync(
      file,
      `staging = "${stage}"\nstate_dir = "${data}/state"\n[[backends]]\nid = "media"\nkind = "local"\nmount_point = "${target}"\nsubdirectory = "media"\nreserve_bytes = 0\n`,
      { mode: 0o600 },
    );
    agent = spawn(join(dir, "agent"), ["-config", file, "-socket", sock], {
      stdio: "inherit",
    });
    writeFileSync(
      cfg,
      readFileSync("../config.example.toml", "utf8")
        .replace("Owner = 0", "Owner = 42")
        .replace("Users = []", "Users = [42]")
        .replace("/run/televault/agent.sock", sock)
        .replace("/staging", stage),
    );
  }
  app = spawn(exe, ["-config", cfg, "serve"], {
    env: { ...process.env, TV_LISTEN: listen, TV_DATA: data },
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
  await page.getByLabel("Language").selectOption("en");
  await page.locator(".access input").fill(credential);
  await button(page, "Create administrator").click();
  await expect(page.locator("nav")).toBeVisible();
  if (process.platform === "linux") {
    await nav(page, "Services");
    await button(page, "Stop services").click();
    await expect(button(page, "Start bot and scheduler")).toBeVisible();
    await nav(page, "Connect v2rayN");
  }
});
test.afterEach(() => {
  app?.kill();
  agent?.kill();
});

test("setup, validation, durable progress and session protection", async ({
  page,
}) => {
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
  await page.locator(".access input").fill(credential);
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
        path: test.info().outputPath("overview.png"),
        fullPage: true,
      });
  }
});

test("host policy preview and transactional update", async ({ page }) => {
  await nav(page, "Storage targets");
  await button(page, "Load host policy").click();
  if (process.platform !== "linux") {
    await expect(page.getByRole("alert")).toContainText("Storage agent");
    return;
  }
  await page.getByLabel("Destination subdirectory").fill("archive");
  await button(page, "Validate & preview").click();
  await expect(page.locator("h3")).toHaveText("Preview");
  await button(page, "Apply policy").click();
  await expect(page.getByRole("status")).toContainText("Policy saved");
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
      req.url?.startsWith("/api/profiles?") &&
      req.headers.authorization === "Bearer " + key
    )
      data = [{ indexId: "node-7", remarks: "Test node", address: secret }];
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
    await expect(button(page, "Test node")).toBeVisible();
  } finally {
    proxy.close();
  }
});
