"use strict";

// Plain-English descriptions of the seven invariants.
const INV = {
  I1: ["Paid but not delivered", "Money was captured but the order was never fulfilled."],
  I2: ["Free goods / double charge", "Fulfilled with no payment behind it, or backed by more than one charge."],
  I3: ["Fulfilled more than once", "A duplicate or repeated message shipped the same order twice."],
  I4: ["Paid out more than taken in", "Refunds plus lost disputes exceed what was actually captured."],
  I5: ["Refund during an open dispute", "A refund went out while a dispute was still open — risking paying twice."],
  I6: ["Trusted a forged message", "Acted on a payment notification that had an invalid signature."],
  I7: ["Records out of sync", "The shop's records disagree with the real payment state."],
};

let selected = "callback-only";

function money(paise) {
  return "₹" + (paise / 100).toLocaleString("en-IN", { maximumFractionDigits: 2 });
}
function el(html) { const t = document.createElement("template"); t.innerHTML = html.trim(); return t.content.firstChild; }
function esc(s) { return String(s).replace(/[&<>]/g, c => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;" }[c])); }

// ---- boot the Go/WASM engine ----
async function boot() {
  const go = new Go();
  let res;
  try {
    res = await WebAssembly.instantiateStreaming(fetch("main.wasm"), go.importObject);
  } catch (e) {
    // Fallback for hosts that serve .wasm with the wrong MIME type.
    const bytes = await (await fetch("main.wasm")).arrayBuffer();
    res = await WebAssembly.instantiate(bytes, go.importObject);
  }
  go.run(res.instance); // never resolves (engine stays alive); do not await
  // wait until the engine has registered its functions (generous for slow links)
  for (let i = 0; i < 600 && !window.dtReady; i++) await new Promise(r => setTimeout(r, 50));
  if (!window.dtReady) { document.getElementById("boot").textContent = "Could not start the engine — please refresh."; return; }

  document.getElementById("boot").style.display = "none";
  document.getElementById("demoUI").style.display = "block";
  renderChecks();
  renderAppList();
  wireControls();
  run();
}

function renderChecks() {
  const box = document.getElementById("checks");
  box.innerHTML = "";
  for (const code of ["I1", "I2", "I3", "I4", "I5", "I6", "I7"]) {
    box.appendChild(el(`<div class="check">
      <div class="ci">${code}</div>
      <div class="ct">${esc(INV[code][0])}</div>
      <div class="cd">${esc(INV[code][1])}</div>
    </div>`));
  }
}

function renderAppList() {
  const apps = JSON.parse(window.dtCatalog());
  const list = document.getElementById("appList");
  list.innerHTML = "";
  for (const a of apps) {
    const tag = a.correct ? `<span class="tag correct">correct</span>` : `<span class="tag buggy">has a bug</span>`;
    const desc = a.correct ? "Reference integration — should pass cleanly." : esc(a.bug);
    const card = el(`<button class="app-card ${a.name === selected ? "active" : ""}" data-name="${a.name}">
      <div><span class="nm">${esc(a.name)}</span>${tag}</div>
      <div class="desc">${desc}</div>
    </button>`);
    card.addEventListener("click", () => {
      selected = a.name;
      [...list.children].forEach(c => c.classList.toggle("active", c.dataset.name === selected));
      run();
    });
    list.appendChild(card);
  }
}

function wireControls() {
  document.getElementById("runBtn").addEventListener("click", run);
  document.getElementById("shrinkBtn").addEventListener("click", doShrink);
  document.getElementById("randBtn").addEventListener("click", () => {
    document.getElementById("seed").value = Math.floor(Math.random() * 100000);
    run();
  });
  document.getElementById("seed").addEventListener("keydown", e => { if (e.key === "Enter") run(); });
}

function seed() { return parseInt(document.getElementById("seed").value || "0", 10) || 0; }

let runCount = 0;

function run() {
  const btn = document.getElementById("runBtn");
  btn.disabled = true;
  btn.classList.add("running");
  const label = btn.dataset.label || btn.textContent;
  btn.dataset.label = label;
  btn.textContent = "Running…";
  // brief delay so the "Running…" state is visible even though compute is instant
  setTimeout(() => {
    try {
      renderRun(JSON.parse(window.dtRun(selected, seed())));
    } finally {
      btn.disabled = false;
      btn.classList.remove("running");
      btn.textContent = label;
    }
  }, 160);
}

function renderRun(r) {
  runCount++;
  const out = document.getElementById("result");
  const shrinkBtn = document.getElementById("shrinkBtn");
  out.innerHTML = "";
  out.appendChild(el(`<div class="runline">Ran the full chaos battery · app <b>${esc(r.app)}</b> · seed <b>${r.seed}</b> · run #${runCount}</div>`));

  // verdict
  if (r.pass) {
    out.appendChild(el(`<div class="verdict pass"><span>✓</span><span class="big">No money-safety problems found — this code held up under the chaos.</span></div>`));
    shrinkBtn.disabled = true;
  } else {
    const n = r.violations.length;
    out.appendChild(el(`<div class="verdict fail"><span>✕</span><span class="big">${n} money-safety ${n === 1 ? "problem" : "problems"} found.</span></div>`));
    shrinkBtn.disabled = false;
  }

  // orders table
  const rows = r.orders.map(o => {
    let outcome;
    if (o.fulfilled > 1) outcome = `<span class="pill bad">fulfilled ×${o.fulfilled}</span>`;
    else if (o.fulfilled === 1 && o.forgery) outcome = `<span class="pill bad">acted on a forgery</span>`;
    else if (o.fulfilled === 1) outcome = `<span class="pill ok">fulfilled once</span>`;
    else if (o.captured > 0) outcome = `<span class="pill bad">paid, NOT fulfilled</span>`;
    else outcome = `<span class="pill warn">—</span>`;
    let m = o.captured > 0 ? `<span class="money">${money(o.captured)} captured</span>` : `<span class="muted">—</span>`;
    if (o.refund > 0) m += ` <span class="money" style="color:var(--amber)">· ${money(o.refund)} refunded</span>`;
    return `<tr><td>${esc(o.scenario)}</td><td>${outcome}</td><td>${m}</td></tr>`;
  }).join("");
  out.appendChild(el(`<table class="orders"><thead><tr><th>Situation thrown at the code</th><th>What the shop did</th><th>Money</th></tr></thead><tbody>${rows}</tbody></table>`));

  // violations
  for (const v of r.violations) {
    const plain = INV[v.invariant] ? INV[v.invariant][1] : "";
    out.appendChild(el(`<div class="viol">
      <div class="vhead"><span class="code">${esc(v.invariant)}</span><span class="vname">${esc(v.name)}</span></div>
      <div class="vplain">${esc(plain)}</div>
      <div class="vdetail">${esc(v.detail)}</div>
    </div>`));
  }

  // clear any old shrink panel
  const old = document.getElementById("shrinkBox");
  if (old) old.remove();

  // re-trigger the fade-in animation so every run visibly refreshes
  out.classList.remove("flash");
  void out.offsetWidth;
  out.classList.add("flash");
}

function doShrink() {
  const r = JSON.parse(window.dtShrink(selected, seed()));
  const old = document.getElementById("shrinkBox"); if (old) old.remove();
  if (!r.failed) return;

  const chips = r.steps.map(s => `<span class="step-chip">${esc(s)}</span>`).join("");
  const box = el(`<div class="shrink-box" id="shrinkBox">
    <div style="font-weight:700;margin-bottom:4px">Smallest way to reproduce it</div>
    <div class="section-sub" style="margin:0">DOUBLETAKE trimmed the failure from <b>${r.full_steps}</b> situations down to <b>${r.steps.length}</b> that still breaks <b>${esc(r.invariant)}</b> (${esc(r.violation_name)}).</div>
    <div class="steps">${chips}</div>
    <div class="tabs">
      <div class="tab active" data-t="timeline">Timeline</div>
      <div class="tab" data-t="go">Go regression test</div>
      <div class="tab" data-t="yaml">YAML scenario</div>
    </div>
    <pre class="code timeline" id="codeView"></pre>
  </div>`);
  document.getElementById("result").appendChild(box);

  const views = { timeline: r.timeline, go: r.go_test, yaml: r.yaml };
  const codeView = box.querySelector("#codeView");
  function show(t) {
    codeView.textContent = views[t] || "";
    codeView.classList.toggle("timeline", t === "timeline");
    box.querySelectorAll(".tab").forEach(x => x.classList.toggle("active", x.dataset.t === t));
  }
  box.querySelectorAll(".tab").forEach(tab => tab.addEventListener("click", () => show(tab.dataset.t)));
  show("timeline");
  box.scrollIntoView({ behavior: "smooth", block: "nearest" });
}

boot();
