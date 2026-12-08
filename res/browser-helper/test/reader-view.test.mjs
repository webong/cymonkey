import test from 'node:test';
import assert from 'node:assert/strict';
import {createEngineRouter, createFirefoxReaderView, createAgentDesktopReaderView} from '../dist/index.js';

function viewer(readerView) {
  const tabs = {resolve: async ({tabId}) => ({id: tabId}), send: assert.fail};
  const router = createEngineRouter({tabs, readerView, executeMainWorld: assert.fail});
  return (method, name, input) => router.call({target: {tabId: 17}, delivery: 'viewer', request: {method, params: {name, input}}});
}

test('viewer routes idempotent requests to one tab and recovers from rejected actions', async () => {
  let enabled = false;
  let clicks = 0;
  const call = viewer(createFirefoxReaderView({
    get: async id => { assert.equal(id, 17); return {isArticle: true, isInReaderMode: enabled}; },
    toggleReaderMode: async id => { assert.equal(id, 17); clicks++; enabled = !enabled; },
  }));
  assert.deepEqual(await viewer()('capabilities'), []);
  assert.deepEqual(await call('capabilities'), ['reader.get','reader.set']);
  await assert.rejects(call('act', 'reader.set', {enabled: 'false'}), /boolean/);
  await Promise.all([call('act','reader.set',{enabled:true}),call('act','reader.set',{enabled:true})]);
  assert.equal(clicks, 1);
  assert.deepEqual(await call('act','reader.get'), {available:true,enabled:true});
  assert.equal((await call('act','reader.set',{enabled:false})).enabled, false);
});

test('Firefox Reader View waits for the source article to return on exit', async () => {
  let enabled = true;
  let sourceReads = 0;
  const driver = createFirefoxReaderView({
    get: async () => {
      if (!enabled) sourceReads++;
      return {isInReaderMode: enabled, isArticle: sourceReads > 1};
    },
    toggleReaderMode: async () => { enabled = false; },
  });
  assert.deepEqual(await driver.set(17, false), {available: true, enabled: false});
  assert.equal(sourceReads, 2);
});

test('desktop viewer rejects mismatched article, other extension, and in-page toolbar lookalikes', async () => {
  const articleURL = 'https://example.com/story';
  const field = {role:'textfield',name:'Address and search bar',value:articleURL};
  const tree = {children:[
    {role:'toolbar',children:[field]},
    {role:'webarea',children:[{role:'toolbar',children:[{name:'Extensions'}, {name:'Reader View',ref_id:'from-page'}]}]},
  ]};
  const driver = createAgentDesktopReaderView({
    target: async () => ({windowId:'article-window',browser:'chrome',extensionId:'expected',articleURL}),
    snapshot: async windowId => { assert.equal(windowId,'article-window'); return {tree}; },
    click: assert.fail,
  });
  assert.deepEqual(await driver.get(17), {available:false,enabled:false});
  await assert.rejects(driver.set(17,true), /unavailable/);
  field.value = 'http://example.com/story';
  await assert.rejects(driver.set(17,true), /bound article/);
  field.value = 'chrome-extension://different/data/reader/index.html?url='+encodeURIComponent(articleURL);
  await assert.rejects(driver.get(17), /Different extension/);
});
