import assert from 'node:assert/strict';
import {execFileSync} from 'node:child_process';
import {once} from 'node:events';
import {mkdtemp, readFile, rm} from 'node:fs/promises';
import {createServer} from 'node:http';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import test from 'node:test';
import {setTimeout as wait} from 'node:timers/promises';
import puppeteer from 'puppeteer-core';
import {createEngineRouter} from '../res/browser-helper/dist/index.js';

const videoID = 'selected-video';
const article = `<!doctype html><title>Video fullscreen fixture</title>
  <button id="fullscreen-control" type="button">Fullscreen</button>
  <video id="${videoID}" src="/clip.webm" style="display:block;width:320px;height:180px"
    muted autoplay loop playsinline></video>`;
const ready = enabled => ({status: 'ready', implementation: 'native', enabled});

async function until(predicate, description, timeout = 6000) {
  const deadline = performance.now() + timeout;
  do {
    if (await predicate()) return;
    await wait(30);
  } while (performance.now() < deadline);
  assert.fail(description);
}

// Puppeteer's ordinary evaluate requests grant synthetic activation. Use the
// browser protocols directly so the only activation comes from pointer input.
async function isolatedEvaluator(page, product) {
  if (product === 'firefox') {
    const realm = page.mainFrame().browsingContext.createWindowRealm('cymonkey-fullscreen-fixture');
    return async (expression, awaitPromise) => {
      const response = await realm.evaluate(expression, awaitPromise, {userActivation: false});
      if (response.type === 'exception') throw new Error(response.exceptionDetails.text);
      return response.result.value;
    };
  }
  const client = await page.createCDPSession();
  const {frameTree: {frame}} = await client.send('Page.getFrameTree');
  const {executionContextId: contextId} = await client.send('Page.createIsolatedWorld', {
    frameId: frame.id, worldName: 'cymonkey-fullscreen-fixture',
  });
  return async (expression, awaitPromise) => {
    const response = await client.send('Runtime.evaluate', {
      expression, awaitPromise, contextId, returnByValue: true, userGesture: false,
    });
    if (response.exceptionDetails) {
      throw new Error(response.exceptionDetails.exception?.description ?? response.exceptionDetails.text);
    }
    return response.result.value;
  };
}

async function openPlayer(page, product) {
  const evaluate = await isolatedEvaluator(page, product);
  async function read(expression, awaitPromise = false) {
    const script = awaitPromise
      ? `(async () => JSON.stringify(await (${expression})))()`
      : `JSON.stringify((${expression}))`;
    return JSON.parse(await evaluate(script, awaitPromise));
  }
  await read(`(() => {
    globalThis.fixtureSelectedVideo = document.getElementById(${JSON.stringify(videoID)});
    globalThis.fixtureFullscreenChanges = 0;
    document.addEventListener('fullscreenchange', () => fixtureFullscreenChanges++);
    return true;
  })()`);
  const state = () => read(`(() => {
    const video = document.getElementById(${JSON.stringify(videoID)});
    const rect = video.getBoundingClientRect();
    return {fullscreen: document.fullscreenElement?.id ?? null, exact: document.fullscreenElement === video,
      changes: globalThis.fixtureFullscreenChanges, width: rect.width, height: rect.height,
      paused: video.paused, currentTime: video.currentTime, activation: navigator.userActivation.isActive};
  })()`);
  await until(async () => (await state()).currentTime > 0, 'fixture video never played');
  return {
    page, read, state,
    async click(enabled) {
      const target = enabled ? 'fullscreen-control' : videoID;
      const {x, y} = await read(`(() => {
        const rect = document.getElementById(${JSON.stringify(target)}).getBoundingClientRect();
        return {x: rect.left + rect.width / 2, y: rect.top + rect.height / 2};
      })()`);
      // WebDriver/CDP dispatches a real browser pointer press and release.
      await page.mouse.click(x, y);
    },
    gesture: () => read('globalThis.fixtureGesture'),
    async arm(request) {
      await read(`(async () => {
        const request = ${JSON.stringify(request)};
        const {armVideoFullscreen} = await import(new URL('/sdk/video-fullscreen.js', location.href).href);
        const video = globalThis.fixtureSelectedVideo;
        const control = request.enabled ? document.getElementById('fullscreen-control') : video;
        control.addEventListener('click', event => {
          globalThis.fixtureGesture = {trusted: event.isTrusted, activation: navigator.userActivation.isActive};
        }, {capture: true, once: true});
        globalThis.fixtureBinding = armVideoFullscreen(video, control, request);
        return true;
      })()`, true);
      const result = read('globalThis.fixtureBinding.result', true).catch(error => {
        if (page.isClosed() || page.url() !== request.target.url) return {status: 'stale-target'};
        throw error;
      });
      // Attach the rejection handler before the host finishes arming.
      void result.catch(() => {});
      return {
        result,
        cancel: () => read('Promise.resolve(globalThis.fixtureBinding.cancel()).then(() => true)', true),
      };
    },
  };
}

for (const product of ['chrome', 'firefox']) {
  test(`${product} enters fullscreen only for the selected video on a genuine click`, {timeout: 60000}, async t => {
    const env = product === 'chrome' ? 'CYMONKEY_CHROME_BIN' : 'CYMONKEY_FIREFOX_BIN';
    const executablePath = process.env[env];
    assert.ok(executablePath, `set ${env}`);
    const temporary = await mkdtemp(join(tmpdir(), `cymonkey-fullscreen-${product}-`));
    let browser, server;
    t.after(async () => {
      try {
        await browser?.close();
      } finally {
        if (server?.listening) await new Promise(resolve => server.close(resolve));
        await rm(temporary, {recursive: true, force: true});
      }
    });
    const clip = join(temporary, 'clip.webm');
    execFileSync('ffmpeg', ['-loglevel', 'error', '-f', 'lavfi', '-i', 'testsrc2=duration=8:size=160x90:rate=15',
      '-c:v', 'libvpx', '-threads', '1', '-an', clip]);
    const bytes = await readFile(clip);
    server = createServer(async (request, response) => {
      if (request.url === '/clip.webm') {
        response.writeHead(200, {'Content-Type': 'video/webm'}).end(bytes);
        return;
      }
      const module = /^\/sdk\/([a-z0-9-]+\.js)$/.exec(request.url)?.[1];
      if (module) {
        try {
          const source = await readFile(new URL(`../res/browser-helper/dist/${module}`, import.meta.url));
          response.writeHead(200, {'Content-Type': 'application/javascript'}).end(source);
        } catch {
          response.writeHead(404).end();
        }
        return;
      }
      response.writeHead(200, {'Content-Type': 'text/html; charset=utf-8'}).end(article);
    });
    server.listen(0, '127.0.0.1');
    await once(server, 'listening');
    const base = `http://127.0.0.1:${server.address().port}`;
    browser = await puppeteer.launch({
      browser: product, executablePath, userDataDir: join(temporary, 'profile'),
      headless: false, defaultViewport: null,
    });
    t.diagnostic(await browser.version());

    const selected = await browser.newPage();
    await selected.goto(base + '/selected');
    const player = await openPlayer(selected, product);
    const control = await browser.newPage();
    await control.goto(base + '/control');
    const other = await openPlayer(control, product);
    const target = {tabId: 1, url: selected.url(), videoId: videoID};
    const controlTarget = {tabId: 2, url: control.url(), videoId: videoID};
    const pages = new Map([[target.tabId, selected], [controlTarget.tabId, control]]);
    const {videoFullscreen} = createEngineRouter({
      tabs: {resolve: async ({tabId}) => ({id: tabId, url: pages.get(tabId)?.url()}), send: assert.fail},
      executeMainWorld: assert.fail,
      videoFullscreen: {
        authorize: ({target: requested}) => requested.tabId === target.tabId && requested.url === target.url &&
          requested.videoId === target.videoId,
        arm: request => player.arm(request),
      },
    });
    assert.deepEqual(await videoFullscreen.arm(controlTarget, true), {status: 'denied'});
    await selected.bringToFront();
    const before = await player.state();
    assert.equal(before.fullscreen, null);
    assert.equal(before.activation, false, 'test setup must not grant synthetic activation');
    assert.equal(before.paused, false);

    const synthetic = await videoFullscreen.arm(target, true);
    assert.equal(synthetic.status, 'armed');
    await player.read("document.getElementById('fullscreen-control').dispatchEvent(new MouseEvent('click', {bubbles:true}))");
    assert.deepEqual(await player.gesture(), {trusted: false, activation: false});
    assert.equal((await player.state()).fullscreen, null);
    await synthetic.cancel();
    await synthetic.result;

    const enter = await videoFullscreen.arm(target, true);
    assert.equal(enter.status, 'armed');
    await player.click(true);
    assert.deepEqual(await enter.result, ready(true));
    assert.deepEqual(await player.gesture(), {trusted: true, activation: true});
    const fullscreen = await player.state();
    assert.equal(fullscreen.fullscreen, videoID);
    assert.equal(fullscreen.exact, true);
    assert.ok(fullscreen.width > before.width && fullscreen.height > before.height, 'the selected video expanded');
    assert.equal((await other.state()).fullscreen, null);
    assert.equal((await other.state()).changes, 0);
    t.diagnostic('A trusted click put the exact selected video in native fullscreen. The control tab stayed unchanged.');

    const exit = await videoFullscreen.arm(target, false);
    assert.equal(exit.status, 'armed');
    await player.click(false);
    assert.deepEqual(await exit.result, ready(false));
    assert.equal((await player.gesture()).trusted, true);
    const restored = await player.state();
    assert.equal(restored.fullscreen, null);
    assert.deepEqual([restored.width, restored.height, restored.paused], [before.width, before.height, false]);
    await until(async () => {
      const {currentTime, paused} = await player.state();
      return !paused && Math.abs(currentTime - restored.currentTime) > 0.1;
    }, 'normal playback did not advance after fullscreen exit');
    t.diagnostic('Exiting fullscreen restored the original video size and playback advanced.');

    const replaced = await videoFullscreen.arm(target, true);
    assert.equal(replaced.status, 'armed');
    await player.read(`(() => {
      const original = document.getElementById(${JSON.stringify(videoID)});
      original.replaceWith(original.cloneNode(true));
      return true;
    })()`);
    await player.click(true);
    assert.deepEqual(await replaced.result, {status: 'stale-target'});
    assert.equal((await player.state()).fullscreen, null);
    assert.equal((await other.state()).changes, 0);
    const rearmed = await videoFullscreen.arm(target, true);
    assert.equal(rearmed.status, 'armed');
    assert.deepEqual(await rearmed.result, {status: 'stale-target'}, 'the original reference is stale on rearm');

    await selected.goto(base + '/navigated');
    assert.deepEqual(await videoFullscreen.arm(target, true), {status: 'stale-target'});
    t.diagnostic('Replacing the bound node with a same-ID video or navigating the selected tab rejected the stale selection.');
  });
}
