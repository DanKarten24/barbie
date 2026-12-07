const assert = require("node:assert/strict");
const fs = require("node:fs");
const test = require("node:test");
const vm = require("node:vm");

function panel() {
  const script = fs.readFileSync(require.resolve("./web/panel.js"), "utf8");
  const document = {querySelector: () => ({addEventListener() {}}), querySelectorAll: () => []};
  const context = vm.createContext({document: {...document, querySelector(selector) {
    return selector === ".toggle" ? document.querySelector() : null;
  }}});
  vm.runInContext(script, context);
  return code => vm.runInContext(code, context);
}

test("history overlap and webhook copies share identity, equal text does not", () => {
  const run = panel();
  run(`
    const row = {Channel: "9", ID: "40", Text: "Да", Timestamp: "2026-12-07T10:00:00Z"};
    remember([row, row, {...row, ID: "41"}, {...row, Channel: "10"}]);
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
