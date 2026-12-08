import type {ReaderViewDriver} from './reader-view.js';

import type {DarkModeDriver} from './dark-mode.js';

export function createViewerHandler(drivers: {reader?: ReaderViewDriver; darkMode?: DarkModeDriver}) {
  const pending = new Map<number, Promise<unknown>>();
  async function runInTab<T>(tabId: number, run: () => Promise<T>) {
    // Two concurrent setters must not toggle the same tab twice.
    const result = (pending.get(tabId) ?? Promise.resolve()).then(run, run);
    pending.set(tabId, result);
    try {
      return await result;
    } finally {
      if (pending.get(tabId) === result) pending.delete(tabId);
    }
  }

  async function call(tabId: number, value: unknown) {
    const request = value as {method?: string; params?: {name?: string; input?: {enabled?: unknown}}} | null;
    if (request?.method === 'capabilities') return Object.entries(drivers).filter(([, driver]) => driver).flatMap(([name]) => [name + '.get', name + '.set']);
    if (request?.method !== 'act') throw new Error('unsupported viewer request');
    const params = request.params;
    const [feature, operation, ...extra] = String(params?.name ?? '').split('.');
    if ((feature !== 'reader' && feature !== 'darkMode') || extra.length || !['get', 'set'].includes(operation)) throw new Error('unsupported viewer action');
    const driver = drivers[feature];
    if (!driver) throw new Error(feature + ' driver is unavailable');
    return runInTab(tabId, () => {
      if (operation === 'get') return driver.get(tabId);
      const enabled = params?.input?.enabled;
      if (typeof enabled !== 'boolean') throw new Error(feature + '.set requires a boolean enabled value');
      return driver.set(tabId, enabled);
    });
  }
  return {call, runInTab};
}
