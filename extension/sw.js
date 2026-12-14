// PT Nexus Cookie 同步扩展的后台脚本：负责「浏览器代签」。
//
// 为什么代签要放在扩展里跑，而不是服务端：
// OurBits 这类站的签到页挂的是 Cloudflare Turnstile，站点会把 cf-turnstile-response
// 交回 challenges.cloudflare.com 做 siteverify，那个 token 只能由真实浏览器执行 CF 的
// JS 换出来。服务器上跑无头浏览器既重又容易被判定为自动化，而用户本来就开着浏览器、
// 也已经在这些站点登录着 —— 让浏览器自己访问一次签到页最省事：页面上的
// TurnstileCallback 会在验证通过后自动提交表单。
//
// 分工（结论只认服务端）：
//   1. GET  /api/sites/tasks/signin/browser_targets —— 服务端判定「必须浏览器完成」的站；
//   2. 扩展在后台标签逐个打开签到页，等一会儿让它自己过验证并提交，然后关掉标签；
//   3. POST /api/sites/tasks/signin/browser_report   —— 服务端重新抓页面确认结果并落库。
// 扩展只负责「让浏览器访问一次」，不判断也不上报签到成败，避免把「标签页开了」当成「签成了」。

const CONFIG_KEY = "ptnexus_cookie_sync_config";
const TOKEN_KEY = "ptnexus_cookie_sync_token";
const BROWSER_STATE_KEY = "ptnexus_browser_signin_state";

const POLL_ALARM = "ptnexus_browser_signin_poll";
const SETTLE_ALARM = "ptnexus_browser_signin_settle";

// 每 2 小时看一次清单：服务端通常在 00:04-08:10 之间跑签到，
// 固定单点（比如 00:40）会漏掉「服务端晚一点才判定成需代签」的情况。
const POLL_PERIOD_MINUTES = 120;
// 打开签到页后等多久再关：Turnstile 一般 3-10 秒出 token，页面随后自动提交表单；
// 留 40 秒是为了兜住慢网和站点自己的排队。
const PAGE_SETTLE_SECONDS = 40;
// 同一站点一天最多试几次：失败（验证没过 / 登录态失效）时别无限刷。
const MAX_ATTEMPTS_PER_DAY = 2;
const TOKEN_SAFE_WINDOW_MS = 60 * 1000;

chrome.runtime.onInstalled.addListener(() => {
  void ensurePollAlarm();
  void runBrowserSignin("installed");
});

chrome.runtime.onStartup.addListener(() => {
  void ensurePollAlarm();
  void runBrowserSignin("startup");
});

chrome.alarms.onAlarm.addListener((alarm) => {
  if (alarm.name === POLL_ALARM) {
    void runBrowserSignin("alarm");
    return;
  }
  if (alarm.name === SETTLE_ALARM) {
    void settleAndReport();
  }
});

// popup 的「浏览器代签」按钮走这里立即执行一次。
chrome.runtime.onMessage.addListener((message, _sender, sendResponse) => {
  if (!message || message.type !== "browser-signin-now") {
    return false;
  }
  runBrowserSignin("manual")
    .then((result) => sendResponse({ success: true, result }))
    .catch((error) => sendResponse({ success: false, message: errorText(error) }));
  return true;
});

async function ensurePollAlarm() {
  const existing = await chrome.alarms.get(POLL_ALARM);
  if (existing) {
    return;
  }
  await chrome.alarms.create(POLL_ALARM, {
    delayInMinutes: 1,
    periodInMinutes: POLL_PERIOD_MINUTES,
  });
}

// runBrowserSignin 是主流程：拉清单 → 打开签到页 → 挂一个 40 秒后的闹钟去收尾。
//
// 为什么要挂闹钟而不是「await 等待」：MV3 的 service worker 空闲 30 秒会被回收，
// 直接用 sleep 等 40 秒很可能等到一半就被杀。闹钟能把 worker 重新叫醒。
async function runBrowserSignin(reason) {
  const state = await loadState();
  const today = dateKey(new Date());
  if (state.date !== today) {
    state.date = today;
    state.attempts = {};
    state.summary = [];
    state.openTabs = [];
  }

  const config = await readConfig();
  if (!config.apiBaseUrl || !config.username) {
    return { skipped: "未配置 API 地址或用户名" };
  }

  let targets = [];
  try {
    targets = await callWithAuth(config, (token) =>
      requestJSON(config, "/api/sites/tasks/signin/browser_targets", { token })
    ).then((data) => (Array.isArray(data?.data) ? data.data : []));
  } catch (error) {
    await saveState(state);
    // fetch 跨域失败在 SW 里表现为 TypeError：多半是还没授权 API 地址的 host 权限
    // （授权只能由用户在 popup 里触发，后台没有这个能力）。
    const hint =
      error instanceof TypeError
        ? "无法访问 API（请先在扩展里点一次「同步」，授权 API 地址后再试）"
        : errorText(error);
    return { error: `获取待代签站点失败：${hint}` };
  }

  const pending = targets.filter((item) => {
    const site = toSafeString(item?.site);
    const url = toSafeString(item?.url);
    if (!site || !url) {
      return false;
    }
    return (state.attempts[site] || 0) < MAX_ATTEMPTS_PER_DAY;
  });
  if (!pending.length) {
    await saveState(state);
    return { skipped: "没有待代签站点", reason, total: targets.length };
  }

  const opened = [];
  for (const item of pending) {
    const site = toSafeString(item.site);
    const url = toSafeString(item.url);
    const attempt = state.attempts[site] || 0;
    try {
      // 第一次用后台标签（active:false，不抢焦点）；第二次改成前台标签：
      // 有些站的 Turnstile 在不可见标签里不出 token，切到前台才有可能过，
      // 真需要点一下的时候用户也能直接看到。
      const tab = await chrome.tabs.create({ url, active: attempt >= 1 });
      opened.push({ site, tabId: tab?.id, url });
      state.openTabs = (state.openTabs || []).concat([{ site, tabId: tab?.id }]);
      state.attempts[site] = attempt + 1;
    } catch (error) {
      state.summary.push({ site, status: "error", message: errorText(error) });
    }
  }
  if (!opened.length) {
    await saveState(state);
    return { error: "签到页都打不开", reason };
  }

  await saveState(state);
  await chrome.alarms.create(SETTLE_ALARM, {
    when: Date.now() + PAGE_SETTLE_SECONDS * 1000,
  });
  return { opened: opened.length, reason };
}

// settleAndReport 在页面停留够久之后收尾：关标签 + 让服务端复查真实结果。
async function settleAndReport() {
  const state = await loadState();
  if (state.date !== dateKey(new Date())) {
    return;
  }
  const config = await readConfig();
  const sites = Object.keys(state.attempts || {});
  if (!config.apiBaseUrl || !sites.length) {
    return;
  }

  // 只关「我们自己打开的那些标签」，按 tabId 精确关：
  // 用 URL 模糊匹配会误伤用户自己开着的同一站点页面。
  const openedTabs = Array.isArray(state.openTabs) ? state.openTabs : [];
  for (const item of openedTabs) {
    if (!item || !item.tabId) {
      continue;
    }
    try {
      await chrome.tabs.remove(item.tabId);
    } catch (_error) {
      // 标签已被用户关掉/改地址，忽略。
    }
  }
  state.openTabs = [];

  try {
    const data = await callWithAuth(config, (token) =>
      requestJSON(config, "/api/sites/tasks/signin/browser_report", {
        method: "POST",
        token,
        payload: { sites },
      })
    );
    const results = Array.isArray(data?.data?.results) ? data.data.results : [];
    state.summary = results.map((item) => ({
      site: toSafeString(item.site),
      status: toSafeString(item.status),
      message: toSafeString(item.message),
    }));
  } catch (error) {
    state.summary = sites.map((site) => ({
      site,
      status: "error",
      message: errorText(error),
    }));
  }
  state.reportedAt = new Date().toISOString();
  await saveState(state);
}

async function callWithAuth(config, callback) {
  let token = await ensureToken(config, { forceLogin: false });
  try {
    return await callback(token);
  } catch (error) {
    if (error && error.status === 401) {
      token = await ensureToken(config, { forceLogin: true });
      return callback(token);
    }
    throw error;
  }
}

async function ensureToken(config, { forceLogin }) {
  if (!forceLogin) {
    const cached = await storageGet(TOKEN_KEY);
    const record = cached[TOKEN_KEY];
    if (isTokenUsable(record, config)) {
      return record.token;
    }
  }
  if (!config.password) {
    throw new Error("登录凭据已过期，请在扩展里点一次「同步」以刷新登录");
  }
  const data = await requestJSON(config, "/api/auth/login", {
    method: "POST",
    payload: { username: config.username, password: config.password },
  });
  if (!data?.success || !data?.token) {
    throw new Error(data?.message || "登录失败");
  }
  await storageSet({
    [TOKEN_KEY]: {
      token: data.token,
      apiBaseUrl: config.apiBaseUrl,
      username: config.username,
      expiresAt: decodeTokenExpiryMs(data.token),
    },
  });
  return data.token;
}

async function requestJSON(config, path, options) {
  const method = options?.method || "GET";
  const headers = {};
  if (options?.token) {
    headers.Authorization = `Bearer ${options.token}`;
  }
  if (options?.payload !== undefined) {
    headers["Content-Type"] = "application/json";
  }
  const response = await fetch(`${config.apiBaseUrl}${path}`, {
    method,
    headers,
    body: options?.payload !== undefined ? JSON.stringify(options.payload) : undefined,
  });
  const text = await response.text();
  let data = {};
  if (text) {
    try {
      data = JSON.parse(text);
    } catch (_error) {
      data = { message: text };
    }
  }
  if (!response.ok) {
    const error = new Error(data?.message || `HTTP ${response.status}`);
    error.status = response.status;
    throw error;
  }
  return data;
}

async function readConfig() {
  const data = await storageGet(CONFIG_KEY);
  const config = data[CONFIG_KEY] || {};
  const apiBaseUrl = toSafeString(config.apiBaseUrl).replace(/\/$/, "");
  return {
    apiBaseUrl,
    username: toSafeString(config.username),
    password: String(config.password || ""),
  };
}

async function loadState() {
  const data = await storageGet(BROWSER_STATE_KEY);
  const state = data[BROWSER_STATE_KEY];
  if (!state || typeof state !== "object") {
    return { date: "", attempts: {}, summary: [] };
  }
  return {
    date: toSafeString(state.date),
    attempts: state.attempts && typeof state.attempts === "object" ? state.attempts : {},
    summary: Array.isArray(state.summary) ? state.summary : [],
    openTabs: Array.isArray(state.openTabs) ? state.openTabs : [],
    reportedAt: toSafeString(state.reportedAt),
  };
}

async function saveState(state) {
  await storageSet({ [BROWSER_STATE_KEY]: state });
}

function isTokenUsable(record, config) {
  if (!record || typeof record !== "object") {
    return false;
  }
  if (toSafeString(record.apiBaseUrl) !== config.apiBaseUrl) {
    return false;
  }
  if (toSafeString(record.username) !== config.username) {
    return false;
  }
  const expiresAt = Number(record.expiresAt || 0);
  return expiresAt === 0 ? Boolean(record.token) : expiresAt - TOKEN_SAFE_WINDOW_MS > Date.now();
}

function decodeTokenExpiryMs(token) {
  const parts = String(token || "").split(".");
  if (parts.length !== 3) {
    return 0;
  }
  try {
    const payload = JSON.parse(atob(parts[1].replace(/-/g, "+").replace(/_/g, "/")));
    return Number(payload.exp || 0) * 1000;
  } catch (_error) {
    return 0;
  }
}

function dateKey(date) {
  const year = date.getFullYear();
  const month = String(date.getMonth() + 1).padStart(2, "0");
  const day = String(date.getDate()).padStart(2, "0");
  return `${year}-${month}-${day}`;
}

function toSafeString(value) {
  return value === null || value === undefined ? "" : String(value).trim();
}

function errorText(error) {
  return error && error.message ? error.message : String(error);
}

function storageGet(keys) {
  return new Promise((resolve) => chrome.storage.local.get(keys, (data) => resolve(data || {})));
}

function storageSet(value) {
  return new Promise((resolve) => chrome.storage.local.set(value, () => resolve()));
}
