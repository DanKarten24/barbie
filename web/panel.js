const profileZone = document.querySelector("#profile-timezone");
if (profileZone) {
  const form = profileZone.querySelector("form");
  const mode = form.elements.mode;
  const input = form.elements.timezone;
  const orgInput = document.querySelector("#organization-zone");
  const device = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  const cookie = "barbie_timezone=" + encodeURIComponent(device);
  const current = () => document.cookie.split(/;\s*/).includes(cookie);
  if (!current()) {
    document.cookie = cookie + "; Path=/; Max-Age=31536000; SameSite=Lax" +
      (location.protocol === "https:" ? "; Secure" : "");
    if (profileZone.dataset.mode === "auto" && current() && profileZone.dataset.viewer !== device) {
      location.reload();
    }
  }
  const options = document.querySelector("#timezone-options");
  const cities = {"Europe/Moscow":"Москва", "Asia/Tomsk":"Томск", "Asia/Novosibirsk":"Новосибирск",
    "Asia/Yekaterinburg":"Екатеринбург", "Asia/Krasnoyarsk":"Красноярск", "Asia/Omsk":"Омск",
    "Asia/Irkutsk":"Иркутск", "Asia/Vladivostok":"Владивосток", "Europe/Samara":"Самара",
    "Europe/Kaliningrad":"Калининград"};
  const zones = new Set([device, profileZone.dataset.organization, "UTC", ...Object.keys(cities),
    ...(Intl.supportedValuesOf?.("timeZone") || [])]);
  for (const zone of zones) {
    const option = document.createElement("option");
    option.value = zone;
    option.label = cities[zone] || zone.replaceAll("_", " ");
    options.append(option);
  }
  function preview(field, zone) {
    const box = field.form.querySelector(".timezone-preview");
    try {
      const time = new Intl.DateTimeFormat("ru-RU", {timeZone: zone, hour:"2-digit", minute:"2-digit"});
      box.querySelector("time").textContent = time.format(new Date());
      box.querySelector("span").textContent = cities[zone] || zone;
    } catch {
      box.querySelector("time").textContent = "";
      box.querySelector("span").textContent = "Выберите город из списка";
    }
  }
  function refreshZone() {
    const manual = mode.value === "manual";
    input.disabled = !manual;
    input.required = manual;
    input.parentElement.hidden = !manual;
    preview(input, manual ? input.value : mode.value === "auto" ? device : profileZone.dataset.organization);
    if (orgInput) preview(orgInput, orgInput.value);
  }
  form.addEventListener("input", refreshZone);
  orgInput?.addEventListener("input", refreshZone);
  refreshZone();
  document.querySelector(".profile").addEventListener("click", () => {
    form.reset();
    refreshZone();
    profileZone.showModal();
  });
  profileZone.querySelector("[data-profile-close]").addEventListener("click", () => profileZone.close());
  form.addEventListener("submit", async event => {
    event.preventDefault();
    const error = form.querySelector("[role=alert]");
    error.hidden = true;
    try {
      const response = await fetch(form.action, {method:"POST", headers:{Accept:"application/json"},
        body:new URLSearchParams(new FormData(form))});
      if (response.status !== 204) throw new Error();
      location.reload();
    } catch {
      error.textContent = "Не удалось сохранить часовой пояс. Проверьте выбор и повторите попытку.";
      error.hidden = false;
    }
  });
}

const toggle = document.querySelector(".toggle");

toggle.addEventListener("click", () => {
  const collapsed = document.body.classList.toggle("collapsed");
  const label = collapsed ? "Развернуть меню" : "Свернуть меню";
  toggle.setAttribute("aria-expanded", String(!collapsed));
  toggle.setAttribute("aria-label", label);
  toggle.title = label;
});

function watchAvatars(container) {
  container.querySelectorAll(".dialog-avatar-image").forEach(image => {
    image.addEventListener("error", () => { image.hidden = true; });
    image.addEventListener("load", () => { image.hidden = false; });
    if (image.currentSrc && image.complete && !image.naturalWidth) image.hidden = true;
  });
}
watchAvatars(document);

const historyPane = document.querySelector(".chat-messages");
const draftDock = document.querySelector("#chat-draft");
let followChat = true;
function nearChatEnd() {
  return historyPane.scrollHeight - historyPane.scrollTop - historyPane.clientHeight < 40;
}
if (historyPane) {
  historyPane.scrollTop = historyPane.scrollHeight;
  historyPane.addEventListener("scroll", () => { followChat = nearChatEnd(); }, {passive:true});
  const followResize = new ResizeObserver(() => {
    if (followChat) historyPane.scrollTop = historyPane.scrollHeight;
  });
  followResize.observe(historyPane);
  followResize.observe(draftDock);
}

async function readPage(params) {
  const response = await fetch(location.pathname + "?" + new URLSearchParams(params), {cache: "no-store"});
  if (!response.ok || response.redirected) throw new Error("history unavailable");
  return response.json();
}

const streams = [{local: true, cursor: "", done: false}];
const messages = new Map();
const messageAliases = new Map();
const historyIdentities = new Map();
let discovered = false;
let visible = 20;
let busy = false;
let refreshing = false;
let historyRetryQueued = false;
let latestLocal = "";
let failed = false;
const older = historyPane?.querySelector(".older");
const historyList = document.querySelector(".chat-history");
advanceLatestLocal([...historyList?.querySelectorAll("[data-local]") || []].map(el => ({Local: el.dataset.local})));

let replayThrough = "";
if (historyList?.hasAttribute("data-replay")) {
  historyList.addEventListener("click", event => {
    const button = event.target.closest(".dialog-replay");
    if (!button) return;
    replayThrough = button.value;
    historyList.querySelector(".replay-selected")?.classList.remove("replay-selected");
    button.closest("article").classList.add("replay-selected");
    void fetchDraft(replayThrough, true);
  });
}

function remember(rows) {
  let changed = false;
  for (const row of rows || []) {
    const sourceKey = JSON.stringify([row.Channel, row.ID]);
    // Umnico can repeat the same lead message through multiple linked sources.
    // Require the provider ID and matching message facts before joining different channels.
    const identity = JSON.stringify([row.ID, sortTimestamp(row.Timestamp), !!row.Outgoing,
      row.Text, !!row.HasAttachments]);
    const matchingKey = historyIdentities.get(identity);
    const matching = messages.get(matchingKey);
    const alias = messageAliases.get(sourceKey);
    let id = alias ?? sourceKey;
    if (alias) {
      const known = messages.get(alias);
      if (row.Local && known?.Local && known.Channel !== row.Channel) id = sourceKey;
    } else if (matching && !(row.Local && matching.Local && matching.Channel !== row.Channel)) {
      id = matchingKey;
    }
    messageAliases.set(sourceKey, id);
    if (!matchingKey) historyIdentities.set(identity, id);
    const previous = messages.get(id);
    // Remote history can supply a fresh link for an older local message.
    if (previous && row.Files?.length && (!row.Local || !previous.Files?.length)) {
      previous.Files = row.Files;
      previous.HasAttachments = true;
      changed = true;
    }
    if (row.HasAttachments && !row.Files?.length && previous?.Files?.length) row.Files = previous.Files;
    if (!previous || (row.Local && (!previous.Local || row.Text !== previous.Text ||
      row.Timestamp !== previous.Timestamp || row.Sender !== previous.Sender ||
      row.Outgoing !== previous.Outgoing || row.HasAttachments !== previous.HasAttachments))) {
      messages.set(id, row);
      changed = true;
    }
  }
  return changed;
}

function sortTimestamp(value) {
  return value.replace(/(?:\.(\d+))?Z$/, (_, fraction = "") => "." + fraction.padEnd(9, "0") + "Z");
}

function ordered() {
  return [...messages.entries()].sort((a, b) =>
    sortTimestamp(a[1].Timestamp).localeCompare(sortTimestamp(b[1].Timestamp)) ||
    (a[1].Local && b[1].Local ? a[1].Local.length - b[1].Local.length ||
      a[1].Local.localeCompare(b[1].Local) : Number(Boolean(b[1].Local)) - Number(Boolean(a[1].Local))) ||
    a[0].localeCompare(b[0]));
}

function chatFiles(files) {
  const box = document.createElement("div");
  box.className = "chat-files";
  if (!files?.length) {
    box.classList.add("chat-attachment");
    box.textContent = "Вложение в Umnico";
  }
  for (const file of files || []) {
    const item = document.createElement("div");
    item.className = "chat-file";
    const source = "?file=" + encodeURIComponent(file.Ticket);
    if (file.Photo) {
      const open = document.createElement("button");
      open.type = "button";
      open.className = "photo-open";
      open.setAttribute("aria-label","Увеличить фото");
      const image = document.createElement("img");
      image.alt = "Фото";
      image.loading = "lazy";
      image.src = source;
      open.append(image);
      item.append(open);
    }
    const link = document.createElement("a");
    link.href = source + "&download=1";
    link.download = "";
    link.textContent = "↓ Скачать · " + file.Name;
    item.append(link);
    box.append(item);
  }
  return box;
}

const photoViewer = document.querySelector("#photo-viewer");
if (photoViewer) {
  const image = photoViewer.querySelector("img");
  const save = photoViewer.querySelector("a");
  historyList.addEventListener("click", event => {
    const button = event.target.closest(".photo-open");
    if (!button) return;
    image.src = button.querySelector("img").src;
    save.href = button.parentElement.querySelector("a").href;
    photoViewer.showModal();
  });
  historyList.addEventListener("error", event => {
    if (event.target.matches?.(".photo-open img")) {
      event.target.parentElement.replaceWith("Фото недоступно");
    }
  },true);
  photoViewer.addEventListener("click", event => {
    if (event.target === photoViewer || event.target.closest("button")) photoViewer.close();
  });
  photoViewer.addEventListener("close", () => image.removeAttribute("src"));
}

async function advance(stream) {
  const page = await readPage(stream.local
    ? {history: "local", before: stream.cursor}
    : {history: "remote", source: stream.source, cursor: stream.cursor});
  remember(page.Messages);
  if (stream.local && !latestLocal) advanceLatestLocal(page.Messages);
  stream.cursor = page.Next;
  stream.done = !page.Next;
  if (page.Messages?.length) {
    stream.oldest = page.Messages.reduce((oldest, row) => {
      const current = sortTimestamp(row.Timestamp);
      return current < oldest ? current : oldest;
    }, sortTimestamp(page.Messages[0].Timestamp));
  }
}

function drawHistory() {
  const atBottom = nearChatEnd();
  const anchor = [...historyList.querySelectorAll("article")].find(el =>
    el.getBoundingClientRect().bottom > historyPane.getBoundingClientRect().top);
  const top = anchor?.getBoundingClientRect().top;
  const fragment = document.createDocumentFragment();
  let day = "";
  let replacement;
  for (const [id, row] of ordered().slice(-visible)) {
    const date = row.LocalDay;
    if (date !== day) {
      const label = document.createElement("div");
      label.className = "chat-day";
      label.textContent = day = date;
      fragment.append(label);
    }
    const bubble = document.createElement("article");
    bubble.className = "chat-bubble" + (row.Outgoing ? " outgoing" : "");
    bubble.dataset.id = id;
    if (row.Local) bubble.dataset.local = row.Local;
    bubble.setAttribute("aria-label", row.Outgoing ? "Исходящее" : "Входящее");
    if (anchor?.dataset.id === id) replacement = bubble;
    if (row.Sender) {
      const sender = document.createElement("small");
      sender.textContent = row.Sender;
      bubble.append(sender);
    }
    const body = document.createElement("p");
    body.textContent = row.Text;
    bubble.append(body);
    if (row.HasAttachments) {
      bubble.append(chatFiles(row.Files));
    }
    const time = document.createElement("time");
    time.dateTime = row.Timestamp;
    time.title = row.TimeHint || "";
    time.textContent = row.Time;
    bubble.append(time);
    if (historyList.hasAttribute("data-replay") && !row.Outgoing && row.Local && row.Text.trim()) {
      const button = document.createElement("button");
      button.type = "button";
      button.className = "dialog-replay";
      button.value = row.Local;
      button.title = "Проверить ответ бота до этого сообщения";
      button.setAttribute("aria-label", button.title);
      const icon = document.createElement("span");
      icon.setAttribute("aria-hidden", "true");
      icon.textContent = "▷";
      button.append(icon);
      bubble.append(button);
      bubble.classList.toggle("replay-selected", row.Local === replayThrough);
    }
    fragment.append(bubble);
  }
  if (messages.size) historyList.replaceChildren(fragment);
  older.hidden = !failed && messages.size <= visible && streams.every(s => s.done);
  older.textContent = failed ? "История загружена частично. Повторить" : "Показать предыдущие сообщения";
  if (replacement && !atBottom) historyPane.scrollTop += replacement.getBoundingClientRect().top - top;
  else historyPane.scrollTop = historyPane.scrollHeight;
  syncQueueAction();
}

async function advanceHistoryRound(pending, unavailable) {
  const results = await Promise.allSettled(pending.map(advance));
  for (const [index, result] of results.entries()) {
    const stream = pending[index];
    stream.failed = result.status === "rejected";
    if (stream.failed) unavailable.add(stream);
  }
}

async function loadHistory(more) {
  if (busy) return;
  if (refreshing) {
    if (more) historyRetryQueued = true;
    return;
  }
  busy = true;
  older.disabled = true;
  if (more) older.textContent = "Загружаем историю…";
  if (more && !failed) visible += 20;
  failed = false;
  try {
    if (!discovered) {
      try {
        const page = await readPage({history:"remote"});
        for (const source of new Set(page.Sources || [])) streams.push({source, cursor:"", done:false});
        discovered = true;
      } catch { failed = true; }
    }
    // Continue healthy streams even when another source failed in this load.
    const unavailable = new Set();
    for (let round = 0; round < 8; round++) {
      const boundary = ordered().at(-visible);
      const pending = streams.filter(s => !s.done && !unavailable.has(s) &&
        (s.failed || s.oldest === undefined || !boundary || s.oldest >= sortTimestamp(boundary[1].Timestamp)));
      if (!pending.length) break;
      await advanceHistoryRound(pending, unavailable);
    }
    failed ||= streams.some(s => s.failed);
    drawHistory();
  } finally {
    older.disabled = false;
    busy = false;
  }
}

if (historyPane) {
  // Draft generation can import older messages without advancing the tail.
  draftDock.addEventListener("draftloaded", async () => {
    try {
      const current = await readPage({history:"local"});
      if (remember(current.Messages)) drawHistory();
      if (current.Next && streams[0].done) {
        streams[0].cursor = current.Next;
        streams[0].done = false;
        older.hidden = false;
      }
    } catch { failed = true; older.hidden = false; }
  });
  older.onclick = () => loadHistory(true);
  loadHistory(false);
}

function advanceLatestLocal(rows) {
  for (const row of rows || []) {
    if (row.Local && BigInt(row.Local) > BigInt(latestLocal)) latestLocal = row.Local;
  }
}

const chatMode = document.querySelector("#chat-mode");
chatMode?.addEventListener("change", () => chatMode.form.requestSubmit());
const copyNotice = document.querySelector(".copy-notice");
let copyTimer;
async function copyPhone(event) {
  const button = event.currentTarget;
  try {
    await navigator.clipboard.writeText(button.dataset.phone);
    copyNotice.textContent = "Скопировано";
  } catch {
    const range = document.createRange();
    range.selectNodeContents(button);
    const selection = window.getSelection();
    selection.removeAllRanges();
    selection.addRange(range);
    copyNotice.textContent = "Скопируйте номер вручную";
  }
  clearTimeout(copyTimer);
  copyNotice.classList.add("visible");
  copyTimer = setTimeout(() => copyNotice.classList.remove("visible"), 1600);
}
document.querySelectorAll(".copy-phone").forEach(button => button.addEventListener("click", copyPhone));

function displayChatPhone(phone, source) {
  function control() {
    const button = document.createElement("button");
    button.type = "button";
    button.className = "copy-phone";
    button.dataset.phone = button.textContent = phone;
    button.title = "Скопировать номер";
    button.setAttribute("aria-label", "Скопировать номер " + phone);
    button.addEventListener("click", copyPhone);
    return button;
  }
  document.querySelector("#header-phone").replaceChildren(" · ", control());
  document.querySelector("#card-phone").replaceChildren(control());
  document.querySelector("#phone-source").textContent = "Телефон · " + source;
}

const phoneAdd = document.querySelector(".phone-add");
if (phoneAdd) {
  const empty = phoneAdd.querySelector(".phone-empty");
  const add = phoneAdd.querySelector("#add-phone");
  const form = phoneAdd.querySelector("form");
  const error = form.querySelector("[role=alert]");
  const input = form.elements.phone;
  const cancel = form.querySelector(".phone-cancel");
  const save = form.querySelector("[type=submit]");
  add.addEventListener("click", () => {
    empty.hidden = true;
    form.hidden = false;
    input.focus();
  });
  cancel.addEventListener("click", () => {
    form.reset();
    error.textContent = "";
    form.hidden = true;
    empty.hidden = false;
    add.focus();
  });
  input.addEventListener("keydown", event => {
    if (event.key === "Escape") cancel.click();
  });
  form.addEventListener("submit", async event => {
    event.preventDefault();
    if (save.disabled) return;
    save.disabled = cancel.disabled = input.readOnly = true;
    error.textContent = "";
    try {
      const response = await fetch(form.action, {method:"POST", redirect:"error", body:new URLSearchParams({phone:input.value})});
      if (response.status === 400) {
        error.textContent = "Проверьте номер и код страны";
        return;
      }
      if (response.status === 409) {
        error.textContent = "Номер или чат изменился. Обновите страницу.";
        return;
      }
      if (!response.ok) throw new Error();
      const phone = await response.text();
      if (!/^\+[1-9]\d{9,14}$/.test(phone)) throw new Error();
      if (phoneAdd.isConnected) displayChatPhone(phone, "Вручную");
    } catch {
      error.textContent = "Не удалось сохранить. Попробуйте ещё раз.";
    } finally {
      save.disabled = cancel.disabled = input.readOnly = false;
    }
  });
}

const searchBox = document.querySelector("#dialog-search");
const searchStatus = document.querySelector("#search-status");
let searchTimer, searchPending = false, displayedSearch = "";
searchBox?.addEventListener("input", () => {
  clearTimeout(searchTimer);
  searchStatus.textContent = "Поиск…";
  searchTimer = setTimeout(() => {
    searchPending = true;
    refreshDialogs();
  }, 300);
});

const dialogList = document.querySelector(".dialog-list");
let dialogListMarkup = dialogList?.innerHTML;
const queueTabs = document.querySelectorAll(".queue-tabs button");
const resolveChat = document.querySelector("#resolve-chat");
const queueError = document.querySelector(".queue-error");
let queueFilter = dialogList?.dataset.filter || "";
let reading = "", resolving = "";

function requestListUpdate() {
  searchPending = true;
  void refreshDialogs();
}

for (const tab of queueTabs) tab.addEventListener("click", () => {
  queueFilter = tab.dataset.queue;
  requestListUpdate();
});

function applyQueue(next) {
  const data = next.dataset;
  const before = draftRevision(dialogList.dataset);
  Object.assign(dialogList.dataset, data);
  if (before !== draftRevision(data)) {
    refreshDraft();
    void refreshRequestSummary();
  }
  for (const tab of queueTabs) {
    tab.setAttribute("aria-pressed", String(tab.dataset.queue === data.filter));
    const counter = tab.querySelector("b");
    if (counter) {
      counter.textContent = data[tab.dataset.queue];
      counter.hidden = counter.textContent === "0";
    }
  }
  if (queueTabs.length) {
    const url = new URL(location.href);
    if (data.filter) url.searchParams.set("queue", data.filter);
    else url.searchParams.delete("queue");
    if (url.href !== location.href) history.replaceState(history.state, "", url);
    const back = document.querySelector(".chat-back");
    if (back) back.href = data.filter ? "/?queue=" + data.filter : "/";
  }
  if (resolveChat) {
    const active = ["queued","running"].includes(data.draft);
    resolveChat.parentElement.hidden = data.pending !== "true" && !active;
    resolveChat.parentElement.querySelector("span").textContent = active ? "В работе у бота" : "Ждёт ответа";
  }
}

function visibleIncoming(id, pane, list) {
  if (!id || document.hidden) return false;
  const bubble = list.querySelector('article[data-local="' + id + '"]:not(.outgoing)');
  if (!bubble) return false;
  const box = bubble.getBoundingClientRect();
  const view = pane.getBoundingClientRect();
  return box.bottom > view.top && box.top < view.bottom && view.height > 0;
}

function syncQueueAction() {
  if (!resolveChat) return;
  const data = dialogList.dataset;
  const seen = visibleIncoming(data.head, historyPane, historyList);
  resolveChat.disabled = !!resolving || !seen;
  if (seen && data.new === "true" && reading !== data.head && !resolving) {
    reading = data.head;
    void acknowledgeChat("read", data.head);
  }
}

async function acknowledgeChat(action, message) {
  try {
    const response = await fetch(location.pathname + "/queue", {
      method:"POST", body:new URLSearchParams({action, message}), keepalive:true
    });
    if (response.status !== 204 || response.redirected) throw new Error();
    const changed = response.headers.get("X-Chat-Changed");
    queueError.textContent = changed && action === "resolve" ? "Чат обновился. Проверьте последнее сообщение." : "";
    if (dialogList.dataset.head === message && !changed) {
      dialogList.dataset.new = "false";
      if (action === "resolve") resolveChat.parentElement.hidden = true;
    }
    requestListUpdate();
  } catch {
    queueError.textContent = action === "resolve" ? "Не удалось закрыть вопрос. Попробуйте ещё раз." : "Не удалось отметить чат прочитанным.";
    if (action === "read") reading = "";
  } finally {
    if (action === "resolve") {
      resolving = "";
      syncQueueAction();
    }
  }
}
if (resolveChat) {
  resolveChat.addEventListener("click", () => {
    resolving = dialogList.dataset.head;
    resolveChat.disabled = true;
    void acknowledgeChat("resolve", resolving);
  });
  historyPane.addEventListener("scroll", syncQueueAction, {passive:true});
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) requestListUpdate();
  });
  syncQueueAction();
}

function selectedDialogOffset(list) {
  const selected = list.querySelector('.dialog-link[aria-current="page"]');
  if (!selected || !list.clientHeight) return null;
  return selected.getBoundingClientRect().top - list.getBoundingClientRect().top - list.clientTop;
}

function positionSelectedDialog(list, align) {
  const offset = selectedDialogOffset(list);
  if (offset === null) return;
  const target = list.scrollTop + offset;
  const tail = parseFloat(list.style.getPropertyValue("--dialog-tail")) || 0;
  const needed = Math.max(0, Math.ceil(target + list.clientHeight - (list.scrollHeight - tail)));
  list.style.setProperty("--dialog-tail", needed + "px");
  if (align) list.scrollTop = target;
}

if (dialogList) {
  positionSelectedDialog(dialogList, true);
  function selectDialog(link) {
    dialogList.querySelector('.dialog-link[aria-current="page"]')?.removeAttribute("aria-current");
    link?.setAttribute("aria-current", "page");
    positionSelectedDialog(dialogList, true);
  }
  dialogList.addEventListener("click", event => {
    const link = event.target.closest(".dialog-link");
    if (!link || event.defaultPrevented || event.button !== 0 || event.ctrlKey ||
        event.metaKey || event.shiftKey || event.altKey || link.target) return;
    selectDialog(link);
  });
  window.addEventListener("pageshow", event => {
    if (event.persisted) {
      const links = dialogList.querySelectorAll(".dialog-link");
      selectDialog(Array.from(links).find(link => link.pathname === location.pathname));
    }
  });
  new ResizeObserver(() => {
    const offset = selectedDialogOffset(dialogList);
    positionSelectedDialog(dialogList, offset !== null && Math.abs(offset) < 2);
  }).observe(dialogList);
}
dialogList?.addEventListener("click", event => {
  const button = event.target.closest(".load-older-dialogs");
  if (button) refreshDialogs(button);
});

async function refreshDialogs(button) {
  if (document.hidden || (!button && busy && !searchPending) || refreshing) return;
  const query = searchBox?.value.trim() || "";
  const filter = queueFilter;
  const changedQuery = displayedSearch !== query || filter !== dialogList.dataset.filter;
  searchPending = false;
  if (button) button.disabled = true;
  refreshing = true;
  try {
    const params = new URLSearchParams({list: ""});
    if (filter) params.set("queue", filter);
    if (!changedQuery && dialogList.dataset.through !== "0") params.set("through", dialogList.dataset.through);
    if (button && !changedQuery) params.set("older", "");
    const headers = query ? {"X-Dialog-Search": encodeURIComponent(query)} : {};
    const response = await fetch(location.pathname + "?" + params, {cache:"no-store", headers});
    if (!response.ok || response.redirected) throw new Error("list unavailable");
    const mode = response.headers.get("X-Dialog-Mode");
    if (mode && chatMode && mode !== chatMode.dataset.state) {
      location.reload();
      return;
    }
    const template = document.createElement("template");
    template.innerHTML = await response.text();
    if (query !== (searchBox?.value.trim() || "") || filter !== queueFilter) return;
    if (searchStatus) searchStatus.textContent = "";
    displayedSearch = query;
    const list = dialogList;
    const next = template.content.querySelector(".dialog-list");
    if (next) applyQueue(next);
    if (next && (changedQuery || dialogListMarkup !== next.innerHTML)) {
      dialogListMarkup = next.innerHTML;
      const scroll = list.scrollTop;
      const offset = selectedDialogOffset(list);
      const aligned = offset !== null && Math.abs(offset) < 2;
      list.replaceChildren(...next.childNodes);
      watchAvatars(list);
      positionSelectedDialog(list, !changedQuery && aligned);
      if (changedQuery) list.style.removeProperty("--dialog-tail");
      if (changedQuery || !aligned) list.scrollTop = changedQuery ? 0 : scroll;
    }
    if (!button && historyPane && latestLocal) {
      for (let batch = 0; batch < 4; batch++) {
        const recent = await readPage({history:"local", after:latestLocal});
        const count = messages.size;
        const changed = remember(recent.Messages);
        advanceLatestLocal(recent.Messages);
        if (changed) {
          if (visible > 20 || historyPane.scrollTop + historyPane.clientHeight < historyPane.scrollHeight - 40)
            visible += messages.size - count;
          drawHistory();
        }
        if (!recent.Next) break;
      }
    }
    syncQueueAction();
  } catch {
    if (searchStatus) searchStatus.textContent = "Не удалось обновить чаты. Повторяем…";
  }
  finally {
    if (button) button.disabled = false;
    refreshing = false;
    if (searchPending) void refreshDialogs();
    if (historyRetryQueued) {
      historyRetryQueued = false;
      void loadHistory(true);
    }
  }
}
if (dialogList) setInterval(refreshDialogs, 10000);

function draftRevision(data) {
  return [data.head, data.draft, data.token, data.canDraft].join("/");
}

function draftCountdown(seconds) {
  const units = seconds % 10, tens = seconds % 100;
  const word = tens >= 11 && tens <= 14 ? "секунд" : units === 1 ? "секунду" : units >= 2 && units <= 4 ? "секунды" : "секунд";
  return seconds > 0 ? "Бот начнёт обработку через " + seconds + " " + word + "." : "В очереди на обработку";
}


let draftTimer, warningTimer, draftRequest;
function refreshDraft() {
  if (draftDock && !replayThrough) void fetchDraft("");
}

function returnToLive() {
  replayThrough = "";
  historyList.querySelector(".replay-selected")?.classList.remove("replay-selected");
  void fetchDraft("", true);
}

function mountDraft(root, forceScroll) {
  const follow = forceScroll || nearChatEnd();
  draftDock.replaceChildren(root);
  if (root.matches(".live-draft")) wireDraft(root);
  root.querySelector("[data-return]")?.addEventListener("click", returnToLive);
  root.querySelector("[data-repeat]")?.addEventListener("click", () => fetchDraft(replayThrough, true));
  root.querySelector("[data-debug]")?.addEventListener("click", event => {
    const button = event.currentTarget;
    const dialog = root.querySelector("[data-debug-content]").content.firstElementChild.cloneNode(true);
    document.body.append(dialog);
    dialog.addEventListener("close", () => {
      dialog.remove();
      if (button.isConnected) button.focus({preventScroll:true});
    }, {once:true});
    prepareBarbieTrace(dialog.querySelector("[data-trace]"));
    dialog.showModal();
  });
  followChat = follow;
  if (follow) historyPane.scrollTop = historyPane.scrollHeight;
}

async function fetchDraft(through, forceScroll = false) {
  draftRequest?.abort();
  const controller = draftRequest = new AbortController();
  clearInterval(draftTimer);
  clearTimeout(warningTimer);
  const params = new URLSearchParams({preview:"1"});
  if (through) params.set("through",through);
  const loading = document.createElement("section");
  loading.className = "draft-loading";
  loading.innerHTML = '<span class="draft-spinner" aria-hidden="true"></span>' +
    (through ? 'Проверяем ответ по истории… <button class="draft-return" data-return>К текущему ответу</button>' : 'Загружаем ответ…');
  // Drop stale actions immediately. Avoid flashing a loader for fast reads.
  const follow = forceScroll || nearChatEnd();
  draftDock.replaceChildren();
  if (follow) historyPane.scrollTop = historyPane.scrollHeight;
  const delay = setTimeout(() => mountDraft(loading, forceScroll), 350);
  try {
    const response = await fetch(location.pathname + "?" + params, {
      signal:controller.signal, cache:"no-store", redirect:"error"
    });
    if (!response.ok) throw new Error();
    const template = document.createElement("template");
    template.innerHTML = await response.text();
    if (controller.signal.aborted) return;
    const root = template.content.querySelector(through ? ".replay-result" : ".live-draft");
    if (!root) throw new Error();
    mountDraft(root, forceScroll && !loading.isConnected);
    draftDock.dispatchEvent(new Event("draftloaded"));
  } catch {
    if (controller.signal.aborted) return;
    const error = document.createElement("section");
    error.className = "draft-loading";
    error.innerHTML = 'Не удалось загрузить ответ. <button class="draft-return" data-repeat>Повторить</button>' +
      (through ? ' <button class="draft-return" data-return>К текущему ответу</button>' : '');
    mountDraft(error, false);
  } finally {
    clearTimeout(delay);
  }
}

function wireDraft(root) {
  if (root.hidden) return;
  const feedback = root.querySelector(".draft-feedback");
  const warning = root.querySelector(".draft-warn[hidden]");
  if (warning) warningTimer = setTimeout(() => {warning.hidden = false;}, Number(warning.dataset.after)*1000);
  const timer = root.querySelector("[data-seconds]");
  if (timer) {
    const due = Date.now() + Number(timer.dataset.seconds)*1000;
    const update = () => {
      const remaining = Math.max(0, Math.ceil((due-Date.now())/1000));
      timer.textContent = draftCountdown(remaining);
      if (!remaining) {
        clearInterval(draftTimer);
        root.querySelector("[data-command=start]").hidden = true;
        requestListUpdate();
      }
    };
    draftTimer = setInterval(update, 500);
    update();
  }
  for (const button of root.querySelectorAll("[data-command]")) {
    button.addEventListener("click", async () => {
      const buttons = root.querySelectorAll("button:enabled");
      for (const el of buttons) el.disabled = true;
      try {
        const response = await fetch(location.pathname + "/draft", {method:"POST",
          body:new URLSearchParams({action:button.dataset.command,message:root.dataset.message,token:root.dataset.token})});
        if (response.status !== 204 || response.redirected) throw new Error();
        if (root.isConnected) refreshDraft();
        requestListUpdate();
      } catch {
        feedback.textContent = "Не удалось выполнить действие. Повторите ещё раз.";
        for (const el of buttons) el.disabled = false;
      }
    });
  }
  if (root.querySelector(".ai-actions")) {
    if (window.bindAIReply) window.bindAIReply(root);
    else window.addEventListener("composer-ready", () => window.bindAIReply(root), {once:true});
  }
}

if (draftDock) {
  refreshDraft();
  window.addEventListener("pageshow", event => {
    if (event.persisted) refreshDraft();
  });
  setInterval(() => {
    if (!document.hidden && ["queued","running"].includes(dialogList.dataset.draft)) void refreshDialogs();
  }, 3000);
}

function showChatName(name) {
  const title = document.querySelector(".chat-contact h2");
  if (!title || name === undefined) return;
  const display = name || title.dataset.original;
  if (!display) return;
  const initials = display.trim().split(/\s+/).slice(0, 2).map(word => Array.from(word)[0]).join("").toUpperCase();
  const selected = '.dialog-link[aria-current="page"]';
  for (const el of document.querySelectorAll('.chat-contact h2, .client-name strong, #visit-title, ' + selected + ' .dialog-name')) {
    el.textContent = display;
  }
  for (const el of document.querySelectorAll('.chat-header .avatar-letters, .client-name .avatar-letters, ' + selected + ' .avatar-letters')) {
    el.textContent = initials;
  }
}

const requestSummary = document.querySelector("#client-request");
let summaryVersion = 0;
async function refreshRequestSummary() {
  if (!requestSummary) return;
  const version = ++summaryVersion;
  try {
    const response = await fetch(location.pathname + "?summary=1", {redirect:"error", cache:"no-store"});
    if (!response.ok) throw new Error();
    const html = await response.text();
    if (version !== summaryVersion) return;
    requestSummary.innerHTML = html;
    requestSummary.hidden = !requestSummary.childElementCount;
  } catch {
    if (version === summaryVersion) requestSummary.hidden = true;
  }
}
void refreshRequestSummary();

const visits = document.querySelector("#client-visits");
if (visits) {
  const body = visits.querySelector(".visit-body");
  const modal = document.querySelector("#visit-modal");
  const popup = modal.querySelector(".visit-body");
  let pending = false;
  let loaded = false;

  async function loadVisits() {
    if (pending || loaded) return;
    pending = true;
    const identity = document.querySelector("#client-identity");
    const status = identity.querySelector(".identity");
    status.className = "identity";
    status.removeAttribute("title");
    status.textContent = "YCLIENTS …";
    for (const box of [body, popup]) box.textContent = "Загружаем записи и визиты…";
    try {
      const response = await fetch(location.pathname + "?profile=1", {redirect:"error", cache:"no-store"});
      if (!response.ok) throw new Error();
      const html = await response.text();
      popup.innerHTML = html;
      const badge = popup.querySelector(".identity");
      if (!badge) throw new Error();
      showChatName(badge.dataset.chatName);
      const phone = badge.querySelector("template")?.content.querySelector(".copy-phone");
      if (phone) displayChatPhone(phone.dataset.phone, badge.dataset.source);
      body.innerHTML = html;
      identity.replaceChildren(body.querySelector(".identity"));
      loaded = true;
    } catch {
      identity.replaceChildren(document.querySelector("#identity-failure").content.cloneNode(true));
      for (const box of [body, popup]) {
        box.textContent = "Не удалось загрузить записи и визиты. ";
        const retry = document.createElement("button");
        retry.type = "button";
        retry.className = "visit-retry";
        retry.textContent = "Повторить";
        box.append(retry);
      }
    } finally {
      pending = false;
    }
  }

  for (const box of [body, popup]) {
    box.addEventListener("click", event => {
      if (!event.target.closest(".visit-retry")) return;
      loaded = false;
      void loadVisits();
    });
  }
  // The chat header needs the verified name even when the sidebar is collapsed.
  void loadVisits();

  document.querySelector("#visit-open").addEventListener("click", () => {
    modal.showModal();
    void loadVisits();
  });
}
