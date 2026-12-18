const assert = require("node:assert/strict");
const fs = require("node:fs");
const test = require("node:test");
const vm = require("node:vm");

function panel(globals = {}) {
  const script = fs.readFileSync(require.resolve("./web/panel.js"), "utf8");
  const document = {querySelector: () => ({addEventListener() {}}), querySelectorAll: () => []};
  const context = vm.createContext({...globals, document: {...document, querySelector(selector) {
    if (selector === ".copy-notice") return globals.notice;
    return selector === ".toggle" ? document.querySelector() : null;
  }}});
  vm.runInContext(script, context);
  return code => vm.runInContext(code, context);
}

test("attachment links survive both orders of history and webhook delivery", () => {
  for (const order of ["local,remote", "remote,local"]) {
    const run = panel();
    run(`
      const local = {Channel:"9", ID:"40", Text:"", Local:"32", HasAttachments:true, Timestamp:"2026-12-07T10:00:00Z"};
      const remote = {...local, Local:"", Files:[{Ticket:"opaque",Photo:true}]};
      remember([${order}]);
    `);
    assert.equal(run("messages.size"), 1);
    assert.equal(run("[...messages.values()][0].Local"), "32");
    assert.equal(run("[...messages.values()][0].Files[0].Ticket"), "opaque");
  }
});

test("draft timer counts down in Russian and stops at zero", () => {
  const run = panel();
  for (const [seconds, word] of [[120,"секунд"],[111,"секунд"],[21,"секунду"],[22,"секунды"],[1,"секунду"]]) {
    assert.equal(run("draftCountdown(" + seconds + ")"), "Бот начнёт обработку через " + seconds + " " + word + ".");
  }
  assert.equal(run("draftCountdown(0)"), "В очереди на обработку");
  assert.notEqual(run('draftRevision({head:"1",draft:"ready",token:"a"})'), run('draftRevision({head:"1",draft:"ready",token:"b"})'));
});

test("queue only acknowledges the exact visible incoming message in a visible tab", () => {
  const run = panel();
  run(`
    const pane = {getBoundingClientRect: () => ({top:100, bottom:400, height:300})};
    let top = 250;
    const list = {querySelector: selector => selector === 'article[data-local="9007199254740997"]:not(.outgoing)'
      ? {getBoundingClientRect: () => ({top, bottom:top+45})} : null};
    const visibleHead = () => visibleIncoming("9007199254740997", pane, list);
  `);
  assert.equal(run("visibleHead()"), true);
  assert.equal(run('visibleIncoming("9007199254740998", pane, list)'), false);
  assert.equal(run("top = 401; visibleHead()"), false);
  assert.equal(run("top = 50; visibleHead()"), false);
  assert.equal(run("top = 250; document.hidden = true; visibleHead()"), false);
});

test("history overlap and webhook copies share identity, equal text does not", () => {
  const run = panel();
  run(`
    const row = {Channel: "9", ID: "40", Text: "Да", Timestamp: "2026-12-07T10:00:00Z"};
    remember([row, row, {...row, ID: "41"}, {...row, Channel: "10", Timestamp: "2026-12-07T10:00:01Z"}]);
    remember([{...row, Local: "9007199254740995", Sender: "operator"}]);
    remember([row]);
  `);
  assert.equal(run("messages.size"), 3);
  assert.equal(run('messages.get(JSON.stringify(["9", "40"])).Sender'), "operator");
});

test("polling watermark ignores out-of-order and large database IDs", () => {
  const run = panel();
  run('advanceLatestLocal([{Local:"9007199254740997"},{Local:"9007199254740996"},{}])');
  assert.equal(run("latestLocal"), "9007199254740997");
});

test("ordering preserves submillisecond provider timestamps", () => {
  const run = panel();
  run(`
    remember([
      {Channel:"1", ID:"1", Timestamp:"2026-12-07T10:00:00.000001Z"},
      {Channel:"1", ID:"2", Timestamp:"2026-12-07T10:00:00Z"}
    ]);
  `);
  assert.equal(run("ordered().map(entry => entry[1].ID).join(',')"), "2,1");
});

test("lazy avatars wait for loading and recover after an error", () => {
  const run = panel();
  run(`
    const events = {};
    const image = {
      currentSrc: "", complete: true, naturalWidth: 0, hidden: false,
      addEventListener(name, callback) { events[name] = callback; }
    };
    watchAvatars({querySelectorAll: () => [image]});
  `);
  assert.equal(run("image.hidden"), false);
  assert.equal(run("events.error(); image.hidden"), true);
  assert.equal(run("events.load(); image.hidden"), false);
});

test("linked Umnico sources show one copy of the same provider message", () => {
  const run = panel();
  run(`
    const original = {Channel:"user_1400198057", ID:"69413", Local:"99",
      Outgoing:false, Text:"Гоголя, либо Сакко", Timestamp:"2026-12-08T10:51:44Z"};
    const other = {...original, Channel:"user_1111188966", Local:""};
    remember([other, {...original, Local:""}, original, other]);
    remember([{...other, ID:"69414"}]);
  `);
  assert.equal(run("messages.size"), 2);
  assert.equal(run("ordered().find(([,row]) => row.ID === '69413')[1].Local"), "99");
});

test("history retry waits for an active refresh", async () => {
  const run = panel();
  await run("refreshing = true; loadHistory(true)");
  assert.equal(run("historyRetryQueued"), true);
});

test("one failed history stream does not discard progress from another", async () => {
  const run = panel();
  await run(`
    const unavailable = new Set();
    const failing = {source: "offline"};
    const working = {source: "active"};
    advance = async stream => {
      if (stream === failing) throw new Error("timeout");
      stream.cursor = "next";
    };
    advanceHistoryRound([failing, working], unavailable);
  `);
  assert.equal(run("failing.failed && unavailable.has(failing)"), true);
  assert.equal(run('working.cursor === "next" && !working.failed'), true);
});

test("trace shows the actual contract, keeping untrusted field names as text", () => {
  const script = fs.readFileSync(require.resolve("./web/trace.js"), "utf8");
  const document = {querySelectorAll: () => [], createElement: () => ({})};
  const context = vm.createContext({document});
  vm.runInContext(script, context);
  const container = {
    ownerDocument: document, childElementCount: 0, lines: [],
    append(line) { this.lines.push(line.textContent); this.childElementCount++; },
  };
  context.traceRenderContract(container, {});
  assert.equal(container.hidden, true);
  context.traceRenderContract(container, {
    FormatIssue: "Текст перед JSON", ExpectedFields: "ServiceID",
    UnexpectedFields: "Date, <untrusted>", SchemaMode: "json_object",
  });
  assert.equal(container.hidden, false);
  assert.deepEqual(container.lines, [
    "Ошибка формата · Текст перед JSON", "Ожидаемые поля · ServiceID",
    "Лишние поля · Date, <untrusted>", "Режим ответа · json_object",
  ]);
});

test("quality highlights only all-pass results and routes calls outside the verdict", async () => {
  const script = fs.readFileSync(require.resolve("./web/trace.js"), "utf8");
  for (const passed of [true, false]) {
    const items = [true, passed].map((Passed, Ordinal) => ({Ordinal, Passed, Requests: ["request"]}));
    const document = {querySelectorAll: () => [], createElement: () => ({remove() {}})};
    const context = vm.createContext({document, fetch: async () => ({ok: true, json: async () => items})});
    vm.runInContext(script, context);
    let green;
    const calls = [];
    const box = {
      ownerDocument: document, dataset: {count: "2"}, isConnected: true,
      replaceChildren() {}, append() {},
      closest: () => ({toggleAttribute(name, on) { green = on; }}),
    };
    await context.loadJudge(box, item => calls.push(item.Ordinal));
    assert.equal(green, passed);
    assert.deepEqual(calls, [0, 1]);
  }
});

test("phone copy preserves the number and fades its success notice", async () => {
  let copied, hide, visible;
  const notice = {classList: {add() { visible = true; }, remove() { visible = false; }}};
  const run = panel({notice, clearTimeout() {}, setTimeout(fn) { hide = fn; },
    navigator: {clipboard: {async writeText(text) { copied = text; }}}});
  await run('copyPhone({currentTarget: {dataset: {phone: "+70000000000"}}})');
  assert.equal(copied, "+70000000000");
  assert.equal(notice.textContent, "Скопировано");
  assert.equal(visible, true);
  hide();
  assert.equal(visible, false);
});

test("verified name updates the active chat and initials, missing result preserves the name", () => {
  const run = panel();
  run(`
    const title = {dataset: {original: "Клиент"}};
    const labels = [title, {}, {}, {}];
    const initials = [{}, {}, {}];
    document.querySelector = () => title;
    document.querySelectorAll = selector => selector.includes("avatar-letters") ? initials : labels;
    showChatName("Анна Л.");
    showChatName(undefined);
  `);
  assert.equal(run('labels.every(el => el.textContent === "Анна Л.")'), true);
  assert.equal(run('initials.every(el => el.textContent === "АЛ")'), true);
  assert.equal(run('showChatName(""); title.textContent'), "Клиент");
});
