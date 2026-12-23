import { describe, expect, it } from "vitest";
import { fmtRatio, fmtScore, humanBytes, pct, shortHash } from "./format";

describe("format helpers", () => {
  it("humanBytes scales units", () => {
    expect(humanBytes(0)).toBe("0 B");
    expect(humanBytes(1024)).toBe("1.00 KiB");
    expect(humanBytes(1024 * 1024 * 5)).toContain("MiB");
  });
  it("pct handles nullish", () => {
    expect(pct(null)).toBe("—");
    expect(pct(12.345)).toBe("12.3%");
  });
  it("fmtScore drops decimals on vetoes and boosts", () => {
    expect(fmtScore(74.26)).toBe("74.3");
    expect(fmtScore(-9969.4)).toBe("-9,969");
    expect(fmtScore(null)).toBe("—");
  });
  it("fmtRatio keeps two decimals", () => {
    expect(fmtRatio(0.1)).toBe("0.10");
  });
  it("shortHash truncates", () => {
    expect(shortHash("abcdef1234567890", 8)).toBe("abcdef12…");
    expect(shortHash("short", 12)).toBe("short");
  });
});
