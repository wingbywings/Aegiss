const { execFile } = require("node:child_process");
const fs = require("node:fs");
const net = require("node:net");
const readline = require("node:readline");
const { promisify } = require("node:util");

const exec = promisify(execFile);
const cli = "/worker/node_modules/.bin/playwright-cli";
const send = value => process.stdout.write(JSON.stringify(value) + "\n");

async function run(...args) {
  const { stdout } = await exec(cli, [...args, "--json"], { timeout: 15000, maxBuffer: 512 * 1024 });
  const result = JSON.parse(stdout);
  if (result.isError || result.result?.isError) throw new Error("command failed");
}

// No shell, caller-supplied options, file paths, selectors or JavaScript.
function argsFor({ command, ref, value, url }) {
  switch (command) {
    case "open": case "goto":
      if (url?.startsWith("https://")) return ["goto", url];
      break;
    case "snapshot": case "console": case "tab-list": case "tab-close": return [];
    case "tab-new":
      if (url?.startsWith("https://")) return ["goto", url];
      break;
    case "tab-select":
      if (/^[0-2]$/.test(value)) return ["tab-select", value];
      break;
    case "screenshot":
      if (!ref || /^(f[0-9]+)?e[0-9]+$/.test(ref))
        return [command, ...(ref ? [ref] : []), "--filename=capture.png"];
      break;
    case "video-start": return [command, "capture.webm", "--fps=10"];
    case "video-stop": case "tracing-start": case "tracing-stop": return [command];
    case "pdf": return [command, "--filename=capture.pdf"];
    case "viewport":
      if (value === "mobile") return ["resize", "390", "844"];
      if (value === "desktop") return ["resize", "1280", "720"];
      break;
    case "go-back": case "go-forward": case "reload": return [command];
    case "press":
      if (["Enter", "Tab", "Escape", "ArrowDown", "ArrowUp", "Space", "PageDown", "PageUp", "Home", "End"].includes(value)) return [command, value];
      break;
    case "click": case "dblclick": case "hover": case "check": case "uncheck":
      if (/^(f[0-9]+)?e[0-9]+$/.test(ref)) return [command, ref];
      break;
    case "fill": case "select":
      if (/^(f[0-9]+)?e[0-9]+$/.test(ref) && typeof value === "string" && !value.startsWith("-")) return [command, ref, value];
      break;
  }
  throw new Error("invalid command");
}

// Send the CLI trace as bounded individual members. The host checks names
// again and creates a ZIP without mounting a host directory into Chromium.
const traces = ".playwright-cli/traces";
function readTrace() {
  const parts = Object.create(null);
  let remaining = 4 * 1024 * 1024;
  const files = fs.readdirSync(traces, { recursive: true });
  if (files.length > 512) throw new Error("trace member limit");
  for (const name of files) {
    const path = traces + "/" + name;
    const entry = fs.lstatSync(path);
    if (!entry.isFile()) continue;
    remaining -= entry.size;
    if (remaining < 0) throw new Error("trace size limit");
    parts[name] = fs.readFileSync(path, "base64");
  }
  return parts;
}

module.exports = async function browserCLI() {
  process.chdir("/tmp");
  process.env.NO_UPDATE_NOTIFIER = "1";
  fs.writeFileSync("config.json", JSON.stringify({
    browser: {
      browserName: "chromium",
      launchOptions: { headless: true, executablePath: process.env.AEGISS_RENDERER_CHROMIUM },
      contextOptions: { acceptDownloads: false, serviceWorkers: "block", viewport: { width: 1280, height: 720 } },
      initPage: ["/worker/cli-init.cjs"],
    },
    timeouts: { action: 3500, navigation: 12000 },
  }));
  const dynamic = process.env.AEGISS_BROWSER_PUBLIC === "1";
  const pending = new Map();
  let sequence = 0;
  const relay = net.createServer({ allowHalfOpen: true }, socket => {
    let request = "";
    socket.setEncoding("utf8");
    socket.on("error", () => socket.destroy());
    socket.on("data", data => { request += data; });
    socket.on("end", () => {
      const { url, kind } = JSON.parse(request);
      const id = ++sequence;
      pending.set(id, socket);
      send(dynamic ? { id, url, kind } : { url, kind });
    });
  });
  await new Promise(resolve => relay.listen("/tmp/browser.sock", resolve));
  const lines = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
  let busy = false;
  const tabs = [0];
  let active = 0;
  let sequenceTab = 0;
  let recording = false;
  let tracing = false;
  async function act(action) {
    const args = argsFor(action);
    // Reserved exit codes identify fatal stages without forwarding CLI stderr.
    if (action.command === "open") {
      try { await run("open", "--config=/tmp/config.json"); }
      catch (error) { process.exit(error?.killed ? 21 : 20); }
    }
    let failed = false;
    let notice;
    const fail = error => {
      failed = true;
      notice = error?.killed ? "command_timeout" : "command_failed";
    };
    const capture = action.command === "pdf" ? "capture.pdf" :
      action.command === "screenshot" ? "capture.png" :
      action.command === "video-stop" ? "capture.webm" : null;
    if (capture && capture !== "capture.webm") fs.rmSync(capture, { force: true });
    try {
      if (recording && action.command.startsWith("tab-") && action.command !== "tab-list")
        throw new Error("stop recording before switching tabs");
      if (action.command === "video-start") {
        if (recording || tabs.length !== 1) throw new Error("record one tab only");
        fs.rmSync("capture.webm", { force: true });
      }
      if (action.command === "tracing-start") {
        if (tracing) throw new Error("trace in progress");
        fs.rmSync(traces, { recursive: true, force: true });
      }
      if ((action.command === "video-stop" && !recording) || (action.command === "tracing-stop" && !tracing))
        throw new Error("no active recording");
      if (action.command === "tab-new") {
        if (tabs.length >= 3) throw new Error("tab limit");
        const slot = ++sequenceTab;
        fs.writeFileSync("new-tab", String(slot));
        try { await run("tab-new"); }
        finally { fs.rmSync("new-tab", { force: true }); }
        active = tabs.push(slot) - 1;
      } else if (action.command === "tab-close") {
        if (tabs.length < 2) throw new Error("last tab");
        await run("tab-close", String(active));
        tabs.splice(active, 1);
        active = 0;
        await run("tab-select", "0");
      } else if (action.command === "tab-select") {
        if (Number(action.value) >= tabs.length) throw new Error("invalid tab");
      }
    } catch (error) { fail(error); }
    if (!failed && args.length) {
      try { await run(...args); } catch (error) { fail(error); }
    }
    if (!failed && action.command.startsWith("video-")) recording = action.command === "video-start";
    if (!failed && action.command.startsWith("tracing-")) tracing = action.command === "tracing-start";
    if (!failed && action.command === "tab-select") active = Number(action.value);
    const redirect = `redirect-${tabs[active]}`;
    for (let hops = 0; dynamic && fs.existsSync(redirect); hops++) {
      const target = fs.readFileSync(redirect, "utf8");
      fs.unlinkSync(redirect);
      if (hops >= 5 || !target.startsWith("https://")) { failed = true; notice = "redirect_limit"; break; }
      try { await run("goto", target); } catch (error) { fail(error); break; }
    }
    const { stdout } = await exec(cli, ["snapshot", "--raw"], { timeout: 7000, maxBuffer: 512 * 1024 })
      .catch(error => process.exit(error?.killed ? 23 : 22));
    const current = `url-${tabs[active]}`;
    const url = fs.existsSync(current) ? fs.readFileSync(current, "utf8") : "about:blank";
    let data, diagnostics, trace;
    if (!failed && action.command === "tracing-stop") {
      try { trace = readTrace(); } catch (error) { fail(error); }
      finally { fs.rmSync(traces, { recursive: true, force: true }); }
    }
    if (capture) {
      try {
        if (!failed && fs.statSync(capture).size <= 4 * 1024 * 1024)
          data = fs.readFileSync(capture, "base64");
        else failed = true;
      } catch (error) { fail(error); }
      finally { fs.rmSync(capture, { force: true }); }
    }
    if (action.command === "console") {
      try {
        const logs = await exec(cli, ["console", "warning", "--raw"], { timeout: 5000, maxBuffer: 128 * 1024 });
        diagnostics = logs.stdout.slice(0, 2000);
      } catch (error) { fail(error); }
    }
    if (url === "about:blank" || url.startsWith("chrome-error:")) failed = true;
    send({ trace: failed ? undefined : trace, data: failed ? undefined : data, result: { active, tabs: tabs.length, diagnostics, url, failed, notice, snapshot: stdout.slice(0, 12000), truncated: stdout.length > 12000 } });
  }
  try {
    for await (const line of lines) {
      const message = JSON.parse(line);
      if (message.action) {
        if (busy) throw new Error("overlapping browser actions");
        busy = true;
        act(message.action).catch(() => process.exit(1)).finally(() => { busy = false; });
      } else {
        const id = dynamic ? message.id : pending.keys().next().value;
        pending.get(id)?.end(line);
        pending.delete(id);
      }
    }
  } finally {
    relay.close();
    await run("close").catch(() => {});
  }
};

if (require.main === module) {
  module.exports().catch(() => {
    process.stderr.write("browser CLI failed\n");
    process.exitCode = 1;
  });
}
