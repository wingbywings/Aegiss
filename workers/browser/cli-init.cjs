// Loaded only by the CLI daemon. All network bytes must pass through the
// worker's private socket and then through the host's project site policy.
const net = require("node:net");
const fs = require("node:fs");

function fetchResource(url, kind) {
  return new Promise((resolve, reject) => {
    const socket = net.createConnection("/tmp/browser.sock");
    let reply = "";
    socket.setEncoding("utf8");
    socket.on("connect", () => socket.end(JSON.stringify({ url, kind })));
    socket.on("data", data => { reply += data; });
    socket.on("end", () => {
      try { resolve(JSON.parse(reply)); } catch (e) { reject(e); }
    });
    socket.on("error", reject);
  });
}

let opened = false;
exports.default = async ({ page }) => {
  // Ignore unsolicited popups. Only a host tab-new action can allocate a slot.
  let slot = "0";
  if (opened) {
    if (!fs.existsSync("/tmp/new-tab") || await page.opener()) return page.close();
    slot = fs.readFileSync("/tmp/new-tab", "utf8");
    fs.unlinkSync("/tmp/new-tab");
  }
  opened = true;
  const dynamic = process.env.AEGISS_BROWSER_PUBLIC === "1";
  const types = ["document", "stylesheet", "image", "script"];
  if (dynamic) types.push("fetch", "xhr", "font");
  page.on("framenavigated", frame => {
    if (frame === page.mainFrame()) fs.writeFileSync(`/tmp/url-${slot}`, frame.url());
  });
  await page.route("**/*", async route => {
    const req = route.request();
    const kind = req.resourceType();
    if (req.method() !== "GET" || !types.includes(kind) ||
        req.frame() !== page.mainFrame()) return route.abort();
    const result = await fetchResource(req.url(), kind);
    // Playwright does not route the next request of a native redirect.
    // Navigate afresh so the host checks each destination, including its DNS.
    if (dynamic && result.location && kind === "document") {
      fs.writeFileSync(`/tmp/redirect-${slot}`, result.location);
      return route.fulfill({ status: 200, contentType: "text/html", body: "<title>Redirect</title>" });
    }
    if (!result.media) return route.abort();
    return route.fulfill({
      status: 200,
      headers: {
        "content-type": result.media,
        ...(dynamic && result.allowOrigin ? { "access-control-allow-origin": result.allowOrigin } : {}),
        "content-security-policy": dynamic
          ? "default-src 'none'; script-src https: 'unsafe-inline'; style-src https: 'unsafe-inline'; img-src https: data:; font-src https: data:; connect-src https:; form-action 'none'; base-uri 'none'"
          : "sandbox allow-scripts; default-src 'none'; script-src https: 'unsafe-inline'; style-src https: 'unsafe-inline'; img-src https: data:; form-action 'none'; base-uri 'none'",
      },
      body: Buffer.from(result.body || "", "base64"),
    });
  });
};
