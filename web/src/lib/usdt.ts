// Keep API amounts in integer millionths. Reject excess precision before submitting a limit.
export function toMicros(value: string) {
  if (!/^\d{1,10}(?:\.\d{1,6})?$/.test(value)) throw Error("Invalid USDT amount");
  const [whole, fraction = ""] = value.split(".");
  const result = Number(whole + fraction.padEnd(6, "0"));
  if (!Number.isSafeInteger(result)) throw Error("USDT amount exceeds safe range");
  return result;
}

export function decimalAmount(value: number | string) {
  const digits = String(value).padStart(7, "0");
  return (digits.slice(0, -6) + "." + digits.slice(-6)).replace(/\.?0+$/, "");
}

export function usdt(value: number | string) {
  return `${decimalAmount(value)} USDT`;
}
