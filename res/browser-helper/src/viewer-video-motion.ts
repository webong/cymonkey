import type {createTabRouter} from './tabs.js';
import {videoMotionPulseDurationMs, type createVideoMotionSession, type MotionOutput} from './video-motion.js';

export type ViewerVideoSelection = {tabId: number; url: string; videoId: string};
export type ViewerVideoMotionBinding = {
  start(): void | Promise<void>;
  stop(): void | Promise<void>;
  setIntensity(value: number): void | Promise<void>;
};
export type ViewerVideoMotionOptions = {
  authorize(target: Readonly<ViewerVideoSelection>, maxIntensity: number): boolean | Promise<boolean>;
  // Bind the exact video once in the selected document's trusted runtime.
  // Notify onStop when the document or its transport detaches.
  attach(
    target: Readonly<ViewerVideoSelection>,
    options: Parameters<typeof createVideoMotionSession>[1],
  ): Promise<ViewerVideoMotionBinding>;
};
export type ViewerVideoMotionStart = {
  maxIntensity: number;
  device: {invoke: MotionOutput; signal?: AbortSignal};
  onError?: (error: unknown) => void;
};

type ResolveTab = ReturnType<typeof createTabRouter>['resolve'];
type RunInTab = <T>(tabId: number, run: () => Promise<T>) => Promise<T>;

export function createViewerVideoMotion(options: ViewerVideoMotionOptions, resolveTab: ResolveTab, runInTab: RunInTab) {
  const activeTabs = new Set<number>();
  const activeDevices = new WeakSet<ViewerVideoMotionStart['device']>();
  if (typeof options.authorize !== 'function' || typeof options.attach !== 'function') {
    throw new TypeError('Viewer video motion requires host authorization and a trusted video adapter');
  }

  async function checkTarget(target: ViewerVideoSelection) {
    const tab = await resolveTab({tabId: target.tabId});
    if (tab?.id !== target.tabId || tab.url !== target.url) throw new Error('Selected video tab changed');
  }

  return {
    async start(input: ViewerVideoSelection, settings: ViewerVideoMotionStart) {
      const target = selectedVideo(input);
      const {device, maxIntensity, onError} = settings;
      checkIntensity(maxIntensity, 1);
      if (typeof device?.invoke !== 'function') throw new TypeError('A granted Board device session is required');
      return runInTab(target.tabId, async () => {
        await checkTarget(target);
        if (!await options.authorize(target, maxIntensity)) throw new Error('Selected video motion was denied');
        await checkTarget(target);
        if (device.signal?.aborted) throw new Error('Board motion session disconnected');
        if (activeTabs.has(target.tabId) || activeDevices.has(device)) {
          throw new Error('The tab or Board session already has an active video binding');
        }
        activeTabs.add(target.tabId);
        activeDevices.add(device);

        const lifecycle = new AbortController();
        let binding: ViewerVideoMotionBinding | undefined;
        let started = false;
        let intensityLimit = maxIntensity;
        let output = Promise.resolve<unknown>(undefined);
        let startup: Promise<void> | undefined;
        let stopping: Promise<void> | undefined;

        function stop() {
          if (stopping) return stopping;
          const drain = output.catch(() => undefined);
          const sampler = binding;
          const waitForStartup = startup?.catch(() => undefined);
          stopping = Promise.resolve().then(async () => {
            try {
              const results = await Promise.allSettled([
                // Clear the actuator after any in-flight pulse, even if the
                // tab disappeared and its sampler cannot send its last zero.
                drain.then(async () => {
                  if (started && !device.signal?.aborted) {
                    await device.invoke({capability: 'haptic.pulse', input: {intensity: 0, durationMs: videoMotionPulseDurationMs}});
                  }
                }),
                // An asynchronous start can finish after a detach notice.
                Promise.resolve(waitForStartup).then(() => sampler?.stop()),
              ]);
              const failure = results.find(result => result.status === 'rejected');
              if (failure) throw failure.reason;
            } finally {
              activeTabs.delete(target.tabId);
              activeDevices.delete(device);
            }
          });
          device.signal?.removeEventListener('abort', onDeviceLoss);
          lifecycle.abort();
          return stopping;
        }

        function report(error: unknown) {
          try { onError?.(error); } catch { /* notification must not block cleanup */ }
        }

        function fail(error: unknown) {
          if (stopping) return;
          void stop().catch(() => undefined);
          report(error);
        }

        function onDeviceLoss() {
          fail(new Error('Board motion session disconnected'));
        }

        const invoke: MotionOutput = async (action, sample) => {
          if (!started || stopping) return;
          const {intensity, durationMs} = action?.input ?? {};
          try {
            if (typeof intensity !== 'number' || typeof durationMs !== 'number') throw new Error('Invalid video motion pulse');
            checkIntensity(intensity, maxIntensity);
            if (action.capability !== 'haptic.pulse' || !Number.isInteger(durationMs) ||
                durationMs < 1 || durationMs > videoMotionPulseDurationMs) {
              throw new Error('Invalid video motion pulse');
            }
          } catch (error) {
            fail(error);
            throw error;
          }
          output = output.then(async () => {
            if (stopping) return;
            if (intensity > 0) await checkTarget(target);
            if (stopping || intensity > intensityLimit) return;
            return device.invoke({capability: 'haptic.pulse', input: {intensity, durationMs}}, sample);
          });
          void output.catch(fail);
          return output;
        };

        device.signal?.addEventListener('abort', onDeviceLoss, {once: true});
        try {
          binding = await options.attach(target, {
            maxIntensity,
            invoke,
            onError: fail,
            onStop: () => { void stop().catch(report); },
          });
          if (stopping) {
            await binding.stop();
            throw new Error('Selected video detached during setup');
          }
          await checkTarget(target);
          if (stopping) throw new Error('Selected video detached during setup');
          const sampler = binding;
          startup = Promise.resolve().then(async () => {
            if (stopping) return;
            started = true;
            await sampler.start();
          });
          await startup;
          if (stopping) throw new Error('Selected video stopped during startup');
        } catch (error) {
          await stop().catch(() => undefined);
          throw error;
        }

        const sampler = binding;
        return {
          signal: lifecycle.signal,
          stop,
          async setIntensity(value: number) {
            checkIntensity(value, maxIntensity);
            return runInTab(target.tabId, async () => {
              if (stopping) throw new Error('Selected video motion has stopped');
              try {
                await checkTarget(target);
                if (stopping) throw new Error('Selected video motion has stopped');
                intensityLimit = value;
                await sampler.setIntensity(value);
              } catch (error) {
                fail(error);
                throw error;
              }
            });
          },
        };
      });
    },
  };
}

function checkIntensity(value: number, maximum: number) {
  if (!Number.isFinite(value) || value < 0 || value > maximum) throw new RangeError('Video motion intensity exceeds its approved range');
}

function selectedVideo(input: ViewerVideoSelection) {
  if (!Number.isInteger(input?.tabId) || input.tabId < 0) throw new TypeError('A selected tab ID is required');
  if (typeof input.videoId !== 'string' || !input.videoId.trim() || input.videoId.length > 128) {
    throw new TypeError('A selected video ID is required');
  }
  if (typeof input.url !== 'string') throw new TypeError('A selected HTTP(S) page URL is required');
  const url = new URL(input.url);
  if (url.protocol !== 'http:' && url.protocol !== 'https:') throw new TypeError('A selected HTTP(S) page URL is required');
  return Object.freeze({tabId: input.tabId, url: url.href, videoId: input.videoId});
}
