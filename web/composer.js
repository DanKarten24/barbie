(() => {
  const workspace = document.querySelector(".dialog-workspace");
  const box = document.querySelector(".manual-composer");
  // Keep the undo action available across navigation in this tab. The editor
  // on the destination page never receives another conversation's contents.
  const other = document.createElement("aside");
  other.className = "undo-other";
  document.body.append(other);
  let bannerTimers = [];
  function restoreUndo() {
    bannerTimers.forEach(clearInterval);
    bannerTimers = [];
    other.replaceChildren();
    if (!workspace) return;
    let keys;
    try {keys = Object.keys(sessionStorage);} catch {return;}
    for (const key of keys) {
      if (!key.startsWith('["manual-v2",')) continue;
      let scope, data;
      try {scope = JSON.parse(key);data = JSON.parse(sessionStorage.getItem(key));} catch {continue;}
      const path = scope[2];
      if (scope[1] !== workspace.dataset.user || path === location.pathname ||
          !/^\/dialogs\/umnico\/\d+\/\d+$/.test(path) || !/^[a-f0-9]{32}$/.test(data?.ticket) ||
          !(data.until > Date.now())) continue;
      const row = document.createElement("div");
      const label = document.createElement("span");
      const cancel = document.createElement("button");
      cancel.textContent = "Отменить отправку";
      row.append(label,cancel); other.append(row);
      const tick = () => {
        const seconds = Math.ceil((data.until-Date.now())/1000);
        label.textContent = (data.name || "Чат") + " · " + seconds + " с";
        if (seconds <= 0) {clearInterval(timer);row.remove();}
      };
      const timer = setInterval(tick,200);
      bannerTimers.push(timer);
      tick();
      cancel.onclick = async () => {
        cancel.disabled = true;
        try {
          const result = await fetch(path+"/outbox?action=cancel&id="+data.ticket,{method:"POST",redirect:"error"});
          if (!result.ok || (await result.json()).Status !== "cancelled") throw new Error();
          data.until = 0;
          sessionStorage.setItem(key,JSON.stringify(data));
          clearInterval(timer); row.remove();
          location.assign(path);
        } catch {label.textContent="Проверьте отправку";cancel.disabled=false;}
      };
    }
  }
  window.addEventListener("pageshow",restoreUndo);
  restoreUndo();
  if (!box) return;
  const get = selector => box.querySelector(selector);
  const input = get("textarea"), send = get("#manual-send");
  const hint = get("#compose-status"), handle = get("#manual-resize");
  const attach = get("#attach"), fileInput = get("#compose-file"), chip = get(".compose-file");
  const emoji = get("#emoji-open"), picker = get("#emoji-picker");
  const path = box.dataset.chat;
  if (path !== location.pathname || !/^\/dialogs\/umnico\/\d+\/\d+$/.test(path)) {
    hint.textContent = "Проверьте адрес чата";
    return;
  }
  const key = JSON.stringify(["manual-v2",box.dataset.user,path]);
  const heightKey = "barbie_manual_height";
  const list = document.querySelector(".dialog-list");
  let height = 120, drag, file, preview, ticket = "", frozen = false;
  let interval, poll, request = 0, pageActive = true, undoing = false, deadline = 0;
  const head = () => list.dataset.head;
  let ai, syncAI = () => {}, activeAI, secondsLeft = 0;
  let progressButton, originalContent;
  function showProgress() {
    const target = frozen ? (ai?.sending && activeAI?.() || send) : null;
    if (progressButton !== target) {
      if (progressButton) {
        progressButton.replaceChildren(...originalContent);
        progressButton.removeAttribute("aria-busy");
        progressButton.removeAttribute("data-cancel");
        if (progressButton === send) send.setAttribute("aria-label","Отправить");
        progressButton.removeAttribute("title");
        if (progressButton === send) send.title = "Отправить";
      }
      progressButton = target;
      if (target) originalContent = [...target.childNodes];
    }
    send.hidden = frozen && target !== send;
    if (!target) return;
    const cancellable = secondsLeft > 0 && !undoing;
    const label = cancellable ? "Отменить отправку · " + secondsLeft + " с" : undoing ? "Отменяем…" : "Отправляем…";
    target.setAttribute("aria-busy","true");
    target.toggleAttribute("data-cancel",cancellable);
    target.disabled = !cancellable;
    if (target === send) {
      send.setAttribute("aria-label",label);
      send.title = label;
    }
    if (target.textContent !== label) target.textContent = label;
  }
  window.bindAIReply = root => {
    const {token, message} = root.dataset;
    const blocks = [...root.querySelectorAll("article.bot-example")];
    const actions = root.querySelector(".ai-actions");
    const submit = actions.querySelector(".ai-send");
    const edit = actions.querySelector(".ai-edit");
    const reject = actions.querySelector("[data-command=reject]");
    const save = submit.cloneNode(false);
    save.append(submit.querySelector("svg").cloneNode(true));
    save.title = "Сохранить правки";
    save.setAttribute("aria-label",save.title);
    actions.append(save);
    const editIcon = edit.querySelector("path");
    const pencil = editIcon.getAttribute("d");
    const original = blocks.map(el => el.querySelector("p").textContent);
    const text = original.join("\n\n");
    let editor;
    const current = () => ai?.token === token && ai.message === message;
    syncAI = () => {
      if (!root.isConnected) return;
      const match = current();
      const editing = match && ai.editing;
      const done = match && ai.accepted;
      const handoff = root.querySelector(".handoff-actions");
      root.hidden = !!done && !handoff;
      actions.hidden = !!done;
      const busy = frozen || done;
      for (const b of root.querySelectorAll("[data-command], .ai-actions button")) b.disabled = busy;
      if (handoff) for (const b of handoff.querySelectorAll("button")) b.disabled = frozen || !!editing;
      const revised = match && ai.text !== text;
      blocks.forEach((block,index) => {
        block.hidden = !!done || !!editing || (revised && index > 0);
        block.querySelector("p").textContent = revised && index === 0 ? ai.text : original[index];
      });
      submit.hidden = !!editing;
      const sending = frozen && match && ai.sending;
      edit.hidden = !!sending;
      save.hidden = !editing;
      if (reject) reject.hidden = !!(editing || sending);
      edit.lastChild.textContent = editing ? "Отмена" : "Редактировать";
      editIcon.setAttribute("d", editing ? "M9 5 3 11l6 6M3 11h11a6 6 0 0 1 6 6v2" : pencil);
      if (editing && !editor) {
        editor = root.ownerDocument.createElement("textarea");
        editor.className = "ai-editor";
        editor.maxLength = input.maxLength;
        editor.setAttribute("aria-label","Текст ответа AI");
        editor.value = ai.text;
        actions.before(editor);
        const resize = () => {
          editor.style.height = "auto";
          editor.style.height = (editor.scrollHeight + 2) + "px";
        };
        resize();
        editor.oninput = () => {
          resize();
          ai.text = editor.value;
          persist();syncAI();
        };
      }
      if (editor) editor.disabled = busy;
      const value = match ? ai.text : text;
      submit.disabled = save.disabled = busy || !value.trim() || value.length > input.maxLength;
    };
    function finishEdit(keep) {
      if (frozen || !current() || !ai.editing) return;
      if (!keep) ai.text = ai.before ?? text;
      delete ai.before;
      ai.editing = false;
      editor.remove();
      editor = null;
      syncAI(); persist(); edit.focus();
    }
    save.onclick = () => finishEdit(true);
    edit.onclick = () => {
      if (frozen) return;
      if (current() && ai.editing) return finishEdit(false);
      const before = current() ? ai.text : text;
      ai = {token,message,text:before,before,editing:true};
      syncAI(); persist(); editor.focus();
    };
    activeAI = () => current() && root.isConnected && !root.hidden ? submit : null;
    submit.onclick = () => {
      if (frozen && progressButton === submit) return cancelSend();
      if (frozen || submit.hidden || submit.disabled || !pageActive || location.pathname !== path) return;
      if (!token || !root.isConnected) {
        hint.textContent = "";
        refreshDraft();return;
      }
      if (!current()) ai = {token,message,text};
      queue(ai.text, message, token);
    };
    syncAI();
    showProgress();
  };
  function fit() {
    const min = file ? 152 : 104;
    const chat = box.closest(".chat");
    const available = chat.clientHeight - chat.firstElementChild.offsetHeight - 80;
    const max = Math.max(min, Math.min(innerHeight * .42, available));
    const actual = Math.round(Math.max(min,Math.min(max,height)));
    box.style.height = actual + "px";
    handle.setAttribute("aria-valuemin",min);
    handle.setAttribute("aria-valuemax",Math.round(max));
    handle.setAttribute("aria-valuenow",actual);
  }
  try {height = Number(localStorage.getItem(heightKey)) || height;} catch {}
  function saveHeight() {
    height = box.offsetHeight;
    try { localStorage.setItem(heightKey,height); } catch { hint.textContent = "Высота сохранена до перезагрузки"; }
  }
  handle.addEventListener("pointerdown", e => {
    if (e.button !== 0 || drag) return;
    handle.setPointerCapture(e.pointerId);
    drag = {y:e.clientY,h:box.offsetHeight};
  });
  handle.addEventListener("pointermove", e => {
    if (!drag) return;
    height = drag.h + drag.y - e.clientY;
    fit();
  });
  handle.addEventListener("lostpointercapture", () => {drag = null; saveHeight();});
  handle.addEventListener("keydown", e => {
    if (!["ArrowUp","ArrowDown"].includes(e.key)) return;
    e.preventDefault();
    height = box.offsetHeight + (e.key==="ArrowUp" ? 16 : -16);
    fit(); saveHeight();
  });
  new ResizeObserver(fit).observe(box.closest(".chat"));
  window.addEventListener("resize",fit);
  function closeEmoji() {
    picker.hidden = true;
    emoji.setAttribute("aria-expanded","false");
  }
  function controls() {
    syncAI();
    input.disabled = frozen;
    attach.disabled = emoji.disabled = chip.querySelector("button").disabled = frozen;
    send.disabled = frozen || (!file && !input.value.trim()) || input.value.length > input.maxLength;
    showProgress();
    if (frozen) closeEmoji();
  }
  function persist() {
    try {
      if (ticket || input.value || ai) sessionStorage.setItem(key,JSON.stringify({ticket, text:input.value, ai,
        until:ticket ? deadline : 0, name:document.querySelector(".chat-contact h2")?.textContent}));
      else sessionStorage.removeItem(key);
      return true;
    } catch {hint.textContent = "Не удалось сохранить черновик в этой вкладке";return false;}
  }
  function edited() {
    hint.textContent = "";
    persist(); controls();
  }
  input.addEventListener("input",edited);
  function showFile(next) {
    if (preview) URL.revokeObjectURL(preview);
    file = next;
    chip.hidden = !file;
    const img = chip.querySelector("img");
    img.hidden = !file?.type.startsWith("image/");
    if (!img.hidden) img.src = preview = URL.createObjectURL(file);
    else img.removeAttribute("src");
    chip.querySelector("span").textContent = file ? file.name + " · " + Math.ceil(file.size/1024) + " КБ" : "";
    fit(); controls();
  }
  function choose(files) {
    if (frozen || !files.length) return;
    if (files.length !== 1 || file) {hint.textContent = "Один файл на сообщение";return;}
    const f = files[0];
    if (!f.size || f.size > 10*1024*1024 || !/\.(jpe?g|png|gif|webp|pdf|txt|docx|xlsx)$/i.test(f.name)) {
      hint.textContent = "Фото, PDF, TXT, DOCX или XLSX до 10 МБ";return;
    }
    showFile(f); edited();
  }
  attach.onclick = () => fileInput.click();
  fileInput.onchange = () => {choose(fileInput.files);fileInput.value = "";};
  chip.querySelector("button").onclick = () => {showFile(null);edited();};
  input.addEventListener("paste",e => {
    if (e.clipboardData?.files.length) {e.preventDefault();choose(e.clipboardData.files);}
  });
  const chat = box.closest(".chat");
  chat.addEventListener("dragover",e => {
    if (e.dataTransfer.types.includes("Files")) {e.preventDefault();box.classList.add("dragging");}
  });
  chat.addEventListener("dragleave",e => { if (!chat.contains(e.relatedTarget)) box.classList.remove("dragging"); });
  chat.addEventListener("drop",e => {
    e.preventDefault();box.classList.remove("dragging");choose(e.dataTransfer.files);
  });
  emoji.onclick = async () => {
    if (!picker.hidden) {closeEmoji();return;}
    if (!picker.childElementCount) {
      emoji.disabled = true;
      try {
        if (!window.EmojiMart) await new Promise((ok,fail) => {
          const script = document.createElement("script");
          script.src = "/assets/emoji.js"; script.onload = ok; script.onerror = fail;
          document.head.append(script);
        });
        picker.append(new window.EmojiMart.Picker({...window.barbieEmoji, locale:"ru",theme:"light",set:"native",
          previewPosition:"none",skinTonePosition:"none",maxFrequentRows:2,perLine:8,
          onEmojiSelect: symbol => {
            if (frozen) return;
            input.setRangeText(symbol.native,input.selectionStart,input.selectionEnd,"end");
            edited();input.focus();
          }
        }));
      } catch {hint.textContent = "Не удалось загрузить эмодзи";return;}
      finally {emoji.disabled = frozen;}
    }
    if (!frozen) {picker.hidden = false;emoji.setAttribute("aria-expanded","true");}
  };
  document.addEventListener("pointerdown",e => {
    if (!e.composedPath().includes(picker) && !emoji.contains(e.target)) closeEmoji();
  });
  document.addEventListener("keydown",e => {if (e.key==="Escape") closeEmoji();});

  function clearTimers() {clearTimeout(poll);clearInterval(interval);}
  function schedule(ms) {
    clearTimeout(poll);
    poll = setTimeout(() => check("status"),ms);
  }
  function failureText(state) {
    return ({cancelled:"Отправка отменена",failed:state.Failure || "Проверьте подключение Umnico",
      changed:"",unknown:"Статус неизвестен. Проверьте Umnico перед повтором."})[state.Status];
  }
  function apply(state) {
    clearTimers();
    if (state.Status === "pending") {
      deadline = Date.now() + state.Remaining;
      persist();
      const until = performance.now() + state.Remaining;
      hint.textContent = "";
      const tick = () => {
        secondsLeft = Math.max(0, Math.ceil((until-performance.now())/1000));
        showProgress();
      };
      tick(); interval = setInterval(tick,150);
      schedule(state.Remaining+150);
      return;
    }
    secondsLeft = 0;
    if (state.Status === "sending") {undoing=false;showProgress();schedule(1000);return;}
    frozen = false; ticket = "";
    if (ai?.sending) {
      ai.sending = false;
      ai.accepted = state.Status === "accepted";
      ai.editing = false;
      if (state.Body) ai.text = state.Body;
      delete ai.before;
      hint.textContent = ai.accepted ? "" : failureText(state);
      controls();persist();requestListUpdate();
      return;
    }
    if (state.Status === "accepted") {
      input.value = "";showFile(null);
      hint.textContent = "";
      requestListUpdate();
    } else {
      input.value = state.Body || "";
      if (state.Media) {
        const bytes = Uint8Array.from(atob(state.Media), c=>c.charCodeAt(0));
        showFile(new File([bytes],state.Filename,{type:state.MIME}));
      }
      hint.textContent = failureText(state);
      input.focus();
    }
    controls();persist();
  }
  async function check(action, body) {
    if (!ticket || !pageActive || path !== location.pathname) return;
    const seq = ++request;
    const isPost = action !== "status";
    try {
      const response = await fetch(path+"/outbox?"+new URLSearchParams({action,id:ticket}),{
        method:isPost?"POST":"GET",body,cache:"no-store",redirect:"error"
      });
      if (seq!==request || !pageActive) return;
      if ([400,409,413,404].includes(response.status)) {
        const message = response.status===409 ? "" :
          response.status===404 ? "Сообщение не найдено. Проверьте переписку." : await response.text();
        if (seq!==request) return;
        frozen=false;ticket="";hint.textContent=message;
        if (ai?.sending) ai.sending=false;
        controls();persist();requestListUpdate();return;
      }
      if (!response.ok) throw new Error();
      const state = await response.json();
      if (seq!==request || state.ID!==ticket) return;
      if (undoing && state.Status==="pending" && state.Remaining>0) {void check("cancel");return;}
      apply(state);
    } catch {
      if (seq!==request || !pageActive) return;
      hint.textContent = undoing ? "Отмена не подтверждена. Проверяем…" : "Проверяем статус отправки…";
      schedule(1200);
    }
  }
  send.onclick = () => {
    if (frozen && progressButton === send) return cancelSend();
    if (frozen || send.disabled || !pageActive || location.pathname!==path) return;
    queue(input.value,head());
  };
  function queue(text, message, token) {
    if (token) ai.sending = true;
    ticket = crypto.randomUUID().replaceAll("-","");
    deadline = Date.now() + 10000;
    if (!persist()) {ticket="";if (token) ai.sending=false;return;}
    const body = new FormData();
    body.set("head",message);body.set("body",text);
    if (token) body.set("draft",token);
    else if (file) body.set("media",file);
    frozen=true; undoing=false; secondsLeft=0; controls();
    hint.textContent="";
    void check("send",body);
  }
  function cancelSend() {
    if (!ticket || !secondsLeft || undoing) return;
    clearTimers();undoing=true;showProgress();
    void check("cancel");
  }
  function restore() {
    pageActive=true;
    request++;clearTimers();closeEmoji();
    let data;
    try {data=JSON.parse(sessionStorage.getItem(key));} catch {}
    input.value=data?.text || "";
    ticket=data?.ticket || "";
    ai=data?.ai;
    frozen=!!ticket;secondsLeft=0;undoing=false;
    controls();fit();
    if (ticket) {hint.textContent="Проверяем отправку…";void check("status");}
  }
  window.addEventListener("pagehide",()=>{
    pageActive=false;request++;clearTimers();input.value="";input.disabled=true;
  });
  window.addEventListener("pageshow",event => {
    if (event.persisted) restore();
    else if (!frozen) {
      try {input.value = JSON.parse(sessionStorage.getItem(key))?.text || "";} catch {}
      controls();
    }
  });
  restore();
  window.dispatchEvent(new Event("composer-ready"));
})();
