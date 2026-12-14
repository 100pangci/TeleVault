import { defineConfig } from "@playwright/test";
export default defineConfig({
  use: {
    launchOptions: process.env.TV_CHROMIUM_PATH
      ? { executablePath: process.env.TV_CHROMIUM_PATH }
      : {},
  },
  reporter: [["list"]],
});
