// Pi in the import picker: its tab carries Pi's own mark, the custom providers
// of its models.json are picked to come in, each with its host (one on
// Gemini's API alone had none), and one whose key is a command's
// output is listed, said why, and can't be picked. All APIs and keys are
// fixtures.
const assert = require("node:assert/strict");
const fs = require("node:fs/promises");
const path = require("node:path");
const { test } = require("node:test");
const { chromium, webkit } = require("playwright");
const assets = process.env.ASSET_DIR || path.resolve(__dirname, "../assets");
const engines = process.env.BROWSER ? [process.env.BROWSER] : ["chromium", "webkit"];
const langs = ["en", "zh", "zh-TW", "ja", "de", "ko"];
const why = "a command gives its key or a header, and magpie doesn't run it";

const sources = () => [{
  id: "pi", name: "Pi", path: "/fixture/.pi/agent/models.json", found: true,
  items: [
    { ref: "relay-gpt", from: "relay-gpt", fingerprint: "gpt", status: "new",
      provider: { id: "relay-gpt", name: "Relay GPT", responses: "https://relay.example.com/v1", key: "sk-r…7c", models: ["gpt-6.2-sol"] } },
    { ref: "relay-gemini", from: "relay-gemini", fingerprint: "gemini", status: "new",
      provider: { id: "relay-gemini", name: "Relay Gemini", gemini: "https://gemini.example.com/v1beta", key: "sk-g…7c", models: ["gemini-4-argon"] } },
    { ref: "vault", from: "vault", fingerprint: "vault", skip: why, provider: { name: "vault" } },
  ],
}];

for (const engine of engines) {
  for (const lang of langs) {
    for (const width of [900, 390]) {
      test(`${engine} ${lang} ${width}px: Pi's provider is picked, one on a command is not`, async (t) => {
        const browser = await (engine === "webkit" ? webkit.launch() : chromium.launch({ channel: "chromium" }));
        const page = await browser.newPage({ viewport: { width, height: 900 }, reducedMotion: "reduce" });
        page.setDefaultTimeout(7000);
        page.setDefaultNavigationTimeout(60000);
        const errors = [], posts = [];
        page.on("pageerror", (e) => errors.push(e.stack || e.message));
        await page.route("**/*", async (route) => {
          const req = route.request(), url = new URL(req.url());
          const json = (data) => route.fulfill({ json: data });
          if (url.pathname === "/boot.js") return route.fulfill({ contentType: "text/javascript", body: `window.bootPrefs={lang:"${lang}",theme:"light",web:true};` });
          if (url.pathname === "/api/state") return json({ agents: [], profiles: [], settings: { lang, theme: "light" } });
          if (url.pathname === "/api/providers") return json({ providers: [], presets: [], excluded: [], gateway: { running: true, window: true } });
          if (url.pathname === "/api/groups") return json({ groups: [], pools: [] });
          if (url.pathname === "/api/importapps/discovery") return json([]);
          if (url.pathname === "/api/importapps") {
            if (req.method() === "GET") return json(sources());
            posts.push(req.postDataJSON());
            return json({ added: ["Relay GPT", "Relay Gemini"], state: { providers: [], presets: [], excluded: [], gateway: { running: true, window: true } } });
          }
          if (url.pathname === "/api/gateway/trace") return new Promise(() => {});
          if (url.pathname.startsWith("/api/")) return json({});
          const file = path.join(assets, url.pathname === "/" ? "index.html" : url.pathname);
          const contentType = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png" }[path.extname(file)];
          try { await route.fulfill({ body: await fs.readFile(file), contentType }); } catch { await route.fulfill({ status: 404, body: "" }); }
        });
        t.after(async () => {
          await browser.close();
          assert.deepEqual(errors, []);
        });
        await page.goto("http://magpie.test/?view=providers");
        await page.waitForFunction(() => typeof openImportApps === "function");
        await page.evaluate(() => openImportApps());
        const picker = page.locator("#modal .importapps");
        await picker.locator(".approw").first().waitFor();
        const T = (s, v) => page.evaluate(([s, v]) => t(s, v), [s, v]);

        // the tab's mark is Pi's, and it loads
        const logo = picker.locator(".apptab .applogo");
        assert.match(await logo.getAttribute("src"), /icons\/pi\.svg$/);
        await page.waitForFunction(() => document.querySelector("#modal .apptab .applogo").complete);
        assert((await logo.evaluate((img) => img.naturalWidth)) > 0, "Pi's mark loads");

        const go = picker.locator(".approw", { hasText: "Relay GPT" });
        const gem = picker.locator(".approw", { hasText: "Relay Gemini" });
        assert.match(await go.locator(".sub").first().textContent(), /^relay\.example\.com · /);
        assert.match(await gem.locator(".sub").first().textContent(), /^gemini\.example\.com · /);
        const vault = picker.locator(".approw", { hasText: "vault" });
        assert.equal(await go.locator('input[type="checkbox"]').isChecked(), true);
        assert.equal(await vault.locator('input[type="checkbox"]').isDisabled(), true);
        assert.equal(await vault.locator(".sub", { hasText: await T(why) }).count(), 1);
        assert.equal(await vault.locator(".apptag").textContent(), await T("Can't import"));
        if (lang !== "en") assert.notEqual(await T(why), why);

        const fits = await picker.evaluate((ed) => [...ed.querySelectorAll(".approw")].every((r) => r.scrollWidth <= r.clientWidth + 1) && ed.getBoundingClientRect().right <= innerWidth);
        assert(fits, "rows fit the window");

        await picker.locator(".bar button.primary").click();
        await page.waitForFunction(() => !importingApps);
        assert.deepEqual(posts, [{ picks: [{ source: "pi", ref: "relay-gpt", mode: "add" }, { source: "pi", ref: "relay-gemini", mode: "add" }] }]);
      });
    }
  }
}
