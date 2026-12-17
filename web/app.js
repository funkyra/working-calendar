"use strict";

const $ = (id) => document.getElementById(id);
const svgNS = "http://www.w3.org/2000/svg";
const dateLong = new Intl.DateTimeFormat("ru", { dateStyle: "long" });
const monthLong = new Intl.DateTimeFormat("ru", { month: "long" });
const colors = ["#cf4d86", "#9568ce", "#4b9b80", "#c27b42", "#5b86c2", "#c2667e", "#8a833a"];
let data;
let people = new Map();
let filter = "";
let month = monthStart(new Date());
let editingDate = "";
let before = ["", ""];
let toastTimer;
let focusDate = "";

function icon(name, className = "") {
  const svg = document.createElementNS(svgNS, "svg");
  svg.setAttribute("aria-hidden", "true");
  if (className) svg.setAttribute("class", className);
  const use = document.createElementNS(svgNS, "use");
  use.setAttribute("href", "/icons.svg#" + name);
  svg.append(use);
  return svg;
}

function el(tag, className, value) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (value !== undefined) node.textContent = value;
  return node;
}

function initials(name) {
  return name.trim().split(/\s+/).slice(0, 2).map((part) => Array.from(part)[0]).join("").toUpperCase();
}

function actorAvatar(node, person) {
  node.textContent = initials(person.name);
  node.style.setProperty("--person", person.color);
}

function localDate(year, monthIndex, date) {
  return new Date(year, monthIndex, date, 12);
}

function monthStart(date) {
  return localDate(date.getFullYear(), date.getMonth(), 1);
}

function dateKey(date) {
  return [date.getFullYear(), date.getMonth() + 1, date.getDate()]
    .map((part, index) => String(part).padStart(index === 0 ? 4 : 2, "0")).join("-");
}

function fromKey(key) {
  const [year, monthNumber, day] = key.split("-").map(Number);
  return localDate(year, monthNumber - 1, day);
}

function setError(id, message) {
  const node = $(id);
  node.textContent = message;
  node.hidden = !message;
}

async function api(path, method = "GET", body) {
  const headers = { "X-Smena-Request": "1" };
  if (body !== undefined) headers["Content-Type"] = "application/json";
  let response;
  try {
    response = await fetch("/api/" + path, { method, headers, body: JSON.stringify(body) });
  } catch {
    throw new Error("Сервер недоступен. Попробуйте ещё раз.");
  }
  if (response.status === 204) return null;
  let result;
  try {
    result = await response.json();
  } catch {
    throw new Error("Не удалось прочитать ответ сервера.");
  }
  if (!response.ok) {
    throw Object.assign(new Error(result.error), { status: response.status, info: result });
  }
  return result;
}

function botLink(id, url) {
  const link = $(id);
  link.hidden = !url;
  if (url) link.href = url;
}

function showLogin(url, message = "") {
  for (const dialog of document.querySelectorAll("dialog[open]")) dialog.close();
  data = undefined;
  filter = "";
  focusDate = "";
  month = monthStart(new Date());
  $("loading").hidden = true;
  $("dashboard").hidden = true;
  botLink("open-bot", url);
  $("login-view").hidden = false;
  setError("login-error", message);
}

async function load() {
  try {
    showDashboard(await api("state"));
  } catch (error) {
    if (error.status === 401) {
      showLogin(error.info.botURL);
      return false;
    }
    throw error;
  }
  return true;
}

function showDashboard(state) {
  data = state;
  people = new Map(data.team.map((person) => [person.id, person]));
  if (!people.has(filter)) filter = "";
  $("loading").hidden = true;
  $("login-view").hidden = true;
  $("dashboard").hidden = false;
  $("demo-label").hidden = !data.demo;
  $("logout").hidden = data.demo;
  botLink("sidebar-bot", data.botURL);
  actorAvatar($("profile-avatar"), data.me);
  $("profile-name").textContent = data.me.name;
  $("profile-login").textContent = "@" + data.me.login;
  render();
}

function shiftBadge(index, person, dim) {
  const badge = el("span", "shift" + (person ? "" : " empty") + (dim ? " dim" : ""));
  badge.setAttribute("aria-hidden", "true");
  if (person) {
    badge.style.setProperty("--person", person.color);
    const [first, last] = person.name.split(/\s+/);
    const display = last ? first + " " + Array.from(last)[0] + "." : first;
    badge.title = person.name;
    badge.append(icon(index === 0 ? "sun" : "moon"), el("span", "", display));
  } else {
    badge.append(icon(index === 0 ? "sun" : "moon"), el("span", "", "—"));
  }
  return badge;
}

function dayTile(date, today) {
  const key = dateKey(date);
  const assignments = data.days[key] || ["", ""];
  const outside = date.getMonth() !== month.getMonth();
  const tile = el("button", "day");
  tile.type = "button";
  tile.dataset.date = key;
  tile.tabIndex = focusDate === key ? 0 : -1;
  if (outside) tile.classList.add("outside");
  if (date.getDay() === 0 || date.getDay() === 6) tile.classList.add("weekend");
  if (key === today) {
    tile.classList.add("today");
    tile.setAttribute("aria-current", "date");
  }
  if (filter) {
    const match = assignments.includes(filter);
    tile.classList.add(match ? "match" : "filtered-out");
    if (match) tile.style.setProperty("--filter-color", people.get(filter).color);
  }
  const descriptions = assignments.map((id) => people.get(id)?.name || "свободна");
  tile.setAttribute("aria-label", `${dateLong.format(date)}. Первая смена: ${descriptions[0]}. Вторая смена: ${descriptions[1]}.`);
  tile.append(el("span", "date-number", date.getDate()));
  assignments.forEach((id, index) => tile.append(shiftBadge(index, people.get(id), filter && id !== filter)));
  return tile;
}

function renderCalendar() {
  const monthName = monthLong.format(month);
  $("month").textContent = monthName[0].toUpperCase() + monthName.slice(1) + " " + month.getFullYear();
  $("previous").disabled = month.getFullYear() === 1900 && month.getMonth() === 0;
  $("next").disabled = month.getFullYear() === 9999 && month.getMonth() === 11;
  const offset = (month.getDay() + 6) % 7;
  const year = month.getFullYear();
  const monthIndex = month.getMonth();
  const length = localDate(year, monthIndex + 1, 0).getDate();
  const rows = Math.ceil((offset + length) / 7);
  const today = dateKey(new Date());
  const nodes = [];
  if (!focusDate || !focusDate.startsWith(dateKey(month).slice(0, 7))) {
    focusDate = today.startsWith(dateKey(month).slice(0, 7)) ? today : dateKey(month);
  }

  for (let i = 0; i < rows * 7; i++) {
    const date = localDate(year, monthIndex, i - offset + 1);
    nodes.push(date.getFullYear() < 1900 || date.getFullYear() > 9999 ? el("div", "day outside") : dayTile(date, today));
  }
  $("days").replaceChildren(...nodes);
}

function teamButton(person) {
  const id = person?.id || "";
  const button = el("button", "team-button" + (person ? "" : " all"));
  const avatar = el("span", "avatar");
  avatar.setAttribute("aria-hidden", "true");
  if (person) actorAvatar(avatar, person);
  else avatar.append(icon("users"));
  button.type = "button";
  button.dataset.person = id;
  button.classList.toggle("active", filter === id);
  button.setAttribute("aria-pressed", String(filter === id));
  button.append(avatar, el("strong", "", person?.name || "Вся команда"), icon("check", "choice"));
  return button;
}

function render() {
  renderCalendar();
  $("team-list").replaceChildren(teamButton(null), ...data.team.map(teamButton));
  for (const [id, active] of [["nav-calendar", filter !== data.me.id], ["nav-mine", filter === data.me.id]]) {
    $(id).classList.toggle("active", active);
    $(id).setAttribute("aria-pressed", String(active));
  }
}

function changeMonth(offset) {
  const target = localDate(month.getFullYear(), month.getMonth() + offset, 1);
  if (target.getFullYear() < 1900 || target.getFullYear() > 9999) return;
  month = target;
  focusDate = "";
  renderCalendar();
}

function writeAssignments() {
  const form = $("day-form");
  editingDate = form.elements.date.value;
  before = [...(data.days[editingDate] || ["", ""])];
  form.elements.first.value = before[0];
  form.elements.second.value = before[1];
}

function selectDate(key) {
  const form = $("day-form");
  const isSpecificDay = !!key;
  const currentMonth = dateKey(month).slice(0, 7);
  const today = dateKey(new Date());
  form.elements.date.value = key || (today.startsWith(currentMonth) ? today : dateKey(month));
  $("date-label").hidden = isSpecificDay;
  $("day-title").textContent = isSpecificDay ? dateLong.format(fromKey(key)) : "Назначить смену";
  for (const select of form.querySelectorAll("select")) {
    select.replaceChildren(new Option("Не назначен", ""), ...data.team.map((person) => new Option(
      person.name + (person.id === data.me.id ? " (вы)" : ""), person.id,
    )));
  }
  writeAssignments();
  setError("day-error", "");
  $("day-dialog").showModal();
  (isSpecificDay ? form.elements.first : form.elements.date).focus();
}

function colorPreview(color) {
  $("color-avatar").style.setProperty("--person", color);
  for (const button of $("color-presets").children) {
    const selected = button.dataset.color === color;
    button.classList.toggle("selected", selected);
    button.setAttribute("aria-pressed", String(selected));
  }
}

function editProfile() {
  const form = $("profile-form");
  form.elements.displayName.value = data.me.name;
  form.elements.color.value = data.me.color;
  actorAvatar($("color-avatar"), data.me);
  $("color-name").textContent = data.me.name;
  $("color-login").textContent = "@" + data.me.login;
  colorPreview(data.me.color);
  setError("profile-error", "");
  $("profile-dialog").showModal();
  form.elements.displayName.focus();
}

function toast(message) {
  $("toast").querySelector("span").textContent = message;
  $("toast").hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { $("toast").hidden = true; }, 3300);
}

function tab(telegram) {
  $("password-form").hidden = telegram;
  $("telegram-form").hidden = !telegram;
  for (const [id, active] of [["password-tab", !telegram], ["telegram-tab", telegram]]) {
    $(id).setAttribute("aria-pressed", String(active));
    $(id).classList.toggle("selected", active);
  }
  setError("login-error", "");
}

async function submitLogin(event) {
  event.preventDefault();
  const form = event.currentTarget;
  const submit = form.querySelector("[type=submit]");
  submit.disabled = true;
  setError("login-error", "");
  try {
    await api("login", "POST", Object.fromEntries(new FormData(form)));
    form.reset();
    await load();
  } catch (error) {
    setError("login-error", error.message);
  } finally {
    submit.disabled = false;
  }
}

function focusTile(key) {
  const tiles = $("days").querySelectorAll("[data-date]");
  for (const tile of tiles) {
    tile.tabIndex = tile.dataset.date === key ? 0 : -1;
    if (tile.tabIndex === 0) tile.focus();
  }
}

$("password-tab").addEventListener("click", () => tab(false));
$("telegram-tab").addEventListener("click", () => tab(true));
$("password-form").addEventListener("submit", submitLogin);
$("telegram-form").addEventListener("submit", submitLogin);
$("previous").addEventListener("click", () => changeMonth(-1));
$("next").addEventListener("click", () => changeMonth(1));
$("jump-today").addEventListener("click", () => {
  month = monthStart(new Date());
  focusDate = dateKey(new Date());
  renderCalendar();
});
$("team-list").addEventListener("click", (event) => {
  const button = event.target.closest("[data-person]");
  if (!button) return;
  filter = filter === button.dataset.person ? "" : button.dataset.person;
  render();
  Array.from($("team-list").children).find((item) => item.dataset.person === button.dataset.person)?.focus();
});
$("nav-calendar").addEventListener("click", () => { filter = ""; render(); });
$("nav-mine").addEventListener("click", () => { filter = data.me.id; render(); });
$("nav-settings").addEventListener("click", editProfile);
$("side-profile").addEventListener("click", editProfile);
$("new-shift").addEventListener("click", () => selectDate(""));
$("days").addEventListener("click", (event) => {
  const button = event.target.closest("[data-date]");
  if (button) {
    focusDate = button.dataset.date;
    focusTile(focusDate);
    selectDate(focusDate);
  }
});
$("days").addEventListener("keydown", (event) => {
  const step = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7 }[event.key];
  const key = event.target.dataset.date;
  if (!step || !key) return;
  event.preventDefault();
  const target = fromKey(key);
  target.setDate(target.getDate() + step);
  if (target.getFullYear() < 1900 || target.getFullYear() > 9999) return;
  focusDate = dateKey(target);
  if (target.getMonth() !== month.getMonth()) {
    month = monthStart(target);
    renderCalendar();
  }
  focusTile(focusDate);
});
for (const button of document.querySelectorAll(".close-dialog")) {
  button.addEventListener("click", () => button.closest("dialog").close());
}
for (const button of document.querySelectorAll(".select-me")) {
  button.addEventListener("click", () => { $("day-form").elements[button.dataset.shift].value = data.me.id; });
}

$("day-form").elements.date.addEventListener("change", () => {
  writeAssignments();
  setError("day-error", "");
});
$("day-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  const form = event.currentTarget;
  const submit = form.querySelector("[type=submit]");
  if (form.elements.date.value !== editingDate) writeAssignments();
  if (!editingDate) return;
  const key = editingDate;
  const after = [form.elements.first.value, form.elements.second.value];
  submit.disabled = true;
  setError("day-error", "");
  try {
    await api("day/" + key, "PUT", { before, after });
    if (after.some(Boolean)) data.days[key] = after;
    else delete data.days[key];
    month = monthStart(fromKey(key));
    focusDate = key;
    $("day-dialog").close();
    renderCalendar();
    focusTile(key);
    toast("Расписание сохранено");
  } catch (error) {
    if (error.status === 401) {
      showLogin(data.botURL, error.message);
    } else {
      if (error.status === 409) {
        try {
          if (!(await load())) return;
          writeAssignments();
        } catch (refreshError) {
          setError("day-error", refreshError.message);
          return;
        }
      }
      setError("day-error", error.message);
    }
  } finally {
    submit.disabled = false;
  }
});

for (const color of colors) {
  const button = el("button", "color-preset");
  button.type = "button";
  button.dataset.color = color;
  button.setAttribute("aria-label", color);
  button.style.setProperty("--person", color);
  button.addEventListener("click", () => {
    $("profile-form").elements.color.value = color;
    colorPreview(color);
  });
  $("color-presets").append(button);
}
$("profile-form").elements.color.addEventListener("input", (event) => colorPreview(event.target.value));
$("profile-form").elements.displayName.addEventListener("input", (event) => {
  const name = event.target.value.trim();
  $("color-name").textContent = name;
  $("color-avatar").textContent = initials(name);
});
$("profile-form").addEventListener("submit", async (event) => {
  event.preventDefault();
  const form = event.currentTarget;
  const submit = form.querySelector("[type=submit]");
  const current = data;
  const name = form.elements.displayName.value;
  const color = form.elements.color.value;
  const changes = {};
  if (name !== current.me.name) changes.name = name;
  if (color !== current.me.color) changes.color = color;
  if (Object.keys(changes).length === 0) {
    $("profile-dialog").close();
    return;
  }
  submit.disabled = true;
  $("logout").disabled = true;
  setError("profile-error", "");
  try {
    const updated = await api("profile", "PATCH", changes);
    if (data !== current) return;
    showDashboard(updated);
    $("profile-dialog").close();
    toast("Настройки сохранены");
  } catch (error) {
    if (data !== current) return;
    if (error.status === 401) showLogin(current.botURL, error.message);
    else setError("profile-error", error.message);
  } finally {
    submit.disabled = false;
    $("logout").disabled = false;
  }
});
$("logout").addEventListener("click", async () => {
  try {
    await api("logout", "POST");
    showLogin(data.botURL);
  } catch (error) {
    setError("profile-error", error.message);
  }
});

load().catch((error) => { $("loading").textContent = error.message; });
