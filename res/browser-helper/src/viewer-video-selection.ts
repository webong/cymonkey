export type ViewerVideoSelection = {tabId: number; url: string; videoId: string};

export function selectViewerVideo(input: ViewerVideoSelection) {
  if (!Number.isInteger(input?.tabId) || input.tabId < 0) throw new TypeError('A selected tab ID is required');
  if (typeof input.videoId !== 'string' || !input.videoId.trim() || input.videoId.length > 128) {
    throw new TypeError('A selected video ID is required');
  }
  if (typeof input.url !== 'string') throw new TypeError('A selected HTTP(S) page URL is required');
  const url = new URL(input.url);
  if (url.protocol !== 'http:' && url.protocol !== 'https:') throw new TypeError('A selected HTTP(S) page URL is required');
  return Object.freeze({tabId: input.tabId, url: url.href, videoId: input.videoId});
}
