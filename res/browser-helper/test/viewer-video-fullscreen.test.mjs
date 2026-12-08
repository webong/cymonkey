import test from 'node:test';
import assert from 'node:assert/strict';
import {createEngineRouter, createTabRouter} from '../dist/index.js';

const selected = {tabId: 17, url: 'https://video.example/watch', videoId: 'selected'};
const control = {tabId: 23, url: 'https://video.example/control', videoId: 'control'};
const stale = {status: 'stale-target'};
const unavailable = {status: 'unavailable'};
const ready = enabled => ({status: 'ready', implementation: 'native', enabled});

function setup({authorize = () => true, arm}) {
  const openTabs = new Map([selected, control].map(({tabId, url}) => [tabId, {id: tabId, url}]));
  const tabs = createTabRouter({
    tabs: {get: async id => openTabs.get(id), query: assert.fail, sendMessage: assert.fail},
  });
  const {videoFullscreen} = createEngineRouter({
    tabs,
    executeMainWorld: assert.fail,
    videoFullscreen: {authorize, arm},
  });
  return {videoFullscreen, openTabs};
}

function pendingBinding() {
  const {promise: result, resolve} = Promise.withResolvers();
  let cancellations = 0;
  return {
    result, resolve,
    get cancellations() { return cancellations; },
    cancel() {
      cancellations++;
      resolve(unavailable);
    },
  };
}

test('denial and navigation during authorization prevent arming fullscreen', async () => {
  const decision = Promise.withResolvers();
  const entered = Promise.withResolvers();
  let deferDecision = false;
  const {videoFullscreen, openTabs} = setup({
    authorize(request) {
      assert.deepEqual(request, {target: selected, enabled: true});
      if (!deferDecision) return false;
      entered.resolve();
      return decision.promise;
    },
    arm: assert.fail,
  });
  assert.deepEqual(await videoFullscreen.arm(selected, true), {status: 'denied'});
  deferDecision = true;
  const pending = videoFullscreen.arm(selected, true);
  await entered.promise;
  openTabs.delete(selected.tabId);
  decision.resolve(true);
  assert.deepEqual(await pending, stale);
});

test('navigation during arming cancels the newly prepared binding', async () => {
  const entered = Promise.withResolvers();
  const prepared = Promise.withResolvers();
  const binding = pendingBinding();
  const {videoFullscreen, openTabs} = setup({
    arm(request) {
      assert.deepEqual(request, {target: selected, enabled: true});
      entered.resolve();
      return prepared.promise;
    },
  });
  const pending = videoFullscreen.arm(selected, true);
  await entered.promise;
  openTabs.get(selected.tabId).url = control.url;
  prepared.resolve(binding);
  assert.deepEqual(await pending, stale);
  assert.equal(binding.cancellations, 1);
});

test('superseding an armed selection only cancels its own tab', async () => {
  const first = pendingBinding();
  const other = pendingBinding();
  const latest = pendingBinding();
  const bindings = [first, other, latest];
  const {videoFullscreen} = setup({arm: async () => bindings.shift()});
  const original = await videoFullscreen.arm(selected, true);
  const independent = await videoFullscreen.arm(control, true);
  const replacement = await videoFullscreen.arm(selected, false);
  assert.equal(original.status, 'armed');
  assert.equal(independent.status, 'armed');
  assert.equal(replacement.status, 'armed');
  assert.deepEqual(await original.result, unavailable);
  assert.equal(first.cancellations, 1);
  assert.equal(other.cancellations, 0);
  other.resolve(ready(true));
  latest.resolve(ready(false));
  assert.deepEqual(await independent.result, ready(true));
  assert.deepEqual(await replacement.result, ready(false));
});

test('a browser result arriving after navigation is reported as stale', async () => {
  const binding = pendingBinding();
  const {videoFullscreen, openTabs} = setup({arm: async () => binding});
  const armed = await videoFullscreen.arm(selected, true);
  assert.equal(armed.status, 'armed');
  openTabs.get(selected.tabId).url = control.url;
  binding.resolve(ready(true));
  assert.deepEqual(await armed.result, stale);
});
