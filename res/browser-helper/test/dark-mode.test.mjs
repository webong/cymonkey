import test from 'node:test';
import assert from 'node:assert/strict';
import {createDarkReaderDriver,createEngineRouter} from '../dist/index.js';

test('viewer routes concurrent per-site dark mode requests to one tab', async () => {
  let enabled = false, toggles = 0;
  const url = 'https://example.test/article';
  const darkMode = createDarkReaderDriver({
    observe: async id => { assert.equal(id, 4); return {url, available:true, enabled}; },
    toggleSite: async (id, origin) => { assert.equal(id, 4); assert.equal(origin, new URL(url).origin); enabled = !enabled; toggles++; },
  });
  const router = createEngineRouter({tabs:{resolve: async () => ({id:4}),send:assert.fail},executeMainWorld:assert.fail,darkMode});
  const call = request => router.call({delivery:'viewer',target:{tabId:4},request});
  assert.deepEqual(await call({method:'capabilities'}), ['darkMode.get','darkMode.set']);
  const start = () => call({method:'act',params:{name:'darkMode.set',input:{enabled:true}}});
  await Promise.all([start(),start()]);
  assert.equal(toggles,1);
  assert.deepEqual(await call({method:'act',params:{name:'darkMode.get'}}), {available:true,enabled:true});
});
