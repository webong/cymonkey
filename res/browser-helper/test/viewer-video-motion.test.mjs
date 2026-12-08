import test from 'node:test';
import assert from 'node:assert/strict';
import {createEngineRouter, createTabRouter} from '../dist/index.js';

const selected = {tabId: 17, url: 'https://video.example/watch', videoId: 'clip'};
const other = {tabId: 23, url: 'https://elsewhere.example/watch', videoId: 'other-clip'};
const pulse = intensity => ({capability: 'haptic.pulse', input: {intensity, durationMs: 200}});

function setup({authorize = () => true, attach} = {}) {
  const openTabs = new Map([selected, other].map(({tabId, url}) => [tabId, {id: tabId, url}]));
  const tabs = createTabRouter({
    tabs: {get: async id => openTabs.get(id), query: assert.fail, sendMessage: assert.fail},
  });
  const {videoMotion} = createEngineRouter({
    tabs,
    executeMainWorld: assert.fail,
    videoMotion: {authorize, attach},
  });
  return {videoMotion, openTabs};
}

test('authorization is required and a queued navigation prevents attachment', async () => {
  const entered = Promise.withResolvers();
  const approval = Promise.withResolvers();
  let allowed = false;
  const {videoMotion, openTabs} = setup({
    authorize: (target, maximum) => {
      assert.deepEqual(target, selected);
      assert.equal(maximum, .5);
      if (!allowed) return false;
      entered.resolve();
      return approval.promise;
    },
    attach: assert.fail,
  });
  const settings = {maxIntensity: .5, device: {invoke: assert.fail}};
  await assert.rejects(videoMotion.start(selected, settings), /denied/);
  allowed = true;
  const pending = videoMotion.start(selected, settings);
  await entered.promise;
  openTabs.get(selected.tabId).url = other.url;
  approval.resolve(true);
  await assert.rejects(pending, /tab changed/);
});

test('a stale target after attachment cleans up without starting or pulsing', async () => {
  const entered = Promise.withResolvers();
  const finishAttach = Promise.withResolvers();
  let stops = 0;
  const {videoMotion, openTabs} = setup({
    attach: target => {
      assert.deepEqual(target, selected);
      entered.resolve();
      return finishAttach.promise;
    },
  });
  const pending = videoMotion.start(selected, {maxIntensity: .5, device: {invoke: assert.fail}});
  await entered.promise;
  openTabs.delete(selected.tabId);
  finishAttach.resolve({
    start: assert.fail,
    stop: () => { stops++; },
    setIntensity: assert.fail,
  });
  await assert.rejects(pending, /no target tab|tab changed/);
  assert.equal(stops, 1);
});

test('detach drops queued pulses and drains the active pulse before the last zero', async () => {
  const entered = Promise.withResolvers();
  const finishPulse = Promise.withResolvers();
  const intensities = [];
  const sample = {mediaTime: 2.1, movement: .8};
  let sampler;
  let stops = 0;
  const {videoMotion, openTabs} = setup({
    attach: async (target, options) => {
      assert.deepEqual(target, selected);
      sampler = options;
      return {start() {}, stop: () => { stops++; }, setIntensity: assert.fail};
    },
  });
  const handle = await videoMotion.start(selected, {
    maxIntensity: .5,
    device: {async invoke(action, receivedSample) {
      intensities.push(action.input.intensity);
      if (action.input.intensity > 0) {
        assert.deepEqual(receivedSample, sample);
        entered.resolve();
        await finishPulse.promise;
      }
    }},
  });
  const inFlight = sampler.invoke(pulse(.4), sample);
  await entered.promise;
  const queued = sampler.invoke(pulse(.3));
  openTabs.delete(selected.tabId);
  sampler.onStop();
  assert.equal(handle.signal.aborted, true);
  const stopped = handle.stop();
  assert.deepEqual(intensities, [.4]);
  finishPulse.resolve();
  await Promise.all([inFlight, queued, stopped]);
  await sampler.invoke(pulse(.4), sample);
  assert.deepEqual(intensities, [.4, 0]);
  assert.equal(stops, 1);
});

test('device loss during asynchronous startup stops the sampler after startup settles', async () => {
  const entered = Promise.withResolvers();
  const finishStartup = Promise.withResolvers();
  const board = new AbortController();
  const events = [];
  const {videoMotion} = setup({
    attach: async () => ({
      async start() {
        entered.resolve();
        await finishStartup.promise;
        events.push('started');
      },
      stop() { events.push('stopped'); },
      setIntensity: assert.fail,
    }),
  });
  const pending = videoMotion.start(selected, {
    maxIntensity: .5,
    device: {invoke: assert.fail, signal: board.signal},
  });
  await entered.promise;
  board.abort();
  finishStartup.resolve();
  await assert.rejects(pending, /stopped during startup/);
  assert.deepEqual(events, ['started', 'stopped']);
});

test('the viewer enforces the current and approved intensity limits', async () => {
  const intensities = [];
  const errors = [];
  const samplerLimits = [];
  let sampler;
  const {videoMotion} = setup({
    attach: async (_target, options) => {
      sampler = options;
      return {start() {}, stop() {}, setIntensity: value => { samplerLimits.push(value); }};
    },
  });
  const handle = await videoMotion.start(selected, {
    maxIntensity: .5,
    device: {invoke: async action => { intensities.push(action.input.intensity); }},
    onError: error => errors.push(error),
  });
  await sampler.invoke(pulse(.5));
  await handle.setIntensity(.25);
  await assert.rejects(handle.setIntensity(.6), /approved range/);
  await sampler.invoke(pulse(.5));
  await sampler.invoke(pulse(.24));
  await assert.rejects(sampler.invoke(pulse(.6)), /approved range/);
  await handle.stop();
  assert.deepEqual(samplerLimits, [.25]);
  assert.deepEqual(intensities, [.5, .24, 0]);
  assert.equal(handle.signal.aborted, true);
  assert.equal(errors.length, 1);
});

test('one video can use a tab or a Board session, and device loss releases the tab', async () => {
  const board = new AbortController();
  const errors = [];
  const intensities = [];
  let sampler;
  let stops = 0;
  const {videoMotion} = setup({
    attach: async (_target, options) => {
      sampler = options;
      return {start() {}, stop: () => { stops++; }, setIntensity: assert.fail};
    },
  });
  const settings = {
    maxIntensity: .5,
    device: {invoke: async action => { intensities.push(action.input.intensity); }, signal: board.signal},
    onError: error => errors.push(error),
  };
  const handle = await videoMotion.start(selected, settings);
  await assert.rejects(videoMotion.start(other, settings), /active video binding/);
  await assert.rejects(videoMotion.start(selected, {
    maxIntensity: .5, device: {invoke: assert.fail},
  }), /active video binding/);
  await sampler.invoke(pulse(.4));
  board.abort();
  await handle.stop();
  assert.equal(handle.signal.aborted, true);
  assert.equal(stops, 1);
  assert.match(errors[0]?.message, /disconnected/);
  assert.deepEqual(intensities, [.4]);
  await assert.rejects(videoMotion.start(selected, settings), /disconnected/);

  const fresh = await videoMotion.start(selected, {
    maxIntensity: .5, device: {invoke: async action => { intensities.push(action.input.intensity); }},
  });
  await fresh.stop();
  assert.equal(stops, 2);
  assert.deepEqual(intensities, [.4, 0]);
});
