import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import { chromium } from "../../workers/browser/node_modules/playwright-core/index.mjs";

// Run against an isolated instance with an empty project list.
const base = process.env.AEGISS_TEST_BASE;
assert.match(base, /^http:\/\/127\.0\.0\.1:\d+$/);
const browser = await chromium.launch({
  executablePath: process.env.AEGISS_CHROME_PATH || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
  headless: true,
});
try {
  const context = await browser.newContext();
  const page = await context.newPage();
  page.setDefaultTimeout(8000);
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  const api = base + "/api/v1";
  async function post(path, data) {
    const res = await page.request.post(api + path, { data, headers: { "Idempotency-Key": randomUUID() } });
    assert(res.ok(), await res.text());
    return res.json();
  }
  await post("/sessions", { password: process.env.AEGISS_TEST_PASSWORD });
  assert.deepEqual((await (await page.request.get(api + "/projects")).json()).items, []);
  const a = await post("/projects", { name: "Alpha" });
  const b = await post("/projects", { name: "Beta" });
  const create = (goal, auto_start) => post("/explorations", { project_id: Number(a.id), goal, auto_start });
  const active = await create("Running task", true);
  const paused = await create("Paused task", false);
  const child = await create("Domain cleanup", true);
  for (const task of [paused, child]) {
    const res = await page.request.post(api + "/explorations/" + task.id + "/files/upload", {
      multipart: { files: { name: "input.txt", mimeType: "text/plain", buffer: Buffer.from("attachment") } },
    });
    assert.equal(res.status(), 201, await res.text());
  }
  const chat = await post("/conversations", { project_id: Number(a.id), agent_key: "assistant" });
  const button = name => page.getByRole("button", { name, exact: true });
  async function confirm(path) {
    const response = page.waitForResponse(r => r.url() === api + path && r.request().method() === "DELETE");
    await button("确认删除").click();
    const res = await response;
    assert.equal(res.status(), 200, await res.text());
    assert.equal((await res.json()).cleanup_failed, false);
    assert.equal((await page.request.get(api + path)).status(), 404);
  }
  await page.goto(base + "/tasks/?project=" + a.id);
  const observer = await page.context().newPage();
  observer.setDefaultTimeout(8000);
  await observer.goto(base + "/tasks/?project=" + a.id + "&id=" + active.id);
  await observer.getByRole("button", { name: "删除任务", exact: true }).waitFor();
  const remove = button("删除任务 #" + active.id);
  assert(await remove.isDisabled());
  await remove.hover();
  assert.match(await remove.getAttribute("title"), /先手动终止/);
  assert(await observer.getByRole("button", { name: "删除任务", exact: true }).isDisabled());
  for (const path of ["/explorations/" + active.id, "/projects/" + a.id]) {
    const res = await page.request.delete(api + path);
    assert.equal(res.status(), 409);
    const response = await res.json();
    assert.equal(response.code, "task_running");
    assert(response.blockers.some(b => b.task_id === active.id));
    assert.equal((await (await page.request.get(api + "/explorations/" + active.id)).json()).status, "open");
  }
  page.once("dialog", dialog => dialog.accept());
  await button("终止 #" + active.id).click();
  await remove.click();
  await button("取消").click();
  assert.equal((await page.request.get(api + "/explorations/" + active.id)).status(), 200);
  await remove.click();
  await confirm("/explorations/" + active.id);
  await remove.waitFor({ state: "detached" });
  await observer.waitForURL(base + "/tasks/?project=" + a.id);
  await page.getByText("Paused task", { exact: true }).click();
  await button("删除任务").click();
  await confirm("/explorations/" + paused.id);
  await page.waitForURL(base + "/tasks/?project=" + a.id);
  await page.getByText("Domain cleanup", { exact: true }).waitFor();
  await page.goto(base + "/settings/?tab=domains&project=" + a.id);
  await button("删除领域").click();
  const taskLink = page.getByRole("link", { name: "查看任务 #" + child.id, exact: true });
  await taskLink.waitFor();
  assert.equal(await button("确认删除").count(), 0);
  assert.equal((await (await page.request.get(api + "/explorations/" + child.id)).json()).status, "open");
  await taskLink.click();
  page.once("dialog", dialog => dialog.accept());
  await button("终止").click();
  await page.getByText("已终止", { exact: true }).first().waitFor();
  await page.goto(base + "/settings/?tab=domains&project=" + a.id);
  await button("删除领域").click();
  await button("确认删除").waitFor();
  // A task can start after preflight but before the user confirms.
  const late = await create("Late start", true);
  const rejected = page.waitForResponse(r => r.url() === api + "/projects/" + a.id && r.request().method() === "DELETE");
  await button("确认删除").click();
  assert.equal((await rejected).status(), 409);
  await page.getByRole("link", { name: "查看任务 #" + late.id, exact: true }).waitFor();
  assert.equal(await button("确认删除").count(), 0);
  await button("取消").click();
  await post("/explorations/" + late.id + "/cancel", {});
  await button("删除领域").click();
  await confirm("/projects/" + a.id);
  await page.waitForURL(base + "/settings/?tab=domains");
  assert.equal(await page.locator("#project-id").inputValue(), b.id);
  assert.equal((await page.request.get(api + "/explorations/" + child.id)).status(), 404);
  assert.equal((await page.request.get(api + "/conversations/" + chat.id)).status(), 404);
  await observer.waitForFunction(id => document.querySelector("#project-id")?.value === id, b.id);
  await observer.close();
  await button("删除领域 Beta").click();
  await confirm("/projects/" + b.id);
  await page.locator("main").getByText("暂无领域", { exact: true }).waitFor();
  await page.reload();
  await page.locator("main").getByText("暂无领域", { exact: true }).waitFor();
  assert.deepEqual(errors, []);
  console.log("Deletion UI passed");
} finally {
  await browser.close();
}
