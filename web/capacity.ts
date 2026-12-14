export const units = ["B", "KiB", "MiB", "GiB", "TiB"] as const;
export type Unit = (typeof units)[number];
export function parseCapacity(value: string, unit: Unit): bigint | undefined {
  if (!/^\d{1,20}(\.\d{1,40})?$/.test(value)) return;
  const [whole, fraction = ""] = value.split(".");
  const scale = 10n ** BigInt(fraction.length);
  const numerator =
    BigInt(whole + fraction) * 1024n ** BigInt(units.indexOf(unit));
  if (numerator % scale) return;
  const result = numerator / scale;
  if (result <= 9223372036854775807n) return result;
}
export function displayCapacity(value: bigint, unit: Unit): string {
  const scale = 1024n ** BigInt(units.indexOf(unit));
  let remainder = value % scale;
  let digits = "";
  while (remainder) {
    remainder *= 10n;
    digits += (remainder / scale).toString();
    remainder %= scale;
  }
  return (value / scale).toString() + (digits ? "." + digits : "");
}
export function formatTotal(value?: string) {
  if (!value || !/^\d+$/.test(value)) return "—";
  const n = BigInt(value);
  let i = 0,
    scale = 1n;
  const labels = ["B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB", "ZiB", "YiB"];
  while (n >= scale * 1024n && i < labels.length - 1) {
    scale *= 1024n;
    i++;
  }
  const rounded = (n * 10n + scale / 2n) / scale;
  return i ? `${rounded / 10n}.${rounded % 10n} ${labels[i]}` : `${n} B`;
}
