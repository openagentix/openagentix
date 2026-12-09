// The approvals desk of the system of record (a sample page, not a product feature).
// Every value from the API is untrusted: it is shown only through textContent and DOM nodes.
// The approver token lives only in the input field of this tab and is read when a decision is sent.
(function () {
  "use strict";

  var REFRESH_MS = 5000;
  var $ = function (id) { return document.getElementById(id); };
  var state = { selected: null, shown: null, pending: false, timer: null };

  function el(tag, cls, text) {
    var n = document.createElement(tag);
    if (cls) { n.className = cls; }
    if (text !== undefined && text !== null) { n.textContent = String(text); }
    return n;
  }

  function clear(node) { while (node.firstChild) { node.removeChild(node.firstChild); } }

  function money(cents) {
    if (typeof cents !== "number" || !isFinite(cents) || cents === 0) { return ""; }
    return (cents / 100).toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 });
  }

  function prettyPayload(text) {
    try { return JSON.stringify(JSON.parse(text), null, 2); } catch (e) { return String(text); }
  }

  function setStatus(msg) { $("status").textContent = msg; }

  function getJSON(path) {
    return fetch(path, { method: "GET", cache: "no-store", credentials: "omit", headers: { "Accept": "application/json" } })
      .then(function (r) {
        return r.json().catch(function () { return {}; }).then(function (body) {
          if (!r.ok) { throw new Error(body && body.error ? body.error : "http " + r.status); }
          return body;
        });
      });
  }

  function sha256Hex(text) {
    if (!window.crypto || !window.crypto.subtle) { return Promise.reject(new Error("this browser cannot compute SHA-256 here; use ctl.sh")); }
    return window.crypto.subtle.digest("SHA-256", new TextEncoder().encode(text)).then(function (buf) {
      return Array.prototype.map.call(new Uint8Array(buf), function (b) { return ("0" + b.toString(16)).slice(-2); }).join("");
    });
  }

  // ---- lists ----------------------------------------------------------------------------------------------

  function fill(listId, emptyId, items, build) {
    var ul = $(listId);
    clear(ul);
    items.forEach(function (it) { ul.appendChild(build(it)); });
    $(emptyId).hidden = items.length > 0;
  }

  function pendingCard(a) {
    var li = el("li", "card" + (a.id === state.selected ? " selected" : ""));
    var b = el("button", "card-btn");
    b.type = "button";
    b.appendChild(el("span", "id", a.id));
    b.appendChild(el("span", "kind", a.kind));
    b.appendChild(el("span", "case", "case " + a.subject));
    var m = money(a.amount_cents);
    if (m) { b.appendChild(el("span", "amount", m)); }
    b.appendChild(el("span", "who", "proposed by " + a.proposed_by));
    b.addEventListener("click", function () { select(a.id); });
    li.appendChild(b);
    return li;
  }

  function decidedRow(a) {
    var li = el("li", "row");
    li.appendChild(el("span", "badge " + (a.status === "approved" ? "ok" : "no"), a.status));
    li.appendChild(el("span", "id", a.id));
    li.appendChild(el("span", "kind", a.kind));
    li.appendChild(el("span", "case", "case " + a.subject));
    var m = money(a.amount_cents);
    if (m) { li.appendChild(el("span", "amount", m)); }
    li.appendChild(el("span", "who", "by " + (a.decided_by || "?") + (a.decided_at ? " at " + a.decided_at : "")));
    if (a.decision_note) { li.appendChild(el("span", "note", "note: " + a.decision_note)); }
    return li;
  }

  function outboxRow(o) {
    var li = el("li", "row");
    li.appendChild(el("span", "badge " + (o.status === "queued" ? "ok" : "muted"), o.status));
    li.appendChild(el("span", "id", o.id));
    li.appendChild(el("span", "kind", o.kind));
    li.appendChild(el("span", "case", o.subject));
    if (o.approval_id) { li.appendChild(el("span", "who", "approval " + o.approval_id)); }
    return li;
  }

  function ledgerRow(e) {
    var li = el("li", "row");
    li.appendChild(el("span", "badge ok", "posted"));
    li.appendChild(el("span", "kind", e.kind));
    li.appendChild(el("span", "case", "case " + e.case_id));
    li.appendChild(el("span", "case", "account " + e.account_id));
    li.appendChild(el("span", "amount", money(e.amount_cents)));
    li.appendChild(el("span", "who", "approval " + e.approval_id + (e.posted_at ? " at " + e.posted_at : "")));
    return li;
  }

  // ---- detail and decision --------------------------------------------------------------------------------

  function fact(dl, k, v) { dl.appendChild(el("dt", null, k)); dl.appendChild(el("dd", null, v)); }

  function showDetail(a) {
    state.shown = a;
    $("detail").hidden = false;
    var dl = $("detail-facts");
    clear(dl);
    fact(dl, "Request", a.id);
    fact(dl, "Case", a.subject);
    fact(dl, "Kind", a.kind);
    var m = money(a.amount_cents);
    if (m) { fact(dl, "Amount", m); }
    fact(dl, "Proposed by", a.proposed_by);
    fact(dl, "Status", a.status);
    fact(dl, "Payload hash (SHA-256)", a.payload_hash);
    $("detail-payload").textContent = prettyPayload(a.payload);
    var open = a.status === "pending";
    $("approve").disabled = !open;
    $("reject").disabled = !open;
  }

  function select(id) {
    state.selected = id;
    $("result").textContent = "";
    hideConfirm();
    getJSON("/approvals/" + encodeURIComponent(id)).then(showDetail).catch(function (e) { setStatus("Could not load " + id + ": " + e.message); });
    refresh();
  }

  function confirmOpen() { return !$("confirm").hidden; }
  function hideConfirm() { $("confirm").hidden = true; state.pending = false; }

  function ask(what) {
    var a = state.shown;
    if (!a || a.status !== "pending") { return; }
    state.pending = what;
    var m = money(a.amount_cents);
    $("confirm-text").textContent = "You are about to " + what + " " + a.id + ", kind " + a.kind + (m ? ", amount " + m : "") +
      ", for case " + a.subject + ". Only do this after reading the payload above.";
    $("confirm-yes").textContent = "Yes, " + what + " " + a.id;
    $("confirm").hidden = false;
  }

  function decide() {
    var what = state.pending, shown = state.shown;
    var token = $("token").value;
    if (!what || !shown) { return; }
    if (!token) { $("result").textContent = "Enter the approver token first."; hideConfirm(); return; }
    var id = shown.id;
    // Like ctl.sh: read the request again, check it is still pending and unchanged, and check the hash of the text shown.
    getJSON("/approvals/" + encodeURIComponent(id)).then(function (fresh) {
      if (fresh.status !== "pending") { throw new Error(id + " is " + fresh.status + ", not pending"); }
      if (fresh.payload_hash !== shown.payload_hash || fresh.payload !== shown.payload) { throw new Error("the request changed since you read it: reload it and read it again. Nothing was decided"); }
      return sha256Hex(fresh.payload).then(function (h) {
        if (h !== fresh.payload_hash) { throw new Error("the payload_hash the service sent does not match the SHA-256 of the payload it sent: nothing was decided"); }
        var body = what === "approve" ? { payload_hash: fresh.payload_hash, note: $("note").value || "decided on the desk page" } : { note: $("note").value || "decided on the desk page" };
        return fetch("/approvals/" + encodeURIComponent(id) + "/" + what, {
          method: "POST", cache: "no-store", credentials: "omit",
          headers: { "Content-Type": "application/json", "Authorization": "Bearer " + token },
          body: JSON.stringify(body)
        });
      });
    }).then(function (r) {
      return r.json().catch(function () { return {}; }).then(function (b) {
        if (!r.ok) { throw new Error("http " + r.status + ": " + (b && b.error ? b.error : "refused")); }
        $("result").textContent = (b.id || id) + ": " + b.status + " by " + b.decided_by;
        showDetail(b);
      });
    }).catch(function (e) {
      $("result").textContent = "Refused: " + e.message;
    }).then(function () {
      token = "";
      $("token").value = ""; // the field does not keep the token after a decision
      hideConfirm();
      refresh();
    });
  }

  // ---- refresh --------------------------------------------------------------------------------------------

  function refresh() {
    if (confirmOpen()) { return Promise.resolve(); }
    var ledgerOn = document.body.getAttribute("data-ledger") === "1";
    $("ledger-panel").hidden = !ledgerOn;
    var jobs = [getJSON("/approvals"), getJSON("/outbox"), ledgerOn ? getJSON("/ledger") : Promise.resolve({ ledger: [] })];
    return Promise.all(jobs).then(function (r) {
      var all = r[0].approvals || [];
      fill("pending", "pending-empty", all.filter(function (a) { return a.status === "pending"; }), pendingCard);
      fill("decided", "decided-empty", all.filter(function (a) { return a.status !== "pending"; }), decidedRow);
      fill("outbox", "outbox-empty", r[1].outbox || [], outboxRow);
      if (ledgerOn) { fill("ledger", "ledger-empty", r[2].ledger || [], ledgerRow); }
      setStatus("Updated " + new Date().toLocaleTimeString());
    }).catch(function (e) { setStatus("Could not refresh: " + e.message); });
  }

  $("refresh").addEventListener("click", refresh);
  $("approve").addEventListener("click", function () { ask("approve"); });
  $("reject").addEventListener("click", function () { ask("reject"); });
  $("confirm-yes").addEventListener("click", decide);
  $("confirm-no").addEventListener("click", hideConfirm);
  $("token").addEventListener("keydown", function (ev) { if (ev.key === "Enter") { ev.preventDefault(); } });

  refresh();
  state.timer = window.setInterval(refresh, REFRESH_MS);
})();
