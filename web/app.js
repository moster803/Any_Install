// Any Install user interface. Plain JavaScript, no build step.
(() => {
  "use strict";

  const $app = document.getElementById("app");
  const $overlay = document.getElementById("overlay");
  const $toast = document.getElementById("toast");
  const $file = document.getElementById("file-input");

  // The token from the start URL authorises our API calls. It is kept for
  // reloads and removed from the address bar.
  const query = new URLSearchParams(location.search);
  let TOKEN = query.get("t") || "";
  try {
    if (TOKEN) sessionStorage.setItem("anyinstall-token", TOKEN);
    else TOKEN = sessionStorage.getItem("anyinstall-token") || "";
  } catch (e) { /* storage blocked: keep the token in memory */ }
  if (query.get("t")) history.replaceState(null, "", location.pathname);

  // Every open page has its own id, so the program knows when the last one
  // is gone.
  const newId = () => [...crypto.getRandomValues(new Uint8Array(8))].map((b) => b.toString(16).padStart(2, "0")).join("");
  const PAGE = newId();

  // Files the program can open, the same list as in internal/archive.
  const ARCHIVES = ["zip", "7z", "rar", "jar", "mrpack"];
  const FILE_TYPES = [...ARCHIVES, "pak", "utoc", "ucas", "dll", "scs", "package", "ts4script"];

  const S = {
    lang: "de",
    state: null,      // /api/state
    game: null,       // selected game id
    view: "loading",  // loading | pick | main | done | stop
    tab: "new",       // new | mine
    scan: null,
    scanning: false,
    sel: new Set(),       // what is ticked now
    picked: new Set(),    // ticked by the user
    unchecked: new Set(), // unticked by the user
    open: new Set(),   // packs whose single mods are shown
    busyHint: "",
    showOthers: false,
    installed: null,
    result: null,
    running: false,   // an action waits for its answer, the page is locked
    busy: "",
    dialog: null,
    stop: null,       // why the program cannot go on (view "stop")
    confirm: "",
    typed: {},        // text in input fields that is not saved yet, by id
    pathInput: "",
    folderPanel: false,
    folderInput: false,
    pickFilter: "",
  };

  // ---------- helpers ----------

  function t(key, p) {
    const dict = I18N[S.lang] || I18N.de;
    let s = dict[key] ?? I18N.de[key] ?? key;
    if (p) s = s.replace(/\{(\w+)\}/g, (_, k) => (p[k] ?? ""));
    return s;
  }
  function esc(s) {
    return String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  }
  const icon = (id, cls = "") => `<svg class="ic ${cls}" aria-hidden="true"><use href="#i-${id}"/></svg>`;
  const plural = (n, one, many, p = {}) => t(n === 1 ? one : many, { n, ...p });

  async function api(method, path, body, raw, headers) {
    const opts = { method, headers: { "X-Token": TOKEN, ...headers } };
    if (body !== undefined) {
      if (raw) opts.body = body;
      else { opts.headers["Content-Type"] = "application/json"; opts.body = JSON.stringify(body); }
    }
    let res;
    try { res = await fetch(path, opts); } catch (e) { throw { error: "offline_app", detail: String(e) }; }
    const data = await res.json().catch(() => ({}));
    if (res.status === 403) throw { error: "no_key" }; // opened without the key from the start address
    if (!res.ok) throw (data && data.error) ? data : { error: "failed", detail: "HTTP " + res.status };
    return data;
  }

  const game = () => S.state?.games.find((g) => g.id === S.game);
  const loc = () => game()?.location || {};

  function fmtSize(n, exact) {
    if (!n) return "";
    const units = ["B", "KB", "MB", "GB"];
    let i = 0;
    while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
    const digits = (n < 10 || exact && i === 3) && i > 0 ? 1 : 0;
    return n.toLocaleString(S.lang === "de" ? "de-DE" : "en-GB", { maximumFractionDigits: digits }) + " " + units[i];
  }
  function fmtDate(iso) {
    const d = new Date(iso);
    if (isNaN(d)) return "";
    const locale = S.lang === "de" ? "de-DE" : "en-GB";
    const time = d.toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit" });
    const today = new Date();
    const yest = new Date(); yest.setDate(today.getDate() - 1);
    if (d.toDateString() === today.toDateString()) return t("today", { t: time });
    if (d.toDateString() === yest.toDateString()) return t("yesterday", { t: time });
    const opts = { day: "2-digit", month: "2-digit" };
    if (d.getFullYear() !== today.getFullYear()) opts.year = "numeric";
    return d.toLocaleDateString(locale, opts);
  }
  // A mod can support several loaders ("fabric/neoforge").
  const loaders = (l) => String(l || "").split(/[\/,]\s*/).filter(Boolean);
  // A mod file can support several loaders, each with its own Minecraft
  // versions. m.loader is the main one, m.also lists the others.
  const modLoaders = (m) => [{ loader: m.loader, mcVersion: m.mcVersion }, ...(m.also || [])].filter((x) => x.loader);
  const fabricReq = (m) => modLoaders(m).find((x) => loaders(x.loader).includes("fabric"))?.mcVersion || "";
  const loaderName = (l) => loaders(l).map((x) => (I18N.de["loader_" + x] ? t("loader_" + x) : x)).join("/");
  // In demo mode the long temporary folder is shown as "Demo".
  const shownPath = (p) => {
    const root = S.state?.demo;
    return root && p && p.startsWith(root) ? "Demo" + p.slice(root.length) : (p || "");
  };

  function noteText(n) {
    const p = { ...(n.params || {}) };
    if (p.loader) p.loader = loaderName(p.loader);
    let code = n.code;
    if (code === "mc_needs_loader") {
      // Any Install can only set up Fabric.
      code += loaders(n.params?.loader).includes("fabric") ? "" : "_manual";
      if (!p.mc) code += "_any";
    }
    if (["replaces_overhaul", "replaces_off", "overhaul_stay"].includes(code) && +p.n === 1) code += "_1";
    return t("note." + code, p);
  }
  // The notes of a mod. A note keeps the Minecraft version its mod asks
  // for, so that a button can set up Fabric for it.
  const notesOf = (m) => (m.notes || []).map((n) => ({ ...n, req: fabricReq(m) }));
  // In the list of downloads: do not ask for a mod that is ticked there too.
  const openNotes = (m) => notesOf(m).filter((n) => !listed().some((x) => S.sel.has(x.k) && (
    n.code === "mc_needs_fabric_api" ? ["fabric-api", "fabric", "quilted_fabric_api"].includes(x.m.modId)
      : n.code === "needs_er_loader" && x.m.kind === "loader")));
  function notesHTML(notes) {
    if (!notes || !notes.length) return "";
    const more = (n) => n.code === "mc_wrong_version" && n.req && !otherLauncher() && loaders(n.params?.loader).includes("fabric")
      ? ` ${esc(t("or"))} <button class="link" data-action="fabric-more" data-req="${esc(n.req)}" data-mc="${esc(n.params.need)}" data-have="${esc(n.params.have)}">${esc(t("fabric_setup_for", { mc: n.params.need }))}</button>` : "";
    const which = (n) => n.params?.names && +n.params.n > 1
      ? ` <button class="link" data-action="show-names" data-names="${esc(n.params.names)}">${esc(t("which_mods"))}</button>` : "";
    return `<div class="notes">${notes.map((n) =>
      `<div class="note ${esc(n.level)}">${icon(n.level === "info" ? "info" : "warn")}<span>${esc(noteText(n))}${more(n)}${which(n)}</span></div>`).join("")}</div>`;
  }
  // The text of an error. When the program says which mod it is about, its
  // name is always part of the text.
  function errorText(e) {
    const key = "err." + (I18N.de["err." + e.error] ? e.error : "failed");
    const p = { ...e.params };
    for (const k of ["need", "free"]) if (p[k]) p[k] = fmtSize(+p[k], 1) || "0 MB";
    if (!p.mod) return t(key, { ...p, mod: "\0" }).replace(/[„“]\0[“”]/g, t("the_file"));
    const named = t(key, { mod: "\0" }).includes("\0");
    return named ? t(key, p) : t("err_with_mod", { mod: p.mod, text: t(key, p) });
  }

  function showError(e, retry) {
    S.busy = "";
    if (e.error === "no_key") {
      S.view = "stop";
      S.stop = e;
      S.dialog = null;
      S.folderPanel = false;
    } else S.dialog = { text: errorText(e), detail: e.detail || (e instanceof Error ? String(e) : ""), retry };
    render();
  }
  let toastTimer = 0;
  function toast(text) {
    $toast.innerHTML = `<div class="toast">${icon("check")}<span>${esc(text)}</span></div>`;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { $toast.innerHTML = ""; }, 3500);
  }

  // ---------- data ----------

  async function loadState() {
    const st = await api("GET", "/api/state");
    S.state = { ...st, games: st.games || [], steam: st.steam || {} };
    if (!S.langChosen) S.lang = S.state.lang || ((navigator.language || "").toLowerCase().startsWith("de") ? "de" : "en");
    document.documentElement.lang = S.lang;
  }

  // Only the newest answer for the game that is open counts: a slow search
  // must not show up in the game the user has changed to in the meantime.
  let scanNo = 0, installedNo = 0;

  // Searches the downloads. Returns false if that failed or if the answer
  // came too late.
  async function rescan(silent) {
    if (!S.game) return false;
    const id = S.game, no = ++scanNo;
    if (!silent) S.scan = null;
    S.scanning = true;
    if (!silent || !S.scan?.items.length) render(); // "nothing found" would be wrong while searching
    let scan, error;
    try { scan = await api("GET", "/api/scan?game=" + encodeURIComponent(id)); } catch (e) { error = e; }
    if (id !== S.game || no !== scanNo) return false;
    S.scanning = false;
    if (error) {
      S.scan = S.scan || { items: [], others: [] };
      showError(error, () => rescan());
      return false;
    }
    S.scan = { ...scan, items: (scan.items || []).filter((it) => it.mods?.length), others: scan.others || [] };
    preselect();
    render();
    return true;
  }

  async function loadInstalled() {
    if (!S.game) return;
    const id = S.game, no = ++installedNo;
    let inst, error;
    try { inst = await api("GET", "/api/installed?game=" + encodeURIComponent(id)); } catch (e) { error = e; }
    if (id !== S.game || no !== installedNo) return;
    if (error) {
      S.installed = S.installed || { items: [] };
      showError(error);
      return;
    }
    S.installed = { ...inst, items: inst.items || [] };
    // The hints about the game change with its mods (a loader is missing,
    // the anti-cheat is on), so take them over as well.
    if (inst.location) game().location = inst.location;
    render();
  }

  // Selection keys end up in HTML attributes, so they must be plain text.
  const selKey = (it, m) => encodeURIComponent(it.path) + "|" + encodeURIComponent(m.key);

  // All mods in the list with their key and download.
  const listed = () => (S.scan?.items || []).flatMap((it) => it.mods.map((m) => ({ it, m, k: selKey(it, m) })));

  // Mods with the same group are alternatives (variants, or two downloads
  // of the same mod): only one of them can be ticked.
  const sameGroup = (a, b) => a.selectable && b.selectable && !!a.group && a.group === b.group;

  // Two downloads that each bring an overhaul are alternatives as a whole.
  const otherOverhaul = (x, y) => x.it !== y.it && y.m.overhaul && x.it.mods.some((m) => m.overhaul);

  // Ticks new mods and updates, but respects what the user chose.
  function preselect() {
    const mods = listed().filter((x) => x.m.selectable);
    const ticked = [];
    // A single mod of another overhaul's download is fine when it was asked for.
    const tick = (x, asked) => { if (!ticked.some((y) => y.k === x.k || sameGroup(x.m, y.m) || otherOverhaul(x, y) && !(asked && !x.m.overhaul))) ticked.push(x); };
    mods.filter((x) => S.picked.has(x.k)).forEach((x) => tick(x, true));
    mods.filter((x) => x.m.checked && !S.unchecked.has(x.k)).forEach((x) => tick(x, false));
    S.sel = new Set(ticked.map((x) => x.k));
  }

  function setTick(x, on) {
    if (on) {
      const before = listed().filter((y) => y.k !== x.k && sameGroup(x.m, y.m));
      const other = before.find((y) => S.sel.has(y.k) && y.it.path !== x.it.path);
      const packs = x.m.overhaul ? listed().filter((y) => otherOverhaul(y, x)) : [];
      const pack = packs.find((y) => S.sel.has(y.k));
      for (const y of [...before, ...packs]) setTick(y, false);
      if (pack) toast(t("toast_one_overhaul", { file: pack.it.file }));
      else if (other) toast(t("toast_only_one", { file: other.it.file }));
    }
    S.sel[on ? "add" : "delete"](x.k);
    S.picked[on ? "add" : "delete"](x.k);
    S.unchecked[on ? "delete" : "add"](x.k);
    // An overhaul that replaces another one does not work without its mods,
    // and they must not get into the other one without it.
    if (x.m.overhaul && (x.m.notes || []).some((n) => n.code.startsWith("replaces_overhaul"))) {
      const rest = on ? packWanted(x.it) : listed().filter((y) => y.it === x.it);
      rest.filter((y) => !y.m.overhaul && S.sel.has(y.k) !== on && !(on && y.m.status === "older")).forEach((y) => setTick(y, on));
    }
  }

  // What the checkbox of a pack stands for: everything that is not
  // installed yet, and one variant of each mod.
  function packWanted(it) {
    const mods = it.mods.filter((m) => m.selectable).map((m) => ({ it, m, k: selKey(it, m) }));
    const fresh = mods.filter((x) => x.m.status !== "installed");
    const rank = (x) => (S.sel.has(x.k) ? 0 : x.m.checked ? 1 : 2);
    const wanted = [];
    for (const x of fresh.length ? fresh : mods) {
      const i = wanted.findIndex((y) => sameGroup(x.m, y.m));
      if (i < 0) wanted.push(x);
      else if (rank(x) < rank(wanted[i])) wanted[i] = x;
    }
    return wanted;
  }

  async function enterMain() {
    S.view = "main";
    S.tab = "new";
    S.scan = null;
    S.installed = null;
    S.showOthers = false;
    S.typed = {};
    S.sel.clear();
    S.picked.clear();
    S.unchecked.clear();
    render();
    await Promise.all([rescan(true), loadInstalled()]);
  }

  // ---------- views ----------

  function topBar() {
    return `<header class="top">
      <div class="brand">${icon("logo")}<span>Any Install</span>${S.state?.demo ? `<span class="pill warn">DEMO</span>` : ""}</div>
      <div class="lang" role="group" aria-label="Sprache / Language">
        <button data-action="lang" data-lang="de" aria-pressed="${S.lang === "de"}">DE</button>
        <button data-action="lang" data-lang="en" aria-pressed="${S.lang === "en"}">EN</button>
      </div>
    </header>`;
  }

  const coverText = { "7dtd": "7 Days<br>to Die", eldenring: "Elden<br>Ring", minecraft: "Mine<br>craft" };
  function coverHTML(g, cls) {
    const img = g.hasCover ? `<img src="/api/cover/${esc(g.id)}?t=${esc(TOKEN)}" alt="" onerror="this.remove()">` : "";
    return `<div class="cover cv-${esc(g.id)} ${cls || ""}"><span>${coverText[g.id] || esc(g.name)}</span>${img}</div>`;
  }

  function viewLoading() {
    return `${topBar()}<div class="empty"><div class="spinner"></div><span>${esc(t("loading"))}</span></div><div></div>`;
  }

  // The program cannot go on, for example because the address was opened
  // without the key from the start address.
  function viewStop() {
    const noKey = S.stop.error === "no_key";
    return `${topBar()}<div class="empty">${icon("warn")}<b>${esc(noKey ? t("no_key_title") : t("dialog_title"))}</b>
      <span>${esc(errorText(S.stop))}</span>
      ${noKey ? "" : `<button class="btn" data-action="start">${esc(t("retry"))}</button>`}</div><div></div>`;
  }

  // The label on a game tile: which kind of mods Any Install installs.
  function sysLabel(g) {
    const sys = g.location?.system;
    return sys ? t("sys_" + sys) : t("found");
  }

  function viewPick() {
    const st = S.state;
    const steam = st.steam.found
      ? `<span class="found">${icon("check")}${esc(t("steam_found", {
          libs: plural(st.steam.libraries, "libs_1", "libs_n"),
          games: plural(st.steam.games, "games_1", "games_n"),
        }))}</span>`
      : `<span class="found missing">${icon("warn")}${esc(t("steam_missing"))}</span>`;
    const found = st.games.filter((g) => g.location.found);
    const missing = st.games.filter((g) => !g.location.found && !g.location.refused);
    const refused = st.games.filter((g) => g.location.refused);
    const filter = S.pickFilter.trim().toLowerCase();
    const shown = (g) => !filter || g.name.toLowerCase().includes(filter);
    const tile = (g) => {
      const l = g.location;
      if (l.refused) {
        return `<div class="tile missing" data-name="${esc(g.name.toLowerCase())}"${shown(g) ? "" : " hidden"}>${coverHTML(g)}
          <div class="tile-info"><b>${esc(g.name)}</b><span class="pill muted">${esc(t("refused"))}</span>
          <small>${esc(t("note." + l.refused))}</small></div></div>`;
      }
      const input = S.pathInput === g.id
        ? `<p class="hint">${esc(t("err.no_picker"))}</p><div class="field"><input id="path-${esc(g.id)}" placeholder="${esc(t("path_prompt"))}" aria-label="${esc(t("path_prompt"))}" autocomplete="off" spellcheck="false">
           <button class="btn" data-action="save-path" data-game="${esc(g.id)}">${esc(t("save"))}</button></div>` : "";
      if (l.found) {
        // The game may have been found in a place the player does not use,
        // like .minecraft of someone who plays with Prism Launcher.
        const custom = l.via === "custom"
          ? `<small>${esc(t("via_custom"))} · <button class="link" data-action="reset-path" data-game="${esc(g.id)}">${esc(t("reset_path"))}</button></small>`
          : !g.id.startsWith("steam-")
            ? `<small><button class="link" data-action="choose-path" data-game="${esc(g.id)}">${esc(t("other_folder"))}</button></small>${input}` : "";
        return `<div class="tile ok ${S.game === g.id ? "sel" : ""}" data-name="${esc(g.name.toLowerCase())}"${shown(g) ? "" : " hidden"}>
          <button class="tile-hit" data-action="pick-game" data-game="${esc(g.id)}" aria-label="${esc(g.name)}">${coverHTML(g)}</button>
          <div class="tile-info"><b>${esc(g.name)}</b><span class="pill new">${esc(sysLabel(g))}</span>
          <small>${esc(shownPath(l.modsDir))}</small>${custom}</div></div>`;
      }
      return `<div class="tile missing" data-name="${esc(g.name.toLowerCase())}"${shown(g) ? "" : " hidden"}>${coverHTML(g)}
        <div class="tile-info"><b>${esc(g.name)}</b><span class="pill muted">${esc(t("not_found"))}</span>
        <button class="btn" data-action="choose-path" data-game="${esc(g.id)}">${icon("folder")}${esc(t("choose_folder"))}</button>${input}</div></div>`;
    };
    const search = found.length > 6
      ? `<input id="game-search" class="search" type="search" placeholder="${esc(t("search_games"))}" value="${esc(S.pickFilter)}" autocomplete="off" spellcheck="false">` : "";
    return `${topBar()}<div class="pick">
      <div style="display:grid;gap:8px">${steam}
        <h1 class="h1">${esc(t("pick_title"))}</h1><p class="sub">${esc(plural(found.length, "pick_sub_1", "pick_sub"))}</p>${search}</div>
      <div class="tiles">${found.map(tile).join("")}${missing.map(tile).join("")}${refused.map(tile).join("")}</div>
      <p class="sub small">${esc(t("pick_more"))}</p>
      <p class="sub small">Any Install ${esc(st.version)}</p>
    </div><div></div>`;
  }

  function gameHead() {
    const g = game();
    return `<section class="gamehead">
      ${coverHTML(g, "thumb")}
      <div class="gh-text"><span class="gh-name">${esc(g.name)}</span>
        <span class="gh-path" title="${esc(shownPath(loc().modsDir))}">${esc(t("mods_folder"))}${loc().proton ? " (Proton)" : ""}: ${esc(shownPath(loc().modsDir))}</span></div>
      <button class="btn-ghost" data-action="change-game">${esc(t("change_game"))}</button>
    </section>`;
  }

  // Counts downloads, not the mods inside them: an overhaul pack is one.
  function newCount() {
    if (!S.scan) return "";
    return S.scan.items.filter((it) => it.mods.some((m) => m.status === "new" || m.status === "update")).length;
  }
  function mineCount() {
    if (!S.installed) return "";
    return S.installed.items.filter((i) => !i.builtin).length;
  }

  function tabs() {
    const extra = (S.state.extraFolders || []).length;
    return `<nav class="tabs" role="tablist">
      <button class="tab" role="tab" data-action="tab" data-tab="new" aria-selected="${S.tab === "new"}">${esc(t("tab_new"))} <span class="count">${newCount()}</span></button>
      <button class="tab" role="tab" data-action="tab" data-tab="mine" aria-selected="${S.tab === "mine"}">${esc(t("tab_mine"))} <span class="count">${mineCount()}</span></button>
      ${S.tab === "new" ? `<span class="where">${esc(t("searched_in"))} <button class="link" data-action="folders">${esc(t("downloads"))}${extra ? " " + esc(t("plus_folders", { n: extra })) : ""}</button>
        <button class="iconbtn" data-action="refresh" title="${esc(t("refresh"))}" aria-label="${esc(t("refresh"))}">${icon("refresh")}</button></span>` : ""}
    </nav>`;
  }

  function kindMeta(m) {
    if (m.kind === "jar") {
      const loader = [...new Set(modLoaders(m).map((x) => loaderName(x.loader)))].join("/");
      if (!loader) return "";
      return m.mcLabel ? t("mc_for", { loader, mc: m.mcLabel }) : t("mc_any", { loader });
    }
    const label = m.kind && m.kind !== "mod" && m.kind !== "broken" ? t("kind_" + m.kind) : "";
    return label === m.name ? "" : label;
  }

  function statusPill(m) {
    let text = t("st_" + m.status);
    if (m.status === "update" && m.installedVersion && m.version) text = t("st_update_v", { from: m.installedVersion, to: m.version });
    return `<span class="pill ${esc(m.status)}">${esc(text)}</span>`;
  }

  // What the mods that wait for Fabric ask for: the setup picks a Minecraft
  // version that fits as many of them as possible. The button names the
  // version only if all agree.
  function fabricNeed() {
    const waits = (n) => n.code === "mc_needs_loader" && loaders(n.params?.loader).includes("fabric");
    const mods = [...listed().map((x) => x.m), ...(S.installed?.items || [])].filter((m) => (m.notes || []).some(waits));
    if (!mods.length) return null;
    const labels = new Set(mods.map((m) => m.notes.find(waits).params.mc || ""));
    return { req: [...new Set(mods.map(fabricReq).filter(Boolean))].join("\n"), mc: labels.size === 1 ? [...labels][0] : "" };
  }

  // The game folder belongs to another launcher (Prism, CurseForge). Mod
  // loaders are set up there.
  const otherLauncher = () => (loc().notes || []).some((n) => n.code === "mc_other_launcher");

  // Hints about the game's folder (for example a Proton prefix that does
  // not exist yet) and, for Minecraft, the mod loaders.
  function gameBanners() {
    const elsewhere = ["mc_loader_found", "mc_no_loader"]; // shown by minecraftBanner
    const notes = (loc().notes || []).filter((n) => !elsewhere.includes(n.code) && (S.tab === "new" || n.code !== "hint_pick"));
    return notes.map(bannerHTML).join("") + minecraftBanner();
  }

  // A note as a banner. A launch option gets a copy button, a web page a
  // link.
  function bannerHTML(n) {
    const lvl = n.level === "info" ? "info" : "warn";
    let extra = "";
    if (n.params?.option) {
      extra += `<span class="codeline"><code>${esc(n.params.option)}</code>
        <button class="btn-ghost" data-action="copy" data-text="${esc(n.params.option)}">${esc(t("copy"))}</button></span>`;
    }
    if (n.params?.url && /^https:\/\//.test(n.params.url)) {
      extra += `<a class="link" href="${esc(n.params.url)}" target="_blank" rel="noopener noreferrer">${esc(t("open_page"))}</a>`;
    }
    return `<div class="banner ${lvl}">${icon(lvl)}<span>${esc(noteText(n))}${extra}</span></div>`;
  }

  // Minecraft: which mod loaders are set up, and a button to set up Fabric
  // when there is none yet or the mods need it.
  function minecraftBanner() {
    if (S.game !== "minecraft") return "";
    const found = (loc().notes || []).filter((n) => n.code === "mc_loader_found");
    const hasFabric = otherLauncher() || found.some((n) => ["fabric", "quilt"].includes(n.params.loader));
    const need = fabricNeed();
    let out = "";
    if (found.length) {
      out += `<div class="banner ok">${icon("check")}<span>${found.map((n) => esc(t("fabric_ok", { loader: loaderName(n.params.loader), mc: n.params.mc }))).join("<br>")}</span></div>`;
    }
    if (!hasFabric && (need || !found.length)) {
      const label = need && need.mc ? t("fabric_setup_for", { mc: need.mc }) : t("fabric_setup");
      out += `<div class="banner warn">${icon("warn")}<span>${esc(t(found.length ? "fabric_missing" : "note.mc_no_loader"))}<br><small>${esc(t("fabric_hint"))}</small></span>
        <button class="btn" data-action="fabric" data-req="${esc(need ? need.req : "")}">${esc(label)}</button></div>`;
    }
    return out;
  }

  // Name, version and variant of a mod.
  function modName(m) {
    const version = m.version && m.status !== "update" ? ` <span class="ver">${esc(m.version)}</span>` : "";
    return `<span class="rname">${esc(m.name)}${version}${m.variant ? ` <span class="variant">${esc(m.variant)}</span>` : ""}</span>`;
  }

  // An installed mod can be installed once more, but only on request.
  const againHTML = (can) => (can ? `<small>${esc(t("install_again"))}</small>` : "");

  // The x that takes a dropped-in file off the list again.
  const forgetHTML = (it) => it.imported
    ? `<button class="iconbtn" data-action="forget-import" data-path="${esc(it.path)}" aria-label="${esc(t("forget_import"))}" title="${esc(t("forget_import"))}">${icon("x")}</button>` : "";

  let groups = new Map(); // group -> the mods in it, filled by newList

  function modRow(it, m, sub) {
    const k = selKey(it, m);
    const on = S.sel.has(k);
    const again = m.selectable && m.status === "installed";
    const meta = (sub ? [kindMeta(m)] : [it.imported ? t("imported") : it.file, fmtSize(it.size), fmtDate(it.modified), kindMeta(m)])
      .filter(Boolean).join(" · ");
    const others = (groups.get(m.group) || []).filter((x) => x.k !== k && sameGroup(x.m, m));
    const notes = openNotes(m);
    if (others.some((x) => x.it.path !== it.path)) notes.unshift({ code: "only_one", level: "info" });
    const check = m.selectable ? `<span class="check${on ? "" : " unchecked"}${others.length ? " round" : ""}">${on ? icon("check") : ""}</span>` : `<span class="check disabled"></span>`;
    const attrs = m.selectable
      ? `class="row selectable${sub ? " sub" : ""}${again && !on ? " again" : ""}" data-action="toggle-sel" data-sel="${esc(k)}" role="checkbox" aria-checked="${on}" tabindex="0"`
      : `class="row off${sub ? " sub" : ""}"`;
    return `<div ${attrs}>${check}<span class="ftype">${sub ? "" : esc(it.kind === "dir" ? t("folder") : it.kind)}</span>
      <span class="rtext">${modName(m)}
      ${meta ? `<span class="rmeta">${esc(meta)}</span>` : ""}${notesHTML(notes)}</span>
      <span class="rside"><span class="state">${statusPill(m)}${againHTML(again)}</span>${sub ? "" : forgetHTML(it)}</span></div>`;
  }

  // The name without the ending of an archive.
  const baseName = (file) => file.replace(/(\.(?:7z|zip))\.001$/i, "$1").replace(/\.[^.]+$/, (ext) => (ARCHIVES.includes(ext.slice(1).toLowerCase()) ? "" : ext));

  // A download with several mods (an overhaul pack) is one row with one
  // checkbox for all of them; it can be opened to pick single mods.
  // Variants are always shown below it, because only one can be installed.
  function packRow(it) {
    const wanted = packWanted(it);
    const isOn = (x) => S.sel.has(x.k);
    const state = !wanted.length ? "disabled" : wanted.every(isOn) ? "on"
      : it.mods.some((m) => S.sel.has(selKey(it, m))) ? "partial" : "unchecked";
    const check = state === "disabled" ? `<span class="check disabled"></span>`
      : `<span class="check ${state === "on" ? "" : state}">${state === "on" ? icon("check") : state === "partial" ? icon("minus") : ""}</span>`;
    const meta = [it.imported ? t("imported") : it.file, fmtSize(it.size), fmtDate(it.modified), t("pack_contains", { n: it.mods.length })]
      .filter(Boolean).join(" · ");
    // Each hint once for the whole pack.
    const seen = new Set();
    const notes = it.mods.flatMap(openNotes).filter((n) => {
      const key = n.level + noteText(n);
      return seen.has(key) ? false : seen.add(key);
    });
    const variants = it.mods.filter((m) => it.mods.some((o) => o !== m && sameGroup(o, m)));
    if (variants.length) notes.unshift({ code: "variants", level: "info" });
    const statuses = it.mods.map((m) => m.status);
    const status = ["update", "new", "older", "installed", "unsupported"].find((s) => statuses.includes(s)) || "new";
    const again = state !== "disabled" && status === "installed";
    const open = S.open.has(it.path);
    const attrs = state === "disabled" ? `class="row off"`
      : `class="row selectable${again && state === "unchecked" ? " again" : ""}" data-action="toggle-pack" data-path="${esc(it.path)}" role="checkbox" aria-checked="${state === "on" ? "true" : state === "partial" ? "mixed" : "false"}" tabindex="0"`;
    const more = variants.length < it.mods.length
      ? `<span><button class="link" data-action="toggle-open" data-path="${esc(it.path)}">${esc(open ? t("hide_mods") : t("show_mods", { n: it.mods.length }))}</button></span>` : "";
    const shown = open ? it.mods : variants;
    return `<div ${attrs}>${check}<span class="ftype">${esc(it.kind === "dir" ? t("folder") : it.kind)}</span>
      <span class="rtext"><span class="rname">${esc(baseName(it.file))}</span><span class="rmeta">${esc(meta)}</span>${notesHTML(notes)}${more}</span>
      <span class="rside"><span class="state"><span class="pill ${esc(status)}">${esc(t("st_" + status))}</span>${againHTML(again)}</span>${forgetHTML(it)}</span></div>
      ${shown.length ? `<div class="sublist">${shown.map((m) => modRow(it, m, true)).join("")}</div>` : ""}`;
  }

  function newList() {
    if (!S.scan) return `<div class="empty"><div class="spinner"></div><span>${esc(t("scanning"))}</span></div>`;
    const g = game();
    groups = new Map();
    for (const x of listed()) groups.set(x.m.group, [...(groups.get(x.m.group) || []), x]);
    let rows = "";
    for (const it of S.scan.items) {
      rows += it.mods.length > 1 ? packRow(it) : modRow(it, it.mods[0], false);
    }
    let others = "";
    const n = S.scan.others.length;
    if (n) {
      others = `<div class="hidden-note">${esc(n === 1 ? t("others_1", { game: g.name }) : t("others", { n, game: g.name }))}
        <button class="link" data-action="show-others">${esc(S.showOthers ? t("hide") : t("show"))}</button></div>`;
      if (S.showOthers) {
        others += `<div class="list" style="margin-top:8px">` + S.scan.others.map((o) => `<div class="row off">
          <span class="check disabled"></span><span class="ftype">${esc(o.kind)}</span>
          <span class="rtext"><span class="rname">${esc(o.file)}</span><span class="rmeta">${esc([fmtSize(o.size), fmtDate(o.modified)].filter(Boolean).join(" · "))}</span>
          ${o.error ? `<div class="notes"><div class="note error">${icon("warn")}<span>${esc(errorText({ error: o.error }))}</span></div></div>` : ""}</span>
          <span class="rside">${o.error ? `<span class="pill error">${esc(t("unreadable"))}</span>` : `<span class="pill muted">${esc(t("no_mod"))}</span>`}
          ${forgetHTML(o)}</span></div>`).join("") + `</div>`;
      }
    }
    if (!rows && S.scanning) return gameBanners() + `<div class="empty"><div class="spinner"></div><span>${esc(t("scanning"))}</span></div>` + others;
    if (!rows) {
      return gameBanners() + `<div class="empty">${icon("tray")}<b>${esc(t("empty_title"))}</b><span>${esc(t("empty_text"))}</span></div>` + others;
    }
    return gameBanners() + `<div class="list">${rows}</div>` + others;
  }

  function selectedItems() {
    const out = [];
    for (const it of S.scan?.items || []) for (const m of it.mods) {
      if (m.selectable && S.sel.has(selKey(it, m))) out.push({ path: it.path, key: m.key });
    }
    return out;
  }

  // The downloads with something selected; a pack counts once.
  function selectedDownloads() {
    return new Set(selectedItems().map((x) => x.path));
  }

  // The button counts mods, so a pack with 17 mods counts 17; the list
  // shows one row per download and says how many mods a pack contains.
  function footNew() {
    const n = selectedItems().length;
    const label = n === 0 ? t("install_0") : n === 1 ? t("install_1") : t("install_n", { n });
    return `<footer class="foot">
      <div class="drop">${icon("tray")}<span>${esc(t("drop"))}</span>
        <button class="btn" data-action="pick-file">${esc(t("pick_file"))}</button></div>
      <button class="btn-go" data-action="install" ${n ? "" : "disabled"}>${esc(label)}</button>
    </footer>`;
  }

  function coopCard(pw) {
    return `<div class="card">
      <h3>${esc(t("coop_title"))}</h3><p>${esc(t("coop_text"))}</p>
      <div class="field"><input id="coop-pw" value="${esc(pw || "")}" placeholder="${esc(t("coop_placeholder"))}" aria-label="${esc(t("coop_title"))}" maxlength="64" autocomplete="off" spellcheck="false">
        <button class="btn" data-action="save-coop">${esc(t("save"))}</button></div>
    </div>`;
  }

  const groupOrder = ["coop", "loader", "dllmod", "mod", "jar", "resourcepack", "shaderpack", "broken"];

  function mineList() {
    const inst = S.installed;
    if (!inst) return `<div class="empty"><div class="spinner"></div></div>`;
    let out = "";
    if (S.game === "eldenring" && inst.coop?.installed) out += coopCard(inst.coop.password);
    out += gameBanners() + keptBanner();
    if (!inst.items.length) {
      return out + `<div class="empty">${icon("tray")}<b>${esc(t("mine_empty_title"))}</b><span>${esc(t("mine_empty_text"))}</span></div>`;
    }
    const kinds = [...new Set(inst.items.map((i) => i.kind))].sort((a, b) => groupOrder.indexOf(a) - groupOrder.indexOf(b));
    for (const kind of kinds) {
      if (kinds.length > 1) out += `<div class="subhead">${esc(t("group_" + kind))}</div>`;
      out += `<div class="list">`;
      for (const it of inst.items.filter((i) => i.kind === kind)) {
        const sw = it.canToggle
          ? `<button class="switch" role="switch" aria-checked="${it.enabled}" aria-label="${esc(it.name)}" data-action="toggle-mod" data-id="${esc(it.id)}"></button>`
          : `<span class="switch-spacer"></span>`;
        const meta = [it.version ? t("version", { v: it.version }) : "", it.kind === "jar" ? kindMeta(it) : ""].filter(Boolean).join(" · ");
        const repair = (it.notes || []).some((n) => n.code === "nested_wrong")
          ? `<button class="btn" data-action="repair" data-id="${esc(it.id)}">${icon("wrench")}${esc(t("repair"))}</button>` : "";
        const side = it.builtin
          ? `<span class="pill muted">${esc(t("builtin"))}</span>`
          : `${repair}<button class="iconbtn" data-action="remove" data-id="${esc(it.id)}" aria-label="${esc(t("remove"))}" title="${esc(t("remove"))}">${icon("trash")}</button>`;
        const { names: all = [], guess } = inst.overhauls?.[it.id] || {}; // what came with an overhaul
        const allQ = guess ? "remove_all_guess" : "remove_all_q";
        const confirm = S.confirm !== it.id ? "" : all.length
          ? `<div class="confirm"><span>${esc(plural(all.length - 1, allQ + "_1", allQ + "_n", { mod: it.name }))}
               <button class="link" data-action="show-names" data-names="${esc(all.join("\n"))}">${esc(t("which_mods"))}</button></span>
             <button class="btn btn-danger" data-action="confirm-remove" data-id="${esc(it.id)}" data-all="1">${esc(t("remove_all", { n: all.length }))}</button>
             <button class="btn" data-action="confirm-remove" data-id="${esc(it.id)}">${esc(t("remove_only"))}</button>
             <button class="btn-ghost" data-action="cancel-remove">${esc(t("cancel"))}</button></div>`
          : `<div class="confirm"><span>${esc(t("remove_q", { mod: it.name }))}</span>
             <button class="btn btn-danger" data-action="confirm-remove" data-id="${esc(it.id)}">${esc(t("remove"))}</button>
             <button class="btn-ghost" data-action="cancel-remove">${esc(t("cancel"))}</button></div>`;
        out += `<div class="mrow ${it.enabled ? "" : "off"}">${sw}
          <span class="rtext"><span class="rname">${esc(it.name)}</span>${meta ? `<span class="rmeta">${esc(meta)}</span>` : ""}${notesHTML(notesOf(it))}</span>
          <span class="rside">${side}</span>${confirm}</div>`;
      }
      out += `</div>`;
    }
    return out;
  }

  // An overhaul that was taken out still lies in the backup, which can be
  // many gigabytes.
  function keptBanner() {
    const k = S.installed?.kept;
    if (!k) return "";
    return `<div class="banner info">${icon("info")}<span>${esc(t("kept", { mod: k.mod, size: fmtSize(k.size, 1) || "0 MB" }))}</span>
      <button class="btn" data-action="purge" data-id="${esc(k.id)}">${icon("trash")}${esc(t("purge"))}</button></div>`;
  }

  function undoLabel() {
    const last = S.installed?.last;
    if (!last || !I18N.de["undo_" + last.action]) return t("undo_last");
    const mods = (last.mods || []).slice(0, 2).join(", ") + ((last.mods || []).length > 2 ? " …" : "");
    // Cut off in the middle, for example because the PC was turned off.
    if (last.unfinished) return t("undo_what", { what: t("undo_unfinished", { mods }) });
    const what = t("undo_" + last.action, { mods });
    return t("undo_what", { what: last.old && last.action === "install" ? t("undo_brings_back", { mod: last.old }) : what });
  }

  function footMine() {
    const inst = S.installed;
    const items = (inst?.items || []).filter((i) => !i.builtin);
    const on = items.filter((i) => i.enabled).length;
    const launch = inst?.canLaunch
      ? `<button class="btn-go" data-action="launch">${icon("play", "solid")}${esc(t("start_game", { game: game().name }))}</button>` : "";
    return `<footer class="foot">
      <button class="btn-ghost" data-action="undo" ${inst?.last ? "" : "disabled"} title="${esc(undoLabel())}">${icon("undo")}<span style="max-width:340px;overflow:hidden;text-overflow:ellipsis">${esc(inst?.last ? undoLabel() : t("nothing_undo"))}</span></button>
      <button class="btn-ghost" data-action="open-folder">${icon("folder")}${esc(t("open_folder"))}</button>
      <span class="spacer"></span>
      ${items.length ? `<span class="muted">${esc(t("enabled_of", { on, n: items.length }))}</span>` : ""}
      ${launch}
    </footer>`;
  }

  function viewMain() {
    return `${topBar()}${gameHead()}${tabs()}
      <main class="content" id="content">${S.tab === "new" ? newList() : mineList()}</main>
      ${S.tab === "new" ? footNew() : footMine()}`;
  }

  function viewDone() {
    const r = S.result;
    // One line per download, so an overhaul pack is one line.
    const groups = [];
    for (const x of r.installed) {
      const g = groups.find((g) => x.source && g.source === x.source);
      if (g) g.items.push(x); else groups.push({ source: x.source, file: x.file, items: [x] });
    }
    const n = r.installed.length;
    const doneText = (x) => {
      if (x.status === "installed") return t("done_again");
      if (x.status === "older") return x.version ? t("done_older_v", { v: x.version }) : t("done_older");
      if (x.status === "update") return x.version ? t("done_update_v", { v: x.version }) : t("done_update");
      return x.replaced ? t("done_replaced") : t("done_new");
    };
    const list = groups.map((g) => {
      if (g.items.length > 1) {
        return `<li>${icon("check")}<b>${esc(baseName(g.file))}</b><span class="muted">${esc(t("done_pack", { n: g.items.length }))}</span></li>`;
      }
      const x = g.items[0];
      return `<li>${icon("check")}<b>${esc(x.name)}</b><span class="muted">${esc(doneText(x))}</span></li>`;
    }).join("");
    // Chosen, but left out because it would have replaced another chosen mod.
    const skipped = r.skipped.map((x) => {
      const key = "skipped_" + x.reason;
      return `<div class="banner info">${icon("info")}<span>${esc(t(I18N.de[key] ? key : "skipped", { mod: [x.name, x.version].filter(Boolean).join(" ") }))}</span></div>`;
    }).join("");
    const tip = bannerHTML;
    const old = r.replaced;
    const replaced = old ? `<div class="banner ok">${icon("trash")}<span>${esc(plural(old.n, "replaced_1", "replaced_n", { mod: old.mod }))}</span></div>` + bannerHTML({ code: "new_world", level: "info", params: { mod: old.mod } })
      + (old.stay ? bannerHTML({ code: "overhaul_stay", level: "info", params: { n: old.stay } }) : "") : "";
    // Warnings come before the start button, general tips after it.
    const warnings = (r.tips || []).filter((n) => n.level === "warn").map(tip).join("");
    const infos = (r.tips || []).filter((n) => n.level !== "warn").map(tip).join("");
    const coop = S.game === "eldenring" && r.installed.some((x) => x.kind === "coop")
      ? coopCard(S.installed?.coop?.password) : "";
    const launch = r.canLaunch
      ? `<button class="btn-go" data-action="launch">${icon("play", "solid")}${esc(t("start_game", { game: game().name }))}</button>` : "";
    return `${topBar()}<div class="done">
      ${n ? `<div class="bigcheck">${icon("check")}</div>` : ""}
      <h1 class="h1">${esc(n === 0 ? t("done_0") : n === 1 ? t("done_1") : t("done_n", { n }))}</h1>
      <ul class="donelist">${list}</ul>
      ${replaced}${skipped}
      ${warnings}${coop}
      <div class="actions">${launch}<button class="btn-ghost" data-action="back">${esc(t("back_to_list"))}</button></div>
      ${infos}
    </div><div></div>`;
  }

  // ---------- drawing ----------

  // What has the focus inside root: the id or the data attributes of the
  // element, which are the same after drawing again, and the cursor.
  const nameOf = (el) => el.id || JSON.stringify({ ...el.dataset });
  function focusIn(root) {
    const el = document.activeElement;
    return el && el !== root && root.contains(el) ? { name: nameOf(el), from: el.selectionStart, to: el.selectionEnd } : null;
  }
  function focusAgain(root, f) {
    const el = [...root.querySelectorAll("[id],[data-action]")].find((x) => nameOf(x) === f.name);
    if (!el) return;
    el.focus({ preventScroll: true });
    if (f.from != null) el.setSelectionRange(f.from, f.to);
  }

  // Replaces the content of root if it is different. Typed text, the focus
  // and the cursor stay.
  const drawn = new Map();
  function draw(root, html) {
    if (drawn.get(root) === html) return false;
    const focus = focusIn(root);
    drawn.set(root, html);
    root.innerHTML = html;
    for (const el of root.querySelectorAll(".field input")) if (el.id in S.typed) el.value = S.typed[el.id];
    if (focus) focusAgain(root, focus);
    return true;
  }
  // Forgets typed text, so the field shows the saved value again.
  function untype(id) {
    delete S.typed[id];
    drawn.clear();
  }

  function dialogHTML(d) {
    const buttons = d.go
      ? `<button class="btn-ghost" data-action="dialog-ok">${esc(t("cancel"))}</button><button class="${d.go.danger ? "btn btn-danger" : "btn-go"}" data-action="dialog-go">${esc(d.go.label)}</button>`
      : `${d.retry ? `<button class="btn" data-action="dialog-retry">${esc(t("retry"))}</button>` : ""}<button class="btn-go" data-action="dialog-ok">${esc(t("ok"))}</button>`;
    return `<h2 class="${d.title ? "info" : ""}">${icon(d.title ? "info" : "warn")}${esc(d.title || t("dialog_title"))}</h2><p>${esc(d.text)}</p>
      ${d.path ? `<p class="path">${esc(d.path)}</p>` : ""}
      ${d.detail ? `<details><summary>${esc(t("details"))}</summary><pre>${esc(d.detail)}</pre></details>` : ""}
      <div class="actions">${buttons}</div>`;
  }

  function folderHTML() {
    const folders = (S.state.extraFolders || []).map((f) => `<div class="frow"><span>${esc(shownPath(f))}</span>
      <button class="iconbtn" data-action="remove-folder" data-path="${esc(f)}" aria-label="${esc(t("remove"))}">${icon("x")}</button></div>`).join("");
    const input = S.folderInput ? `<p class="hint">${esc(t("err.no_picker"))}</p>
      <div class="field"><input id="folder-path" placeholder="${esc(t("folder_prompt"))}" aria-label="${esc(t("folder_prompt"))}" autocomplete="off" spellcheck="false">
      <button class="btn" data-action="save-folder">${esc(t("save"))}</button></div>` : "";
    return `<h2>${esc(t("folders_title"))}</h2><p>${esc(t("folders_text"))}</p>
      <div class="folders"><div class="frow"><span>${esc(shownPath(S.state.downloads))}</span></div>${folders}</div>${input}
      <div class="actions"><button class="btn" data-action="add-folder">${icon("plus")}${esc(t("add_folder"))}</button>
        <button class="btn-go" data-action="close-folders">${esc(t("close"))}</button></div>`;
  }

  let covered = null; // what had the focus when the page was covered
  function renderOverlay() {
    let html = "";
    if (S.busy) {
      html = `<div class="scrim" aria-live="polite"><div class="busy"><div class="spinner"></div><span>${esc(S.busy)}</span><div class="progress" role="progressbar" aria-valuemin="0" aria-valuemax="100" hidden><div><i></i></div><b></b></div>${S.busyHint ? `<small>${esc(S.busyHint)}</small>` : ""}</div></div>`;
    } else if (S.dialog || S.folderPanel) {
      html = `<div class="scrim" role="dialog" aria-modal="true"><div class="dialog">${S.dialog ? dialogHTML(S.dialog) : folderHTML()}</div></div>`;
    }
    // Nothing on the page can be used while it is covered or an action is
    // running, not even with the keyboard.
    const cover = !!html || S.running;
    if (cover && !$app.inert) covered = focusIn($app);
    const uncover = !cover && $app.inert;
    $app.inert = cover;
    draw($overlay, html);
    // Never on a button that deletes something: a key held down would press it.
    if (html && !focusIn($overlay)) ($overlay.querySelector("#folder-path, .dialog .btn-go") || $overlay.querySelector("[data-action=dialog-ok]"))?.focus();
    if (uncover && covered && !focusIn($app)) focusAgain($app, covered);
  }

  let lastView = "";
  function render() {
    if ((S.view === "main" || S.view === "done") && !game()) S.view = "pick";
    const scroller = $app.querySelector(".content, .pick, .done");
    const scroll = scroller ? scroller.scrollTop : 0;
    const viewKey = S.view + ":" + S.tab + ":" + S.game;
    const views = { loading: viewLoading, pick: viewPick, done: viewDone, main: viewMain, stop: viewStop };
    $app.className = "app" + (S.view === "main" ? "" : " simple");
    if (draw($app, views[S.view]())) {
      const again = $app.querySelector(".content, .pick, .done");
      if (again && viewKey === lastView) again.scrollTop = scroll;
    }
    lastView = viewKey;
    document.title = S.game && game() && S.view !== "pick" ? "Any Install · " + game().name : "Any Install";
    document.body.dataset.drop = t("drop_short");
    renderOverlay();
  }

  // ---------- actions ----------

  // Errors that go away by waiting or closing something: offer to try again.
  const PASSING = ["in_use", "busy", "game_running", "disk_full", "no_space", "offline"];

  // Runs one action. The page is locked until it is finished, so a double
  // click or a second Enter never sends a request twice.
  async function run(busyText, fn, retry) {
    if (S.running) return false;
    S.running = true;
    S.busy = busyText || "";
    renderOverlay();
    // Short actions do not flash a message, but nobody waits without one.
    const slow = setTimeout(() => { if (!S.busy) { S.busy = t("loading"); renderOverlay(); } }, 500);
    let error = null;
    try { await fn(); } catch (e) { error = e; }
    clearTimeout(slow);
    S.running = false;
    S.busy = "";
    S.busyHint = "";
    if (error) {
      showError(error, retry || (PASSING.includes(error.error) ? () => run(busyText, fn) : null));
      // The list may be out of date (changed in a second window or by hand).
      if (S.view === "main" && S.tab === "mine" && !["offline_app", "no_key"].includes(error.error)) loadInstalled();
      return false;
    }
    render();
    return true;
  }

  // Shows how far a big install is. The page is not drawn anew for that, or
  // the spinner would start over every time.
  async function showProgress() {
    let p;
    try { p = await api("GET", "/api/progress"); } catch (e) { return; }
    const box = $overlay.querySelector(".progress");
    if (!box || p.total < 50 * 1024 * 1024) return;
    const percent = Math.min(99, Math.floor(100 * p.done / p.total));
    box.hidden = false;
    box.setAttribute("aria-valuenow", percent);
    box.querySelector("i").style.width = percent + "%";
    box.querySelector("b").textContent = t("progress", { p: percent, done: fmtSize(p.done, 1) || "0 MB", total: fmtSize(p.total, 1) });
  }

  // Keeps a handheld from falling asleep. The browser stops that whenever
  // the window is covered, so it has to be asked again.
  let stayAwake = false, awake = null;
  async function keepAwake(on) {
    stayAwake = on;
    if (on) awake = await navigator.wakeLock?.request("screen").catch(() => null);
    if (!stayAwake) { awake?.release().catch(() => {}); awake = null; }
  }
  document.addEventListener("visibilitychange", () => { if (stayAwake && document.visibilityState === "visible") keepAwake(true); });

  // Shows how far an install is until its answer is there.
  async function watchInstall(answer) {
    keepAwake(true);
    const timer = setInterval(showProgress, 1000);
    try { return await answer; } finally {
      clearInterval(timer);
      keepAwake(false);
    }
  }

  // Asks for the answer of an install whose connection is gone: standby
  // cuts it, but the program goes on.
  async function installAnswer(id) {
    for (let fails = 0; ;) {
      const p = await api("GET", "/api/progress?run=" + id).catch((e) => { if (e.error !== "offline_app" || ++fails === 5) throw e; });
      if (p?.answer) {
        if (p.answer.status !== 200) throw p.answer.body;
        return p.answer.body;
      }
      if (p && p.run !== id) throw { error: "offline_app" }; // it never got that far
      if (p) fails = 0;
      await new Promise((r) => setTimeout(r, 1000));
    }
  }

  // The window was opened again or loaded anew during an install.
  async function resumeInstall() {
    const p = await api("GET", "/api/progress").catch(() => null);
    if (!p?.run) return;
    S.busyHint = t("install_goes_on");
    let error = null;
    await run(t("install_resumed"), async () => {
      try {
        const res = await watchInstall(installAnswer(p.run));
        const n = (res.installed || []).length;
        toast(n ? plural(n, "done_1", "done_n") : t("done_0"));
      } catch (e) { error = e; }
    });
    if (error) showError(error);
  }

  async function install() {
    const items = selectedItems();
    if (!items.length || S.running) return;
    const paths = selectedDownloads();
    const busy = items.length === 1 ? t("installing_1") : t("installing_n", { n: items.length });
    // Big packs take a while to unpack; say so, so nobody thinks it hangs.
    const total = S.scan.items.filter((it) => paths.has(it.path)).reduce((sum, it) => sum + (it.size || 0), 0);
    S.busyHint = (total > 500 * 1024 * 1024 ? t("big_download", { size: fmtSize(total) }) + " " : "") + t("install_goes_on");
    await run(busy, async () => {
      const id = newId();
      const res = await watchInstall(api("POST", "/api/install", { game: S.game, items }, false, { "X-Run": id })
        .catch((e) => { if (e.error !== "offline_app") throw e; return installAnswer(id); }));
      S.result = { ...res, installed: res.installed || [], skipped: res.skipped || [] };
      for (const it of items) {
        const k = selKey(it, it);
        for (const set of [S.sel, S.picked, S.unchecked]) set.delete(k);
      }
      S.view = "done";
      S.installed = null;
      await loadInstalled();
    }, install);
  }

  // Takes over dropped or chosen files and says what became of them.
  async function importFiles(files) {
    if (S.view === "stop" || !files.length) return;
    if (S.running) { toast(t("please_wait")); return; }
    const usable = (f) => FILE_TYPES.includes((f.name.split(".").pop() || "").toLowerCase());
    // Big archives are often split. The parts only work next to each other.
    const part = files.find((f) => !usable(f) && /\.(7z|zip|rar)\.\d{3}$/i.test(f.name));
    const refused = files.filter((f) => !usable(f)).map((f) => f.name);
    const problems = part ? [t("err.split_file", { file: part.name })] : refused.length === 1 ? [t("err.unsupported_file", { file: refused[0] })]
      : refused.length ? [t("err.unsupported_files", { files: refused.slice(0, 5).join(", ") + (refused.length > 5 ? " …" : "") })] : [];
    const added = [];
    let listNew = false;
    if (files.length > refused.length) {
      const ok = await run(t("loading"), async () => {
        for (const f of files.filter(usable)) {
          S.busy = t("importing", { file: f.name });
          renderOverlay();
          const res = await api("POST", "/api/import?name=" + encodeURIComponent(f.name), f, true);
          added.push({ file: f.name, path: (res.path || "").toLowerCase() });
        }
        if (S.view !== "main" && S.view !== "done") return;
        S.view = "main";
        S.tab = "new";
        S.showOthers = false;
        listNew = await rescan(true);
      });
      if (!ok) { // the files before the failed one are there already
        if (S.view === "main" && added.length) rescan(true);
        return;
      }
    }
    let known = "";
    if (listNew) {
      const at = (list, a) => list.find((x) => x.path.toLowerCase() === a.path);
      for (const a of added) {
        if (at(S.scan.items, a)) continue;
        const o = at(S.scan.others, a);
        if (!o) { known = a.file; continue; } // the same mod is in the list already
        S.showOthers = true;
        problems.push(o.error ? errorText({ error: o.error, params: { mod: a.file } }) : t("import_no_mod", { file: a.file, game: game().name }));
      }
    }
    if (problems.length) S.dialog = { text: problems.join("\n") };
    render();
    if (listNew) $app.querySelector(".content")?.scrollTo(0, 0);
    if (added.length && S.view === "pick") toast(t(added.length === 1 ? "import_pick_game" : "import_pick_game_n"));
    else if (known && !problems.length) toast(t("import_known", { file: known }));
  }

  // Sets up Fabric for a Minecraft version that fits req.
  async function setupFabric(req) {
    await run(t("fabric_busy"), async () => {
      const res = await api("POST", "/api/fabric", { req, mc: "" });
      await loadState();
      await Promise.all([rescan(true), loadInstalled()]);
      toast(t("toast_fabric", { profile: res.profile, mc: res.mc }));
    }, () => setupFabric(req));
  }

  // Asks for a folder with the picker of the system. It can take seconds to
  // appear and open behind the window, so the page stays usable, but there
  // is never a second one.
  let picking = false;
  async function pickFolder(path, body, done, noPicker) {
    toast(t("picker_opens"));
    if (picking) return;
    picking = true;
    try {
      done(await api("POST", path, { ...body, pick: true }));
      render();
    } catch (e) {
      if (e.error === "no_picker") noPicker();
      else if (e.error !== "cancelled") showError(e);
    } finally {
      picking = false;
      $toast.innerHTML = "";
    }
  }

  const actions = {
    start,
    lang(el) {
      S.lang = el.dataset.lang;
      S.langChosen = true;
      document.documentElement.lang = S.lang;
      api("POST", "/api/settings", { lang: S.lang }).catch(() => {});
      render();
    },
    async "pick-game"(el) {
      S.game = el.dataset.game;
      api("POST", "/api/settings", { game: S.game }).catch(() => {});
      await enterMain();
    },
    "choose-path"(el) {
      const id = el.dataset.game;
      const g = S.state.games.find((x) => x.id === id);
      return pickFolder("/api/game-path", { game: id, title: t("choose_folder_title", { game: g.name }) },
        () => loadState().then(render, showError),
        () => { S.pathInput = id; render(); document.getElementById("path-" + id)?.focus(); });
    },
    async "save-path"(el) {
      const id = el.dataset.game;
      await run("", async () => {
        await api("POST", "/api/game-path", { game: id, path: document.getElementById("path-" + id)?.value || "" });
        S.pathInput = "";
        untype("path-" + id);
        await loadState();
      });
    },
    async "reset-path"(el) {
      await run("", async () => {
        await api("POST", "/api/game-path", { game: el.dataset.game, reset: true });
        await loadState();
      });
    },
    async "change-game"() {
      S.view = "pick";
      scanNo++; installedNo++; // answers for the old game are not needed anymore
      S.scanning = false;
      render();
      await loadState().catch(() => {});
      render();
    },
    tab(el) {
      S.tab = el.dataset.tab;
      S.confirm = "";
      S.typed = {}; // text left behind must not look as if it was saved
      render();
      if (S.tab === "mine") loadInstalled();
      else rescan(true);
    },
    refresh() { rescan(); },
    "toggle-sel"(el) {
      const x = listed().find((x) => x.k === el.dataset.sel);
      if (x) setTick(x, !S.sel.has(x.k));
      render();
    },
    "toggle-pack"(el) {
      const it = S.scan?.items.find((i) => i.path === el.dataset.path);
      if (!it) return;
      const wanted = packWanted(it);
      if (wanted.every((x) => S.sel.has(x.k))) listed().filter((x) => x.it === it).forEach((x) => setTick(x, false));
      else wanted.forEach((x) => setTick(x, true));
      render();
    },
    "show-names"(el) {
      S.dialog = { title: t("removed_together"), text: el.dataset.names };
      render();
    },
    "toggle-open"(el) {
      const p = el.dataset.path;
      if (S.open.has(p)) S.open.delete(p); else S.open.add(p);
      render();
    },
    "show-others"() { S.showOthers = !S.showOthers; render(); },
    async copy(el) {
      try { await navigator.clipboard.writeText(el.dataset.text); toast(t("toast_copied")); } catch (e) { /* the text stays visible to copy by hand */ }
    },
    install,
    "pick-file"() { $file.click(); },
    async "toggle-mod"(el) {
      const it = S.installed.items.find((i) => i.id === el.dataset.id);
      if (!it) return;
      await run("", async () => {
        await api("POST", "/api/toggle", { game: S.game, id: it.id, on: !it.enabled });
        await loadInstalled();
        toast(it.enabled ? t("toast_off") : t("toast_on"));
      });
    },
    remove(el) { S.confirm = el.dataset.id; render(); },
    "cancel-remove"() { S.confirm = ""; render(); },
    async "confirm-remove"(el) {
      const id = el.dataset.id;
      S.confirm = "";
      await run(t("loading"), async () => {
        await api("POST", "/api/remove", { game: S.game, id, all: !!el.dataset.all });
        await loadInstalled();
        toast(t("toast_removed"));
      });
    },
    purge(el) {
      const k = S.installed?.kept;
      if (k?.id !== el.dataset.id) return;
      const size = fmtSize(k.size, 1) || "0 MB";
      S.dialog = {
        title: t("purge_title"), text: k.names.length > 1 ? t("purge_q_n", { mod: k.mod, names: k.names.join("\n") }) : t("purge_q", { mod: k.mod }),
        go: {
          label: t("purge"), danger: true, since: Date.now(),
          run: () => run(t("loading"), async () => {
            await api("POST", "/api/purge", { game: S.game, id: k.id });
            await loadInstalled();
            toast(t("toast_purged", { size }));
          }),
        },
      };
      render();
    },
    async repair(el) {
      const id = el.dataset.id;
      await run(t("loading"), async () => {
        const res = await api("POST", "/api/repair", { game: S.game, id });
        await loadInstalled();
        toast(t("toast_repaired", { mods: (res.mods || []).join(", ") }));
      });
    },
    async undo() {
      // Trying again must not reach the change before this one.
      const id = S.installed?.last?.id;
      await run(t("loading"), async () => {
        const res = await api("POST", "/api/undo", { game: S.game, id });
        await loadInstalled();
        rescan(true);
        // What the user changed since then was moved aside, not deleted.
        if (res.saved) S.dialog = { title: t("toast_undone"), text: t("undo_saved"), path: shownPath(res.saved) };
        else toast(t("toast_undone"));
      });
    },
    async "open-folder"() {
      await run("", () => api("POST", "/api/open", { game: S.game, what: "mods" }));
    },
    async launch() {
      // A password that was typed but not saved would be missing in the game.
      if (S.typed["coop-pw"]?.trim() && document.getElementById("coop-pw") && !(await actions["save-coop"]())) return;
      await run("", async () => {
        await api("POST", "/api/launch", { game: S.game });
        toast(t("toast_launch", { game: game().name }));
      });
    },
    async "save-coop"() {
      const pw = document.getElementById("coop-pw")?.value || "";
      return run("", async () => {
        await api("POST", "/api/coop-password", { password: pw });
        if (S.installed?.coop) S.installed.coop.password = pw.trim();
        untype("coop-pw");
        await loadInstalled();
        toast(t("toast_saved"));
      });
    },
    fabric(el) { return setupFabric(el.dataset.req || ""); },
    // One more Minecraft version for Fabric. All versions share one mods
    // folder, which is not obvious, so ask first.
    "fabric-more"(el) {
      const { req, mc, have } = el.dataset;
      S.dialog = {
        title: t("fabric_setup_for", { mc }), text: t("fabric_more", { mc, have }) + "\n" + t("fabric_hint"),
        go: { label: t("fabric_setup"), run: () => setupFabric(req) },
      };
      render();
    },
    folders() { S.folderPanel = true; S.folderInput = false; renderOverlay(); },
    "close-folders"() { S.folderPanel = false; untype("folder-path"); render(); rescan(true); },
    "add-folder"() {
      return pickFolder("/api/folders", { title: t("add_folder") },
        (res) => { S.state.extraFolders = res.extraFolders || []; },
        () => { S.folderInput = true; renderOverlay(); document.getElementById("folder-path")?.focus(); });
    },
    async "save-folder"() {
      const add = document.getElementById("folder-path")?.value || "";
      await run("", async () => {
        const res = await api("POST", "/api/folders", { add });
        S.state.extraFolders = res.extraFolders || [];
        S.folderInput = false;
        untype("folder-path");
      });
    },
    async "remove-folder"(el) {
      await run("", async () => {
        const res = await api("POST", "/api/folders", { remove: el.dataset.path });
        S.state.extraFolders = res.extraFolders || [];
      });
    },
    async "forget-import"(el) {
      await run("", async () => {
        await api("POST", "/api/forget-imports", { path: el.dataset.path });
        await rescan(true);
      });
    },
    back() { S.view = "main"; S.tab = "new"; S.typed = {}; render(); rescan(true); },
    "dialog-ok"() { S.dialog = null; render(); },
    "dialog-retry"() { const r = S.dialog?.retry; S.dialog = null; render(); if (r) r(); },
    "dialog-go"() {
      const go = S.dialog?.go;
      if (go?.danger && Date.now() - go.since < 600) return; // the second half of a double click
      S.dialog = null; render(); if (go) go.run();
    },
  };

  function onAction(ev) {
    const el = ev.target.closest("[data-action]");
    if (!el || el.disabled) return;
    const fn = actions[el.dataset.action];
    if (fn) { ev.preventDefault(); fn(el, ev); }
  }
  // Keeps typed text, so that drawing the page again does not lose it.
  function onType(ev) {
    if (ev.target.matches(".field input")) S.typed[ev.target.id] = ev.target.value;
  }
  for (const root of [$app, $overlay]) {
    root.addEventListener("click", onAction);
    root.addEventListener("input", onType);
  }
  document.addEventListener("keydown", (ev) => {
    if ((ev.key === " " || ev.key === "Enter") && ev.target.matches?.('[role="checkbox"][data-action]')) onAction(ev);
    if (ev.key === "Escape" && !S.busy) {
      if (S.dialog) actions["dialog-ok"]();
      else if (S.folderPanel) actions["close-folders"]();
    }
    // Enter in a text field presses the button next to it.
    if (ev.key === "Enter" && !ev.repeat && ev.target.matches?.(".field input")) {
      ev.preventDefault();
      ev.target.closest(".field").querySelector("[data-action]").click();
    }
  });
  // Filtering the game list hides tiles instead of drawing the page again,
  // so the search field keeps the focus.
  $app.addEventListener("input", (ev) => {
    if (ev.target.id !== "game-search") return;
    S.pickFilter = ev.target.value;
    const f = S.pickFilter.trim().toLowerCase();
    for (const el of $app.querySelectorAll(".tile[data-name]")) el.hidden = !!f && !el.dataset.name.includes(f);
  });
  // The file field lies outside of the page that is drawn again and again:
  // the file dialog of the system belongs to it while it is open.
  $file.accept = FILE_TYPES.map((x) => "." + x).join(",");
  $file.addEventListener("change", () => {
    const files = [...$file.files];
    $file.value = ""; // so the same file can be chosen again
    importFiles(files);
  });

  // Drag and drop of downloaded files onto the window. While a file is held
  // over it, "dragover" comes again and again; when it stops, so does the hint.
  let dragTimer = 0;
  function dragging(on) {
    clearTimeout(dragTimer);
    document.body.classList.toggle("dragging", on);
    if (on) dragTimer = setTimeout(() => dragging(false), 500);
  }
  window.addEventListener("dragover", (ev) => {
    ev.preventDefault();
    if (ev.dataTransfer?.types.includes("Files")) dragging(true);
  });
  window.addEventListener("drop", (ev) => {
    ev.preventDefault();
    dragging(false);
    importFiles([...(ev.dataTransfer?.files || [])]);
  });

  // New downloads appear when the user comes back to the window.
  let lastFocusScan = 0;
  function maybeRescan() {
    if (document.visibilityState !== "visible" || S.view !== "main" || S.running || S.scanning) return;
    if (Date.now() - lastFocusScan < 3000) return;
    lastFocusScan = Date.now();
    if (S.tab === "new") rescan(true); else loadInstalled();
  }
  window.addEventListener("focus", maybeRescan);
  document.addEventListener("visibilitychange", maybeRescan);

  // Keep the program alive while the window is open.
  let failedPings = 0;
  async function ping() {
    if (S.view === "stop") return;
    try { await api("GET", "/api/ping?id=" + PAGE); failedPings = 0; } catch (e) {
      if (e.error === "no_key" || ++failedPings === 3) showError(e);
    }
  }
  setInterval(ping, 5000);
  ping();
  window.addEventListener("pagehide", () => { navigator.sendBeacon("/api/bye?t=" + encodeURIComponent(TOKEN) + "&id=" + PAGE); });

  // ---------- start ----------
  async function start() {
    S.view = "loading";
    render();
    try {
      await loadState();
    } catch (e) {
      S.view = "stop";
      S.stop = e;
      render();
      return;
    }
    await resumeInstall();
    const saved = S.state.game && S.state.games.find((g) => g.id === S.state.game && g.location.found);
    if (saved) {
      S.game = saved.id;
      await enterMain();
    } else {
      S.view = "pick";
      render();
    }
  }
  start();
})();
