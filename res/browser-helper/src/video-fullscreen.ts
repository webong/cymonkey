import {BrowserFeatureError, type BrowserFeatureFailure, type BrowserFeatureResult} from './browser-features.js';
import type {createTabRouter} from './tabs.js';
import {selectViewerVideo, type ViewerVideoSelection} from './viewer-video-selection.js';

export type ViewerVideoFullscreenRequest = Readonly<{target: Readonly<ViewerVideoSelection>; enabled: boolean}>;
export type ViewerVideoFullscreenBinding = {
  result: Promise<BrowserFeatureResult>;
  cancel(): void | Promise<void>;
};
export type ViewerVideoFullscreenOptions = {
  authorize(request: ViewerVideoFullscreenRequest): boolean | Promise<boolean>;
  // Resolve the original video reference in its trusted document runtime and
  // deliver stale-target if that document or its transport detaches.
  arm(request: ViewerVideoFullscreenRequest): Promise<ViewerVideoFullscreenBinding>;
};
export type ViewerVideoFullscreenArm =
  | ({status: 'armed'} & ViewerVideoFullscreenBinding)
  | {status: BrowserFeatureFailure};

type ResolveTab = ReturnType<typeof createTabRouter>['resolve'];
type RunInTab = <T>(tabId: number, run: () => Promise<T>) => Promise<T>;

export function createViewerVideoFullscreen(options: ViewerVideoFullscreenOptions, resolveTab: ResolveTab, runInTab: RunInTab) {
  if (typeof options.authorize !== 'function' || typeof options.arm !== 'function') {
    throw new TypeError('Video fullscreen requires host authorization and a trusted document adapter');
  }
  const armed = new Map<number, ViewerVideoFullscreenBinding>();

  return {
    async arm(input: ViewerVideoSelection, enabled: boolean): Promise<ViewerVideoFullscreenArm> {
      const target = selectViewerVideo(input);
      if (typeof enabled !== 'boolean') throw new TypeError('Video fullscreen state requires a boolean');
      const request = Object.freeze({target, enabled});
      const {tabId, url} = target;
      const current = async () => {
        const tab = await resolveTab({tabId}).catch(() => null);
        return tab?.id === tabId && tab.url === url;
      };
      const failure = async (error: unknown): Promise<{status: BrowserFeatureFailure}> => {
        if (!await current()) return {status: 'stale-target'};
        if (error instanceof BrowserFeatureError) return {status: error.status};
        throw error;
      };
      return runInTab(tabId, async () => {
        if (!await current()) return {status: 'stale-target'};
        try {
          if (!await options.authorize(request)) return {status: 'denied'};
          if (!await current()) return {status: 'stale-target'};
          await armed.get(tabId)?.cancel();
          if (!await current()) return {status: 'stale-target'};
          const binding = await options.arm(request);
          const result = binding.result.then(async state => {
            return await current() ? state : {status: 'stale-target'} as const;
          }, failure);
          const release = () => { if (armed.get(tabId) === binding) armed.delete(tabId); };
          armed.set(tabId, binding);
          void result.then(release, release);
          if (!await current()) {
            await binding.cancel();
            return {status: 'stale-target'};
          }
          return {status: 'armed', result, cancel: () => binding.cancel()};
        } catch (error) {
          return failure(error);
        }
      });
    },
  };
}

// Arm a host-owned control in the selected video's document. The caller holds
// the original video reference for this selection and authorizes before arming.
export function armVideoFullscreen(
  video: HTMLVideoElement,
  control: HTMLElement,
  {target, enabled}: ViewerVideoFullscreenRequest,
): ViewerVideoFullscreenBinding {
  const {url} = target;
  const doc = video.ownerDocument;
  const view = doc.defaultView;
  const root = video.getRootNode() as Document | ShadowRoot;
  const controlRoot = control.getRootNode();
  const current = () => !!view && doc.URL === url && video.ownerDocument === doc &&
    video.isConnected && video.getRootNode() === root && control.ownerDocument === doc &&
    control.isConnected && control.getRootNode() === controlRoot;

  let resolve!: (result: BrowserFeatureResult) => void;
  const result = new Promise<BrowserFeatureResult>(done => { resolve = done; });
  let started = false;
  let settled = false;
  const observer = new MutationObserver(() => { if (!current()) stale(); });

  function settle(state: BrowserFeatureResult) {
    if (settled) return;
    settled = true;
    control.removeEventListener('click', click, true);
    view?.removeEventListener('pagehide', stale);
    observer.disconnect();
    resolve(state);
  }
  function stale() { settle({status: 'stale-target'}); }
  function observe() {
    if (!current()) return stale();
    const observed = enabled ? root.fullscreenElement === video : doc.fullscreenElement === null;
    settle(observed ? {status: 'ready', implementation: 'native', enabled} : {status: 'unavailable'});
  }
  function unavailable() { if (current()) settle({status: 'unavailable'}); else stale(); }

  function click(event: MouseEvent) {
    if (!event.isTrusted) return;
    if (!current()) return stale();
    const selected = root.fullscreenElement === video;
    if (doc.fullscreenElement && !selected) return settle({status: 'denied'});
    if (selected === enabled) return observe();
    if (enabled && !view?.navigator.userActivation?.isActive) return unavailable();

    started = true;
    control.removeEventListener('click', click, true);
    event.preventDefault();
    // Invoke the native API on the trusted click stack before any await.
    try {
      const change = enabled ? video.requestFullscreen() : doc.exitFullscreen();
      void change.then(observe, unavailable);
    } catch {
      unavailable();
    }
  }

  if (!current()) stale();
  else if (!doc.fullscreenEnabled || typeof video.requestFullscreen !== 'function' || typeof doc.exitFullscreen !== 'function') unavailable();
  else {
    for (const node of new Set([doc, root, controlRoot])) observer.observe(node, {childList: true, subtree: true});
    view?.addEventListener('pagehide', stale);
    control.addEventListener('click', click, true);
  }
  return {
    result,
    cancel() {
      if (started) return result.then(() => {});
      settle({status: 'unavailable'});
    },
  };
}
