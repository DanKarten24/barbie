"use strict";

function traceJSON(text) {
  try {
    return JSON.parse(text, (_key, value, context) =>
      typeof value === "number" && Number.isInteger(value) && !Number.isSafeInteger(value) &&
      /^-?\d+$/.test(context?.source) ? context.source : value);
  } catch {
    return undefined;
  }
}

function tracePretty(text) {
  // Formatting the original tokens keeps identifiers with more than 53 bits exact.
  if (!text || typeof traceJSON(text) !== "object") return text;
  const tokens = text.match(/"(?:\\.|[^"\\])*"|[{}\[\],:]|[^\s{}\[\],:"]+/g);
  if (!tokens) return text;
  let indent = 0;
  let formatted = "";
  for (let index = 0; index < tokens.length; index += 1) {
    const token = tokens[index];
    const previous = tokens[index - 1];
    if (token === "}" || token === "]") {
      indent -= 1;
      if (previous !== "{" && previous !== "[") formatted += "\n" + "  ".repeat(indent);
    } else if (previous === "{" || previous === "[" || previous === ",") {
      formatted += "\n" + "  ".repeat(indent);
    } else if (previous === ":") {
      formatted += " ";
    }
    formatted += token;
    if (token === "{" || token === "[") indent += 1;
  }
  return formatted;
}

function traceValue(value) {
  if (value === undefined || value === null || value === "") return "";
  return typeof value === "string" ? value : JSON.stringify(value);
}

function traceChangeList(document, changes) {
  const list = document.createElement("ul");
  list.className = "trace-change-list";
  for (const [field, change] of Object.entries(changes)) {
    if (!change || typeof change !== "object") continue;
    const item = document.createElement("li");
    const name = document.createElement("strong");
    name.textContent = field;
    const previous = document.createElement("span");
    previous.textContent = traceValue(change.before);
    previous.className = "trace-before";
    const current = document.createElement("span");
    current.textContent = traceValue(change.after);
    current.className = "trace-after";
    item.append(name, previous, " → ", current);
    list.append(item);
  }
  return list;
}

function traceRenderMemory(container, facts) {
  if (!facts || typeof facts !== "object") return;
  const labels = {
    ClientFirstName: "Имя клиента", Service: "Услуги", Master: "Мастер", Level: "Уровень мастера",
    Preferences: "Условия поиска", GenderHint: "Пол", OtherRecipient: "Запись не для себя",
    Branch: "Филиал", Schedule: "Дата и время", OriginalSchedule: "Исходная дата и время", Wishes: "Пожелания",
  };
  const doc = container.ownerDocument;
  const list = doc.createElement("ul");
  list.className = "trace-change-list";
  for (const [field, label] of Object.entries(labels)) {
    const fact = facts[field];
    if (!fact?.Value) continue;
    const item = doc.createElement("li");
    const name = doc.createElement("strong");
    name.textContent = label;
    let value = fact.Value;
    if (field === "Preferences") {
      const variants = traceJSON(value);
      const fields = {level:"Категория", service:"Услуга", date:"Дата", time:"Время", weekday:"День недели", price:"Цена, ₽"};
      if (Array.isArray(variants)) value = variants.map(a => {
        const parts = [];
        if (a.BranchIDs?.length) parts.push("Филиал № " + a.BranchIDs.join(", "));
        for (const r of a.DateRanges || []) parts.push(r.From === r.To ? r.From : [r.From, r.To].join(" – "));
        for (const w of a.TimeWindows || []) parts.push([w.From, w.To].join(" – "));
        for (const p of a.Preferences || []) {
          const label = fields[p.Field] || p.Field;
          if (p.Any) parts.push(label + " · без ограничений");
          for (const [key, title] of [["Allowed","только"],["Preferred","желательно"],["Excluded","кроме"]]) {
            if (p[key]?.length) parts.push(label + " · " + title + " " + p[key].join(", "));
          }
        }
        return parts.join(" · ");
      }).join(" / ");
    }
    if ((field === "Service" || field === "Master") && fact.CatalogID && fact.CatalogName) {
      value = fact.CatalogName + " · ID " + fact.CatalogID;
    } else if (field === "Branch" && fact.BranchID) {
      value += " · ID филиала " + fact.BranchID;
    }
    item.append(name, " ", value);
    if (field === "ClientFirstName") item.append(fact.Source?.startsWith("self:") ? " · из сообщения клиента" : " · из профиля");
    if (field === "GenderHint" && fact.Source?.startsWith("haircut:")) item.append(" · по выбору стрижки");
    list.append(item);
  }
  if (list.childElementCount) container.append(list);
  else container.append("Сохранённых параметров нет");
}

function traceRenderMessages(container, requestText) {
  const messages = traceJSON(requestText)?.messages;
  if (!Array.isArray(messages)) {
    // Keep malformed or truncated data available without a second click.
    container.nextElementSibling.open = true;
    return;
  }
  const document = container.ownerDocument;
  const labels = {
    system: "Системная инструкция",
    developer: "Инструкция разработчика",
    user: "Пользовательские данные",
    assistant: "Ответ ассистента в контексте",
    tool: "Результат инструмента",
  };
  for (const message of messages) {
    if (!message || typeof message !== "object") continue;
    const details = document.createElement("details");
    const summary = document.createElement("summary");
    summary.textContent = Object.hasOwn(labels, message.role) ? labels[message.role] : String(message.role ?? "Сообщение");
    const content = document.createElement("pre");
    content.textContent = typeof message.content === "string"
      ? tracePretty(message.content)
      : JSON.stringify(message.content ?? message, null, 2);
    details.append(summary, content);
    if (message.role === "user") {
      const memory = traceJSON(message.content)?.ConversationMemory;
      if (memory) {
        const heading = document.createElement("strong");
        heading.textContent = "Память, переданная модели";
        container.append(heading);
        traceRenderMemory(container, memory);
      }
    }
    container.append(details);
  }
}

function traceRenderRule(container, text) {
  const evaluation = traceJSON(text);
  const rules = evaluation?.["Правила по порядку"];
  if (!Array.isArray(rules) || !rules.length) {
    container.nextElementSibling.open = true;
    return;
  }
  const document = container.ownerDocument;
  const source = document.createElement("p");
  source.className = "trace-subtitle";
  source.textContent = evaluation["Файл"] ?? "";
  const list = document.createElement("ol");
  list.className = "trace-rule-list";
  for (const rule of rules) {
    if (!rule || typeof rule !== "object") continue;
    const item = document.createElement("li");
    const id = document.createElement("code");
    id.textContent = rule.id ?? "";
    const status = document.createElement("span");
    status.textContent = rule["Статус"] ?? "";
    if (rule["Статус"] === "Выбрано") status.className = "trace-after";
    item.append(id, status);
    if (Array.isArray(rule["Не выполнены"]) && rule["Не выполнены"].length) {
      const unmet = document.createElement("p");
      unmet.textContent = "Не выполнены " + rule["Не выполнены"].join(", ");
      item.append(unmet);
    }
    if (rule["Статус"] === "Выбрано" && rule.action) {
      const action = document.createElement("p");
      action.textContent = "Действие " + rule.action;
      item.append(action);
    }
    list.append(item);
  }
  container.append(source, list);
}

function traceReadInline(group) {
  const source = group.querySelector("[data-trace-source]").content;
  return Object.fromEntries([...source.querySelectorAll("[data-field]")].map(field =>
    [field.dataset.field, field.textContent]));
}

function traceRenderContract(container, payload) {
  const fields = [
    ["FormatIssue", "Ошибка формата"],
    ["ExpectedFields", "Ожидаемые поля"],
    ["UnexpectedFields", "Лишние поля"],
    ["SchemaMode", "Режим ответа"],
  ];
  for (const [field, label] of fields) {
    if (typeof payload[field] !== "string" || !payload[field]) continue;
    const line = container.ownerDocument.createElement("p");
    line.textContent = label + " · " + payload[field];
    container.append(line);
  }
  container.hidden = !container.childElementCount;
}

function traceRenderPayload(group, payload, copyValues) {
  const template = document.getElementById("trace-data-template");
  const data = group.ownerDocument.importNode(template.content.firstElementChild, true);
  const contract = data.querySelector("[data-trace-contract]");
  traceRenderContract(contract, payload);
  data.hidden = contract.hidden;
  for (const block of data.querySelectorAll("[data-trace-field]")) {
    const field = block.dataset.traceField;
    const text = payload[field];
    if (typeof text !== "string" || text === "") {
      block.remove();
      continue;
    }
    if (field === "Input" && traceJSON(text)?.PreviousMemory) {
      block.remove();
      continue;
    }
    block.hidden = false;
    data.hidden = false;
    const output = block.querySelector("pre");
    output.textContent = tracePretty(text);
    if (field === "Output") {
      const memory = traceJSON(text)?.ConversationMemory;
      if (memory) {
        block.querySelector("h4").remove();
        output.hidden = true;
        traceRenderMemory(block, memory);
      }
    }
    const copy = block.querySelector("[data-trace-copy]");
    if (copy) copyValues.set(copy, text);
    if (field === "Rule") traceRenderRule(block.querySelector("[data-trace-rule]"), text);
    if (field === "Request") traceRenderMessages(block.querySelector("[data-trace-request-messages]"), text);
    if (field === "Changes") {
      const changes = traceJSON(text);
      if (changes && typeof changes === "object" && !Array.isArray(changes)) {
        const list = traceChangeList(group.ownerDocument, changes);
        if (list.childElementCount) {
          output.hidden = true;
          block.querySelector("[data-trace-changes]").append(list);
        }
      }
    }
  }
  if (!data.hidden) group.append(data);
  return !data.hidden;
}

function traceRubles(value) {
  return value.toFixed(2) + " ₽";
}

function traceTotal(node, expected) {
  const data = node.dataset;
  let input = Number(data.input), output = Number(data.output);
  let cost = data.cost === "" ? null : Number(data.cost);
  let incomplete = data.incomplete === "true";
  const seen = new Set();
  return function update(item) {
    if (item && !seen.has(item.Ordinal)) {
      seen.add(item.Ordinal);
      const usage = item.Usage;
      if (!usage || usage.Incomplete || usage.Cost == null) incomplete = true;
      if (usage) {
        input += usage.InputTokens;
        output += usage.OutputTokens;
        if (usage.Cost != null) cost = (cost ?? 0) + usage.Cost;
      }
    }
    const pending = seen.size < expected;
    node.textContent = (pending || incomplete ? "Учтено " : "Всего ") + input + " токенов на входе, " + output + " на выходе"
      + (cost == null ? "" : " · " + traceRubles(cost))
      + (pending ? " · Проверок получено " + seen.size + " из " + expected : "")
      + (incomplete ? " · Для части вызовов нет данных о расходе" : "");
  };
}

function prepareBarbieTrace(root) {
  if (!root || root.dataset.ready) return;
  root.dataset.ready = "1";
  const judge = root.querySelector("[data-judge]");
  const updateTotal = traceTotal(root.querySelector("[data-total]"), Number(judge?.dataset.count || 0));
  updateTotal();
  const document = root.ownerDocument;
  const panes = new Map([...root.querySelectorAll("[data-trace-pane]")].map(pane => [pane.dataset.tracePane, pane]));
  const rows = [...root.querySelectorAll("[data-trace-item]")].map(element => {
    const pane = panes.get(element.dataset.index);
    const calls = [...pane.querySelectorAll("[data-trace-call]")];
    const models = calls.filter(call => call.hasAttribute("data-trace-model"));
    return {element, pane, button: element.querySelector("button"), calls, models};
  });
  if (!rows.length && !judge) return;

  const filterButtons = [...root.querySelectorAll("[data-trace-filter]")];
  const technical = root.querySelector("[data-trace-technical]");
  const overview = root.querySelector("[data-trace-overview]");
  const empty = root.querySelector("[data-trace-empty]");
  const payloads = new WeakMap();
  const copyValues = new WeakMap();
  let modelCount = rows.reduce((count, row) => count + row.models.length, 0);
  root.querySelector("[data-trace-model-count]").textContent = String(modelCount);

  let mode = "main";
  let selected;

  function readPayload(group) {
    if (!payloads.has(group)) {
      const request = group.hasAttribute("data-inline")
        ? Promise.resolve(traceReadInline(group))
        : (async () => {
          const params = new URLSearchParams({
            id: root.dataset.conversation,
            version: root.dataset.version,
            event: group.dataset.tracePayload,
          });
          const response = await fetch("/bot/debug?" + params, {cache: "no-store"});
          if (!response.ok || response.redirected) throw new Error("payload unavailable");
          return response.json();
        })();
      payloads.set(group, request);
      request.catch(() => payloads.delete(group));
    }
    return payloads.get(group);
  }

  // Resolve only unsuccessful attempts, reusing the call's existing payload.
  // A missing/expired payload must not hide the recorded action or fallback.
  async function renderDiagnoses() {
    for (const target of root.querySelectorAll("[data-trace-diagnosis]")) {
      const group = root.querySelector('[data-trace-payload="' + target.dataset.traceDiagnosis + '"]');
      if (!group) continue;
      try {
        traceRenderContract(target, await readPayload(group));
      } catch {
        target.textContent = "Подробности попытки недоступны.";
      }
    }
  }

  async function showPayload(group) {
    if (group.dataset.rendered) return;
    group.dataset.rendered = "loading";
    const status = group.querySelector("[data-trace-load-status]");
    status.hidden = false;
    status.textContent = "Загружаем данные…";
    try {
      const found = traceRenderPayload(group, await readPayload(group), copyValues);
      status.hidden = found;
      if (!found) status.textContent = "Данные этого шага не сохранились.";
      group.dataset.rendered = "yes";
    } catch {
      status.textContent = "Данные недоступны. Возможно, истёк срок хранения.";
      delete group.dataset.rendered;
    }
  }

  function stepLabel(row, prefix = "", suffix = "") {
    const label = document.createElement("span");
    label.textContent = prefix + row.button.querySelector("strong").textContent + suffix;
    return label;
  }

  function renderLinks(row) {
    const links = row.pane.querySelector("[data-trace-links]");
    links.replaceChildren();
    const parentID = row.element.dataset.parent;
    if (parentID && parentID !== "0") {
      const parent = rows.find(candidate => candidate !== row && (
        candidate.element.dataset.step === parentID ||
        candidate.calls.some(call => call.dataset.step === parentID)));
      if (parent) links.append(stepLabel(parent, "Вызван из шага «", "»"));
    }
    links.hidden = !links.children.length;
  }

  function select(row) {
    selected = row;
    for (const candidate of rows) {
      const current = candidate === row;
      candidate.pane.hidden = !current;
      if (current) candidate.button.setAttribute("aria-current", "step");
      else candidate.button.removeAttribute("aria-current");
    }
    if (!row) return;
    renderLinks(row);
    for (const group of row.pane.querySelectorAll("[data-trace-payload]")) {
      if (!group.closest("[data-trace-call]")) showPayload(group);
    }
    if (mode === "model" && row.models.length) row.models[0].open = true;
  }

  function applyFilter(value, target = selected) {
    mode = value;
    for (const button of filterButtons) button.setAttribute("aria-pressed", String(button.dataset.traceFilter === mode));
    technical.closest("label").hidden = mode !== "main";
    if (overview) overview.hidden = mode !== "main";
    for (const row of rows) {
      row.element.hidden = mode === "model" ? row.models.length === 0 :
        row.element.hasAttribute("data-technical") && !technical.checked;
    }
    const first = rows.find(row => !row.element.hidden);
    empty.hidden = Boolean(first);
    select(target && !target.element.hidden ? target : first);
  }

  root.addEventListener("click", async event => {
    const button = event.target.closest("button");
    if (!button) return;
    if (button.hasAttribute("data-trace-filter")) {
      applyFilter(button.dataset.traceFilter);
    } else if (button.hasAttribute("data-trace-select")) {
      select(rows.find(row => row.button === button));
    } else if (button.hasAttribute("data-trace-copy")) {
      const text = copyValues.get(button);
      const label = button.textContent;
      button.disabled = true;
      try {
        await navigator.clipboard.writeText(text);
        button.textContent = "Скопировано";
      } catch {
        button.textContent = "Копирование недоступно";
      }
      setTimeout(() => {
        button.textContent = label;
        button.disabled = false;
      }, 1600);
    }
  });
  technical.addEventListener("change", () => applyFilter("main"));
  root.addEventListener("toggle", event => {
    if (event.target.open && event.target.hasAttribute("data-trace-call")) {
      for (const group of event.target.querySelectorAll("[data-trace-payload]")) showPayload(group);
    }
  }, true);
  function addJudgeStep(item) {
    updateTotal(item);
    if (!item.Requests?.length && !item.Usage) return;
    const fragment = document.importNode(root.querySelector("[data-judge-step]").content, true);
    const element = fragment.querySelector("li");
    const button = element.querySelector("button");
    const pane = fragment.querySelector("section");
    const key = "quality-" + item.Ordinal;
    element.dataset.index = button.dataset.traceSelect = pane.dataset.tracePane = key;
    button.querySelector("strong").textContent = pane.querySelector("h3").textContent = item.Stage;
    if (item.Usage) {
      const price = button.querySelector(".trace-price");
      price.textContent = item.Usage.DurationMS + " мс";
      const amount = document.createElement("span");
      amount.textContent = item.Usage.Cost == null ? "Цена неизвестна" : traceRubles(item.Usage.Cost);
      price.append(amount);
      const info = document.createElement("p");
      info.textContent = item.Usage.InputTokens + " токенов на входе · " + item.Usage.OutputTokens + " на выходе · " + amount.textContent;
      pane.append(info);
    }
    const sample = pane.querySelector("details");
    sample.remove();
    const calls = (item.Requests || []).map((request, index) => {
      const call = sample.cloneNode(true);
      const attempt = item.Requests.length > 1 ? "Попытка " + (index + 1) + " · " : "";
      call.querySelector("summary").textContent = attempt + (traceJSON(request)?.model || "LLM");
      call.addEventListener("toggle", () => {
        if (call.open && call.childElementCount === 1) traceRenderPayload(call, {Request: request}, copyValues);
      });
      pane.append(call);
      return call;
    });
    root.querySelector(".trace-navigation ol").append(element);
    root.querySelector(".trace-main").append(pane);
    rows.push({element, pane, button, calls, models: calls});
    modelCount += calls.length;
    root.querySelector("[data-trace-model-count]").textContent = String(modelCount);
    applyFilter(mode);
  }

  applyFilter("main");
  renderDiagnoses();
  if (judge) loadJudge(judge, addJudgeStep);
}

for (const button of document.querySelectorAll("[data-journal]")) {
  button.addEventListener("click", () => {
    const dialog = document.getElementById(button.dataset.journal);
    prepareBarbieTrace(dialog.querySelector("[data-trace]"));
    dialog.showModal();
  });
}

async function loadJudge(box, addJudgeStep) {
  const doc = box.ownerDocument;
  const line = (text, passed) => {
    const p = doc.createElement("p");
    if (passed !== undefined) p.className = passed ? "judge-pass" : "judge-warning";
    p.textContent = text;
    box.append(p);
  };
  box.replaceChildren();
  const shown = new Set();
  const status = doc.createElement("p");
  status.textContent = "Ожидаем результат проверки…";
  box.append(status);
  for (let i = 0; i < 50 && box.isConnected; i++) {
    try {
      const response = await fetch("/bot/judge?trace=" + encodeURIComponent(box.dataset.judge), {cache: "no-store"});
      if (!response.ok) throw new Error();
      const items = await response.json();
      for (const item of items) {
        if (shown.has(item.Ordinal)) continue;
        shown.add(item.Ordinal);
        const detail = !item.Passed && item.Detail ? " — " + item.Detail : "";
        line(item.Stage + " · " + item.Verdict + detail, item.Passed);
        addJudgeStep(item);
      }
      if (items.length >= Number(box.dataset.count)) {
        box.closest(".trace-finding").toggleAttribute("data-recovered", items.every(item => item.Passed));
        status.remove();
        return;
      }
      box.append(status);
    } catch {
      status.remove();
      line("Результат недоступен. Обновите страницу.");
      return;
    }
    await new Promise(resolve => setTimeout(resolve, 3000));
  }
  status.remove();
  line("Проверка ещё не завершена или прервана. Обновите страницу.");
}

for (const button of document.querySelectorAll("[data-quality-trace], [data-sandbox-trace]")) {
  button.addEventListener("click", async () => {
    button.disabled = true;
    const cell = button.closest("td, article");
    cell.querySelector("[role=status]")?.remove();
    try {
      const sandbox = button.dataset.sandboxTrace;
      const path = sandbox ? "/sandbox?trace=" : "/quality?trace=";
      const response = await fetch(path + encodeURIComponent(sandbox || button.dataset.qualityTrace), {cache: "no-store"});
      if (!response.ok || response.redirected) throw new Error();
      const page = new DOMParser().parseFromString(await response.text(), "text/html");
      const dialog = document.importNode(page.querySelector("#preview-debug"), true);
      document.body.append(dialog);
      dialog.addEventListener("close", () => {
        dialog.remove();
        button.focus();
      }, {once: true});
      prepareBarbieTrace(dialog.querySelector("[data-trace]"));
      dialog.showModal();
    } catch {
      const status = document.createElement("p");
      status.setAttribute("role", "status");
      status.textContent = "Не удалось открыть Debug.";
      cell.append(status);
    } finally {
      button.disabled = false;
    }
  });
}
