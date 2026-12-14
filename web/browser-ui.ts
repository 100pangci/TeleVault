import { expect, type Page } from "@playwright/test";
export async function revealNav(page: Page) {
  const menu = page.getByRole("button", { name: "Menu", exact: true });
  if (
    (await menu.isVisible()) &&
    (await menu.getAttribute("aria-expanded")) !== "true"
  ) {
    await menu.click();
  }
  await expect(page.locator("nav")).toBeVisible();
}
export async function navigateUI(page: Page, name: string) {
  await revealNav(page);
  await page.locator("nav").getByRole("button", { name, exact: true }).click();
}
export async function confirmActionUI(page: Page) {
  const dialog = page.getByRole("dialog");
  await expect(dialog).toBeVisible();
  await dialog
    .getByRole("button", { name: "Confirm action", exact: true })
    .click();
  await expect(dialog).not.toBeVisible();
}
