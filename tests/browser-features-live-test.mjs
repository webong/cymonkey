import assert from 'node:assert/strict';
import {randomUUID} from 'node:crypto';
import {once} from 'node:events';
import {mkdtemp, mkdir, rm, writeFile} from 'node:fs/promises';
import {createServer} from 'node:http';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import test from 'node:test';
import puppeteer from 'puppeteer-core';
import {
  createDarkReaderDriver,
  createEngineRouter,
  createFirefoxReaderView,
  toggleDarkReaderPopup,
} from '../res/browser-helper/dist/index.js';

const title = 'The garden after rain';
const articleMarker = 'The copper rain gauge held twelve millimetres of water.';
const navigationMarker = 'Fixture navigation marker';
const articleText = `${articleMarker} The gardeners measured the beds and planned the harvest. ` +
  'Fresh herbs grew along the walkway beside the greenhouse. A row of water tanks caught the ' +
  'spill from each afternoon storm and kept the vegetables fresh until the next morning.';
const html = `<!doctype html><html lang="en"><title>${title}</title>
  <body style="background:white;color:black"><nav>${navigationMarker}</nav><main><article>
  <h1>${title}</h1>${Array.from({length: 4}, () => `<p>${articleText}</p>`).join('')}
  </article></main></body></html>`;

// The real extensions are supplied by the caller. Each browser receives a fresh profile.
function required(name) {
  const value = process.env[name];
  assert.ok(value, `set ${name}`);
  return value;
}

async function fromChrome(browser, pages, readerId, darkId) {
  const extension = (await browser.extensions()).get(readerId);
  assert.ok(extension, 'Chrome Reader View is installed in the test profile');
  const isReader = url => url.startsWith(`chrome-extension://${readerId}/data/reader/index.html?`);
  const get = async id => ({available: true, enabled: isReader(pages.get(id).url())});
  return {
    readerId,
    readTab: async id => {
      const page = pages.get(id);
      return page && !page.isClosed() ? {id, url: page.url()} : undefined;
    },
    reader: {get, async set(id, enabled, check) {
      const page = pages.get(id);
      await page.bringToFront();
      await check(page.url());
      await page.triggerExtensionAction(extension);
      await page.waitForFunction((extensionId, expected) =>
        location.href.startsWith(`chrome-extension://${extensionId}/data/reader/index.html?`) === expected,
      {timeout: 7000}, readerId, enabled);
      return get(id);
    }},
    popupURL: `chrome-extension://${darkId}/ui/popup/index.html`,
    navigate: (page, url) => page.goto(url, {waitUntil: 'domcontentloaded', timeout: 10000}),
    reloadPopup: popup => popup.reload(),
  };
}

async function firefoxHost(browser, directory, hostId, hostUUID, darkUUID) {
  const manifest = {
    manifest_version: 2,
    name: 'Cymonkey browser feature acceptance host',
    version: '1.0',
    browser_specific_settings: {gecko: {id: hostId}},
    permissions: ['tabs'],
  };
  await mkdir(directory);
  await writeFile(join(directory, 'manifest.json'), JSON.stringify(manifest));
  await writeFile(join(directory, 'host.html'), '<!doctype html><title>Cymonkey acceptance host</title>');
  assert.equal(await browser.installExtension(directory), hostId);
  assert.equal(await browser.installExtension(required('CYMONKEY_FIREFOX_DARK_READER_XPI')), 'addon@darkreader.org');

  const host = await browser.newPage();
  // Firefox's transport does not publish normal navigation events for extension pages.
  const navigate = (page, url) => page.mainFrame().browsingContext.navigate(url, 'interactive');
  await navigate(host, `moz-extension://${hostUUID}/host.html`);
  const readTab = id => host.evaluate(tabId => browser.tabs.get(tabId), id);
  return {
    readTab,
    tabId: url => host.evaluate(async expected =>
      (await browser.tabs.query({})).find(tab => tab.url === expected)?.id, url),
    waitForReader: id => host.waitForFunction(async tabId => (await browser.tabs.get(tabId)).isArticle,
      {timeout: 7000}, id),
    reader: createFirefoxReaderView({
      get: readTab,
      toggleReaderMode: id => host.evaluate(tabId => browser.tabs.toggleReaderMode(tabId), id),
    }),
    popupURL: `moz-extension://${darkUUID}/ui/popup/index.html`,
    navigate,
    reloadPopup: page => page.mainFrame().browsingContext.reload({wait: 'interactive'}),
  };
}

async function checkReaderContent(page, firefox) {
  const article = firefox ? page : await (await page.waitForSelector('#content iframe')).contentFrame();
  assert.ok(article, 'reader rendering surface is present');
  await article.waitForFunction(text => document.body?.innerText.includes(text), {timeout: 7000}, articleMarker);
  const rendered = await article.evaluate(() => document.body.innerText);
  assert.ok(rendered.includes(title), 'reader displays the article heading');
  assert.ok(!rendered.includes(navigationMarker), 'page navigation is absent in Reader View');
}

const hasTheme = page => page.evaluate(() => document.documentElement.hasAttribute('data-darkreader-mode'));
const background = page => page.$eval('body', body => getComputedStyle(body).backgroundColor);

for (const product of ['chrome', 'firefox']) {
  test(`${product} selected-tab Reader View and Dark Reader through the consuming-app API`, {timeout: 60000}, async t => {
    const firefox = product === 'firefox';
    const executablePath = required(firefox ? 'CYMONKEY_FIREFOX_BIN' : 'CYMONKEY_CHROME_BIN');
    const temporary = await mkdtemp(join(tmpdir(), `cymonkey-browser-features-${product}-`));
    const server = createServer((_request, response) => {
      response.setHeader('Content-Type', 'text/html; charset=utf-8');
      response.end(html);
    });
    let browser;
    t.after(async () => {
      try {
        await browser?.close();
      } finally {
        if (server.listening) await new Promise(resolve => server.close(resolve));
        await rm(temporary, {recursive: true, force: true});
      }
    });
    server.listen(0, '127.0.0.1');
    await once(server, 'listening');
    const {port} = server.address();
    const selectedURL = `http://127.0.0.1:${port}/article`;
    const otherURL = `http://localhost:${port}/control`;
    const hostId = 'feature-acceptance@cymonkey.test';
    const hostUUID = randomUUID();
    const darkUUID = randomUUID();
    const options = {browser: product, executablePath, headless: true, userDataDir: join(temporary, 'profile')};
    browser = await puppeteer.launch(firefox ? {
      ...options,
      // Opt in for this disposable WebDriver process. The test opens only known extension pages.
      env: {...process.env, MOZ_REMOTE_ALLOW_SYSTEM_ACCESS: '1'},
      extraPrefsFirefox: {'extensions.webextensions.uuids': JSON.stringify({[hostId]: hostUUID, 'addon@darkreader.org': darkUUID})},
    } : {...options, pipe: true, enableExtensions: true});
    t.diagnostic(await browser.version());

    const pages = new Map();
    const host = firefox
      ? await firefoxHost(browser, join(temporary, 'host-extension'), hostId, hostUUID, darkUUID)
      : await fromChrome(browser, pages,
        await browser.installExtension(required('CYMONKEY_CHROME_READER_VIEW_DIR')),
        await browser.installExtension(required('CYMONKEY_CHROME_DARK_READER_DIR')));
    const selected = await browser.newPage();
    const other = await browser.newPage();
    await selected.goto(selectedURL, {waitUntil: 'domcontentloaded', timeout: 10000});
    await other.goto(otherURL, {waitUntil: 'domcontentloaded', timeout: 10000});
    t.diagnostic('Loaded the selected article and the control site');
    const tabId = firefox ? await host.tabId(selectedURL) : 1;
    const otherId = firefox ? await host.tabId(otherURL) : 2;
    assert.ok(Number.isInteger(tabId) && Number.isInteger(otherId) && tabId !== otherId);
    pages.set(tabId, selected);
    pages.set(otherId, other);

    const popup = await browser.newPage();
    await host.navigate(popup, host.popupURL);
    t.diagnostic('Opened the installed Dark Reader popup');
    const darkMode = createDarkReaderDriver({
      async observe(id) {
        const tab = await host.readTab(id);
        const available = Boolean(tab && /^https?:/.test(tab.url) && !popup.isClosed());
        return {available, enabled: available && await hasTheme(pages.get(id)), url: tab?.url ?? ''};
      },
      async toggleSite(id, origin) {
        const {url} = await host.readTab(id);
        assert.equal(new URL(url).origin, origin);
        await pages.get(id).bringToFront();
        await host.reloadPopup(popup);
        const site = new URL(origin).host;
        try {
          await popup.waitForFunction(expected => document.querySelector('.site-toggle')?.innerText.trim()
            .replace(/[\u200b\u00ad]/g, '') === expected, {polling: 100, timeout: 7000}, site);
        } catch (error) {
          const shown = await popup.evaluate(() => document.querySelector('.site-toggle')?.innerText);
          throw new Error(`Dark Reader popup showed ${JSON.stringify(shown)} while expecting ${site}`, {cause: error});
        }
        assert.equal((await host.readTab(id)).url, url);
        const document = await popup.evaluateHandle(() => globalThis.document);
        try {
          await popup.evaluate(toggleDarkReaderPopup, document, origin, host.popupURL);
        } finally {
          await document.dispose();
        }
      },
    });

    let allowed = true;
    const {browserFeatures: app} = createEngineRouter({
      tabs: {
        resolve: async ({tabId: id}) => host.readTab(id),
        send: assert.fail,
      },
      executeMainWorld: assert.fail,
      readerView: host.reader,
      darkMode,
      browserFeatures: {browser: product, authorize: () => allowed, chromeReaderExtensionId: host.readerId},
    });
    const target = {tabId, url: selectedURL};
    const reader = enabled => ({status: 'ready', implementation: firefox ? 'native' : 'extension', enabled});
    const dark = enabled => ({status: 'ready', implementation: 'extension', enabled});
    await selected.waitForSelector('html[data-darkreader-mode]');
    await other.waitForSelector('html[data-darkreader-mode]');
    await selected.bringToFront();
    await host.waitForReader?.(tabId);
    const otherBackground = await background(other);
    assert.deepEqual(await app.describe(target), {reader: reader(false), darkMode: dark(true)});
    t.diagnostic('Discovered Reader View and Dark Reader in the selected tab');

    assert.deepEqual(await app.set(target, 'reader', true), reader(true));
    await checkReaderContent(selected, firefox);
    assert.equal((await host.readTab(otherId)).url, otherURL);
    assert.deepEqual(await app.set(target, 'reader', false), reader(false));
    await selected.waitForFunction(marker => document.body?.innerText.includes(marker), {}, navigationMarker);
    assert.equal((await host.readTab(tabId)).url, selectedURL);
    t.diagnostic('Enabled Reader View, checked the rendered article, then restored the source page');

    for (const enabled of [false, true]) {
      assert.deepEqual(await app.set(target, 'darkMode', enabled), dark(enabled));
      await selected.waitForFunction(expected =>
        (getComputedStyle(document.body).backgroundColor !== 'rgb(255, 255, 255)') === expected,
      {timeout: 7000}, enabled);
      assert.equal(await hasTheme(other), true);
      assert.equal(await background(other), otherBackground);
      t.diagnostic(`Dark Reader ${enabled ? 'enabled' : 'disabled'} with observed background ${await background(selected)}`);
    }
    allowed = false;
    assert.deepEqual(await app.set(target, 'darkMode', false), {status: 'denied'});
    assert.equal(await hasTheme(selected), true);
    allowed = true;
    const navigatedURL = `${otherURL}?navigated=1`;
    await host.navigate(selected, navigatedURL);
    assert.equal((await host.readTab(tabId)).url, navigatedURL);
    assert.deepEqual(await app.set(target, 'darkMode', false), {status: 'stale-target'});
    assert.equal(await hasTheme(other), true);
  });
}
