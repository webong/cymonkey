import test from 'node:test';
import assert from 'node:assert/strict';
import {createDarkReaderDriver, createEngineRouter, createFirefoxReaderView, createTabRouter} from '../dist/index.js';

const selected = {tabId: 17, url: 'https://article.example/story'};
const other = {id: 23, url: 'https://control.example/story'};

function setup({browser = 'firefox', readerView, darkMode, authorize = () => true, prepareExtension, chromeReaderExtensionId} = {}) {
  const openTabs = new Map([[selected.tabId, {id: selected.tabId, url: selected.url}], [other.id, {...other}]]);
  const tabs = createTabRouter({
    tabs: {get: async id => openTabs.get(id), query: assert.fail, sendMessage: assert.fail},
  });
  const router = createEngineRouter({
    tabs, readerView, darkMode, executeMainWorld: assert.fail,
    browserFeatures: {browser, chromeReaderExtensionId, authorize, prepareExtension},
  });
  return {router, features: router.browserFeatures, openTabs};
}

test('a selected Firefox tab discovers, enables, and disables native Reader View', async () => {
  const state = new Map([[selected.tabId, false], [other.id, false]]);
  const toggled = [];
  const {features, openTabs} = setup({readerView: createFirefoxReaderView({
    get: async id => ({isArticle: true, isInReaderMode: state.get(id)}),
    toggleReaderMode: async id => {
      toggled.push(id);
      const enabled = !state.get(id);
      state.set(id, enabled);
      openTabs.get(id).url = enabled ? `about:reader?url=${encodeURIComponent(selected.url)}` : selected.url;
    },
  })});
  const native = enabled => ({status: 'ready', implementation: 'native', enabled});
  assert.deepEqual(await features.describe(selected), {reader: native(false), darkMode: {status: 'unavailable'}});
  assert.deepEqual(await Promise.all([
    features.set(selected, 'reader', true), features.set(selected, 'reader', true),
  ]), [native(true), native(true)]);
  assert.deepEqual((await features.describe(selected)).reader, native(true));
  assert.deepEqual(await features.set(selected, 'reader', false), native(false));
  assert.deepEqual(toggled, [selected.tabId, selected.tabId]);
  assert.deepEqual(openTabs.get(other.id), other);
  assert.equal(state.get(other.id), false);
});

test('Chrome recognizes the reviewed Reader View URL and rejects other extension and tab identities', async () => {
  const extensionId = 'abcdefghijklmnopabcdefghijklmnop';
  const {features, openTabs} = setup({
    browser: 'chrome', chromeReaderExtensionId: extensionId,
    readerView: {
      get: async id => {
        assert.equal(id, selected.tabId);
        return {available: true, enabled: true};
      },
      set: assert.fail,
    },
  });
  const readerURL = id => `chrome-extension://${id}/data/reader/index.html?url=${encodeURIComponent(selected.url)}`;
  const tab = openTabs.get(selected.tabId);
  tab.url = readerURL(extensionId);
  assert.deepEqual((await features.describe(selected)).reader, {status: 'ready', implementation: 'extension', enabled: true});
  tab.url = readerURL('pnmlkjihgfedcbaponmlkjihgfedcbap');
  assert.deepEqual(await features.set(selected, 'reader', false), {status: 'stale-target'});
  openTabs.set(selected.tabId, {...other, url: selected.url});
  assert.deepEqual(await features.set(selected, 'reader', false), {status: 'stale-target'});
  openTabs.delete(selected.tabId);
  assert.deepEqual(await features.set(selected, 'reader', false), {status: 'stale-target'});
  await assert.rejects(features.describe({url: selected.url}), /selected tab ID/);
  await assert.rejects(features.describe({tabId: selected.tabId, url: readerURL(extensionId)}), /original HTTP/);
});

test('denial prevents driver access and a target change during authorization prevents mutation', async () => {
  let permitted = false;
  const entered = Promise.withResolvers();
  const authorize = Promise.withResolvers();
  const {features, openTabs} = setup({
    darkMode: {get: assert.fail, set: assert.fail},
    authorize: request => {
      assert.deepEqual(request.target, selected);
      if (!permitted) return false;
      entered.resolve();
      return authorize.promise;
    },
  });
  assert.deepEqual(await features.set(selected, 'darkMode', true), {status: 'denied'});
  permitted = true;
  const pending = features.set(selected, 'darkMode', true);
  await entered.promise;
  openTabs.get(selected.tabId).url = other.url;
  authorize.resolve(true);
  assert.deepEqual(await pending, {status: 'stale-target'});
  assert.deepEqual(openTabs.get(other.id), other);
});

test('feature operations recheck the target after queued legacy viewer operations', async () => {
  const started = Promise.withResolvers();
  const finish = Promise.withResolvers();
  const {router, features, openTabs} = setup({
    darkMode: {
      get: async () => {
        started.resolve();
        await finish.promise;
        return {available: true, enabled: false};
      },
      set: assert.fail,
    },
    authorize: assert.fail,
  });
  const first = router.call({
    delivery: 'viewer', target: {tabId: selected.tabId}, request: {method: 'act', params: {name: 'darkMode.get'}},
  });
  await started.promise;
  const next = features.set(selected, 'darkMode', true);
  openTabs.get(selected.tabId).url = new URL('/next-story', selected.url).href;
  finish.resolve();
  assert.deepEqual(await first, {available: true, enabled: false});
  assert.deepEqual(await next, {status: 'stale-target'});
});

test('prepare an unavailable extension only when enabling it, then recheck the bound page', async () => {
  let preparation = 'denied';
  let prepared = false;
  let prepareCalls = 0;
  let toggles = 0;
  const {features, openTabs} = setup({
    darkMode: {
      get: async id => {
        assert.equal(id, selected.tabId);
        return {available: prepared, enabled: false};
      },
      set: async (id, enabled) => {
        assert.equal(id, selected.tabId);
        assert.equal(prepared, true);
        toggles += 1;
        return {available: true, enabled};
      },
    },
    prepareExtension: async request => {
      assert.deepEqual(request, {
        browser: 'firefox', target: selected, feature: 'darkMode', implementation: 'extension', operation: 'set', enabled: true,
      });
      prepareCalls += 1;
      if (preparation === 'navigate') openTabs.get(selected.tabId).url = other.url;
      prepared = preparation !== 'denied';
      return prepared ? 'ready' : 'denied';
    },
  });
  assert.deepEqual((await features.describe(selected)).darkMode, {status: 'unavailable'});
  assert.deepEqual(await features.set(selected, 'darkMode', false), {status: 'unavailable'});
  assert.equal(prepareCalls, 0);
  assert.deepEqual(await features.set(selected, 'darkMode', true), {status: 'denied'});
  assert.equal(toggles, 0);
  preparation = 'ready';
  assert.deepEqual(await features.set(selected, 'darkMode', true), {status: 'ready', implementation: 'extension', enabled: true});
  assert.equal(toggles, 1);
  prepared = false;
  preparation = 'navigate';
  assert.deepEqual(await features.set(selected, 'darkMode', true), {status: 'stale-target'});
  assert.equal(prepareCalls, 3);
  assert.equal(toggles, 1);
  assert.deepEqual(openTabs.get(other.id), other);
});

test('the Dark Reader driver checks the bound target after its pre-toggle observation', async () => {
  let observations = 0;
  const {features, openTabs} = setup({darkMode: createDarkReaderDriver({
    observe: async id => {
      assert.equal(id, selected.tabId);
      observations += 1;
      if (observations === 2) openTabs.get(id).url = other.url;
      return {available: true, enabled: false, url: selected.url};
    },
    toggleSite: assert.fail,
  })});
  assert.deepEqual(await features.set(selected, 'darkMode', true), {status: 'stale-target'});
  assert.equal(observations, 2);
  assert.deepEqual(openTabs.get(other.id), other);
});

test('the Dark Reader driver refuses a site that differs from the selected tab', async () => {
  const {features, openTabs} = setup({darkMode: createDarkReaderDriver({
    observe: async () => ({available: true, enabled: false, url: other.url}),
    toggleSite: assert.fail,
  })});
  assert.deepEqual(await features.set(selected, 'darkMode', true), {status: 'stale-target'});
  assert.equal(openTabs.get(selected.tabId).url, selected.url);
});
