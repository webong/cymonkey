import assert from 'node:assert/strict';
import test from 'node:test';
import {createBrowserAdapter, createEngineRouter, createSiteBlockingDriver, createTabRouter} from '../dist/index.js';

const selected = {tabId: 17, url: 'https://selected.example/story'};
const control = {tabId: 23, url: 'https://notselected.example/control'};
const sameSite = {tabId: 24, url: 'http://selected.example:8080/another-page'};
const subdomain = {tabId: 25, url: 'https://news.selected.example/'};
const native = enabled => ({status: 'ready', implementation: 'native', enabled});

function setup({authorize = () => true} = {}) {
  const openTabs = new Map([selected, control, sameSite, subdomain].map(({tabId, url}, index) =>
    [tabId, {id: tabId, url, windowId: index === 0 ? 1 : 2}]));
  const tabAPI = {get: async id => openTabs.get(id), query: assert.fail, sendMessage: assert.fail};
  const records = new Map();
  const rules = new Map();
  const updates = [];
  let beforeRead = () => {};
  const adapter = createBrowserAdapter({
    storage: {
      async get(keys) { return Object.fromEntries([keys].flat().map(key => [key, records.get(key)])); },
      async set(values) {
        for (const [key, value] of Object.entries(values)) records.set(key, value);
      },
    },
    network: {
      async getDynamicRules() {
        beforeRead();
        return [...rules.values()];
      },
      async updateDynamicRules(changes) {
        updates.push(changes);
        for (const id of changes.removeRuleIds) rules.delete(id);
        for (const rule of changes.addRules ?? []) rules.set(rule.id, rule);
      },
    },
  });
  const router = createEngineRouter({
    tabs: createTabRouter({tabs: tabAPI}),
    siteBlocking: createSiteBlockingDriver({tabs: tabAPI, adapter, trackerDomains: ['tracker.example', 'Ads.Example']}),
    executeMainWorld: assert.fail,
    browserFeatures: {browser: 'chrome', authorize, prepareExtension: assert.fail},
  });
  return {
    adapter, openTabs, router, rules, updates,
    features: router.browserFeatures,
    beforeRuleRead(callback) { beforeRead = callback; },
  };
}

test('site blocking is shared by hostname across windows and preserves unrelated rules', async t => {
  t.mock.method(crypto, 'getRandomValues', values => {
    values[0] = 6;
    return values;
  });
  const {adapter, features, rules} = setup();
  const condition = {
    initiatorDomains: ['selected.example'],
    requestDomains: ['ads.example', 'tracker.example'],
    domainType: 'thirdParty',
    excludedResourceTypes: ['main_frame'],
  };
  const unrelated = [{id: 1, action: {type: 'block'}, condition}, {id: 2, action: {type: 'block'}, condition}];
  await adapter.network.install('other-owner', [unrelated[0]]);
  rules.set(unrelated[1].id, unrelated[1]);

  assert.deepEqual((await features.describe(selected)).siteBlocking, native(false));
  assert.deepEqual(await features.set(selected, 'siteBlocking', true), native(true));
  assert.deepEqual((await features.describe(sameSite)).siteBlocking, native(true));
  assert.deepEqual((await features.describe(subdomain)).siteBlocking, native(true));
  assert.deepEqual((await features.describe(control)).siteBlocking, native(false));
  const ownedRules = await adapter.network.list('site-blocking');
  assert.equal(ownedRules.length, 1);
  const [owned] = ownedRules;
  assert.deepEqual(owned, {id: owned.id, action: {type: 'block'}, condition});
  assert.deepEqual(await features.set(sameSite, 'siteBlocking', false), native(false));
  assert.deepEqual((await features.describe(selected)).siteBlocking, native(false));
  assert.deepEqual([...rules.values()], unrelated);
});

test('turning on blocking for two sites concurrently preserves both settings', async () => {
  const {adapter, features} = setup();
  assert.deepEqual(await Promise.all([
    features.set(selected, 'siteBlocking', true),
    features.set(control, 'siteBlocking', true),
  ]), [native(true), native(true)]);
  const [rule] = await adapter.network.list('site-blocking');
  assert.deepEqual(rule.condition.initiatorDomains, ['notselected.example', 'selected.example']);
  assert.deepEqual(await features.set(selected, 'siteBlocking', false), native(false));
  assert.deepEqual((await features.describe(control)).siteBlocking, native(true));
});

test('a target change during the native registry read prevents the rule write', async () => {
  const {adapter, beforeRuleRead, features, openTabs, updates} = setup();
  const install = adapter.network.install;
  adapter.network.install = (...args) => {
    beforeRuleRead(() => { openTabs.get(selected.tabId).url = control.url; });
    return install(...args);
  };
  assert.deepEqual(await features.set(selected, 'siteBlocking', true), {status: 'stale-target'});
  assert.deepEqual(updates, []);
});

test('the guarded registry refuses to replace a native rule with no recorded owner', async () => {
  const {adapter, rules, updates} = setup();
  const original = {id: 1, action: {type: 'block'}, condition: {requestDomains: ['other.example']}};
  rules.set(original.id, original);
  await assert.rejects(adapter.network.install('site-blocking', [
    {...original, condition: {requestDomains: ['tracker.example']}},
  ], async () => {}), /outside the owner namespace/);
  assert.deepEqual([...rules.values()], [original]);
  assert.deepEqual(updates, []);
});

test('site blocking requires the host-authorized route before accessing native rules', async () => {
  const requests = [];
  const {beforeRuleRead, features, router, updates} = setup({
    authorize: request => { requests.push(request); return false; },
  });
  beforeRuleRead(assert.fail);
  assert.deepEqual(await features.set(selected, 'siteBlocking', true), {status: 'denied'});
  assert.deepEqual(requests, [{
    target: selected, feature: 'siteBlocking', browser: 'chrome', implementation: 'native',
    operation: 'set', enabled: true,
  }]);
  await assert.rejects(router.call({
    delivery: 'viewer', target: {tabId: selected.tabId},
    request: {method: 'act', params: {name: 'siteBlocking.set', input: {enabled: true}}},
  }), /unsupported viewer action/);
  assert.deepEqual(updates, []);
});
