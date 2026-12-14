import { test, expect } from "@playwright/test";
import { readFileSync, readdirSync } from "node:fs";

test("embedded assets contain no CDN, remote fonts or dynamic theme runtime", () => {
  const assets = readdirSync("dist/assets");
  expect(assets.filter((name) => name.endsWith(".js"))).toHaveLength(1);
  expect(assets.filter((name) => name.endsWith(".css"))).toHaveLength(1);
  expect(assets.every((name) => /\.(css|js)$/.test(name))).toBe(true);
  for (const name of assets.filter((name) => name.endsWith(".css"))) {
    const css = readFileSync("dist/assets/" + name, "utf8");
    expect(css).not.toMatch(
      /@font-face|@import\s|url\(\s*["']?(?:https?:)?\/\//i,
    );
  }
  const html = readFileSync("dist/index.html", "utf8");
  expect(html).toContain('href="/favicon.svg"');
  const favicon = readFileSync("dist/favicon.svg", "utf8");
  expect(favicon).toBe(readFileSync("public/favicon.svg", "utf8"));
  expect(favicon).not.toMatch(
    /<script|<foreignObject|\s(?:href|src|on\w+)\s*=/i,
  );
  expect(Buffer.byteLength(favicon)).toBeLessThan(2048);
  expect(html).not.toMatch(/(?:src|href)\s*=\s*["'](?:https?:)?\/\//i);
  const notices = readFileSync("dist/licenses.md", "utf8");
  expect(notices).toContain("beercss - 5.0.3 (MIT)");
  expect(notices).not.toContain("material-dynamic-colors");
});
