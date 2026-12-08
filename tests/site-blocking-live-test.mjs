import assert from 'node:assert/strict';
import {randomUUID} from 'node:crypto';
import {once} from 'node:events';
import {mkdtemp, mkdir, rm, writeFile} from 'node:fs/promises';
import {createServer} from 'node:http';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import test from 'node:test';
import puppeteer from 'puppeteer-core';
import {createBrowserAdapter, createEngineRouter, createSiteBlockingDriver} from '../res/browser-helper/dist/index.js';

const selectedHost = 'selected.localhost';
const controlHost = 'control.localhost';
const trackerHost = 'tracker.localhost';
const hostnames = [selectedHost, controlHost, trackerHost];
const extensionID = 'site-blocking-acceptance@cymonkey.test';

async function openExtension(browser, firefox, directory, uuid) {
  await mkdir(directory);
  const manifest = {
    manifest_version: 3,
    name: 'Cymonkey site blocking acceptance',
    version: '1.0',
    permissions: ['tabs', 'storage', 'declarativeNetRequest'],
    ...(firefox ? {browser_specific_settings: {gecko: {
      id: extensionID,
      data_collection_permissions: {required: ['none']},
    }}} : {}),
  };
  await writeFile(join(directory, 'manifest.json'), JSON.stringify(manifest));
  await writeFile(join(directory, 'host.html'), '<!doctype html><title>Cymonkey site blocking host</title>');
  const id = await browser.installExtension(directory);
  const host = await browser.newPage();
  if (firefox) {
    assert.equal(id, extensionID);
    // BiDi does not publish the normal Puppeteer navigation events for extension pages.
    await host.mainFrame().browsingContext.navigate(`moz-extension://${uuid}/host.html`, 'interactive');
  } else {
    await host.goto(`chrome-extension://${id}/host.html`, {waitUntil: 'domcontentloaded', timeout: 10000});
  }
  return host;
}

async function testRequest(page, url) {
  return page.evaluate(async requestURL => {
    try {
      const response = await fetch(requestURL, {cache: 'no-store'});
      return {status: response.status, body: await response.text()};
    } catch (error) {
      return {error: error.name};
    }
  }, url);
}

for (const product of ['chrome', 'firefox']) {
  test(`${product} blocks the real tracker request only for the enabled site`, {timeout: 60000}, async t => {
    const firefox = product === 'firefox';
    const binaryEnv = firefox ? 'CYMONKEY_FIREFOX_BIN' : 'CYMONKEY_CHROME_BIN';
    const executablePath = process.env[binaryEnv];
    assert.ok(executablePath, `set ${binaryEnv}`);
    const temporary = await mkdtemp(join(tmpdir(), `cymonkey-site-blocking-${product}-`));
    const trackerOrigins = [];
    const server = createServer((request, response) => {
      const url = new URL(request.url, 'http://fixture.localhost');
      if (url.pathname === '/tracker') {
        trackerOrigins.push(request.headers.origin);
        response.writeHead(200, {
          'Content-Type': 'text/plain; charset=utf-8',
          'Access-Control-Allow-Origin': '*',
          'Cache-Control': 'no-store',
        }).end('tracker received');
        return;
      }
      response.writeHead(200, {'Content-Type': 'text/html; charset=utf-8'})
        .end('<!doctype html><title>Site blocking fixture</title>');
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
    const selectedURL = `http://${selectedHost}:${port}/site`;
    const controlURL = `http://${controlHost}:${port}/site`;
    const trackerURL = `http://${trackerHost}:${port}/tracker`;

    const uuid = randomUUID();
    const options = {browser: product, executablePath, headless: true, userDataDir: join(temporary, 'profile')};
    browser = await puppeteer.launch(firefox ? {
      ...options,
      // Required by Firefox BiDi for navigating to the temporary extension's own page.
      env: {...process.env, MOZ_REMOTE_ALLOW_SYSTEM_ACCESS: '1'},
      extraPrefsFirefox: {
        'extensions.webextensions.uuids': JSON.stringify({[extensionID]: uuid}),
        'network.dns.localDomains': hostnames.join(','),
        'network.proxy.type': 0,
      },
    } : {
      ...options,
      pipe: true,
      enableExtensions: true,
      args: ['--no-proxy-server', `--host-resolver-rules=${hostnames.map(name => `MAP ${name} 127.0.0.1`).join(', ')}`],
    });
    t.diagnostic(await browser.version());

    const host = await openExtension(browser, firefox, join(temporary, 'extension'), uuid);
    const selected = await browser.newPage();
    const control = await browser.newPage();
    await selected.goto(selectedURL, {waitUntil: 'domcontentloaded', timeout: 10000});
    await control.goto(controlURL, {waitUntil: 'domcontentloaded', timeout: 10000});
    assert.equal(selected.url(), selectedURL);
    assert.equal(control.url(), controlURL);

    const tabId = await host.evaluate(async url =>
      (await (globalThis.browser ?? globalThis.chrome).tabs.query({})).find(tab => tab.url === url)?.id, selectedURL);
    assert.ok(Number.isInteger(tabId), 'the fixture extension discovered the selected tab');
    const tabs = {
      get: id => host.evaluate(value => (globalThis.browser ?? globalThis.chrome).tabs.get(value), id),
    };
    const storage = {
      get: keys => host.evaluate(value => (globalThis.browser ?? globalThis.chrome).storage.local.get(value), keys),
      set: values => host.evaluate(value => (globalThis.browser ?? globalThis.chrome).storage.local.set(value), values),
    };
    const network = {
      getDynamicRules: () => host.evaluate(() => (globalThis.browser ?? globalThis.chrome).declarativeNetRequest.getDynamicRules()),
      updateDynamicRules: action => host.evaluate(value =>
        (globalThis.browser ?? globalThis.chrome).declarativeNetRequest.updateDynamicRules(value), action),
    };
    const adapter = createBrowserAdapter({storage, network});
    const siteBlocking = createSiteBlockingDriver({tabs, adapter, trackerDomains: [trackerHost]});
    const {browserFeatures} = createEngineRouter({
      tabs: {resolve: ({tabId: id}) => tabs.get(id), send: assert.fail},
      executeMainWorld: assert.fail,
      siteBlocking,
      browserFeatures: {browser: product, authorize: request =>
        request.feature === 'siteBlocking' && request.target.tabId === tabId && request.target.url === selectedURL},
    });
    const target = {tabId, url: selectedURL};
    const ready = enabled => ({status: 'ready', implementation: 'native', enabled});
    const reachesServer = async page => {
      const previousHits = trackerOrigins.length;
      assert.deepEqual(await testRequest(page, trackerURL), {status: 200, body: 'tracker received'});
      assert.deepEqual(trackerOrigins.slice(previousHits), [new URL(page.url()).origin]);
    };

    assert.deepEqual((await browserFeatures.describe(target)).siteBlocking, ready(false));
    await reachesServer(selected);

    assert.deepEqual(await browserFeatures.set(target, 'siteBlocking', true), ready(true));
    assert.ok((await network.getDynamicRules()).some(rule =>
      rule.action.type === 'block' && rule.condition.initiatorDomains?.includes(selectedHost) &&
      rule.condition.requestDomains?.includes(trackerHost)), 'the browser has an active site-scoped tracker rule');
    await selected.reload({waitUntil: 'domcontentloaded', timeout: 10000});
    assert.deepEqual((await browserFeatures.describe(target)).siteBlocking, ready(true));
    const previousHits = trackerOrigins.length;
    assert.deepEqual(await testRequest(selected, trackerURL), {error: 'TypeError'});
    assert.equal(trackerOrigins.length, previousHits, 'the blocked request did not reach the server');
    await reachesServer(control);

    assert.deepEqual(await browserFeatures.set(target, 'siteBlocking', false), ready(false));
    assert.deepEqual((await browserFeatures.describe(target)).siteBlocking, ready(false));
    await reachesServer(selected);
    t.diagnostic('Tracker reached the server with blocking off, was blocked with it on, and reached it from the control site');
  });
}
