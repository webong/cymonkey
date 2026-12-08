import test from 'node:test';
import assert from 'node:assert/strict';
import {execFileSync} from 'node:child_process';
import {randomUUID} from 'node:crypto';
import {once} from 'node:events';
import {createServer} from 'node:http';
import {readFile, mkdtemp, rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {setTimeout as wait} from 'node:timers/promises';
import puppeteer, {CDPSessionEvent, TargetCloseError} from 'puppeteer-core';
import {createEngineRouter, createTabRouter} from '../res/browser-helper/dist/index.js';
import {startMotionOperator} from './video-motion-operator.mjs';

const selectedVideo = 'selected-video';
const bindingName = '__cymonkeyMotionSignal';
const article = `<!doctype html><title>Selected video fixture</title>
  <video id="${selectedVideo}" muted preload="auto" src="/cue.webm"></video>`;
const liveArticle = `<!doctype html><title>Live video fixture</title>
  <video id="${selectedVideo}" autoplay muted playsinline></video>
  <canvas width="96" height="64" hidden></canvas>
  <script>
    const video = document.querySelector('video');
    const canvas = document.querySelector('canvas');
    const context = canvas.getContext('2d');
    const stream = canvas.captureStream(0);
    const [track] = stream.getVideoTracks();
    const audio = new AudioContext();
    const silentAudio = audio.createMediaStreamDestination();
    stream.addTrack(silentAudio.stream.getAudioTracks()[0]);
    let frames = 0;
    let timer;
    video.srcObject = stream;
    const frame = () => {
      context.fillStyle = frames++ % 2 ? 'white' : 'black';
      context.fillRect(0, 0, canvas.width, canvas.height);
      track.requestFrame();
    };
    const stall = () => { clearInterval(timer); timer = undefined; };
    globalThis.liveFixture = {
      resume() { if (!timer) timer = setInterval(frame, 50); },
      stall,
      end() { stall(); track.stop(); },
    };
    liveFixture.resume();
  </script>`;

async function eventually(predicate, description, timeout = 6000) {
  const deadline = performance.now() + timeout;
  do {
    const value = await predicate();
    if (value) return value;
    await wait(20);
  } while (performance.now() < deadline);
  assert.fail(description);
}

async function attachSampler(page, target, options) {
  const client = await page.createCDPSession();
  const worldName = 'cymonkey-video-motion-' + randomUUID();
  const {frameTree} = await client.send('Page.getFrameTree');
  const {executionContextId} = await client.send('Page.createIsolatedWorld', {
    frameId: frameTree.frame.id, worldName,
  });
  let detached = false;

  function onDetach() {
    if (detached) return;
    detached = true;
    options.onStop();
  }
  function onContextDestroyed(event) {
    if (event.executionContextId === executionContextId) onDetach();
  }
  function transportClosed(error) {
    return detached || client.detached || page.isClosed() || error instanceof TargetCloseError;
  }
  async function evaluate(expression) {
    const response = await client.send('Runtime.evaluate', {
      contextId: executionContextId, expression, awaitPromise: true, returnByValue: true,
    });
    if (response.exceptionDetails) {
      throw new Error(response.exceptionDetails.exception?.description ?? response.exceptionDetails.text);
    }
    return response.result.value;
  }
  async function onBinding(event) {
    if (detached || event.name !== bindingName || event.executionContextId !== executionContextId) return;
    const message = JSON.parse(event.payload);
    if (message.kind === 'error') { options.onError(new Error(message.message)); return; }
    if (message.kind === 'stop') { options.onStop(); return; }
    let failure;
    try {
      await options.invoke(message.action, message.sample);
    } catch (error) {
      failure = String(error);
    }
    if (!detached) {
      await evaluate(`globalThis.completePulse(${JSON.stringify(message.id)}, ${JSON.stringify(failure ?? null)})`)
        .catch(error => { if (!transportClosed(error)) options.onError(error); });
    }
  }
  function onBindingCalled(event) {
    void onBinding(event).catch(options.onError);
  }

  page.once('close', onDetach);
  client.on(CDPSessionEvent.Disconnected, onDetach);
  client.on('Runtime.executionContextDestroyed', onContextDestroyed);
  client.on('Runtime.executionContextsCleared', onDetach);
  client.on('Runtime.bindingCalled', onBindingCalled);
  async function stop() {
    try {
      if (!detached) await evaluate('globalThis.motionSampler?.stop()');
    } catch (error) {
      if (!transportClosed(error)) throw error;
    } finally {
      detached = true;
      page.off('close', onDetach);
      client.off(CDPSessionEvent.Disconnected, onDetach);
      client.off('Runtime.executionContextDestroyed', onContextDestroyed);
      client.off('Runtime.executionContextsCleared', onDetach);
      client.off('Runtime.bindingCalled', onBindingCalled);
      await client.detach().catch(() => {});
    }
  }

  try {
    await client.send('Runtime.enable');
    await client.send('Runtime.addBinding', {name: bindingName, executionContextName: worldName});
    await evaluate(`(async () => {
      const {createVideoMotionSession} = await import(${JSON.stringify(new URL('/motion.js', target.url).href)});
      if (location.href !== ${JSON.stringify(target.url)}) throw new Error('Selected document changed');
      const video = document.getElementById(${JSON.stringify(target.videoId)});
      if (!(video instanceof HTMLVideoElement)) throw new Error('Selected video is missing');
      const pulseReplies = new Map();
      let sequence = 0;
      const send = message => globalThis[${JSON.stringify(bindingName)}](JSON.stringify(message));
      globalThis.completePulse = (id, failure) => {
        const pending = pulseReplies.get(id);
        if (!pending) return;
        pulseReplies.delete(id);
        if (failure) pending.reject(new Error(failure));
        else pending.resolve();
      };
      globalThis.motionSampler = createVideoMotionSession(video, {
        maxIntensity: ${JSON.stringify(options.maxIntensity)},
        invoke(action, sample) {
          const id = ++sequence;
          const result = new Promise((resolve, reject) => pulseReplies.set(id, {resolve, reject}));
          send({kind: 'pulse', id, action, sample});
          return result;
        },
        onError: error => send({kind: 'error', message: String(error)}),
        onStop: () => send({kind: 'stop'}),
      });
    })()`);
    assert.equal(await page.evaluate(name => typeof globalThis[name], bindingName), 'undefined');
  } catch (error) {
    await stop();
    throw error;
  }

  return {
    start: () => evaluate('globalThis.motionSampler.start()'),
    stop,
    setIntensity: value => evaluate(`globalThis.motionSampler.setIntensity(${JSON.stringify(value)})`),
  };
}

async function openHaptics(operator) {
  const session = await operator.request('POST', '/v1/device-sessions', {
    open: {adapterId: 'motion', deviceId: 'simulator', grant: {capabilities: ['haptic.pulse', 'haptic.status']}},
    ttlSeconds: 120,
  }, {expected: 201});
  const path = '/v1/device-sessions/' + encodeURIComponent(session.sessionId);
  const trace = [];
  const attempts = [];
  const invoke = async (action, sample) => {
    attempts.push(action);
    const sent = performance.now();
    const {output} = await operator.request('POST', path + '/actions', action);
    assert.equal(output.simulated, true);
    const received = performance.now();
    trace.push({intensity: output.intensity, mediaTime: sample?.mediaTime, roundTripMs: received - sent, received});
    return output;
  };
  return {
    trace, attempts, device: {invoke}, path,
    async status() {
      const result = await operator.request('POST', path + '/actions', {capability: 'haptic.status'});
      assert.equal(result.output.simulated, true);
      return result.output.intensity;
    },
    close: () => operator.request('DELETE', path, undefined, {expected: 204}),
  };
}

async function seekVideo(page, time, rate = 1) {
  await page.evaluate(async (id, time, rate) => {
    const video = document.getElementById(id);
    video.pause();
    if (Math.abs(video.currentTime - time) > 0.01) {
      const seeked = new Promise(resolve => video.addEventListener('seeked', resolve, {once: true}));
      video.currentTime = time;
      await seeked;
    }
    video.playbackRate = rate;
  }, selectedVideo, time, rate);
}

const playVideo = page => page.evaluate(id => document.getElementById(id).play(), selectedVideo);

async function verifyLiveStream(t, {openTab, start, approve, operator, activeAfter}) {
  const control = await openTab(12, '/live/control');
  const selected = await openTab(11, '/live/selected');
  const board = await openHaptics(operator);
  const errors = [];
  const ceiling = 0.25;
  const stopCalls = [];
  const attach = async (page, tabId) => {
    const motion = await start(page, tabId, board, errors, ceiling);
    stopCalls.push(motion.stop);
    return motion;
  };
  async function silenceAfter(index, started, description) {
    const cleared = await eventually(() => {
      const offset = board.trace.slice(index).findIndex(sample => sample.intensity === 0 && sample.mediaTime === undefined);
      return offset === -1 ? null : {index: index + offset, sample: board.trace[index + offset]};
    }, `${description} never sent an accepted zero pulse`, 1500);
    assert.equal(await board.status(), 0, `Board output continued after ${description}`);
    const attempts = board.attempts.filter(action => action.input.intensity > 0).length;
    await wait(300); // Observe beyond one receiver pulse lifetime.
    assert.equal(board.attempts.filter(action => action.input.intensity > 0).length, attempts);
    assert.equal(board.trace.slice(cleared.index + 1).some(sample => sample.intensity > 0), false);
    t.diagnostic(`${description} cleared Board output in ${(cleared.sample.received - started).toFixed(1)} ms`);
  }

  try {
    approve(11);
    await assert.rejects(start(control, 12, board, errors), /denied/i);
    // Leave the selected player paused while the distinct control tab plays live motion.
    await selected.evaluate(async id => {
      const video = document.getElementById(id);
      if (video.paused) return;
      const paused = new Promise(resolve => video.addEventListener('pause', resolve, {once: true}));
      video.pause();
      await paused;
    }, selectedVideo);
    const motion = await attach(selected, 11);
    await control.bringToFront();
    const controlFrames = await control.evaluate(id => document.getElementById(id).getVideoPlaybackQuality().totalVideoFrames, selectedVideo);
    const controlStart = board.attempts.length;
    await control.waitForFunction((id, frames) => document.getElementById(id).getVideoPlaybackQuality().totalVideoFrames >= frames + 6,
      {polling: 30}, selectedVideo, controlFrames);
    assert.equal(board.attempts.length, controlStart, 'the live control tab sent a pulse');
    assert.equal(await board.status(), 0);
    t.diagnostic('control tab presented six more live frames and sent zero pulse requests');

    await selected.bringToFront();
    await playVideo(selected);
    const firstPulse = await activeAfter(0, board.trace);
    assert(Number.isFinite(firstPulse.mediaTime), 'live pulse is missing its video frame time');
    await eventually(() => board.trace.some(sample => sample.intensity >= 0.24), 'the alternating live frames did not approach the intensity ceiling');

    const stallIndex = board.trace.length;
    const stallStart = performance.now();
    await selected.evaluate(() => globalThis.liveFixture.stall());
    await silenceAfter(stallIndex, stallStart, 'live-frame stall');
    assert.deepEqual(await selected.evaluate(id => {
      const video = document.getElementById(id);
      return {paused: video.paused, ended: video.ended, active: video.srcObject.active};
    }, selectedVideo), {paused: false, ended: false, active: true}, 'the stall must keep the live source attached and playing');
    assert.equal(motion.signal.aborted, false, 'a recoverable stall ended the motion binding');
    const resumeIndex = board.trace.length;
    await selected.evaluate(() => globalThis.liveFixture.resume());
    const resumedPulse = await activeAfter(resumeIndex, board.trace);
    assert(resumedPulse.mediaTime > firstPulse.mediaTime, 'the resumed pulse did not follow the advancing live video clock');

    const endIndex = board.trace.length;
    const endStart = performance.now();
    const ended = await selected.evaluate(id => {
      const stream = document.getElementById(id).srcObject;
      globalThis.liveFixture.end();
      return {active: stream.active, video: stream.getVideoTracks()[0].readyState, audio: stream.getAudioTracks()[0].readyState};
    }, selectedVideo);
    assert.deepEqual(ended, {active: true, video: 'ended', audio: 'live'}, 'the video track should end while silent audio keeps the stream active');
    await eventually(() => motion.signal.aborted, 'ending the live stream did not terminate motion');
    await motion.stop();
    await silenceAfter(endIndex, endStart, 'live-track end');

    const next = await openTab(13, '/live/detach');
    approve(13);
    await next.bringToFront();
    const nextIndex = board.trace.length;
    const detached = await attach(next, 13);
    await activeAfter(nextIndex, board.trace);
    const detachIndex = board.trace.length;
    const detachStart = performance.now();
    await next.close();
    await eventually(() => detached.signal.aborted, 'detaching the live tab did not terminate motion');
    await detached.stop();
    await silenceAfter(detachIndex, detachStart, 'live-tab detach');

    assert(board.trace.every(sample => sample.intensity >= 0 && sample.intensity <= ceiling));
    assert(board.attempts.every(action => action.input.intensity <= ceiling && action.input.durationMs <= 200));
    assert.deepEqual(errors, []);
    t.diagnostic(`maximum accepted live intensity ${Math.max(...board.trace.map(sample => sample.intensity))}`);
  } finally {
    await Promise.allSettled(stopCalls.map(stop => stop()));
    await board.close();
    await Promise.allSettled([selected.close(), control.close()]);
  }
}

test('an explicitly selected Chrome tab drives the authenticated Board simulator through the viewer', {timeout: 120000}, async t => {
  const temp = await mkdtemp(join(tmpdir(), 'cymy-viewer-motion-'));
  let browser, operator, server;
  try {
    assert.ok(process.env.CYMONKEY_CHROME_BIN, 'set CYMONKEY_CHROME_BIN');
    const clip = join(temp, 'cue.webm');
    // Two seconds still, two seconds of alternating frames, then two seconds still.
    execFileSync('ffmpeg', ['-loglevel', 'error', '-f', 'lavfi', '-i',
      "nullsrc=s=96x64:r=10:d=6,geq=lum='if(between(N,20,39),235*mod(N,2),16)':cb=128:cr=128",
      '-c:v', 'libvpx', '-deadline', 'realtime', clip]);
    const [source, bytes] = await Promise.all([readFile('res/browser-helper/dist/video-motion.js'), readFile(clip)]);
    server = createServer((request, response) => {
      if (request.url === '/motion.js') {
        response.writeHead(200, {'Content-Type': 'application/javascript'}).end(source);
      } else if (request.url === '/cue.webm') {
        response.writeHead(200, {'Content-Type': 'video/webm'}).end(bytes);
      } else {
        response.writeHead(200, {'Content-Type': 'text/html; charset=utf-8'})
          .end(request.url.startsWith('/live/') ? liveArticle : article);
      }
    });
    server.listen(0, '127.0.0.1');
    await once(server, 'listening');
    const origin = 'http://127.0.0.1:' + server.address().port;

    operator = await startMotionOperator(temp);
    await operator.request('GET', '/v1/devices', undefined, {authenticate: false, expected: 401});
    const board = await openHaptics(operator);
    browser = await puppeteer.launch({
      executablePath: process.env.CYMONKEY_CHROME_BIN, headless: true, userDataDir: join(temp, 'chrome'),
    });
    t.diagnostic(await browser.version());
    const pages = new Map();
    async function openTab(id, path) {
      const page = await browser.newPage();
      await page.goto(origin + path);
      await page.waitForFunction(id => document.getElementById(id)?.readyState >= 2, {}, selectedVideo);
      pages.set(id, page);
      return page;
    }
    const control = await openTab(2, '/control');
    const selected = await openTab(1, '/selected');
    const tabs = createTabRouter({tabs: {
      get: async id => {
        const page = pages.get(id);
        return page && !page.isClosed() ? {id, url: page.url()} : {};
      },
      query: assert.fail,
      sendMessage: assert.fail,
    }});
    let approvedTab = 1;
    const errors = [];
    const router = createEngineRouter({
      tabs, executeMainWorld: assert.fail,
      videoMotion: {
        authorize: target => target.tabId === approvedTab && target.videoId === selectedVideo,
        attach: (target, options) => attachSampler(pages.get(target.tabId), target, options),
      },
    });
    const start = (page, tabId, session = board, reported = errors, maxIntensity = 0.5) => router.videoMotion.start(
      {tabId, url: page.url(), videoId: selectedVideo},
      {maxIntensity, device: session.device, onError: error => reported.push(String(error))},
    );
    const activeAfter = (index, trace = board.trace) => eventually(
      () => trace.slice(index).find(sample => sample.intensity > 0.15), 'Board never received the motion cue',
    );
    const isSilent = async (session = board) => assert.equal(await session.status(), 0);

    await assert.rejects(start(control, 2), /denied/i);
    const motion = await start(selected, 1);
    await control.bringToFront();
    await seekVideo(control, 2);
    await playVideo(control);
    await control.waitForFunction(id => document.getElementById(id).currentTime >= 2.3, {polling: 50, timeout: 6000}, selectedVideo);
    assert.equal(board.trace.some(sample => sample.intensity > 0), false);
    await isSilent();

    await selected.bringToFront();
    await playVideo(selected);
    const firstCue = await activeAfter(0);
    // Allow a bounded presentation/canvas skew for this ten-frame-per-second fixture.
    assert(firstCue.mediaTime >= 1.8 && firstCue.mediaTime <= 2.4, `first cue at ${firstCue.mediaTime}s`);
    const pauseIndex = board.trace.length;
    await selected.evaluate(id => document.getElementById(id).pause(), selectedVideo);
    await eventually(() => board.trace.slice(pauseIndex).some(sample => sample.intensity === 0), 'pause did not send zero');
    await isSilent();

    await seekVideo(selected, 1, 1.5);
    await motion.setIntensity(0.25);
    const rewindIndex = board.trace.length;
    await playVideo(selected);
    const replayCue = await activeAfter(rewindIndex);
    assert(replayCue.mediaTime >= 1.8 && replayCue.mediaTime <= 2.4, `replayed cue at ${replayCue.mediaTime}s`);
    assert(board.trace.slice(rewindIndex).every(sample => sample.intensity <= 0.25));
    await motion.stop();
    await isSilent();
    assert(board.trace.every(sample => sample.intensity <= 0.5));
    assert(board.trace.filter(sample => sample.intensity > 0).every(sample =>
      sample.mediaTime >= 1.8 && sample.mediaTime <= 4.2));
    t.diagnostic(`first cue ${firstCue.mediaTime.toFixed(3)}s and rewind cue ${replayCue.mediaTime.toFixed(3)}s at 1.5×`);
    t.diagnostic(`maximum measured positive-pulse Board round trip ${Math.max(...board.trace.filter(sample => sample.intensity > 0)
      .map(sample => sample.roundTripMs)).toFixed(1)}ms`);

    await seekVideo(selected, 2, 1.5);
    const replacementIndex = board.trace.length;
    const replacement = await start(selected, 1);
    await playVideo(selected);
    await activeAfter(replacementIndex);
    await selected.evaluate(id => {
      const video = document.getElementById(id);
      video.replaceWith(video.cloneNode());
    }, selectedVideo);
    await eventually(() => replacement.signal.aborted, 'replacing the selected video did not terminate its motion');
    await replacement.stop();
    const replacementEnd = board.trace.length;
    await selected.waitForFunction(id => document.getElementById(id).readyState >= 2, {}, selectedVideo);
    await seekVideo(selected, 2);
    await playVideo(selected);
    await selected.waitForFunction(id => document.getElementById(id).currentTime >= 2.3, {}, selectedVideo);
    assert.equal(board.trace.slice(replacementEnd).some(sample => sample.intensity > 0), false);
    await isSilent();

    await seekVideo(selected, 2, 1.5);
    const detachIndex = board.trace.length;
    const detach = await start(selected, 1);
    await playVideo(selected);
    await activeAfter(detachIndex);
    await selected.close();
    await eventually(() => detach.signal.aborted, 'closing the selected tab did not terminate motion');
    await detach.stop();
    await isSilent();
    await board.close();
    assert.deepEqual(errors, []);

    approvedTab = 3;
    const reconnect = await openTab(3, '/another-selection');
    await seekVideo(reconnect, 2, 1.5);
    const closingBoard = await openHaptics(operator);
    const lossErrors = [];
    const loss = await start(reconnect, 3, closingBoard, lossErrors);
    await playVideo(reconnect);
    await activeAfter(0, closingBoard.trace);
    await closingBoard.close();
    await eventually(() => loss.signal.aborted, 'Board session loss did not terminate motion');
    await eventually(() => lossErrors.some(error => error.includes('unknown_session')), 'Board loss was not reported');
    const attemptsAtLoss = closingBoard.attempts.filter(action => action.input.intensity > 0).length;
    await reconnect.waitForFunction(id => document.getElementById(id).currentTime >= 2.8, {}, selectedVideo);
    assert.equal(closingBoard.attempts.filter(action => action.input.intensity > 0).length, attemptsAtLoss);
    await operator.request('POST', closingBoard.path + '/actions', {capability: 'haptic.status'}, {expected: 404});
    t.diagnostic('video replacement, tab close, and Board session loss terminated output');
    await t.test('live stream stall, end, and detach clear output while the control tab sends no pulses', t => verifyLiveStream(t, {
      openTab, start, approve: tabId => { approvedTab = tabId; }, operator, activeAfter,
    }));
  } finally {
    try {
      await browser?.close();
    } finally {
      try {
        await operator?.close();
      } finally {
        if (server?.listening) await new Promise(resolve => server.close(resolve));
        await rm(temp, {recursive: true, force: true});
      }
    }
  }
});
