import { execFileSync } from "node:child_process";
import { mkdirSync } from "node:fs";
const result = { build: "failed", regression: "blocked", check: "aegiss-source-v1", details: "compile failed" };
try {
  mkdirSync("/tmp/checkout");
  execFileSync("tar", ["-xf", "-", "-C", "/tmp/checkout"], { stdio: ["inherit", "ignore", "ignore"] });
  const file = "/tmp/checkout/web/src/answer.ts";
  execFileSync(process.execPath, ["--check", file], { stdio: "ignore" });
  result.build = "passed";
  result.regression = "failed";
  result.details = "exact expected behavior was not observed";
  const value = execFileSync(process.execPath, ["--input-type=module", "-e", "import { answer } from '" + file + "'; console.log(answer());"], { encoding: "utf8" });
  if (value === "verified\n") {
    result.regression = "passed";
    result.details = "checked syntax and exact output";
  }
} catch {
  // Return a fixed, bounded failure receipt.
}
console.log(JSON.stringify(result));
