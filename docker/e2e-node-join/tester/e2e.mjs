// Playwright-driven end-to-end test for the Docker dual-instance node-join flow.
// Phases are invoked by run.sh (which restarts/stops containers between some
// phases). Every assertion is written to /reports/results-<phase>.json so the
// host runner and final report can cite real results.
import { chromium } from 'playwright-core';
import fs from 'node:fs';
import path from 'node:path';

const A_UI = process.env.A_UI || 'http://a:8080';
const B_UI = process.env.B_UI || 'http://b:8080';
const A_DATA = process.env.A_DATA_INSPECT || '/inspect-a';
const B_DATA = process.env.B_DATA_INSPECT || '/inspect-b';
const SHARED = process.env.E2E_SHARED || '/e2e-shared';
const REPORTS = process.env.REPORTS_DIR || '/reports';
const CHROMIUM = process.env.CHROMIUM_PATH || '/usr/bin/chromium';
const STATE_PATH = path.join(SHARED, 'state.json');
const RESULTS = [];
let browser;
let pageA;
let pageB;

function loadState() {
  try {
    return JSON.parse(fs.readFileSync(STATE_PATH, 'utf8'));
  } catch {
    return {};
  }
}
function saveState(patch) {
  const next = { ...loadState(), ...patch };
  fs.writeFileSync(STATE_PATH, JSON.stringify(next, null, 2));
  return next;
}
function check(name, ok, detail = '') {
  const entry = { name, ok: !!ok, detail: detail === undefined ? '' : String(detail) };
  RESULTS.push(entry);
  console.log(`${entry.ok ? 'PASS' : 'FAIL'} ${name}${entry.detail ? ` :: ${entry.detail}` : ''}`);
}
function logInfo(name, detail) {
  RESULTS.push({ name, ok: true, info: true, detail: String(detail ?? '') });
  console.log(`INFO ${name} :: ${detail ?? ''}`);
}

async function waitFor(fn, timeoutMs = 20000, desc = 'condition', intervalMs = 300) {
  const start = Date.now();
  let lastErr = null;
  while (Date.now() - start < timeoutMs) {
    try {
      const r = await fn();
      if (r) return r;
    } catch (e) {
      lastErr = e;
    }
    await new Promise((r) => setTimeout(r, intervalMs));
  }
  throw new Error(`timeout waiting for ${desc} (${timeoutMs}ms)${lastErr ? `: ${lastErr.message}` : ''}`);
}

async function newPage(baseUrl) {
  const context = await browser.newContext({
    locale: 'en-US',
    viewport: { width: 1440, height: 1000 },
  });
  await context.addInitScript(() => {
    try {
      localStorage.setItem('niuniu.language', 'en');
      localStorage.setItem('niuniu.providerOnboarding.dismissed.v1', '1');
    } catch {}
  });
  const page = await context.newPage();
  page.on('pageerror', (e) => console.log(`[pageerror ${baseUrl}] ${e.message}`));
  page.on('console', (m) => {
    if (m.type() === 'error') console.log(`[console.error ${baseUrl}] ${m.text().slice(0, 300)}`);
  });
  return page;
}

function errCode(r) {
  const e = r?.json?.error;
  if (e && typeof e === 'object' && typeof e.code === 'string') return e.code;
  if (typeof r?.json?.code === 'string') return r.json.code;
  if (typeof e === 'string') return e;
  return '';
}
function errMessage(r) {
  const e = r?.json?.error;
  if (e && typeof e === 'object') return String(e.message || e.code || '');
  if (typeof e === 'string') return e;
  return String(r?.json?.message || r?.text || '');
}

async function api(page, method, apiPath, body) {
  if (!/^https?:/.test(page.url())) {
    throw new Error(`api(${method} ${apiPath}) called before page navigated`);
  }
  return await page.evaluate(
    async ({ method, apiPath, body }) => {
      const init = { method, headers: {} };
      if (body !== undefined) {
        init.headers['Content-Type'] = 'application/json';
        init.body = JSON.stringify(body);
      }
      const res = await fetch(apiPath, init);
      const text = await res.text();
      let json = null;
      try {
        json = text ? JSON.parse(text) : null;
      } catch {}
      return { status: res.status, ok: res.ok, json, text };
    },
    { method, apiPath, body },
  );
}

async function acceptConsentIfPresent(page, label) {
  const heading = page.getByRole('heading', { name: 'Data Privacy & Disclaimer' });
  try {
    await heading.waitFor({ state: 'visible', timeout: 4000 });
  } catch {
    return false;
  }
  const box = page.locator('[role="checkbox"]').first();
  await box.click();
  await page.getByRole('button', { name: 'Agree and continue' }).click();
  await heading.waitFor({ state: 'hidden', timeout: 10000 });
  check(`${label} consent accepted through UI gate`, true);
  return true;
}

async function openNodesPage(page, base) {
  await page.goto(`${base}/nodes`, { waitUntil: 'domcontentloaded' });
  await page.waitForSelector('[data-testid="nodes-mode-pill"]', { timeout: 20000 });
  await acceptConsentIfPresent(page, base === A_UI ? 'A' : 'B');
  await page.waitForSelector('[data-testid="node-join-card"]', { timeout: 20000 });
}

async function openAddNodeDialog(page) {
  await openNodesPage(page, B_UI);
  await page.click('[data-testid="add-node-button"]');
  await page.waitForSelector('[data-testid="add-node-dialog"]', { timeout: 10000 });
  await page.waitForSelector(
    '[data-testid="add-node-address-content"], [data-testid="add-node-gateway-error"]',
    { timeout: 15000 },
  );
  const err = await page.locator('[data-testid="add-node-gateway-error"]').count();
  if (err > 0) {
    throw new Error(`B gateway failed: ${await page.locator('[data-testid="add-node-gateway-error"]').innerText()}`);
  }
  await waitFor(
    async () => (await page.getAttribute('[data-testid="add-node-gateway-status"]', 'data-waiting')) === 'true',
    10000,
    'B gateway waiting=true in add-node dialog',
  );
  const url = (await page.locator('[data-testid="add-node-address-value-0"]').innerText()).trim();
  if (!/^http:\/\/.+:\d+$/.test(url)) {
    throw new Error(`unexpected B gateway URL: ${url}`);
  }
  return url;
}

async function switchToCodeTab(page) {
  await page.click('[data-testid="add-node-tab-code"]');
  await page.waitForSelector('[data-testid="add-node-code-panel"]', { timeout: 10000 });
}

async function fillAndCompletePairing(page, code) {
  await page.fill('[data-testid="add-node-code-input"]', code);
  await page.click('[data-testid="add-node-complete-button"]');
}

async function waitAddNodeError(page, timeout = 10000) {
  const loc = page.locator('[data-testid="add-node-code-panel"] [role="alert"]');
  await loc.waitFor({ state: 'visible', timeout });
  return (await loc.innerText()).trim();
}

async function openJoinDialog(page) {
  await openNodesPage(page, A_UI);
  await page.waitForSelector('[data-testid="node-join-card"]');
  await page.click('[data-testid="join-as-node-button"]');
  await page.waitForSelector('[data-testid="join-as-node-dialog"]', { timeout: 10000 });
  await page.waitForSelector('[data-testid="join-entry-panel"]', { timeout: 10000 });
}

async function startPairingFromA(page, gatewayUrl) {
  await page.fill('[data-testid="join-manual-input"]', gatewayUrl);
  await page.click('[data-testid="join-start-button"]');
  const codeLoc = page.locator('[data-testid="join-pairing-code"]');
  await codeLoc.waitFor({ state: 'visible', timeout: 15000 });
  const raw = (await codeLoc.innerText()).trim();
  const code = raw.replace(/[^0-9]/g, '');
  if (!/^\d{6}$/.test(code)) throw new Error(`A pairing code is not 6 digits: "${raw}"`);
  return code;
}

async function nodesList(page) {
  const r = await api(page, 'GET', '/api/nodes');
  if (!r.ok) throw new Error(`GET /api/nodes -> ${r.status} ${r.text}`);
  return Array.isArray(r.json) ? r.json : (r.json?.nodes ?? []);
}

function findTaskDirInA(taskId) {
  const root = path.join(A_DATA, '.niuniu', 'node-join', 'node', 'workspaces');
  const wanted = `session-${taskId}`;
  const stack = [root];
  while (stack.length) {
    const dir = stack.pop();
    let entries = [];
    try {
      entries = fs.readdirSync(dir, { withFileTypes: true });
    } catch {
      continue;
    }
    for (const e of entries) {
      if (!e.isDirectory()) continue;
      const full = path.join(dir, e.name);
      if (e.name === wanted) return full;
      stack.push(full);
    }
  }
  return null;
}

function readClaudeEvents() {
  const logPath = path.join(SHARED, 'claude-events.jsonl');
  try {
    return fs
      .readFileSync(logPath, 'utf8')
      .split('\n')
      .filter(Boolean)
      .map((l) => {
        try {
          return JSON.parse(l);
        } catch {
          return null;
        }
      })
      .filter(Boolean);
  } catch {
    return [];
  }
}

async function waitTaskStatus(pageB, botId, taskId, wanted, timeoutMs = 40000) {
  return await waitFor(
    async () => {
      const r = await api(pageB, 'GET', `/api/bots/${botId}/sessions/${taskId}`);
      if (!r.ok) return null;
      const t = r.json;
      if (wanted.includes(t.status)) return t;
      return null;
    },
    timeoutMs,
    `task ${taskId} status in ${wanted.join('|')}`,
    400,
  );
}

async function waitChatContains(pageB, taskId, needle, timeoutMs = 40000) {
  return await waitFor(
    async () => {
      const r = await api(pageB, 'GET', `/api/sessions/${taskId}/messages`);
      if (!r.ok) return null;
      const msgs = r.json?.messages ?? [];
      const hit = msgs.find((m) => String(m.content || '').includes(needle));
      return hit || null;
    },
    timeoutMs,
    `chat messages for task ${taskId} contain ${needle}`,
    500,
  );
}

async function assertTaskExecutedOnA({ marker, taskId, botId, gatewayUrl, label }) {
  const markerLine = `E2E_REPLY marker=${marker}`;
  const chatMsg = await waitChatContains(pageB, taskId, markerLine);
  check(`${label}: B task chat contains node reply`, !!chatMsg, String(chatMsg?.content || '').slice(0, 260));
  const content = String(chatMsg?.content || '');
  check(`${label}: reply reports MCP_OK=true`, content.includes('MCP_OK=true'), content.match(/MCP_OK=\w+/)?.[0]);
  check(
    `${label}: reply MCP api-base is B node gateway`,
    content.includes(`MCP_API_BASE=${gatewayUrl}`),
    content.match(/MCP_API_BASE=\S+/)?.[0],
  );

  // B UI renders the reply in the task page chat panel.
  await pageB.goto(`${B_UI}/sessions/${taskId}`, { waitUntil: 'domcontentloaded' });
  let uiOk = false;
  try {
    await pageB.getByText(markerLine).first().waitFor({ state: 'visible', timeout: 20000 });
    uiOk = true;
  } catch {}
  check(`${label}: B task detail UI shows reply message`, uiOk);

  // A workspace on disk (mounted read-only from A's data volume).
  const dir = findTaskDirInA(taskId);
  check(`${label}: workspace exists in A node-join data volume`, !!dir, dir || 'not found under A workspaces');
  if (dir) {
    const resultPath = path.join(dir, 'e2e-node-result.json');
    let res = null;
    try {
      res = JSON.parse(fs.readFileSync(resultPath, 'utf8'));
    } catch {}
    check(`${label}: fake CLI wrote workspace result on A`, !!res && res.marker === marker, resultPath);
    check(`${label}: A result MCP ok`, res?.mcp?.ok === true && res?.mcp?.is_error !== true, JSON.stringify(res?.mcp || {}).slice(0, 300));
    check(
      `${label}: A result cwd is node-join workspace`,
      String(res?.cwd || '').includes('.niuniu/node-join/node/workspaces') && String(res?.cwd || '').includes(`session-${taskId}`),
      res?.cwd,
    );
    check(
      `${label}: A result MCP workspace id matches task`,
      String(res?.mcp?.workspace_id || '') === String(taskId),
      res?.mcp?.workspace_id,
    );
    check(`${label}: A result MCP api-base is gateway`, res?.mcp?.api_base === gatewayUrl, res?.mcp?.api_base);
    const mcpPath = path.join(dir, '.mcp.json');
    let mcpDoc = null;
    try {
      mcpDoc = JSON.parse(fs.readFileSync(mcpPath, 'utf8'));
    } catch {}
    const entry = mcpDoc?.mcpServers?.niuniu;
    const args = entry?.args || [];
    const apiBaseIdx = args.indexOf('--api-base');
    check(`${label}: A workspace .mcp.json targets gateway`, apiBaseIdx >= 0 && args[apiBaseIdx + 1] === gatewayUrl, args.join(' '));
    check(`${label}: A workspace .mcp.json has MCP session token`, !!entry?.env?.NIUNIU_MCP_TOKEN, entry?.env?.NIUNIU_MCP_TOKEN ? 'present' : 'missing');
    check(`${label}: A workspace .mcp.json invokes real niuniu-mcp`, /niuniu-mcp$/.test(String(entry?.command || '')), entry?.command);
    const wsidIdx = args.indexOf('--workspace-id');
    check(`${label}: A workspace .mcp.json workspace-id = task`, wsidIdx >= 0 && args[wsidIdx + 1] === String(taskId), args.join(' '));
  }

  // Shared fake-CLI event log (MCP call proof).
  const events = readClaudeEvents();
  const mcpEvent = events.find((e) => e.event === 'mcp_call' && e.marker === marker);
  check(`${label}: fake CLI recorded MCP call event`, !!mcpEvent, mcpEvent ? JSON.stringify(mcpEvent).slice(0, 300) : 'no event');
  check(`${label}: MCP event ok/api_base/workspace`, mcpEvent?.ok === true && mcpEvent?.api_base === gatewayUrl && String(mcpEvent?.workspace_id) === String(taskId), `${mcpEvent?.ok} ${mcpEvent?.api_base} ${mcpEvent?.workspace_id}`);
  check(`${label}: MCP event used real token`, mcpEvent?.has_token === true, String(mcpEvent?.has_token));

  // Memory written through the real MCP HTTP call is visible on B.
  const mem = await waitFor(
    async () => {
      const r = await api(pageB, 'GET', `/api/bots/${botId}/memories?scope=bot&query=${encodeURIComponent(marker)}&limit=50`);
      if (!r.ok) return null;
      const arr = Array.isArray(r.json) ? r.json : (r.json?.memories ?? r.json?.items ?? []);
      const hit = arr.find((m) => String(m.content || '').includes(marker));
      return hit || null;
    },
    15000,
    `B bot memory contains ${marker}`,
    400,
  ).catch(() => null);
  check(`${label}: MCP memory write persisted on B`, !!mem && String(mem.content).includes(marker), mem ? String(mem.content).slice(0, 220) : 'not found');
}

function parseMetadata(task) {
  try {
    if (task?.metadata && typeof task.metadata === 'object') return task.metadata;
    if (typeof task?.metadata === 'string' && task.metadata.trim()) return JSON.parse(task.metadata);
  } catch {}
  return {};
}

async function createTaskViaUI(pageB, botId, { title, description, projectName }) {
  await pageB.goto(`${B_UI}/sessions`, { waitUntil: 'domcontentloaded' });
  await pageB.waitForSelector('[data-testid="bot-sidebar-section"]', { timeout: 20000 });
  const row = pageB.locator(`[data-testid="bot-row-${botId}"]`);
  await row.waitFor({ state: 'visible', timeout: 20000 });
  await row.hover();
  await row.locator('button[aria-label="New task"]').click();
  await pageB.waitForSelector('#bot-task-title', { timeout: 10000 });
  await pageB.fill('#bot-task-title', title);
  await pageB.fill('#bot-task-description', description);
  await pageB.click('#bot-task-project');
  await pageB.getByRole('option', { name: projectName, exact: true }).click();
  await pageB.locator('[role="dialog"] button[type="submit"]').click();
  const task = await waitFor(
    async () => {
      const r = await api(pageB, 'GET', `/api/bots/${botId}/sessions`);
      if (!r.ok) return null;
      const arr = Array.isArray(r.json) ? r.json : (r.json?.sessions ?? r.json?.tasks ?? []);
      return arr.find((t) => t.title === title) || null;
    },
    20000,
    `task created via UI: ${title}`,
    300,
  );
  const id = Number(task.id ?? task.session_id);
  if (!Number.isFinite(id) || id <= 0) throw new Error(`bad task id: ${JSON.stringify(task)}`);
  await pageB.goto(`${B_UI}/sessions/${id}`, { waitUntil: 'domcontentloaded' });
  await pageB.waitForSelector('[data-testid="bot-context-bar"]', { timeout: 20000 });
  return id;
}

async function clickStartTask(pageB) {
  // On the task page the inline context bar has no Start button; the action
  // lives in the workspace toolbar's "More" dropdown menu.
  const more = pageB.locator('button[aria-label="More"]').filter({ hasText: 'More' }).first();
  await more.waitFor({ state: 'visible', timeout: 20000 });
  await more.click();
  const item = pageB.getByRole('menuitem', { name: 'Start task' }).first();
  await item.waitFor({ state: 'visible', timeout: 10000 });
  await item.click();
}

async function phaseConsent() {
  pageB = await newPage(B_UI);
  await openNodesPage(pageB, B_UI);
  const csB = await api(pageB, 'GET', '/api/consent/status');
  check('B consent gate no longer blocks', csB.json?.needs_consent !== true, JSON.stringify(csB.json));
  pageA = await newPage(A_UI);
  await openNodesPage(pageA, A_UI);
  const csA = await api(pageA, 'GET', '/api/consent/status');
  check('A consent gate no longer blocks', csA.json?.needs_consent !== true, JSON.stringify(csA.json));
}

async function phaseStartExpiredPairing() {
  pageB = await newPage(B_UI);
  pageA = await newPage(A_UI);
  const gatewayUrl = await openAddNodeDialog(pageB);
  logInfo('B gateway URL', gatewayUrl);
  await switchToCodeTab(pageB);
  await openJoinDialog(pageA);
  const code = await startPairingFromA(pageA, gatewayUrl);
  const st = await api(pageA, 'GET', '/api/node-join/status');
  check('A shows 6-digit pairing code in join dialog UI', /^\d{6}$/.test(code), code);
  check('A node-join status is pairing', st.json?.state === 'pairing' && st.json?.paired === false, JSON.stringify(st.json));
  saveState({ gatewayUrl, expiredCode: code });
  // Leave B's Add Node dialog open (gateway waiting) and A polling; host
  // expires the pairing session in B's DB right after this phase exits.
}

async function phaseClaimExpired() {
  const state = loadState();
  pageB = await newPage(B_UI);
  pageA = await newPage(A_UI);
  await pageA.goto(`${A_UI}/nodes`, { waitUntil: 'domcontentloaded' });
  await pageA.waitForSelector('[data-testid="nodes-mode-pill"]', { timeout: 20000 });
  const gatewayUrl = await openAddNodeDialog(pageB);
  check('B gateway URL stable across phases', gatewayUrl === state.gatewayUrl, `${gatewayUrl} vs ${state.gatewayUrl}`);
  await switchToCodeTab(pageB);
  await fillAndCompletePairing(pageB, state.expiredCode);
  const expiredErr = await waitAddNodeError(pageB);
  check('B rejects expired pairing code in UI', /expired/i.test(expiredErr), expiredErr);
  check('expired code did not create a node', (await nodesList(pageB)).length === 0, `count=${(await nodesList(pageB)).length}`);

  // A polls the expired session and lands in error state.
  const aStatus = await waitFor(
    async () => {
      const r = await api(pageA, 'GET', '/api/node-join/status');
      const s = r.json;
      if (s?.state === 'error' && /expired|PAIRING_EXPIRED/i.test(s.last_error || '')) return s;
      return null;
    },
    15000,
    'A node-join status error with expired pairing',
    400,
  );
  check('A surfaces expired pairing error', aStatus.state === 'error' && /expired/i.test(aStatus.last_error || ''), aStatus.last_error);
  await openNodesPage(pageA, A_UI);
  await waitFor(
    async () => (await pageA.getAttribute('[data-testid="node-join-card"]', 'data-state')) === 'error',
    10000,
    'A node-join card error state',
  );
  const cardText = await pageA.locator('[data-testid="node-join-status-desc"]').innerText();
  check('A UI shows expired pairing error text', /expired/i.test(cardText), cardText);

  // A leaves (clears identity + credentials).
  await pageA.click('[data-testid="node-join-leave-button"]');
  await pageA.waitForSelector('[data-testid="node-join-confirm-dialog"]', { timeout: 5000 });
  await pageA.click('[data-testid="node-join-leave-confirm"]');
  const left = await waitFor(
    async () => {
      const r = await api(pageA, 'GET', '/api/node-join/status');
      if (r.json?.state === 'idle' && r.json?.paired === false) return r.json;
      return null;
    },
    10000,
    'A node-join status idle after leave',
  );
  check('A leave clears pairing locally', left.state === 'idle' && left.paired === false, JSON.stringify(left));

  // Wrong code via the B UI.
  await pageB.fill('[data-testid="add-node-code-input"]', '000000');
  await pageB.click('[data-testid="add-node-complete-button"]');
  const wrongErr = await waitAddNodeError(pageB);
  check('B rejects wrong pairing code with error message', wrongErr.length > 0 && !/expired/i.test(wrongErr), wrongErr);
  const wrongApi = await api(pageB, 'POST', '/api/nodes/pairing/claim', { code: '000000' });
  check(
    'B API rejects unknown pairing code',
    !wrongApi.ok && ['PAIRING_NOT_FOUND', 'PAIRING_INVALID_CODE'].includes(errCode(wrongApi)),
    `${wrongApi.status} ${errCode(wrongApi)} ${errMessage(wrongApi)}`,
  );
  check('wrong code did not create a node', (await nodesList(pageB)).length === 0, `count=${(await nodesList(pageB)).length}`);
  await pageB.keyboard.press('Escape');
  await pageB.waitForSelector('[data-testid="add-node-dialog"]', { state: 'hidden', timeout: 5000 }).catch(() => {});
}

async function phasePair() {
  const state = loadState();
  pageB = await newPage(B_UI);
  pageA = await newPage(A_UI);
  const gatewayUrl = await openAddNodeDialog(pageB);
  check('B gateway running & waiting in Add Node UI', gatewayUrl === state.gatewayUrl, gatewayUrl);
  await switchToCodeTab(pageB);
  await openJoinDialog(pageA);
  const code = await startPairingFromA(pageA, gatewayUrl);
  check('A join dialog displays 6-digit code', /^\d{6}$/.test(code), code);
  await fillAndCompletePairing(pageB, code);
  await pageB.waitForSelector('[data-testid="add-node-dialog"]', { state: 'hidden', timeout: 20000 });
  check('B Add Node dialog closes after successful pairing', true);

  const node = await waitFor(
    async () => {
      const list = await nodesList(pageB);
      return list.find((n) => n.name === 'niuniu-node-a' && n.online === true && n.status === 'online');
    },
    25000,
    'B sees node niuniu-node-a online',
  );
  check('B nodes API shows A online with paired status', node.online === true && node.status === 'online' && node.id > 0, JSON.stringify({ id: node.id, name: node.name, status: node.status, online: node.online }));

  await pageB.goto(`${B_UI}/nodes`, { waitUntil: 'domcontentloaded' });
  await pageB.waitForSelector(`[data-testid="node-card-${node.id}"]`, { timeout: 15000 });
  const cardText = await pageB.locator(`[data-testid="node-card-${node.id}"]`).innerText();
  check('B nodes page renders A card online', cardText.includes('niuniu-node-a') && /online/i.test(cardText), cardText.replace(/\s+/g, ' ').slice(0, 200));
  check('B node card shows paired badge', (await pageB.locator(`[data-testid="node-badge-paired-${node.id}"]`).count()) === 1);

  // A UI auto-updates to connected (no manual refresh).
  await pageA.waitForSelector('[data-testid="join-connected-panel"]', { state: 'visible', timeout: 20000 });
  const aName = (await pageA.locator('[data-testid="join-connected-name"]').innerText()).trim();
  const aServer = (await pageA.locator('[data-testid="join-connected-server"]').innerText()).trim();
  check('A join dialog auto-switches to connected', aName === 'niuniu-node-a' && aServer === gatewayUrl, `${aName} @ ${aServer}`);
  const aStatus = await api(pageA, 'GET', '/api/node-join/status');
  check(
    'A node-join status online/connected/paired',
    aStatus.json?.state === 'online' && aStatus.json?.connected === true && aStatus.json?.paired === true && aStatus.json?.node_id === node.id,
    JSON.stringify({ state: aStatus.json?.state, connected: aStatus.json?.connected, paired: aStatus.json?.paired, node_id: aStatus.json?.node_id, server_url: aStatus.json?.server_url }),
  );
  await pageA.click('[data-testid="join-done-button"]');

  // B sidebar node filter appears on the sessions page.
  await pageB.goto(`${B_UI}/sessions`, { waitUntil: 'domcontentloaded' });
  await pageB.waitForSelector('[data-testid="bot-node-filter"]', { state: 'visible', timeout: 20000 });
  const options = await pageB.locator('[data-testid="bot-node-filter"] option').allInnerTexts();
  check('B sidebar node filter lists paired node A', options.some((o) => o.includes('niuniu-node-a')), options.join(' | '));

  // Duplicate use of the consumed pairing code (API-level precise error).
  const dup = await api(pageB, 'POST', '/api/nodes/pairing/claim', { code });
  check('B rejects reuse of consumed pairing code', !dup.ok && errCode(dup) === 'PAIRING_ALREADY_USED', `${dup.status} ${errCode(dup)} ${errMessage(dup)}`);
  const dupConfirm = await api(pageB, 'POST', '/api/nodes/pairing/confirm', { code });
  check('B confirm rejects consumed pairing code', !dupConfirm.ok && ['PAIRING_ALREADY_USED', 'PAIRING_EXPIRED'].includes(errCode(dupConfirm)), `${dupConfirm.status} ${errCode(dupConfirm)} ${errMessage(dupConfirm)}`);

  saveState({ gatewayUrl, code, nodeId: node.id, nodeName: node.name });
}

async function phaseDisconnectReconnect() {
  const state = loadState();
  pageA = await newPage(A_UI);
  pageB = await newPage(B_UI);
  await openNodesPage(pageA, A_UI);
  await pageB.goto(`${B_UI}/nodes`, { waitUntil: 'domcontentloaded' });
  await pageB.waitForSelector('[data-testid="nodes-mode-pill"]', { timeout: 20000 });
  await pageA.waitForSelector('[data-testid="node-join-card"][data-state="connected"]', { timeout: 20000 });
  await pageA.click('[data-testid="node-join-disconnect-button"]');
  await pageA.waitForSelector('[data-testid="node-join-confirm-dialog"]', { timeout: 5000 });
  await pageA.click('[data-testid="node-join-disconnect-confirm"]');
  const disc = await waitFor(
    async () => {
      const r = await api(pageA, 'GET', '/api/node-join/status');
      if (r.json?.state === 'disconnected' && r.json?.paired === true && r.json?.connected === false) return r.json;
      return null;
    },
    10000,
    'A status disconnected (paired kept)',
  );
  check('A disconnect keeps credentials and stops connection', disc.state === 'disconnected' && disc.paired === true, JSON.stringify({ state: disc.state, paired: disc.paired }));
  await waitFor(
    async () => {
      const list = await nodesList(pageB);
      const n = list.find((x) => x.id === state.nodeId);
      return n && n.online === false && n.status === 'offline';
    },
    12000,
    'B sees node offline after A disconnect',
  );
  check('B marks node A offline after A disconnects', true);

  await pageA.waitForSelector('[data-testid="node-join-card"][data-state="disconnected"]', { timeout: 10000 });
  await pageA.click('[data-testid="node-join-reconnect-button"]');
  await waitFor(
    async () => {
      const r = await api(pageA, 'GET', '/api/node-join/status');
      return r.json?.state === 'online' && r.json?.connected === true;
    },
    15000,
    'A status online after reconnect',
  );
  await waitFor(
    async () => {
      const list = await nodesList(pageB);
      const n = list.find((x) => x.id === state.nodeId);
      return n && n.online === true && n.status === 'online';
    },
    15000,
    'B sees node online after A reconnect',
  );
  check('A reconnect restores online state on both sides', true);
}

async function phaseVerifyAutoResume() {
  const state = loadState();
  pageA = await newPage(A_UI);
  pageB = await newPage(B_UI);
  await pageA.goto(`${A_UI}/nodes`, { waitUntil: 'domcontentloaded' });
  await pageA.waitForSelector('[data-testid="nodes-mode-pill"]', { timeout: 20000 });
  await pageB.goto(`${B_UI}/nodes`, { waitUntil: 'domcontentloaded' });
  await pageB.waitForSelector('[data-testid="nodes-mode-pill"]', { timeout: 20000 });
  await waitFor(
    async () => {
      const r = await api(pageA, 'GET', '/api/node-join/status');
      return r.json?.state === 'online' && r.json?.connected === true && r.json?.node_id === state.nodeId;
    },
    25000,
    'A auto-resumed online after restart',
  );
  check('A auto-resumes pairing after server restart (no re-pairing)', true);
  await waitFor(
    async () => {
      const list = await nodesList(pageB);
      const n = list.find((x) => x.id === state.nodeId);
      return n && n.online === true && n.status === 'online';
    },
    20000,
    'B sees auto-resumed node online',
  );
  check('B sees node online again after A restart', true);
  await openNodesPage(pageA, A_UI);
  await pageA.waitForSelector('[data-testid="node-join-card"][data-state="connected"]', { timeout: 15000 });
  check('A node-join card shows connected after restart', true);
}

async function phaseTasks() {
  const state = loadState();
  const runId = Date.now().toString(36);
  const marker1 = `E2E_MARKER1_${runId}`;
  const marker2 = `E2E_MARKER2_${runId}`;
  pageB = await newPage(B_UI);
  pageA = await newPage(A_UI);
  await openNodesPage(pageB, B_UI);

  // Seed a project fixture via API (project has no repo; task workspace is no_repo).
  const projectName = `E2E Project ${runId}`;
  const proj = await api(pageB, 'POST', '/api/projects', { name: projectName, description: 'e2e node join project' });
  const projectId = proj.json?.id ?? proj.json?.project?.id;
  check('B created project fixture', proj.ok && !!projectId, `${proj.status} id=${projectId}`);

  // Create Bot through the real UI, pinned to run node A.
  await pageB.goto(`${B_UI}/sessions`, { waitUntil: 'domcontentloaded' });
  await pageB.waitForSelector('[data-testid="bot-sidebar-section"]', { timeout: 20000 });
  await pageB.click('[data-testid="bot-sidebar-create-menu-trigger"]');
  await pageB.click('[data-testid="bot-sidebar-new-bot"]');
  await pageB.waitForSelector('#bot-name', { timeout: 10000 });
  const botName = `E2E Node Bot ${runId}`;
  await pageB.fill('#bot-name', botName);
  await pageB.click('[data-testid="bot-node-select"]');
  await pageB.getByRole('option', { name: new RegExp(`^${state.nodeName}`) }).click();
  await pageB.locator('[role="dialog"] button[type="submit"]').click();
  await pageB.waitForSelector('#bot-name', { state: 'hidden', timeout: 20000 });
  const bot = await waitFor(
    async () => {
      const r = await api(pageB, 'GET', '/api/bots');
      const arr = Array.isArray(r.json) ? r.json : (r.json?.bots ?? []);
      return arr.find((b) => b.name === botName);
    },
    15000,
    'bot created via UI appears in API',
  );
  const botNodeId = bot.node_id ?? bot.node?.id ?? null;
  check('B Bot created via UI pinned to node A', String(botNodeId) === String(state.nodeId), `bot=${bot.id} node_id=${botNodeId} expected=${state.nodeId}`);

  // Task 1: run on node A and verify execution + MCP through gateway.
  const task1 = await createTaskViaUI(pageB, bot.id, {
    title: `E2E Remote Task ${marker1}`,
    description: `Run on node A. E2E_MCP_MARKER=${marker1}`,
    projectName,
  });
  const t1Detail = await api(pageB, 'GET', `/api/bots/${bot.id}/sessions/${task1}`);
  const meta1 = parseMetadata(t1Detail.json);
  check(
    'task 1 selected execution node A (metadata)',
    String(meta1?.execution_node?.node_id) === String(state.nodeId) && meta1?.execution_node?.reason === 'bot_node',
    JSON.stringify(meta1?.execution_node || {}),
  );
  await pageB.waitForSelector('[data-testid="bot-context-task-node"]', { timeout: 20000 });
  const taskNodeText = await pageB.locator('[data-testid="bot-context-task-node"]').innerText();
  check('task 1 page shows execution node A tag', taskNodeText.includes(state.nodeName), taskNodeText);
  await pageB.waitForSelector('[data-testid="bot-context-bar"]', { timeout: 20000 });
  await clickStartTask(pageB);
  const done1 = await waitTaskStatus(pageB, bot.id, task1, ['done', 'failed'], 40000);
  check('task 1 started from B UI reaches done status', done1.status === 'done', `status=${done1.status} reason=${done1.status_reason || ''}`);
  await assertTaskExecutedOnA({ marker: marker1, taskId: task1, botId: bot.id, gatewayUrl: state.gatewayUrl, label: 'task 1' });

  // Task 2: created now (queued), started later while A is offline, then retried after reconnect.
  const task2 = await createTaskViaUI(pageB, bot.id, {
    title: `E2E Offline Retry Task ${marker2}`,
    description: `Wait for offline retry. E2E_MCP_MARKER=${marker2}`,
    projectName,
  });
  const t2Detail = await api(pageB, 'GET', `/api/bots/${bot.id}/sessions/${task2}`);
  check('task 2 starts queued on node A', t2Detail.json?.status === 'queued' && String(parseMetadata(t2Detail.json)?.execution_node?.node_id) === String(state.nodeId), `status=${t2Detail.json?.status}`);

  saveState({ projectName, projectId, botId: bot.id, botName, task1, task2, marker1, marker2 });
}

async function phaseOfflineTask() {
  const state = loadState();
  pageB = await newPage(B_UI);
  await pageB.goto(`${B_UI}/nodes`, { waitUntil: 'domcontentloaded' });
  await pageB.waitForSelector('[data-testid="nodes-mode-pill"]', { timeout: 20000 });
  const offline = await waitFor(
    async () => {
      const list = await nodesList(pageB);
      const n = list.find((x) => x.id === state.nodeId);
      return n && n.online === false && n.status === 'offline' ? n : null;
    },
    15000,
    'B sees node A offline while container stopped',
  );
  check('B nodes API marks node A offline while A stopped', offline.status === 'offline', JSON.stringify({ status: offline.status, online: offline.online }));
  await pageB.goto(`${B_UI}/nodes`, { waitUntil: 'domcontentloaded' });
  await pageB.waitForSelector(`[data-testid="node-card-${state.nodeId}"]`, { timeout: 15000 });
  const card = await pageB.locator(`[data-testid="node-card-${state.nodeId}"]`).innerText();
  check('B nodes page shows A offline', /offline/i.test(card) || (await pageB.locator(`[data-testid="node-badge-offline-${state.nodeId}"]`).count()) === 1, card.replace(/\s+/g, ' ').slice(0, 200));

  // Attempting to start task 2 while the assigned node is offline must fail
  // cleanly (no local fallback, no silent migration) and park the task queued.
  await pageB.goto(`${B_UI}/sessions/${state.task2}`, { waitUntil: 'domcontentloaded' });
  await pageB.waitForSelector('[data-testid="bot-context-bar"]', { timeout: 20000 });
  await clickStartTask(pageB);
  let toastSeen = false;
  try {
    await pageB.getByText(/Failed to start task/i).first().waitFor({ state: 'visible', timeout: 8000 });
    toastSeen = true;
  } catch {}
  check('B UI shows start-task failure toast for offline node', toastSeen);

  const direct = await api(pageB, 'POST', `/api/bots/${state.botId}/sessions/${state.task2}/start`, {});
  check('B API rejects start on offline node with NODE_OFFLINE', direct.status === 409 && errCode(direct) === 'NODE_OFFLINE', `${direct.status} ${errCode(direct)} ${errMessage(direct)}`);
  const after = await api(pageB, 'GET', `/api/bots/${state.botId}/sessions/${state.task2}`);
  const meta = parseMetadata(after.json);
  check(
    'task 2 remains queued waiting_node_offline (no local fallback)',
    after.json?.status === 'queued' && meta?.execution_node?.state === 'waiting_node_offline',
    `status=${after.json?.status} exec=${JSON.stringify(meta?.execution_node || {})}`,
  );
  // No A execution result exists for task 2 yet.
  check('task 2 not executed locally on B during offline', findTaskDirInA(state.task2) === null, 'no A workspace yet');
}

async function phaseReconnectTask2() {
  const state = loadState();
  pageA = await newPage(A_UI);
  pageB = await newPage(B_UI);
  await pageA.goto(`${A_UI}/nodes`, { waitUntil: 'domcontentloaded' });
  await pageA.waitForSelector('[data-testid="nodes-mode-pill"]', { timeout: 20000 });
  await pageB.goto(`${B_UI}/nodes`, { waitUntil: 'domcontentloaded' });
  await pageB.waitForSelector('[data-testid="nodes-mode-pill"]', { timeout: 20000 });
  await waitFor(
    async () => {
      const r = await api(pageA, 'GET', '/api/node-join/status');
      return r.json?.state === 'online' && r.json?.connected === true;
    },
    30000,
    'A auto-resumed online after container start',
  );
  check('A auto-resumes online after container restart', true);
  await waitFor(
    async () => {
      const list = await nodesList(pageB);
      const n = list.find((x) => x.id === state.nodeId);
      return n && n.online === true;
    },
    20000,
    'B sees A online after container start',
  );
  check('B marks node A online after reconnect', true);

  await pageB.goto(`${B_UI}/sessions/${state.task2}`, { waitUntil: 'domcontentloaded' });
  await pageB.waitForSelector('[data-testid="bot-context-bar"]', { timeout: 20000 });
  await clickStartTask(pageB);
  const done2 = await waitTaskStatus(pageB, state.botId, state.task2, ['done', 'failed'], 40000);
  check('task 2 starts successfully after node reconnect', done2.status === 'done', `status=${done2.status} reason=${done2.status_reason || ''}`);
  await assertTaskExecutedOnA({
    marker: state.marker2,
    taskId: state.task2,
    botId: state.botId,
    gatewayUrl: state.gatewayUrl,
    label: 'task 2',
  });
}

async function phaseLeave() {
  const state = loadState();
  pageA = await newPage(A_UI);
  pageB = await newPage(B_UI);
  await openNodesPage(pageA, A_UI);
  await pageB.goto(`${B_UI}/nodes`, { waitUntil: 'domcontentloaded' });
  await pageB.waitForSelector('[data-testid="nodes-mode-pill"]', { timeout: 20000 });
  await pageA.waitForSelector('[data-testid="node-join-card"][data-state="connected"]', { timeout: 20000 });
  await pageA.click('[data-testid="node-join-leave-button"]');
  await pageA.waitForSelector('[data-testid="node-join-confirm-dialog"]', { timeout: 5000 });
  await pageA.click('[data-testid="node-join-leave-confirm"]');
  const left = await waitFor(
    async () => {
      const r = await api(pageA, 'GET', '/api/node-join/status');
      if (r.json?.state === 'idle' && r.json?.paired === false && r.json?.connected === false) return r.json;
      return null;
    },
    10000,
    'A status idle after leave',
  );
  check('A UI leave clears pairing and disconnects', left.state === 'idle' && left.paired === false, JSON.stringify({ state: left.state, paired: left.paired }));
  await waitFor(
    async () => {
      const list = await nodesList(pageB);
      const n = list.find((x) => x.id === state.nodeId);
      return n && n.online === false && n.status === 'offline';
    },
    12000,
    'B sees node A offline after leave',
  );
  check('B marks node A offline after A leaves', true);
}

async function main() {
  const phase = process.argv[2] || 'consent';
  const phases = {
    consent: phaseConsent,
    'start-expired-pairing': phaseStartExpiredPairing,
    'claim-expired': phaseClaimExpired,
    pair: phasePair,
    'disconnect-reconnect': phaseDisconnectReconnect,
    'verify-auto-resume': phaseVerifyAutoResume,
    tasks: phaseTasks,
    'offline-task': phaseOfflineTask,
    'reconnect-task2': phaseReconnectTask2,
    leave: phaseLeave,
  };
  const fn = phases[phase];
  if (!fn) throw new Error(`unknown phase ${phase}`);
  fs.mkdirSync(REPORTS, { recursive: true });
  browser = await chromium.launch({
    executablePath: CHROMIUM,
    headless: true,
    args: ['--no-sandbox', '--disable-dev-shm-usage', '--disable-gpu'],
  });
  let fatal = null;
  try {
    await fn();
  } catch (e) {
    fatal = e;
    check(`${phase} completed without fatal error`, false, e.stack || e.message);
    for (const [name, page] of [['a', pageA], ['b', pageB]]) {
      if (!page) continue;
      try {
        await page.screenshot({ path: path.join(REPORTS, `failure-${phase}-${name}.png`), fullPage: true });
      } catch {}
    }
  } finally {
    try {
      await browser.close();
    } catch {}
  }
  const failed = RESULTS.filter((r) => !r.ok);
  const out = {
    phase,
    startedAt: new Date().toISOString(),
    fatal: fatal ? String(fatal.stack || fatal) : null,
    passed: RESULTS.filter((r) => r.ok && !r.info).length,
    failed: failed.length,
    results: RESULTS,
  };
  fs.writeFileSync(path.join(REPORTS, `results-${phase}.json`), JSON.stringify(out, null, 2));
  console.log(`\n=== phase ${phase}: ${out.passed} passed, ${out.failed} failed${fatal ? ' (FATAL)' : ''} ===`);
  if (failed.length > 0 || fatal) process.exit(1);
}

main().catch((e) => {
  console.error(e);
  process.exit(1);
});
