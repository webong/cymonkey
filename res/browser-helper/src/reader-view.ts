// Runs in the viewer host. A driver operates on the exact tab selected by the
// host and returns only after it observes the requested state in that tab.
export type ReaderViewState = {available: boolean; enabled: boolean};
export type ReaderViewDriver = {
  get(tabId: number): Promise<ReaderViewState>;
  set(tabId: number, enabled: boolean): Promise<ReaderViewState>;
};

export function createReaderViewHandler(driver?: ReaderViewDriver) {
  const pending = new Map<number, Promise<unknown>>();
  return async (tabId: number, value: unknown) => {
    const request = value as {method?: string; params?: {name?: string; input?: {enabled?: unknown}}} | null;
    if (request?.method === 'capabilities') return driver ? ['reader.get', 'reader.set'] : [];
    if (!driver) throw new Error('Reader View driver is unavailable');
    if (request?.method !== 'act') throw new Error('unsupported viewer request');
    const params = request.params;
    const run = () => {
      if (params?.name === 'reader.get') return driver.get(tabId);
      if (params?.name !== 'reader.set') throw new Error('unsupported viewer action');
      const enabled = params.input?.enabled;
      if (typeof enabled !== 'boolean') throw new Error('reader.set requires a boolean enabled value');
      return driver.set(tabId, enabled);
    };
    // Two concurrent setters must not toggle the same tab twice.
    const result = (pending.get(tabId) ?? Promise.resolve()).then(run, run);
    pending.set(tabId, result);
    try {
      return await result;
    } finally {
      if (pending.get(tabId) === result) pending.delete(tabId);
    }
  };
}

export function createFirefoxReaderView(tabs: {
  get(id: number): Promise<{isArticle?: boolean; isInReaderMode?: boolean}>;
  toggleReaderMode(id: number): Promise<void>;
}): ReaderViewDriver {
  const get = async (id: number) => {
    const tab = await tabs.get(id);
    return {available: tab.isArticle === true || tab.isInReaderMode === true, enabled: tab.isInReaderMode === true};
  };
  return {get, async set(id, enabled) {
    const before = await get(id);
    if (before.enabled === enabled) return before;
    if (!before.available) throw new Error('Reader View is unavailable on this tab');
    await tabs.toggleReaderMode(id);
    return waitForReaderState(() => get(id), enabled);
  }};
}

async function waitForReaderState(read: () => Promise<ReaderViewState>, enabled: boolean) {
  const deadline = Date.now() + 5000;
  do {
    const state = await read();
    if (state.enabled === enabled) return state;
    await new Promise(resolve => setTimeout(resolve, 120));
  } while (Date.now() < deadline);
  throw new Error('Reader View state change was not observed');
}

type AXNode = {role?: string; name?: string; value?: string; ref_id?: string;
  native_id?: {value?: string}; children?: AXNode[]};
type DesktopTarget = {windowId: string; articleURL: string} & (
  {browser: 'chrome'; extensionId: string} | {browser: 'firefox'}
);

// The caller binds the active article tab to a provider window. Snapshot and
// click must share one agent-desktop MCP session so refs remain window-scoped.
export function createAgentDesktopReaderView(deps: {
  target(tabId: number): Promise<DesktopTarget>;
  snapshot(windowId: string): Promise<{tree: AXNode}>;
  click(ref: string): Promise<void>;
}): ReaderViewDriver {
  async function observe(target: DesktopTarget) {
    const {tree} = await deps.snapshot(target.windowId);
    const groups: AXNode[] = [];
    const controls: AXNode[] = [];
    function visit(node: AXNode, toolbar: boolean) {
      if (node.role === 'webarea') return;
      toolbar ||= node.role === 'toolbar';
      if (toolbar) {
        controls.push(node);
        if (node.children?.some(n => n.name === 'Extensions')) groups.push(node);
      }
      for (const child of node.children ?? []) visit(child, toolbar);
    }
    visit(tree, false);
    const firefox = target.browser === 'firefox';
    const address = controls.find(n => firefox ? n.native_id?.value === 'urlbar-input' : n.name === 'Address and search bar');
    let value = address?.value ?? '';
    let enabled = false;
    let button: AXNode | undefined;
    if (target.browser === 'chrome') {
      const reader = (groups.length === 1 ? groups[0].children : [])?.filter(n => n.name?.split('\n')[0] === 'Reader View');
      if (reader?.length === 1) button = reader[0];
      if (value.startsWith('chrome-extension://')) {
        const url = new URL(value);
        if (url.hostname !== target.extensionId || url.pathname !== '/data/reader/index.html') throw new Error('Different extension tab selected');
        value = url.searchParams.get('url') ?? '';
        enabled = true;
      }
    } else {
      button = controls.find(n => n.native_id?.value === 'reader-mode-button' && ['Enter Reader View','Close Reader View'].includes(n.name ?? ''));
      enabled = button?.name === 'Close Reader View';
    }
    const expected = new URL(target.articleURL);
    // Chrome elides the scheme and root slash in an unfocused address bar.
    // Resolve only its display form against the article bound by the host.
    let displayed = value;
    if (target.browser === 'chrome' && !enabled && (value === expected.host || value.startsWith(expected.host + '/'))) {
      displayed = expected.protocol + '//' + value;
    }
    if (!['https:', 'http:'].includes(expected.protocol) ||
        (displayed !== expected.href && !(expected.pathname === '/' && displayed + '/' === expected.href))) {
      throw new Error('Selected window does not show the bound article');
    }
    return {state: {available: Boolean(button?.ref_id), enabled}, ref: button?.ref_id};
  }
  return {
    async get(id) { return (await observe(await deps.target(id))).state; },
    async set(id, enabled) {
      const target = await deps.target(id);
      const before = await observe(target);
      if (before.state.enabled === enabled) return before.state;
      if (!before.ref) throw new Error('Reader View toolbar action unavailable');
      await deps.click(before.ref);
      return waitForReaderState(async () => (await observe(target)).state, enabled);
    },
  };
}
