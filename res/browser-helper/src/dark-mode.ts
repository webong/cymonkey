// The host reads extension availability, the selected tab URL and Dark
// Reader's rendered theme marker. The toggle targets the same tab and origin.
export type DarkModeState = {available: boolean; enabled: boolean};
type Observation = DarkModeState & {url: string};
export type DarkModeDriver = {
  get(tabId: number): Promise<DarkModeState>;
  set(tabId: number, enabled: boolean): Promise<DarkModeState>;
};

export function createDarkReaderDriver(host: {
  observe(tabId: number): Promise<Observation>;
  toggleSite(tabId: number, expectedOrigin: string): Promise<void>;
}): DarkModeDriver {
  const state = ({available, enabled}: Observation) => ({available, enabled});
  return {
    async get(id) { return state(await host.observe(id)); },
    async set(id, enabled) {
      const before = await host.observe(id);
      if (!before.available) throw new Error('Dark Reader site control is unavailable');
      if (enabled === before.enabled) return state(before);
      const {origin, protocol} = new URL(before.url);
      if (!['http:', 'https:'].includes(protocol)) throw new Error('Site control requires a web page');
      await host.toggleSite(id, origin);
      const deadline = Date.now() + 5000;
      do {
        const current = await host.observe(id);
        if (!current.available || new URL(current.url).origin !== origin) throw new Error('Dark Reader target changed');
        if (current.enabled === enabled) return state(current);
        await new Promise(resolve => setTimeout(resolve, 100));
      } while (Date.now() < deadline);
      throw new Error('Dark Reader theme change was not observed');
    },
  };
}

// Bind this callback to Dark Reader's own popup document in the host. The
// selected site must match before clicking, even if the active tab changed.
export function toggleDarkReaderPopup(document: Document, expectedOrigin: string, popupURL: string) {
  const url = new URL(popupURL);
  if (!['chrome-extension:', 'moz-extension:'].includes(url.protocol) ||
      url.pathname !== '/ui/popup/index.html' || document.location.href !== url.href) {
    throw new Error('Unexpected Dark Reader popup');
  }
  const button = document.querySelector<HTMLElement>('.site-toggle');
  const site = button?.innerText.trim().replace(/[\u200b\u00ad]/g, '');
  if (!button || button.classList.contains('site-toggle--disabled') || site !== new URL(expectedOrigin).host) {
    throw new Error('Dark Reader popup is unavailable for the selected site');
  }
  button.click();
}
