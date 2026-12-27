// Checks the user interface in a real browser, with the demo world.
// Needs Go, Node and Playwright with Chromium:  node scripts/ui-check.mjs
// SHOTS=folder also saves pictures of the main views. BROWSER=msedge uses
// the installed Microsoft Edge instead of Chromium.
import { execFileSync, spawn } from "node:child_process";
import { createRequire } from "node:module";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { crc32 } from "node:zlib";

const require = createRequire(import.meta.url);
const { chromium } = (() => { try { return require("playwright"); } catch { return require("playwright-core"); } })();
const repo = path.dirname(path.dirname(fileURLToPath(import.meta.url)));
const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "anyinstall-ui-"));
const shots = process.env.SHOTS;
const only = process.argv[2]; // part of a check's name

const exe = path.join(tmp, process.platform === "win32" ? "ai.exe" : "ai");
execFileSync("go", ["build", "-o", exe, "."], { cwd: repo, stdio: "inherit" });

// Starts the program with a fresh demo world.
async function startApp() {
  const home = fs.mkdtempSync(path.join(tmp, "home-"));
  const p = spawn(exe, ["--demo"], {
    env: { ...process.env, HOME: home, TMPDIR: home, TEMP: home, TMP: home, ANYINSTALL_NO_BROWSER: "1" },
    stdio: ["ignore", "pipe", "ignore"],
  });
  const url = await new Promise((resolve, reject) => {
    let out = "";
    p.stdout.on("data", (d) => { const m = (out += d).match(/http:\/\/\S+/); if (m) resolve(m[0]); });
    p.on("exit", () => reject(new Error("the program ended: " + out)));
  });
  return { url, root: path.join(home, "AnyInstall-Demo"), stop: () => p.kill() };
}

const browser = await chromium.launch({ channel: process.env.BROWSER || undefined });
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const checks = [];
const check = (name, opts, fn) => checks.push({ name, opts, fn });
function same(got, want, what) {
  if (JSON.stringify(got) !== JSON.stringify(want)) throw new Error(`${what}: got ${JSON.stringify(got)}, want ${JSON.stringify(want)}`);
}
function has(text, part, what) {
  if (!String(text).includes(part)) throw new Error(`${what}: "${part}" is missing in "${text}"`);
}

const text = (pg, sel) => pg.$eval(sel, (e) => e.innerText.replace(/\s*\n+\s*/g, " / ")).catch(() => "");
const openGame = async (pg, id) => {
  if (await pg.$("[data-action=change-game]")) await pg.click("[data-action=change-game]");
  await pg.click(`[data-action=pick-game][data-game="${id}"]`);
  await pg.waitForSelector("#content .list, #content .empty b");
};
const tab = async (pg, name) => { await pg.click(`[data-tab=${name}]`); await sleep(250); };
const ticked = (pg) => pg.$$eval("#content [role=checkbox][data-sel]", (e) => e.map((x) => (x.ariaChecked === "true" ? 1 : 0)));
const focused = (pg) => pg.evaluate(() => document.activeElement.id || JSON.stringify({ ...document.activeElement.dataset }));
const file = (name, content = "x") => ({ name, mimeType: "application/octet-stream", buffer: Buffer.from(content) });
const choose = async (pg, files, before) => {
  const [chooser] = await Promise.all([pg.waitForEvent("filechooser"), pg.click("[data-action=pick-file]")]);
  if (before) await before();
  await chooser.setFiles(files);
  await sleep(400);
};
const drop = async (pg, names) => {
  const dt = await pg.evaluateHandle((names) => {
    const d = new DataTransfer();
    for (const n of names) d.items.add(new File(["x"], n));
    return d;
  }, names);
  await pg.dispatchEvent("body", "drop", { dataTransfer: dt });
  await sleep(400);
};
// Answers of the program that the demo cannot give.
const answer = (pg, url, status, body) => pg.route(url, (r) => r.fulfill({ status, json: body }));
const count = (pg, url) => { let n = 0; pg.on("request", (r) => { if (r.url().includes(url)) n++; }); return () => n; };
const mod = (key, more = {}) => ({ key, name: key, modId: key.toLowerCase(), kind: "mod", status: "new", selectable: true, checked: true, group: key.toLowerCase(), ...more });
const item = (name, mods, more = {}) => ({ path: "/dl/" + name, file: name, kind: "zip", size: 1000, modified: "2026-12-01T10:00:00Z", mods, ...more });
// Writes a download that is some minutes old.
function zip(file, files, minutes = 0) {
  const parts = [], list = [];
  let at = 0, n = 0;
  for (const [name, text] of Object.entries(files)) {
    const data = Buffer.from(text), path = Buffer.from(name);
    const head = Buffer.alloc(26);
    head.writeUInt16LE(20, 0); head.writeUInt16LE(0x800, 2); head.writeUInt32LE(crc32(data), 10);
    head.writeUInt32LE(data.length, 14); head.writeUInt32LE(data.length, 18); head.writeUInt16LE(path.length, 22);
    parts.push(Buffer.from("PK\x03\x04"), head, path, data);
    const tail = Buffer.alloc(14);
    tail.writeUInt32LE(at, 10);
    list.push(Buffer.from("PK\x01\x02\x14\x00"), head, tail, path);
    at += 30 + path.length + data.length; n++;
  }
  const dir = Buffer.concat(list), end = Buffer.alloc(18);
  end.writeUInt16LE(n, 4); end.writeUInt16LE(n, 6); end.writeUInt32LE(dir.length, 8); end.writeUInt32LE(at, 12);
  fs.writeFileSync(file, Buffer.concat([...parts, dir, Buffer.from("PK\x05\x06"), end]));
  const time = Date.now() / 1000 - minutes * 60;
  fs.utimesSync(file, time, time);
}
// The files of an overhaul for 7 Days to Die and the mods it brings.
function overhaul(name, brings) {
  const files = {};
  for (const x of [name, ...brings]) files[`Mods/${x}/ModInfo.xml`] = `<?xml version="1.0"?><xml><Name value="${x.replace(/ /g, "")}"/><DisplayName value="${x}"/><Version value="1.0"/></xml>`;
  for (const x of ["items", "blocks", "recipes", "loot", "progression", "entityclasses", "entitygroups", "buffs", "quests"]) files[`Mods/${name}/Config/${x}.xml`] = "<configs>" + " ".repeat(300 << 10) + "</configs>";
  return files;
}
const rowOf = (name) => `#content .row:has(.rname:text("${name}"))`;

// ---------- choosing mods ----------

check("variants of a mod are shown, only one can be ticked", { game: "7dtd" }, async ({ pg }) => {
  await answer(pg, /api\/scan/, 200, { items: [item("MyHud.zip", [
    mod("Large", { name: "MyHud", group: "myhud", variant: "Option A - Large" }),
    mod("Small", { name: "MyHud", group: "myhud", variant: "Option B - Small" }),
  ])] });
  await pg.click("[data-action=refresh]");
  await pg.waitForSelector(".sublist");
  same(await pg.$$eval(".sublist .variant", (e) => e.map((x) => x.textContent)), ["Option A - Large", "Option B - Small"], "variants");
  same(await ticked(pg), [1, 0], "only the first is ticked");
  await pg.click(".sublist .row:nth-child(2)");
  same(await ticked(pg), [0, 1], "the other one is ticked");
  await pg.click("[data-tab=mine]"); await tab(pg, "new");
  same(await ticked(pg), [0, 1], "the choice survives a new search");
  await pg.click(".sublist .row:nth-child(2)");
  await pg.click("[data-tab=mine]"); await tab(pg, "new");
  same(await ticked(pg), [0, 0], "none stays none");
  await pg.click("[data-action=toggle-pack]");
  same(await ticked(pg), [1, 0], "the pack ticks one of them");
  has(await text(pg, ".btn-go"), "1 Mod installieren", "button");
});

check("variants stay visible in a closed pack", { game: "7dtd" }, async ({ pg }) => {
  const plain = Array.from({ length: 12 }, (_, i) => mod("Teil" + i));
  await answer(pg, /api\/scan/, 200, { items: [item("Paket.zip", [...plain, mod("A", { group: "v", variant: "groß" }), mod("B", { group: "v", variant: "klein", checked: false })])] });
  await pg.click("[data-action=refresh]");
  await pg.waitForSelector(".sublist");
  same((await pg.$$(".sublist .row")).length, 2, "rows while closed");
  has(await text(pg, ".row"), "Mehrere Varianten", "hint");
  same(await pg.getAttribute("[data-action=toggle-pack]", "aria-checked"), "true", "one variant is enough for a full tick");
  await pg.click("[data-action=toggle-open]");
  same((await pg.$$(".sublist .row")).length, 14, "rows while open");
});

check("two downloads of one mod: only one can be ticked", { game: "7dtd" }, async ({ pg }) => {
  await answer(pg, /api\/scan/, 200, { items: [
    item("Fov 2.zip", [mod("a", { name: "Fov", group: "fov", version: "2.0" })]), item("Fov 1.zip", [mod("b", { name: "Fov", group: "fov", version: "1.0", checked: false })]),
  ] });
  await pg.click("[data-action=refresh]");
  await pg.waitForSelector(rowOf("Fov"));
  same(await ticked(pg), [1, 0], "start");
  await pg.click('[data-sel*="Fov%201"]');
  same(await ticked(pg), [0, 1], "after the click");
  has(await text(pg, ".toast"), "„Fov 2.zip“ ist jetzt abgewählt", "message");
});

check("installed mods can be installed again, but are not ticked", { game: "7dtd" }, async ({ pg }) => {
  const list = (status) => ({ items: [item("HUD.zip", [mod("HUD", { status, reinstall: status === "installed", checked: status === "new" })])] });
  await pg.route(/api\/scan/, (r) => r.fulfill({ json: list(state) }));
  let state = "new";
  await pg.click("[data-action=refresh]");
  await pg.waitForSelector(rowOf("HUD"));
  same(await ticked(pg), [1], "new");
  await pg.route(/api\/install$/, (r) => { state = "installed"; return r.fulfill({ json: { installed: [{ name: "HUD", status: "new", source: "/dl/HUD.zip", file: "HUD.zip", kind: "mod" }] } }); });
  await pg.click("[data-action=install]");
  await pg.click("[data-action=back]");
  await sleep(200);
  same(await ticked(pg), [0], "not ticked after the install");
  has(await text(pg, ".row"), "Schon installiert / noch einmal installieren", "row");
  has(await text(pg, ".tab[data-tab=new]"), "0", "does not count as new");
  await pg.click(".row");
  has(await text(pg, ".btn-go"), "1 Mod installieren", "button");
});

// ---------- overhauls ----------

check("a new overhaul replaces the old one", { game: "7dtd" }, async ({ pg, app }) => {
  const dl = path.join(app.root, "Downloads");
  const shot = (name) => shots && pg.screenshot({ path: path.join(shots, `overhaul-${name}.png`) });
  const pack = (file) => `#content .row:has(.rmeta:text("${file}"))`;
  const mine = async () => +(await text(pg, ".tab[data-tab=mine]")).match(/\d+/)[0];
  zip(path.join(dl, "Alt.zip"), overhaul("Alte Welt", ["0-Kern", "0-Waffen"]), 60);
  await pg.click("[data-action=refresh]");
  await pg.waitForSelector(pack("Alt.zip"));
  await pg.click("[data-action=install]");
  await pg.waitForSelector(".done");
  await pg.click("[data-action=back]");
  await sleep(300);
  const before = await mine();
  zip(path.join(dl, "Neu.zip"), overhaul("Neue Welt", ["0-Kern"]), -1);
  await pg.click("[data-action=refresh]");
  await pg.waitForSelector(pack("Neu.zip"));
  await sleep(300);
  has(await text(pg, pack("Neu.zip")), "Dieses Overhaul ersetzt „Alte Welt“. Beide zusammen laufen nicht, deshalb entfernt Any Install dabei 3 alte Mods.", "hint");
  await shot("vorher");
  await pg.click("[data-action=show-names]");
  same(await text(pg, ".dialog p"), "Alte Welt / 0-Kern / 0-Waffen", "names");
  await shot("welche");
  await pg.click("[data-action=dialog-ok]");
  has(await text(pg, ".btn-go"), "2 Mods installieren", "button");
  await pg.click("[data-action=install]");
  await pg.waitForSelector(".done");
  const done = await text(pg, ".done");
  has(done, "„Alte Welt“ wurde entfernt, zusammen 3 alte Mods.", "result");
  has(done, "Fang mit dem neuen Overhaul eine neue Welt an. Deine alte Welt passt nur zu „Alte Welt“.", "new world");
  same((await pg.$$("[data-action=purge]")).length, 0, "nothing to delete on this page");
  has(done, "noch eingeschaltet", "other mods");
  await shot("fertig");
  await pg.click("[data-action=back]");
  await tab(pg, "mine");
  same((await pg.$$(`.mrow:has(.rname:text("Alte Welt"))`)).length, 0, "the old one is gone");
  same(await mine(), before - 1, "mods");
  has(await text(pg, "[data-action=undo]"), "Rückgängig: „Alte Welt“ zurückholen", "undo");
  has(await text(pg, "#content"), "Die Dateien von „Alte Welt“ (2,6 MB) liegen noch in der Sicherung", "backup");
  await shot("meine");
  await pg.setViewportSize({ width: 480, height: 800 });
  same(await pg.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true, "fits into a narrow window");
  await shot("schmal");
  await pg.setViewportSize({ width: 1280, height: 720 });

  // Undo, the same once more, then free the space.
  await pg.click("[data-action=undo]");
  await pg.waitForSelector(`.mrow:has(.rname:text("Alte Welt"))`);
  same(await mine(), before, "mods after undo");
  await tab(pg, "new");
  await pg.click("[data-action=install]");
  await pg.waitForSelector(".done");
  await pg.click("[data-action=back]");
  await tab(pg, "mine");
  const purges = count(pg, "/api/purge");
  await pg.focus("[data-action=purge]");
  await pg.keyboard.down("Enter"); await pg.keyboard.down("Enter"); await pg.keyboard.up("Enter");
  await pg.dblclick("[data-action=purge]");
  await pg.waitForSelector(".dialog");
  await pg.evaluate(() => document.querySelector("[data-action=dialog-go]").click()); // as if it was under the mouse
  await sleep(300);
  same(purges(), 0, "a double click or a key held down deletes nothing");
  has(await text(pg, ".dialog"), "Diese Mods wurden zusammen mit „Alte Welt“ entfernt und lassen sich danach nicht mehr zurückholen.", "question");
  has(await text(pg, ".dialog"), "0-Waffen", "names");
  await shot("loeschen");
  await sleep(700);
  await pg.click("[data-action=dialog-go]");
  await pg.waitForSelector('.toast:has-text("Gelöscht. 2,6 MB sind wieder frei.")');
  same((await pg.$$("[data-action=purge]")).length, 0, "the button is gone");

  // The whole overhaul can be removed.
  await pg.click(`.mrow:has(.rname:text("Neue Welt")) [data-action=remove]`);
  has(await text(pg, ".confirm"), "„Neue Welt“ ist ein Overhaul und hat einen weiteren Mod mitgebracht", "question");
  await shot("entfernen");
  await pg.click("[data-action=confirm-remove][data-all]");
  await sleep(500);
  same(await mine(), before - 3, "mods at the end");
});

check("only one overhaul can be ticked", { game: "7dtd" }, async ({ pg }) => {
  await answer(pg, /api\/scan/, 200, { items: [
    item("B.zip", [mod("Welt B", { overhaul: true }), mod("Kern", { group: "kern" })]),
    item("A.zip", [mod("Welt A", { overhaul: true, checked: false }), mod("Kern A", { name: "Kern", group: "kern", checked: false }), mod("Extra", { checked: false })]),
    item("Klein.zip", [mod("Klein")]),
  ] });
  await pg.click("[data-action=refresh]");
  await pg.waitForSelector('[data-action=toggle-pack][data-path="/dl/A.zip"]');
  const packs = () => pg.$$eval("[data-action=toggle-pack]", (e) => e.map((x) => x.ariaChecked));
  same(await packs(), ["true", "false"], "start");
  has(await text(pg, ".btn-go"), "3 Mods installieren", "button");
  await pg.click('[data-action=toggle-pack][data-path="/dl/A.zip"]');
  same(await packs(), ["false", "true"], "after the click");
  has(await text(pg, ".toast"), "Es kann nur ein Overhaul installiert sein. „B.zip“ ist jetzt abgewählt.", "message");
  has(await text(pg, ".btn-go"), "4 Mods installieren", "button");
  // A single mod from the other download is allowed, and stays ticked.
  await pg.click('[data-action=toggle-open][data-path="/dl/B.zip"]');
  await pg.click('.sublist .row:has(.rname:text("Kern"))');
  const n = (await ticked(pg)).filter(Boolean).length;
  await pg.click("[data-tab=mine]"); await tab(pg, "new");
  same((await ticked(pg)).filter(Boolean).length, n, "ticks after a new search");
});

check("an overhaul that replaces another one goes with its mods or not at all", { game: "7dtd" }, async ({ pg }) => {
  const notes = [{ code: "replaces_overhaul_guess", level: "warn", params: { mod: "Alt", n: "3", names: "Alt\nKern\nMeiner" } }];
  await answer(pg, /api\/scan/, 200, { items: [item("Neu.zip", [mod("Neue Welt", { overhaul: true, notes }), mod("Kern"), mod("Waffen")])] });
  await pg.click("[data-action=refresh]");
  await pg.waitForSelector('[data-action=toggle-pack][data-path="/dl/Neu.zip"]');
  has(await text(pg, "#content"), "Es können auch eigene von dir dabei sein, sieh dir die Liste an.", "hint");
  await pg.click("[data-action=toggle-open]");
  same(await ticked(pg), [1, 1, 1], "start");
  await pg.click(`.sublist ${rowOf("Neue Welt").replace("#content ", "")}`);
  same(await ticked(pg), [0, 0, 0], "without the overhaul");
  await pg.click(`.sublist ${rowOf("Neue Welt").replace("#content ", "")}`);
  same(await ticked(pg), [1, 1, 1], "with it");
  await pg.click(`.sublist ${rowOf("Waffen").replace("#content ", "")}`);
  same(await ticked(pg), [1, 1, 0], "one mod less");
});

check("the page says when it is a guess what belongs to an overhaul", { game: "7dtd" }, async ({ pg }) => {
  await answer(pg, /api\/installed/, 200, { items: [{ id: "a", name: "Alt", kind: "mod", enabled: true, canToggle: true, overhaul: true, paths: [] }], overhauls: { a: { names: ["Alt", "Kern", "Meiner"], guess: true } }, location: {}, canLaunch: false });
  await tab(pg, "mine");
  await pg.click("[data-action=remove]");
  has(await text(pg, ".confirm"), "Zu dem Overhaul „Alt“ gehören vermutlich 2 weitere Mods. Es können aber auch eigene von dir dabei sein", "question");
});

// ---------- adding files ----------

check("a chosen file is taken even if the page was drawn again", { game: "7dtd" }, async ({ pg }) => {
  const imports = count(pg, "/api/import?");
  await choose(pg, [file("Truck.scs")], async () => { await pg.click("[data-action=lang][data-lang=en]"); await pg.click("[data-action=lang][data-lang=de]"); });
  same(imports(), 1, "imports");
  await pg.click("[data-action=dialog-ok]");
  await choose(pg, [file("Truck.scs")]);
  same(imports(), 2, "the same file can be chosen again");
  same(await pg.getAttribute("#file-input", "accept"), ".zip,.7z,.rar,.jar,.mrpack,.pak,.utoc,.ucas,.dll,.scs,.package,.ts4script", "file types");
});

check("usable files are taken, the others are named", { game: "steam-227300" }, async ({ pg }) => {
  const imports = count(pg, "/api/import?");
  await drop(pg, ["Truck.scs", "Foto.png"]);
  same(imports(), 1, "imports");
  has(await text(pg, ".dialog"), "„Foto.png“ kann Any Install nicht öffnen", "message");
  await pg.click("[data-action=dialog-ok]");
  has(await text(pg, "#content"), "hineingezogen", "list");
  // ... and can be taken off the list again.
  await pg.click(`${rowOf("Truck")} [data-action=forget-import]`);
  await sleep(300);
  if ((await text(pg, "#content")).includes("hineingezogen")) throw new Error("the file is still in the list");
});

check("a part of a split archive says what to do", { game: "7dtd" }, async ({ pg }) => {
  await drop(pg, ["Overhaul.7z.001", "Overhaul.7z.002"]);
  has(await text(pg, ".dialog"), "ist ein Teil von einem aufgeteilten Archiv", "message");
});

check("an empty list tells that it is searching", { game: "7dtd" }, async ({ pg }) => {
  let wait = 0;
  await pg.route(/api\/scan/, async (r) => { await sleep(wait); await r.fulfill({ json: { items: [], others: [] } }); });
  await pg.click("[data-action=refresh]");
  await sleep(300);
  has(await text(pg, "#content"), "Keine neuen Mods gefunden", "empty list");
  wait = 1200;
  await sleep(3000); // coming back too soon does not search again
  await pg.evaluate(() => window.dispatchEvent(new Event("focus")));
  await sleep(400);
  has(await text(pg, "#content"), "Durchsuche", "while searching");
  await sleep(1300);
  has(await text(pg, "#content"), "Keine neuen Mods gefunden", "after searching");
});

check("a file that is no mod for this game says so", { game: "7dtd" }, async ({ pg }) => {
  await drop(pg, ["Kaputt.zip", "Truck.scs"]);
  const msg = await text(pg, ".dialog");
  has(msg, "„Kaputt.zip“ ist nicht das, was der Name sagt", "text instead of an archive");
  has(msg, "In „Truck.scs“ wurde kein Mod für 7 Days to Die erkannt", "other game");
  await pg.click("[data-action=dialog-ok]");
  has(await text(pg, "#content"), "Truck.scs", "the files are shown");
});

check("a file dropped before choosing a game is kept", {}, async ({ pg }) => {
  const hint = () => pg.evaluate(() => getComputedStyle(document.body, "::after").content);
  await pg.evaluate(() => { const d = new DataTransfer(); d.items.add(new File(["x"], "a.zip")); document.body.dispatchEvent(new DragEvent("dragover", { dataTransfer: d, bubbles: true, cancelable: true })); });
  same(await hint(), '"Hier loslassen"', "hint while dragging");
  await sleep(700);
  same(await hint(), "none", "the hint goes away");
  await drop(pg, ["Truck.scs"]);
  has(await text(pg, ".toast"), "Wähle jetzt das Spiel", "message");
  await openGame(pg, "steam-227300");
  has(await text(pg, "#content"), "Truck", "list");
});

// ---------- one action at a time ----------

check("double Enter and double click send one request", { game: "7dtd" }, async ({ pg }) => {
  const toggles = count(pg, "/api/toggle");
  let installs = 0;
  await pg.route(/api\/install$/, async (r) => { installs++; await sleep(300); await r.continue(); });
  await pg.focus("[data-action=install]");
  await pg.keyboard.press("Enter"); await pg.keyboard.press("Enter");
  has(await text(pg, ".busy"), "Auch wenn du das Fenster schließt", "hint while installing");
  await pg.waitForSelector(".done");
  same(installs, 1, "installs");
  await pg.click("[data-action=back]"); await tab(pg, "mine");
  await pg.route(/api\/toggle/, async (r) => { await sleep(200); await r.continue(); });
  await pg.dblclick(".switch[aria-checked=true]", { force: true });
  await sleep(600);
  same(toggles(), 1, "toggles");
});

check("a big install shows how far it is", { game: "7dtd" }, async ({ pg }) => {
  let ended = false, free = 0;
  await pg.route(/api\/progress/, (r) => r.fulfill({ json: { done: 5.5 * 2 ** 30, total: 12.7 * 2 ** 30 } }));
  await pg.route(/api\/install$/, async (r) => {
    if (!free) return r.fulfill({ status: 409, json: { error: "no_space", params: { need: String(12.7 * 2 ** 30), free: String(3 * 2 ** 30), folder: "C:/Mods" } } });
    await sleep(1800); ended = true; await r.continue();
  });
  await pg.click(".btn-go");
  await pg.waitForSelector(".dialog");
  has(await text(pg, ".dialog"), "etwa 12,7 GB, frei sind 3 GB", "too little space");
  free = 1;
  await pg.click("[data-action=dialog-retry]");
  await pg.waitForFunction(() => document.querySelector(".progress b")?.textContent);
  same(ended, false, "the progress came after the install");
  has(await text(pg, ".progress"), "43 % (5,5 GB von 12,7 GB)", "progress");
  same(await pg.$eval(".progress", (e) => [e.ariaValueNow, e.querySelector("i").style.width]), ["43", "43%"], "bar");
  await pg.waitForSelector(".done");
});

check("standby in the middle of an install", { game: "7dtd" }, async ({ pg }) => {
  let id = "", installs = 0, asked = 0;
  // The program gets the order, but the page never gets the answer.
  await pg.route(/api\/install$/, async (r) => { installs++; id = r.request().headers()["x-run"]; await r.fetch(); await r.abort(); });
  await pg.route(/api\/progress\?run=/, (r) => {
    has(r.request().url(), "run=" + id, "asked for");
    asked++;
    if (asked === 1) return r.abort();
    if (asked < 4) return r.fulfill({ json: { done: 0, total: 0, run: id } });
    return r.continue();
  });
  await pg.click(".btn-go");
  await pg.waitForSelector(".done");
  same([installs, asked, (await pg.$$(".dialog")).length], [1, 4, 0], "installs, questions, errors");
  has(await text(pg, ".done"), "5 Mods", "result");
});

check("the page is loaded again during an install", { game: "7dtd" }, async ({ pg, app }) => {
  let asked = 0, body = { installed: [{ name: "A" }] }, status = 200;
  await pg.route(/api\/progress/, (r) => {
    const p = { done: 2 ** 30, total: 2 ** 32, run: "x" };
    if (asked >= 3) p.run = "";
    if (r.request().url().includes("run=x") && ++asked >= 3) { p.run = ""; p.answer = { status, body }; }
    return r.fulfill({ json: p });
  });
  await pg.goto(app.url);
  await pg.waitForFunction(() => document.querySelector(".progress b")?.textContent);
  has(await text(pg, "#overlay"), "Die Installation läuft noch", "message");
  await pg.waitForSelector("#content .list");
  has(await text(pg, ".toast"), "1 Mod ist installiert", "message at the end");
  asked = 0; status = 409; body = { error: "in_use" };
  await pg.goto(app.url);
  await pg.waitForSelector(".dialog");
  has(await text(pg, ".dialog"), "gerade in Benutzung", "error of the install");
});

check("a slow answer of another game is dropped", {}, async ({ pg }) => {
  await pg.route(/api\/(scan|installed)\?game=7dtd/, async (r) => { const resp = await r.fetch(); await sleep(700); await r.fulfill({ response: resp }).catch(() => {}); });
  await pg.click('[data-action=pick-game][data-game="7dtd"]');
  await openGame(pg, "steam-990080");
  const before = await text(pg, "#content");
  await sleep(1000);
  same(await text(pg, "#content"), before, "new mods");
  await openGame(pg, "7dtd").catch(() => {});
  await pg.click("[data-action=change-game]");
  await openGame(pg, "eldenring");
  await tab(pg, "mine");
  await sleep(1000);
  if ((await text(pg, "#content")).includes("Bessere Karte")) throw new Error("mods of the other game are shown");
});

check("a late error of another game is dropped", {}, async ({ pg }) => {
  await pg.route(/api\/(scan|installed)\?game=7dtd/, async (r) => { await sleep(500); await r.fulfill({ status: 500, json: { error: "failed" } }); });
  await pg.click('[data-action=pick-game][data-game="7dtd"]');
  await openGame(pg, "minecraft");
  await sleep(700);
  same(await text(pg, ".dialog"), "", "dialog");
});

// ---------- typing and keyboard ----------

check("a typed co-op password is saved before the game starts", { game: "eldenring" }, async ({ pg, app }) => {
  await pg.route(/api\/install$/, async (r) => {
    const res = await r.fetch();
    await r.fulfill({ json: { ...(await res.json()), canLaunch: true } });
  });
  const ini = path.join(app.root, "Steam/steamapps/common/ELDEN RING/Game/SeamlessCoop/ersc_settings.ini");
  let saved = "";
  await pg.route(/api\/launch/, (r) => { saved = fs.readFileSync(ini, "utf8"); return r.fulfill({ json: { ok: true } }); });
  await pg.click("[data-action=install]"); await pg.waitForSelector(".done");
  await pg.fill("#coop-pw", "Kumpelabend9");
  await pg.click(".done [data-action=launch]");
  await sleep(400);
  has(saved, "Kumpelabend9", "password when the game starts");
});

check("typed text, focus and cursor survive", { game: "eldenring" }, async ({ pg, app }) => {
  await pg.click("[data-action=install]"); await pg.waitForSelector(".done");
  await pg.click("[data-action=back]"); await tab(pg, "mine");
  await pg.fill("#coop-pw", "");
  await pg.type("#coop-pw", "Neues;Passwort");
  await sleep(3000);
  await pg.evaluate(() => window.dispatchEvent(new Event("focus")));
  await sleep(300);
  same([await pg.inputValue("#coop-pw"), await focused(pg)], ["Neues;Passwort", "coop-pw"], "after coming back");
  await pg.keyboard.press("Enter");
  await pg.waitForSelector(".dialog");
  await pg.keyboard.press("Enter"); // OK
  await sleep(100);
  same([await pg.inputValue("#coop-pw"), await focused(pg)], ["Neues;Passwort", "coop-pw"], "after an error");
  await pg.click("[data-action=lang][data-lang=en]");
  same(await pg.inputValue("#coop-pw"), "Neues;Passwort", "after changing the language");
  await pg.fill("#coop-pw", "Kumpelabend7");
  await pg.press("#coop-pw", "Enter");
  await sleep(300);
  has(await text(pg, ".toast"), "Saved", "message");
  const ini = path.join(app.root, "Steam/steamapps/common/ELDEN RING/Game/SeamlessCoop/ersc_settings.ini");
  has(fs.readFileSync(ini, "utf8"), "Kumpelabend7", "saved password");
});

check("the focus stays on the row and inside a dialog", { game: "7dtd" }, async ({ pg }) => {
  const row = await pg.$("#content [role=checkbox]");
  await row.focus();
  const at = await focused(pg);
  await pg.keyboard.press("Space");
  same(await focused(pg), at, "after Space");
  await answer(pg, /api\/install$/, 500, { error: "in_use", params: { mod: "Neues HUD" }, detail: "x" });
  await pg.focus("[data-action=install]");
  await pg.keyboard.press("Enter");
  await pg.waitForSelector(".dialog");
  has(await text(pg, ".dialog"), "„Neues HUD“: Eine Datei ist gerade in Benutzung", "error with the name of the mod");
  for (let i = 0; i < 5; i++) {
    await pg.keyboard.press("Tab");
    if (await pg.evaluate(() => document.querySelector("#app").contains(document.activeElement))) throw new Error("the focus left the dialog");
  }
  await pg.keyboard.press("Escape");
  has(await focused(pg), "install", "after closing the dialog");
  // A mouse or a finger must not leave a focus frame behind.
  await pg.click("#content [role=checkbox]");
  same(await pg.evaluate(() => !!document.querySelector("#app :focus-visible")), false, "focus frame after a click");
});

check("a folder can be typed when there is no folder window", { game: "7dtd" }, async ({ pg, app }) => {
  await pg.route(/api\/(folders|game-path)/, (r) => (r.request().postDataJSON().pick ? r.fulfill({ status: 409, json: { error: "no_picker" } }) : r.continue()));
  await pg.click("[data-action=folders]"); await pg.click("[data-action=add-folder]");
  await pg.waitForSelector("#folder-path");
  has(await text(pg, ".dialog"), "Füge den Pfad bitte als Text ein", "explanation");
  same(await pg.getAttribute("#folder-path", "placeholder"), "Pfad zum Ordner einfügen", "label");
  await pg.keyboard.type("/gibt/es/nicht"); await pg.keyboard.press("Enter");
  await sleep(200);
  has(await text(pg, ".dialog"), "Diesen Ordner gibt es nicht", "error");
  await pg.keyboard.press("Enter");
  same([await pg.inputValue("#folder-path"), await focused(pg)], ["/gibt/es/nicht", "folder-path"], "the folder window stays open");
  await pg.fill("#folder-path", path.join(app.root, "Documents")); await pg.keyboard.press("Enter");
  await sleep(200);
  has(await text(pg, ".folders"), "Documents", "folder list");
  await pg.keyboard.press("Escape");
  same(await text(pg, ".dialog"), "", "closed");
});

check("another folder can be chosen for a game that was found", {}, async ({ pg, app }) => {
  await pg.route(/api\/game-path/, (r) => (r.request().postDataJSON().pick ? r.fulfill({ status: 409, json: { error: "no_picker" } }) : r.continue()));
  await pg.click("[data-action=choose-path][data-game=minecraft]");
  await pg.waitForSelector("#path-minecraft");
  const other = path.join(app.root, "Prism/instances/Test/minecraft");
  fs.mkdirSync(path.join(other, "mods"), { recursive: true });
  fs.writeFileSync(path.join(other, "options.txt"), "");
  await pg.fill("#path-minecraft", other); await pg.press("#path-minecraft", "Enter");
  await sleep(400);
  has(await text(pg, ".tile:has([data-game=minecraft])"), "Prism", "folder on the tile");
  await pg.click("[data-action=reset-path][data-game=minecraft]");
  await sleep(300);
  if ((await text(pg, ".tile:has([data-game=minecraft])")).includes("Prism")) throw new Error("still the other folder");
});

// ---------- Minecraft ----------

const mcMod = (name, loader, code, mc) => mod(name, { kind: "jar", loader, mcVersion: mc, mcLabel: mc + "+", checked: false, notes: [{ code, level: "error", params: { loader, mc: mc + "+", need: mc + "+", have: "1.21.1" } }] });
const mcState = async (pg, notes, mods, installed = []) => {
  await pg.route(/api\/installed/, async (r) => {
    const j = await (await r.fetch()).json();
    await r.fulfill({ json: { ...j, location: { ...j.location, notes }, items: installed } });
  });
  await pg.route(/api\/state/, async (r) => {
    const j = await (await r.fetch()).json();
    j.games.find((g) => g.id === "minecraft").location.notes = notes;
    await r.fulfill({ json: j });
  });
  await answer(pg, /api\/scan/, 200, { items: mods.map((m) => item(m.name + ".jar", [m], { kind: "jar" })) });
  await pg.reload();
  await pg.waitForSelector(".tiles, #content .list");
  await openGame(pg, "minecraft");
  await sleep(200);
  return pg.$$eval(".banner", (e) => e.map((x) => x.innerText.replace(/\s*\n+\s*/g, " / ")));
};
const loaderNote = (loader) => ({ code: "mc_loader_found", level: "info", params: { loader, mc: "1.21.1" } });

check("Minecraft: one clear hint about the mod loader", {}, async ({ pg }) => {
  let b = await mcState(pg, [{ code: "mc_no_loader", level: "warn" }], [mcMod("Sodium", "fabric", "mc_needs_loader", "1.21.1")]);
  same(b.length, 1, "banners without a loader");
  has(b[0], "Fabric für Minecraft 1.21.1+ einrichten", "button");
  b = await mcState(pg, [loaderNote("forge")], [mcMod("Sodium", "fabric", "mc_needs_loader", "1.21.1")]);
  same(b.length, 2, "banners with Forge");
  has(b[1], "Für deine Fabric-Mods fehlt noch Fabric", "Fabric is missing");
  b = await mcState(pg, [loaderNote("forge")], [mcMod("QuiltMod", "quilt", "mc_needs_loader", "1.21.1")]);
  same(b.length, 1, "no Fabric button for a Quilt mod");
  has(await text(pg, "#content .row"), "nutze dafür den offiziellen Quilt-Installer", "Quilt hint");
});

check("Minecraft: Fabric setup asks for all mods that wait for it", {}, async ({ pg }) => {
  const sodium = mcMod("Sodium", "fabric", "mc_needs_loader", "1.21.1");
  // Runs with NeoForge as well, which needs another Minecraft version.
  const both = { ...mcMod("Karte", "neoforge", "mc_needs_loader", "1.21.4"), mcVersion: "26.1", also: [{ loader: "fabric", mcVersion: "1.21.4" }] };
  both.notes[0].params.loader = "fabric";
  const mine = { ...mcMod("Iris", "fabric", "mc_needs_loader", "1.21.5"), id: "mod:iris.jar", enabled: true, canToggle: true };
  const b = await mcState(pg, [{ code: "mc_no_loader", level: "warn" }], [sodium, both], [mine]);
  has(b[0], "Fabric einrichten", "no version in the button, the mods do not agree");
  has(await text(pg, "#content .row:nth-of-type(2)"), "NeoForge/Fabric", "both loaders are shown");
  let sent = null;
  await pg.route(/api\/fabric/, (r) => { sent = r.request().postDataJSON(); return r.fulfill({ json: { profile: "fabric-loader-1.21.5", mc: "1.21.5" } }); });
  await pg.click("[data-action=fabric]");
  await sleep(300);
  same(sent, { req: [sodium.mcVersion, "1.21.4", mine.mcVersion].join("\n"), mc: "" }, "request");
});

check("no hint asks for a mod that is ticked as well", {}, async ({ pg }) => {
  const sodium = mod("Sodium", { kind: "jar", loader: "fabric", notes: [{ code: "mc_needs_fabric_api", level: "info" }] });
  const api = mod("Fabric API", { kind: "jar", loader: "fabric", modId: "fabric-api" });
  await mcState(pg, [], [sodium, api]);
  if ((await text(pg, rowOf("Sodium"))).includes("Fabric API")) throw new Error("the hint is there although Fabric API is ticked");
  await pg.click(rowOf("Fabric API"));
  has(await text(pg, rowOf("Sodium")), "Braucht zusätzlich den Mod „Fabric API“", "hint without Fabric API");
});

check("Minecraft: no Fabric button for the folder of another launcher", {}, async ({ pg }) => {
  const b = await mcState(pg, [{ code: "mc_other_launcher", level: "info" }], [mcMod("Sodium", "fabric", "mc_wrong_version", "1.21.5")]);
  same(b.length, 1, "banners");
  has(b[0], "gehört zu einem anderen Launcher", "hint");
  same((await pg.$$("[data-action=fabric], [data-action=fabric-more]")).length, 0, "Fabric buttons");
});

check("hints about the game follow its mods", { game: "eldenring" }, async ({ pg }) => {
  let on = true;
  await pg.route(/api\/toggle/, (r) => { on = !on; return r.fulfill({ json: { ok: true } }); });
  await pg.route(/api\/installed/, async (r) => {
    const j = await (await r.fetch()).json();
    j.location.notes = on ? [{ code: "er_loader_eac", level: "warn" }] : [];
    j.items = [{ id: on ? "loader" : "loader:off", name: "Elden Mod Loader", kind: "loader", enabled: on, canToggle: true }];
    j.last = { action: "install", mods: ["dinput8.dll"], unfinished: true };
    await r.fulfill({ json: j });
  });
  await tab(pg, "mine");
  has(await text(pg, "#content"), "startet Elden Ring aber mit Easy Anti-Cheat", "warning");
  has(await text(pg, ".foot"), "Abgebrochene Änderung an dinput8.dll", "cut-off change");
  await pg.click("[data-action=toggle-mod]");
  await sleep(300);
  if ((await text(pg, "#content")).includes("Easy Anti-Cheat")) throw new Error("the warning is still there");
});

check("Minecraft: Fabric for a second version", {}, async ({ pg }) => {
  await mcState(pg, [loaderNote("fabric")], [mcMod("Iris", "fabric", "mc_wrong_version", "1.21.5"), mcMod("Alt", "forge", "mc_wrong_version", "1.20.1")]);
  same((await pg.$$("[data-action=fabric-more]")).length, 1, "only for Fabric mods");
  let sent = null;
  await pg.route(/api\/fabric/, (r) => { sent = r.request().postDataJSON(); return r.fulfill({ json: { profile: "fabric-loader-1.21.5", mc: "1.21.5" } }); });
  await pg.click("[data-action=fabric-more]");
  same(await ticked(pg), [0, 0], "the row is not ticked by the button");
  has(await text(pg, ".dialog"), "denselben Mods-Ordner", "explanation");
  await pg.click("[data-action=dialog-ok]");
  same(sent, null, "cancelled");
  await pg.click("[data-action=fabric-more]"); await pg.click("[data-action=dialog-go]");
  await sleep(300);
  same(sent, { req: "1.21.5", mc: "" }, "request");
  has(await text(pg, ".toast"), "fabric-loader-1.21.5", "message");
});

// ---------- answers of the program ----------

check("results name what was left out", { game: "7dtd" }, async ({ pg }) => {
  await answer(pg, /api\/install$/, 200, {
    installed: [{ name: "HUD", version: "1.0", status: "older", file: "a.zip", source: "a" }, { name: "Karte", status: "installed", file: "b.zip", source: "b" }, { name: "Neu", status: "new", replaced: true, file: "c.zip", source: "c" }],
    skipped: [{ name: "HUD", version: "0.9", reason: "older_version" }, { name: "Zwilling", reason: "same_target" }],
  });
  await pg.click("[data-action=install]");
  await pg.waitForSelector(".done");
  const t = await text(pg, ".done");
  for (const part of ["3 Mods", "jetzt ältere Version 1.0", "noch einmal installiert", "der Mod davor ist gesichert", "„HUD 0.9“ wurde nicht installiert, weil du auch eine neuere", "„Zwilling“ wurde nicht installiert, weil ein anderer"]) has(t, part, "result");
});

check("undo tells where newer changes are", { game: "7dtd" }, async ({ pg }) => {
  await answer(pg, /api\/undo/, 200, { ok: true, saved: "/spiel/AnyInstall-Backup/geaendert" });
  await pg.route(/api\/installed/, async (r) => { const j = await (await r.fetch()).json(); j.last = { action: "install", mods: ["HUD"] }; await r.fulfill({ json: j }); });
  await tab(pg, "mine");
  await pg.click("[data-action=undo]");
  await sleep(300);
  const t = await text(pg, ".dialog");
  has(t, "Rückgängig gemacht", "title"); has(t, "/spiel/AnyInstall-Backup/geaendert", "folder");
});

check("trying to undo again means the same change", { game: "7dtd" }, async ({ pg }) => {
  const ids = [];
  await pg.route(/api\/undo/, (r) => {
    ids.push(JSON.parse(r.request().postData()).id);
    return ids.length === 1 ? r.fulfill({ status: 500, json: { error: "in_use" } }) : r.fulfill({ json: { ok: true } });
  });
  await pg.route(/api\/installed/, async (r) => {
    const j = await (await r.fetch()).json();
    j.last = { id: ids.length ? "before" : "newest", action: "install", mods: ["HUD"] };
    await r.fulfill({ json: j });
  });
  await tab(pg, "mine");
  await pg.click("[data-action=undo]");
  await pg.waitForSelector("[data-action=dialog-retry]");
  await sleep(300);
  await pg.click("[data-action=dialog-retry]");
  await sleep(300);
  same(ids, ["newest", "newest"], "undone");
});

check("the address without the key shows one clear message", { bare: true }, async ({ pg }) => {
  await pg.waitForSelector(".empty b");
  has(await text(pg, "#app"), "Bitte starte Any Install über das Programm", "message");
  same([(await pg.$$(".dialog")).length, (await pg.$$(".tiles")).length], [0, 0], "nothing else");
});

check("pages have an id, and a missing list is no error", { game: "7dtd" }, async ({ pg }) => {
  const pings = [];
  pg.on("request", (r) => { const m = r.url().match(/api\/ping\?id=(\w+)/); if (m) pings.push(m[1]); });
  await pg.evaluate(() => { navigator.sendBeacon = (url) => { localStorage.bye = url; return true; }; });
  await answer(pg, /api\/scan/, 200, { items: null, others: null });
  await pg.click("[data-action=refresh]");
  await pg.waitForSelector(".empty b");
  same(await text(pg, ".dialog"), "", "dialog");
  await sleep(5200);
  await pg.reload();
  await sleep(200);
  same(new Set(pings).size, 2, "one id for each loaded page: " + pings);
  has(await pg.evaluate(() => localStorage.bye), "&id=" + pings[0], "goodbye of the first page");
});

// ---------- small screens ----------

check("nothing sticks out of the window", {}, async ({ pg, app }) => {
  const steam = path.join(app.root, "Steam/steamapps");
  const name = "Warhammer 40,000: Dawn of War II - Retribution Anniversary Complete Edition";
  fs.writeFileSync(path.join(steam, "appmanifest_999001.acf"), `"AppState"\n{\n"appid" "999001"\n"name" "${name}"\n"installdir" "Long Game"\n"StateFlags" "4"\n}\n`);
  fs.mkdirSync(path.join(steam, "common/Long Game/Mods/" + "Sehr_langer_Mod_Ordner_".repeat(6)), { recursive: true });
  fs.writeFileSync(path.join(steam, "common/Long Game/Game.exe"), "");
  await pg.reload();
  await pg.waitForSelector(".tiles");
  const outside = async (where) => {
    if (shots) await pg.screenshot({ path: path.join(shots, where + ".png") });
    const bad = await pg.evaluate(() => [...document.querySelectorAll("button, input:not([hidden]), .row, .mrow, .banner, .pill, .dialog, .toast")].filter((e) => {
      const r = e.getBoundingClientRect();
      const y = !e.closest(".content, .pick, .done, .dialog"); // those scroll
      return r.width && (r.right > innerWidth + 1 || r.left < -1 || (y && (r.bottom > innerHeight + 1 || r.top < -1)));
    }).map((e) => e.dataset.action || e.className));
    same(bad, [], where);
    const small = await pg.evaluate(() => [...document.querySelectorAll("button")].filter((e) => { const r = e.getBoundingClientRect(); return r.width && (r.height < 34 || r.width < 34); }).map((e) => e.dataset.action + " " + Math.round(e.getBoundingClientRect().height)));
    same(small, [], where + ", buttons too small for a finger");
  };
  for (const [width, height] of [[1280, 720], [1280, 640], [800, 600], [480, 800]]) {
    await pg.setViewportSize({ width, height });
    const at = `${width}x${height}-`;
    if (await pg.$("[data-action=change-game]")) await pg.click("[data-action=change-game]");
    await outside(at + "pick");
    for (const id of ["7dtd", "minecraft", "eldenring", "steam-999001"]) {
      await openGame(pg, id);
      if (id === "7dtd" && (await pg.$("[data-action=show-others]"))) await pg.click("[data-action=show-others]");
      await outside(at + id + "-new");
      await tab(pg, "mine");
      await outside(at + id + "-mine");
    }
    await tab(pg, "new"); await pg.click("[data-action=folders]");
    await outside(at + "folders");
    await pg.click("[data-action=close-folders]");
    await openGame(pg, "eldenring");
    if (await pg.$("[data-action=install]:not([disabled])")) {
      await pg.click("[data-action=install]"); await pg.waitForSelector(".done"); await sleep(200);
      await outside(at + "done");
      await pg.click("[data-action=back]"); await tab(pg, "mine"); await pg.click("[data-action=undo]"); await sleep(400);
    }
  }
});

// ---------- run ----------

let failed = 0;
for (const c of checks) {
  if (only && !c.name.includes(only)) continue;
  const app = await startApp();
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 720 }, locale: "de-DE" });
  const pg = await ctx.newPage();
  pg.setDefaultTimeout(8000);
  const errors = [];
  pg.on("pageerror", (e) => errors.push(e.message));
  try {
    await pg.goto(c.opts.bare ? new URL("/", app.url).href : app.url);
    if (!c.opts.bare) await pg.waitForSelector(".tiles");
    if (c.opts.game) await openGame(pg, c.opts.game);
    await c.fn({ pg, app });
    same(errors, [], "JavaScript errors");
    console.log("ok    " + c.name);
  } catch (e) {
    failed++;
    console.log("FAIL  " + c.name + "\n      " + e.message.split("\n").slice(0, 3).join("\n      "));
    if (shots) await pg.screenshot({ path: path.join(shots, "fail-" + failed + ".png") }).catch(() => {});
  }
  await ctx.close();
  app.stop();
}
await browser.close();
fs.rmSync(tmp, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
console.log(failed ? `${failed} failed` : "all fine");
process.exit(failed ? 1 : 0);
