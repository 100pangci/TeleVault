import { test, expect } from "@playwright/test";
import { parseCapacity, displayCapacity, formatTotal, units } from "./capacity";
test("exact binary unit conversion and large totals", () => {
  for (const size of [
    0n,
    1n,
    1023n,
    53687091201n,
    9007199254740991n,
    9223372036854775807n,
  ]) {
    for (const unit of units)
      expect(parseCapacity(displayCapacity(size, unit), unit)).toBe(size);
  }
  for (const v of [
    "",
    "-1",
    "1e3",
    "1.5",
    "9223372036854775808",
    "928683748873194847543857348587",
  ])
    expect(parseCapacity(v, "B")).toBeUndefined();
  expect(parseCapacity("0.5", "KiB")).toBe(512n);
  expect(parseCapacity("0.1", "KiB")).toBeUndefined();
  expect(formatTotal("9223372036854775808")).toBe("8.0 EiB");
});
