import {BrowserFeatureError, type BrowserFeatureTargetCheck} from './browser-features.js';
import type {createBrowserAdapter, NetworkRule} from './runtime.js';

export type SiteBlockingState = {available: boolean; enabled: boolean};
export type SiteBlockingDriver = {
  get(tabId: number): Promise<SiteBlockingState>;
  set(tabId: number, enabled: boolean, checkTarget?: BrowserFeatureTargetCheck): Promise<SiteBlockingState>;
};
export type SiteBlockingOptions = {
  tabs: {get(tabId: number): Promise<{id?: number; url?: string}>};
  adapter: ReturnType<typeof createBrowserAdapter>;
  trackerDomains: readonly string[];
};

const owner = 'site-blocking';
const hostnamePattern = /^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/;
const matchesSite = (hostname: string, site: string) => hostname === site || hostname.endsWith(`.${site}`);
const ready = (enabled: boolean): SiteBlockingState => ({available: true, enabled});
const unavailable: SiteBlockingState = {available: false, enabled: false};

export function createSiteBlockingDriver({tabs, adapter, trackerDomains}: SiteBlockingOptions): SiteBlockingDriver {
  if (!Array.isArray(trackerDomains) || trackerDomains.length === 0 ||
      trackerDomains.some(domain => typeof domain !== 'string' || !validHostname(domain.toLowerCase()))) {
    throw new TypeError('Site blocking requires a reviewed list of ASCII tracker hostnames');
  }
  const requestDomains = [...new Set(trackerDomains.map(domain => domain.toLowerCase()))].sort();
  let pending = Promise.resolve<unknown>(undefined);

  async function readTab(tabId: number) {
    const tab = await tabs.get(tabId);
    if (tab.id !== tabId) throw new BrowserFeatureError('stale-target', 'The selected tab is no longer accessible');
    let url: URL | undefined;
    try { url = new URL(tab.url ?? ''); } catch { /* Report unsupported pages below. */ }
    const hostname = url?.hostname.replace(/\.$/, '');
    if (!url || !['http:', 'https:'].includes(url.protocol) || !hostname || !validHostname(hostname)) {
      throw new BrowserFeatureError('unavailable', 'Site blocking requires an HTTP(S) page with a supported hostname');
    }
    return {url: url.href, hostname};
  }

  async function readRule() {
    const rules = await adapter.network.list(owner);
    if (!rules.length) return;
    const [rule] = rules;
    const condition = rule.condition as Partial<SiteBlockingCondition> | undefined;
    if (rules.length !== 1 || (rule.action as {type?: string} | undefined)?.type !== 'block' ||
        !condition || !hostnames(condition.initiatorDomains) || !hostnames(condition.requestDomains) ||
        condition.domainType !== 'thirdParty' || condition.excludedResourceTypes?.length !== 1 ||
        condition.excludedResourceTypes[0] !== 'main_frame') {
      throw new Error('Unexpected native site-blocking rule');
    }
    return {id: rule.id, sites: condition.initiatorDomains, requestDomains: condition.requestDomains};
  }

  return {
    async get(tabId) {
      if (!adapter.capabilities().networkRules) return {...unavailable};
      await pending;
      const {hostname} = await readTab(tabId);
      const rule = await readRule();
      return ready(rule?.sites.some(site => matchesSite(hostname, site)) ?? false);
    },
    set(tabId, enabled, checkTarget) {
      const result = pending.then(async () => {
        if (!adapter.capabilities().networkRules) return {...unavailable};
        const {hostname, url} = await readTab(tabId);
        const check = async () => {
          await checkTarget?.(url);
          if ((await readTab(tabId)).url !== url) {
            throw new BrowserFeatureError('stale-target', 'The selected tab no longer shows the bound page');
          }
        };
        await check();

        const previous = await readRule();
        const sites = previous?.sites ?? [];
        const inherited = sites.some(site => hostname !== site && matchesSite(hostname, site));
        if (!enabled && inherited) {
          throw new BrowserFeatureError('unavailable', 'Disable blocking on the enabled parent hostname');
        }
        const nextSites = enabled ? [...new Set(inherited ? sites : [...sites, hostname])].sort() :
          sites.filter(site => site !== hostname);
        if (previous && !nextSites.length) {
          await adapter.network.remove(owner, [previous.id], check);
        } else if (nextSites.length && (!previous || !sameDomains(sites, nextSites) ||
            (enabled && !sameDomains(previous.requestDomains, requestDomains)))) {
          const id = previous?.id ?? ((crypto.getRandomValues(new Uint32Array(1))[0] >>> 1) || 1);
          const condition: SiteBlockingCondition = {
            initiatorDomains: nextSites,
            requestDomains: enabled ? requestDomains : previous?.requestDomains ?? requestDomains,
            domainType: 'thirdParty',
            excludedResourceTypes: ['main_frame'],
          };
          const rule: NetworkRule = {id, action: {type: 'block'}, condition};
          await adapter.network.install(owner, [rule], check);
        }

        const current = await readRule();
        const applied = current?.sites.some(site => matchesSite(hostname, site)) ?? false;
        if (applied !== enabled) throw new Error('Native site-blocking state change was not observed');
        await check();
        return ready(applied);
      });
      pending = result.catch(() => undefined);
      return result;
    },
  };
}

type SiteBlockingCondition = {
  initiatorDomains: string[];
  requestDomains: string[];
  domainType: 'thirdParty';
  excludedResourceTypes: ['main_frame'];
};

function validHostname(hostname: string) {
  return hostname.length <= 253 && hostnamePattern.test(hostname);
}

function hostnames(value: unknown): value is string[] {
  return Array.isArray(value) && value.length > 0 &&
    value.every(hostname => typeof hostname === 'string' && validHostname(hostname));
}

function sameDomains(left: string[], right: string[]) {
  const domains = new Set(left);
  return domains.size === right.length && right.every(domain => domains.has(domain));
}
