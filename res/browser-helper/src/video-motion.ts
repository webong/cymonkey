// Frame differences measure overall movement, including camera motion and cuts.
export type MotionSample = {mediaTime: number; movement: number};
export type MotionOutput = (action: {
  capability: 'haptic.pulse'; input: {intensity: number; durationMs: number};
}, sample?: Readonly<MotionSample>) => Promise<unknown>;

export const videoMotionPulseDurationMs = 200;

export function createVideoMotionSession(video: HTMLVideoElement, options: {
  maxIntensity: number;
  invoke: MotionOutput;
  onSample?: (sample: MotionSample) => void;
  onError: (error: unknown) => void;
  onStop?: () => void;
}) {
  if (!(options.maxIntensity >= 0 && options.maxIntensity <= 1) || !Number.isFinite(options.maxIntensity)) throw new Error('Invalid intensity limit');
  const canvas = video.ownerDocument.createElement('canvas');
  canvas.width = 32;
  canvas.height = 24;
  const context = canvas.getContext('2d', {willReadFrequently:true});
  if (!context || typeof video.requestVideoFrameCallback !== 'function') throw new Error('Video frame sampling is unavailable');
  const pixels = context;
  const page = video.ownerDocument.defaultView;
  const source = video.srcObject;
  const liveStream = source && 'getVideoTracks' in source ? source : undefined;
  const videoTracks = liveStream?.getVideoTracks().filter(track => track.readyState === 'live') ?? [];
  let running = false;
  let callback = 0;
  let liveTimer: ReturnType<typeof setInterval> | undefined;
  let lastLiveFrameAt: number | undefined;
  let previous: Uint8ClampedArray | undefined;
  let lastTime = -Infinity;
  let accumulated = 0;
  let frames = 0;
  let limit = options.maxIntensity;
  let epoch = 0;
  let busy = false;
  let queue: Promise<unknown> = Promise.resolve();
  const pulse = (intensity: number, sample?: MotionSample) =>
    options.invoke({capability: 'haptic.pulse', input: {intensity, durationMs: videoMotionPulseDurationMs}}, sample);
  const silence = () => {
    epoch++;
    previous = undefined;
    lastLiveFrameAt = undefined;
    lastTime = -Infinity;
    accumulated = 0;
    frames = 0;
    queue = queue.catch(() => {}).then(() => pulse(0));
    return queue;
  };
  const interrupt = () => { void silence().catch(fail); };
  const finish = () => { void stop().catch(options.onError); };
  const sourceEvents = ['emptied','abort','error','ended'] as const;
  const clockEvents = ['pause','seeking','ratechange','waiting'] as const;
  function fail(error: unknown) {
    if (!running) return;
    finish();
    options.onError(error);
  }
  function hasSelectedSource() {
    if (!liveStream) return true;
    if (video.srcObject !== liveStream || !videoTracks.length) return false;
    const currentTracks = liveStream.getVideoTracks().filter(track => track.readyState === 'live');
    return currentTracks.length === videoTracks.length && videoTracks.every(track => currentTracks.includes(track));
  }
  function checkVideo(now: number) {
    if (!running) return false;
    if (!video.isConnected || !hasSelectedSource()) {
      finish();
      return false;
    }
    if (lastLiveFrameAt !== undefined && now - lastLiveFrameAt >= videoMotionPulseDurationMs) interrupt();
    return true;
  }
  function frame(_now: number, meta: VideoFrameCallbackMetadata) {
    const now = performance.now();
    if (!checkVideo(now)) return;
    callback = video.requestVideoFrameCallback(frame);
    if (video.paused || video.seeking || video.ended) return;
    if (liveStream) lastLiveFrameAt = now;
    try {
      pixels.drawImage(video,0,0,canvas.width,canvas.height);
      const current = pixels.getImageData(0,0,canvas.width,canvas.height).data;
      const prior = previous;
      previous = current;
      if (!prior) return;
      let delta = 0;
      for (let i=0; i<current.length; i+=4) {
        delta += Math.abs(current[i]-prior[i]) + Math.abs(current[i+1]-prior[i+1]) + Math.abs(current[i+2]-prior[i+2]);
      }
      accumulated += delta / (canvas.width * canvas.height * 3 * 255);
      frames++;
      if (meta.mediaTime - lastTime < 0.075 * Math.abs(video.playbackRate)) return;
      const movement = accumulated / frames;
      accumulated = 0;
      frames = 0;
      lastTime = meta.mediaTime;
      const sample = {mediaTime: meta.mediaTime, movement};
      options.onSample?.({...sample});
      // Drop samples under backpressure. Never play an accumulated cue late.
      if (busy || !running) return;
      busy = true;
      const generation = epoch;
      queue = queue.then(() => generation === epoch ? pulse(movement * limit, sample) : undefined).finally(() => {busy=false;});
      void queue.catch(fail);
    } catch (error) { fail(error); }
  }
  const removal = new MutationObserver(() => { if (!video.isConnected) finish(); });
  function start() {
    if (running) return;
    if (!video.isConnected) throw new Error('Select a mounted video');
    if (!hasSelectedSource()) throw new Error('Select a video with its original live tracks');
    running=true;
    for (const event of clockEvents) video.addEventListener(event,interrupt);
    for (const event of sourceEvents) video.addEventListener(event,finish);
    page?.addEventListener('pagehide',finish);
    removal.observe(video.ownerDocument,{subtree:true,childList:true});
    callback=video.requestVideoFrameCallback(frame);
    // A live source can stop producing frames without a media event. A script
    // can also end a track without firing its ended event.
    if (liveStream) liveTimer = setInterval(() => checkVideo(performance.now()), 50);
  }
  async function stop() {
    if (!running) { await queue; return; }
    running=false;
    video.cancelVideoFrameCallback(callback);
    clearInterval(liveTimer);
    for (const event of clockEvents) video.removeEventListener(event,interrupt);
    for (const event of sourceEvents) video.removeEventListener(event,finish);
    page?.removeEventListener('pagehide',finish);
    removal.disconnect();
    try {
      await silence();
    } finally {
      options.onStop?.();
    }
  }
  return {start, stop, async setIntensity(value: number) {
    if (!Number.isFinite(value) || value<0 || value>options.maxIntensity) throw new Error('Invalid intensity limit');
    limit=value;
    if (running) await silence();
  }};
}
