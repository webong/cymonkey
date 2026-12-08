import type {DarkModeDriver} from './dark-mode.js';
import type {ReaderViewDriver} from './reader-view.js';
import type {SiteBlockingDriver} from './site-blocking.js';
import type {createTabRouter} from './tabs.js';

export type BrowserFeature = 'reader' | 'darkMode' | 'siteBlocking';
export type BrowserFeatureTarget = {tabId: number; url: string};
export type BrowserFeatureTargetCheck = (observedURL?: string) => Promise<void>;
export type BrowserFeatureImplementation = 'native' | 'extension';
export type BrowserFeatureFailure = 'unavailable' | 'denied' | 'stale-target';
export type BrowserFeatureResult =
  | {status: 'ready'; implementation: BrowserFeatureImplementation; enabled: boolean}
  | {status: BrowserFeatureFailure};

export type BrowserFeatureRequest = {
  target: BrowserFeatureTarget;
  feature: BrowserFeature;
  browser: 'chrome' | 'firefox';
  implementation: BrowserFeatureImplementation;
} & ({operation: 'describe'} | {operation: 'set'; enabled: boolean});

export type BrowserFeatureOptions = {
  browser: BrowserFeatureRequest['browser'];
  // The ID of the reviewed Chrome Reader View installation.
  chromeReaderExtensionId?: string;
  authorize(request: BrowserFeatureRequest): boolean | Promise<boolean>;
  // Use the host's reviewed extension install flow for this selected profile.
  prepareExtension?(request: BrowserFeatureRequest): Promise<'ready' | 'denied' | 'unavailable'>;
};

export class BrowserFeatureError extends Error {
  constructor(readonly status: BrowserFeatureFailure, message: string) {
    super(message);
    this.name = 'BrowserFeatureError';
  }
}

type Drivers = {reader?: ReaderViewDriver; darkMode?: DarkModeDriver; siteBlocking?: SiteBlockingDriver};
type ResolveTab = ReturnType<typeof createTabRouter>['resolve'];
type RunInTab = <T>(tabId: number, run: () => Promise<T>) => Promise<T>;

export function createBrowserFeatureActions(
  options: BrowserFeatureOptions,
  drivers: Drivers,
  resolveTab: ResolveTab,
  runInTab: RunInTab,
) {
  if (!['chrome', 'firefox'].includes(options.browser) || typeof options.authorize !== 'function') {
    throw new TypeError('Browser features require a supported browser and host authorization');
  }

  function select(input: BrowserFeatureTarget) {
    if (!Number.isInteger(input?.tabId) || input.tabId < 0) throw new TypeError('A selected tab ID is required');
    const url = webURL(input.url);
    if (!url) throw new TypeError('The original HTTP(S) tab URL is required');
    const target = Object.freeze({tabId: input.tabId, url});
    return {
      target,
      async check(feature: BrowserFeature, observedURL?: string) {
        if (observedURL !== undefined && sourceURL(observedURL, options) !== target.url) {
          throw new BrowserFeatureError('stale-target', 'The browser driver observed a different page');
        }
        const tab = await resolveTab({tabId: target.tabId}).catch(error => {
          if (error instanceof BrowserFeatureError) throw error;
          throw new BrowserFeatureError('stale-target', 'The selected tab is no longer accessible');
        });
        if (tab?.id !== target.tabId || sourceURL(tab.url, options) !== target.url) {
          throw new BrowserFeatureError('stale-target', 'The selected tab no longer shows the bound page');
        }
        if (feature === 'darkMode' && !webURL(tab.url)) {
          throw new BrowserFeatureError('unavailable', 'Dark Reader requires an ordinary web page');
        }
        if (feature === 'siteBlocking' && !webURL(tab.url)) {
          throw new BrowserFeatureError('unavailable', 'Site blocking requires an ordinary web page');
        }
      },
    };
  }

  async function perform(
    selection: ReturnType<typeof select>,
    feature: BrowserFeature,
    operation: {operation: 'describe'} | {operation: 'set'; enabled: boolean},
  ): Promise<BrowserFeatureResult> {
    const {target} = selection;
    const check: BrowserFeatureTargetCheck = observedURL => selection.check(feature, observedURL);
    const {browser} = options;
    const implementation = feature === 'siteBlocking' || (browser === 'firefox' && feature === 'reader') ? 'native' : 'extension';
    const request = Object.freeze({target, browser, feature, implementation, ...operation});
    try {
      await check();
      if (!await options.authorize(request)) return {status: 'denied'};
      const driver = drivers[feature];
      if (!driver || (browser === 'chrome' && feature === 'reader' && !options.chromeReaderExtensionId)) {
        return {status: 'unavailable'};
      }

      await check();
      if (feature === 'siteBlocking' && operation.operation === 'set') {
        const state = await driver.set(target.tabId, operation.enabled, check);
        await check();
        return state.available ? {status: 'ready', implementation, enabled: state.enabled} : {status: 'unavailable'};
      }
      let state = await driver.get(target.tabId);
      await check();
      if (operation.operation === 'set' && operation.enabled && !state.available &&
          implementation === 'extension' && options.prepareExtension) {
        const status = await options.prepareExtension(request);
        await check();
        if (status !== 'ready') return {status};
        state = await driver.get(target.tabId);
        await check();
      }
      if (!state.available) return {status: 'unavailable'};
      if (operation.operation === 'set' && operation.enabled !== state.enabled) {
        state = await driver.set(target.tabId, operation.enabled, check);
        await check();
      }
      return state.available ? {status: 'ready', implementation, enabled: state.enabled} : {status: 'unavailable'};
    } catch (error) {
      if (error instanceof BrowserFeatureError) return {status: error.status};
      // A tab may be closed or navigate while a driver is waiting on the browser.
      try {
        await check();
      } catch (targetError) {
        if (targetError instanceof BrowserFeatureError) return {status: targetError.status};
        throw targetError;
      }
      throw error;
    }
  }

  return {
    async describe(input: BrowserFeatureTarget) {
      const selection = select(input);
      return runInTab(selection.target.tabId, async () => ({
        reader: await perform(selection, 'reader', {operation: 'describe'}),
        darkMode: await perform(selection, 'darkMode', {operation: 'describe'}),
        ...(drivers.siteBlocking && {siteBlocking: await perform(selection, 'siteBlocking', {operation: 'describe'})}),
      }));
    },
    async set(input: BrowserFeatureTarget, feature: BrowserFeature, enabled: boolean) {
      if (feature !== 'reader' && feature !== 'darkMode' && feature !== 'siteBlocking') throw new TypeError('Unknown browser feature');
      if (typeof enabled !== 'boolean') throw new TypeError('Browser feature state requires a boolean');
      const selection = select(input);
      return runInTab(selection.target.tabId, () => perform(selection, feature, {operation: 'set', enabled}));
    },
  };
}

function webURL(value: string | null | undefined) {
  if (typeof value !== 'string' || !value) return;
  try {
    const url = new URL(value);
    if (url.protocol === 'http:' || url.protocol === 'https:') return url.href;
  } catch {
    return;
  }
}

function sourceURL(value: string | undefined, options: BrowserFeatureOptions) {
  if (!value) return;
  const ordinary = webURL(value);
  if (ordinary) return ordinary;
  try {
    const url = new URL(value);
    if (options.browser === 'firefox' && url.protocol === 'about:' && url.pathname === 'reader') {
      return webURL(url.searchParams.get('url'));
    }
    if (options.browser === 'chrome' && url.protocol === 'chrome-extension:' &&
        url.hostname === options.chromeReaderExtensionId && url.pathname === '/data/reader/index.html') {
      return webURL(url.searchParams.get('url'));
    }
  } catch {
    return;
  }
}
