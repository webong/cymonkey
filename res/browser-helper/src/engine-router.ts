import type {createTabRouter} from './tabs.js';

import {createBrowserFeatureActions, type BrowserFeatureOptions} from './browser-features.js';
import {createViewerHandler} from './viewer-actions.js';
import {createViewerVideoFullscreen, type ViewerVideoFullscreenOptions} from './video-fullscreen.js';
import {createViewerVideoMotion, type ViewerVideoMotionOptions} from './viewer-video-motion.js';
import type {DarkModeDriver} from './dark-mode.js';
import type {ReaderViewDriver} from './reader-view.js';
import type {SiteBlockingDriver} from './site-blocking.js';

export type EngineDelivery = 'page-runtime' | 'augmentation-package' | 'sandbox' | 'viewer';
export type EngineRouterDependencies = {
  readerView?: ReaderViewDriver;
  darkMode?: DarkModeDriver;
  siteBlocking?: SiteBlockingDriver;
  browserFeatures?: BrowserFeatureOptions;
  videoMotion?: ViewerVideoMotionOptions;
  videoFullscreen?: ViewerVideoFullscreenOptions;
  tabs: ReturnType<typeof createTabRouter>;
  executeMainWorld: (tabId: number, request: unknown) => Promise<unknown>;
  onComplete?: (event: {tabId: number; augmentationId?: string; sandboxId?: string; delivery: EngineDelivery}) => void | Promise<void>;
};

const identifier = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/;
const valid = (value: unknown): value is string => typeof value === 'string' && identifier.test(value);

export function createEngineRouter(dependencies: EngineRouterDependencies) {
  if (!dependencies?.tabs?.resolve || !dependencies.tabs.send || typeof dependencies.executeMainWorld !== 'function') {
    throw new Error('engine router dependencies are incomplete');
  }
  const drivers = {reader: dependencies.readerView, darkMode: dependencies.darkMode};
  const viewer = createViewerHandler(drivers);
  return {
    browserFeatures: dependencies.browserFeatures && createBrowserFeatureActions(
      dependencies.browserFeatures, {...drivers, siteBlocking: dependencies.siteBlocking},
      target => dependencies.tabs.resolve(target), viewer.runInTab,
    ),
    videoMotion: dependencies.videoMotion && createViewerVideoMotion(
      dependencies.videoMotion, target => dependencies.tabs.resolve(target), viewer.runInTab,
    ),
    videoFullscreen: dependencies.videoFullscreen && createViewerVideoFullscreen(
      dependencies.videoFullscreen, target => dependencies.tabs.resolve(target), viewer.runInTab,
    ),
    async call(input: {request: unknown; target?: {tabId?: number}; augmentationId?: string; delivery?: EngineDelivery; sandboxId?: string}) {
      const delivery = input?.delivery ?? 'page-runtime';
      if (!['page-runtime', 'augmentation-package', 'sandbox', 'viewer'].includes(delivery)) throw new Error('unsupported engine delivery');
      const tab = await dependencies.tabs.resolve(input.target);
      let result: unknown;
      if (delivery === 'viewer') {
        result = await viewer.call(tab.id, input.request);
      } else if (delivery === 'sandbox') {
        if (!valid(input.augmentationId) || !valid(input.sandboxId)) throw new Error('sandbox delivery requires valid augmentation and sandbox IDs');
        result = await dependencies.tabs.send({tabId: tab.id}, 'cymonkey.display.sandbox', 'call', {
          augmentationId: input.augmentationId, id: input.sandboxId, request: input.request,
        });
      } else if (delivery === 'augmentation-package') {
        if (!valid(input.augmentationId)) throw new Error('package delivery requires a valid augmentation ID');
        result = await dependencies.tabs.send({tabId: tab.id}, 'cymonkey.display.augmentation-runtime', 'dispatch', {
          augmentationId: input.augmentationId, request: input.request,
        });
      } else {
        result = await dependencies.executeMainWorld(tab.id, input.request);
      }
      await dependencies.onComplete?.({tabId: tab.id, augmentationId: input.augmentationId, sandboxId: input.sandboxId, delivery});
      return result;
    },
  };
}
