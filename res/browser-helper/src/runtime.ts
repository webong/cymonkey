import {createRuleRegistry, createScopedStorage, createScriptRegistry} from 'ext-web/workspace';

export type StorageArea = {
  get(keys: string | string[]): Promise<Record<string, unknown>>;
  set(values: Record<string, unknown>): Promise<void>;
};

export type ScriptRegistration = {
  id: string;
  matches: string[];
  files: string[];
  excludeMatches?: string[];
  runAt?: 'document_start' | 'document_end' | 'document_idle';
  allFrames?: boolean;
  persistAcrossSessions?: boolean;
  world?: 'ISOLATED' | 'MAIN';
};

export type NetworkRule = {id: number; [key: string]: unknown};

export type BrowserAdapterEvent = {
  id: string;
  type: string;
  occurredAt: string;
  owner: string;
  data: Record<string, unknown>;
};

export type BrowserAdapterDependencies = {
  storage: StorageArea;
  scripting?: {
    registerContentScripts(scripts: Array<Record<string, unknown>>): Promise<void>;
    unregisterContentScripts(options: {ids: string[]}): Promise<void>;
    executeScript?(options: {target: {tabId: number; allFrames?: boolean}; files: string[]; world: 'ISOLATED' | 'MAIN'}): Promise<Array<{frameId: number}>>;
    insertCSS?(options: {target: {tabId: number; allFrames?: boolean}; css: string}): Promise<void>;
    removeCSS?(options: {target: {tabId: number; allFrames?: boolean}; css: string}): Promise<void>;
  };
  network?: {
    getDynamicRules(): Promise<NetworkRule[]>;
    updateDynamicRules(options: {removeRuleIds: number[]; addRules?: NetworkRule[]}): Promise<void>;
  };
  assetPrefix?: (owner: string) => string;
  now?: () => string;
};

const ownerPattern = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/;
const keyPattern = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/;
const eventsKey = 'cymonkey.browserAdapter.events.v1';
const sequenceKey = 'cymonkey.browserAdapter.eventSequence.v1';
// Use the pinned ext-web registry's ownership ledger to scope native reads.
const networkOwnersKey = 'ext.web.networkOwners.v1';

export function createBrowserAdapter(dependencies: BrowserAdapterDependencies) {
  if (!dependencies?.storage?.get || !dependencies.storage.set) throw new Error('browser storage adapter is required');
  const {storage, scripting, network} = dependencies;
  if (network && (!network.getDynamicRules || !network.updateDynamicRules)) throw new Error('browser network-rule adapter requires read and update APIs');
  const assetPrefix = dependencies.assetPrefix ?? ((owner: string) => `augmentations/${owner}/`);
  let queue = Promise.resolve<unknown>(undefined);
  const serialize = <T>(operation: () => Promise<T>): Promise<T> => {
    const result = queue.then(operation, operation);
    queue = result.catch(() => undefined);
    return result;
  };

  async function networkOwners() {
    const owners = (await storage.get(networkOwnersKey))[networkOwnersKey];
    return record(owners) ? owners : {};
  }

  function networkRegistry(owner: string, checkTarget?: () => Promise<void>, installing: number[] = []) {
    if (!network) throw new Error('browser network-rule adapter is unavailable');
    const scopedOwner = namespace(owner);
    // Ext calls this read inside its serialized mutation, before updating the browser.
    const checkedNetwork = checkTarget && {
      async getDynamicRules() {
        const current = await network.getDynamicRules();
        if (installing.length) {
          const owners = await networkOwners();
          if (current.some(rule => installing.includes(rule.id) && owners[rule.id] !== scopedOwner)) {
            throw new Error('Cannot replace a network rule outside the owner namespace');
          }
        }
        await checkTarget();
        return current;
      },
      updateDynamicRules: (changes: Parameters<typeof network.updateDynamicRules>[0]) => network.updateDynamicRules(changes),
    };
    return createRuleRegistry({network: checkedNetwork || network, storage, namespace: scopedOwner});
  }

  async function appendEvent(type: string, owner: string, data: Record<string, unknown> = {}): Promise<BrowserAdapterEvent> {
    checkOwner(owner);
    if (!/^[a-z][a-z0-9._-]{0,127}$/.test(type)) throw new Error('event type is invalid');
    return serialize(async () => {
      const stored = await storage.get([eventsKey, sequenceKey]);
      const sequence = Number(stored[sequenceKey] || 0) + 1;
      const events = Array.isArray(stored[eventsKey]) ? [...stored[eventsKey]] as BrowserAdapterEvent[] : [];
      const event = {id: String(sequence), type, owner, occurredAt: dependencies.now?.() ?? new Date().toISOString(), data: {...data}};
      events.push(event);
      if (events.length > 256) events.splice(0, events.length - 256);
      await storage.set({[eventsKey]: events, [sequenceKey]: sequence});
      return event;
    });
  }

  return {
    capabilities() {
      return {storage: true, events: true, scripts: Boolean(scripting), networkRules: Boolean(network)};
    },
    storage: {
      async get(owner: string, keys: string[]) {
        checkOwner(owner);
        const validated = checkKeys(keys);
        return createScopedStorage({storage, namespace: namespace(owner)}).get(validated);
      },
      async set(owner: string, values: Record<string, unknown>) {
        checkOwner(owner);
        if (!record(values)) throw new Error('storage values must be an object');
        const keys = checkKeys(Object.keys(values));
        await createScopedStorage({storage, namespace: namespace(owner)}).set(values);
        await appendEvent('storage.updated', owner, {keys: [...keys].sort()});
        return {keys: [...keys].sort()};
      },
    },
    events: {
      append: appendEvent,
      async read(options: {after?: string; limit?: number; types?: string[]} = {}) {
        const after = Number(options.after ?? '0');
        if (!Number.isSafeInteger(after) || after < 0) throw new Error('events.after must be a non-negative integer');
        const limit = Math.min(Math.max(options.limit ?? 100, 1), 256);
        const types = new Set(options.types ?? []);
        const stored = await storage.get([eventsKey, sequenceKey]);
        const events = Array.isArray(stored[eventsKey]) ? stored[eventsKey] as BrowserAdapterEvent[] : [];
        return {events: events.filter((event) => Number(event.id) > after && (!types.size || types.has(event.type))).slice(0, limit), cursor: String(stored[sequenceKey] ?? 0)};
      },
    },
    scripts: {
      async register(owner: string, requested: ScriptRegistration[]) {
        checkOwner(owner);
        if (!scripting) throw new Error('browser scripting adapter is unavailable');
        if (!Array.isArray(requested) || requested.length === 0) throw new Error('scripts must be a non-empty array');
        const registry = createScriptRegistry({scripting, namespace: namespace(owner), assetPrefix: assetPrefix(owner)});
        const ids = await registry.registerMany(requested);
        await appendEvent('script.registered', owner, {ids});
        return {ids};
      },
      async unregister(owner: string, ids: string[]) {
        checkOwner(owner);
        if (!scripting) throw new Error('browser scripting adapter is unavailable');
        if (!Array.isArray(ids) || ids.length === 0) throw new Error('ids must be a non-empty array');
        const registry = createScriptRegistry({scripting, namespace: namespace(owner), assetPrefix: assetPrefix(owner)});
        const scoped = ids.map(registry.id);
        await registry.unregister(ids);
        await appendEvent('script.unregistered', owner, {ids: scoped});
        return {ids: scoped};
      },
      async execute(owner: string, tabId: number, files: string[], options: {allFrames?: boolean; world?: 'ISOLATED' | 'MAIN'} = {}) {
        checkOwner(owner);
        if (!scripting?.executeScript) throw new Error('browser script execution is unavailable');
        checkTab(tabId);
        const checked = checkFiles(owner, files, assetPrefix);
        const results = await scripting.executeScript({target: {tabId, allFrames: options.allFrames === true}, files: checked, world: options.world ?? 'ISOLATED'});
        await appendEvent('script.executed', owner, {tabId, frames: results.map((result) => result.frameId)});
        return {tabId, frames: results.map((result) => result.frameId)};
      },
      async style(owner: string, tabId: number, css: string, operation: 'insert' | 'remove') {
        checkOwner(owner);
        checkTab(tabId);
        if (typeof css !== 'string' || !css) throw new Error('css is required');
        if (operation === 'insert' && scripting?.insertCSS) await scripting.insertCSS({target: {tabId}, css});
        else if (operation === 'remove' && scripting?.removeCSS) await scripting.removeCSS({target: {tabId}, css});
        else throw new Error('browser style action is unavailable');
        await appendEvent(`style.${operation === 'insert' ? 'inserted' : 'removed'}`, owner, {tabId});
        return {tabId};
      },
    },
    network: {
      async list(owner: string) {
        checkOwner(owner);
        if (!network) throw new Error('browser network-rule adapter is unavailable');
        const owners = await networkOwners();
        return (await network.getDynamicRules()).filter(rule => owners[rule.id] === namespace(owner));
      },
      async install(owner: string, rules: NetworkRule[], checkTarget?: () => Promise<void>) {
        checkOwner(owner);
        const checked = checkRules(rules);
        const ids = await networkRegistry(owner, checkTarget, checked.map(rule => rule.id)).install(checked);
        const result = {ids};
        await appendEvent('network.rules.installed', owner, result);
        return result;
      },
      async remove(owner: string, ids: number[], checkTarget?: () => Promise<void>) {
        checkOwner(owner);
        checkRuleIDs(ids);
        const removed = await networkRegistry(owner, checkTarget).remove(ids);
        const result = {ids: removed};
        await appendEvent('network.rules.removed', owner, result);
        return result;
      },
    },
  };
}

function checkOwner(owner: string) {
  if (!ownerPattern.test(owner)) throw new Error('valid owner id is required');
}
function checkKeys(keys: string[]) {
  if (!Array.isArray(keys) || keys.length > 256 || keys.some((key) => typeof key !== 'string' || !keyPattern.test(key))) throw new Error('storage keys must be bounded identifiers');
  return keys;
}
function checkTab(tabId: number) {
  if (!Number.isInteger(tabId) || tabId < 0) throw new Error('valid tab id is required');
}
function namespace(owner: string) { return `cymonkey.${owner}`; }
function checkFiles(owner: string, files: string[], prefixFor: (owner: string) => string) {
  if (!Array.isArray(files) || !files.length) throw new Error('files must be a non-empty array');
  const prefix = prefixFor(owner);
  if (!prefix || prefix.startsWith('/') || prefix.includes('..') || !prefix.endsWith('/')) throw new Error('asset prefix is invalid');
  return files.map((file) => {
    if (typeof file !== 'string' || !file.startsWith(prefix) || file.includes('..') || /[:?#\\]/.test(file)) throw new Error(`file must be packaged below ${prefix}`);
    return file;
  });
}
function checkRuleIDs(ids: number[]) {
  if (!Array.isArray(ids) || !ids.length || ids.some((id) => !Number.isInteger(id) || id <= 0) || new Set(ids).size !== ids.length) throw new Error('rule ids must be unique positive integers');
}
function checkRules(rules: NetworkRule[]) {
  if (!Array.isArray(rules) || !rules.length || rules.some((rule) => !record(rule) || !Number.isInteger(rule.id) || rule.id <= 0)) throw new Error('rules must have positive integer ids');
  checkRuleIDs(rules.map((rule) => rule.id));
  return rules;
}
function record(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}
