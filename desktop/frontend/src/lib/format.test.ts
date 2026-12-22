import { describe, expect, it } from "vitest";
import { formatCountdown, formatMicroUSD, resetClockLabel } from "./format";

describe("format helpers", () => {
  it("formats microdollars and reset clocks", () => {
    expect(formatMicroUSD(13_400_000)).toBe("$13.40");
    expect(formatCountdown(3661)).toBe("01:01:01");
    expect(resetClockLabel(0, 0, "America/Chicago")).toBe("00:00 America/Chicago");
  });
});
