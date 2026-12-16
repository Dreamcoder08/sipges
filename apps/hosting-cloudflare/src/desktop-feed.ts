/**
 * Private HTTPS desktop update feed served from Cloudflare R2 (ADR 0037 §5).
 *
 * Only GET/HEAD to an explicit allowlist of feed paths is served, behind a per-install read-only
 * Bearer token, with ETag / If-None-Match conditional responses so desktop clients poll cheaply.
 */

export type DesktopFeedR2Object = {
  readonly httpEtag?: string;
  readonly etag?: string;
  readonly body?: ReadableStream<Uint8Array> | null;
  arrayBuffer(): Promise<ArrayBuffer>;
};

export type DesktopFeedBucket = {
  get(key: string): Promise<DesktopFeedR2Object | null>;
};

const FEED_PREFIX = '/desktop-updates/';
const SAFE_ZIP_RE = /^[A-Za-z0-9._-]+\.zip$/;

function constantTimeEqual(a: string, b: string): boolean {
  const enc = new TextEncoder();
  const ab = enc.encode(a);
  const bb = enc.encode(b);
  const len = Math.max(ab.length, bb.length);
  let diff = ab.length ^ bb.length;
  for (let i = 0; i < len; i++) {
    diff |= (ab[i] ?? 0) ^ (bb[i] ?? 0);
  }
  return diff === 0;
}

function resolveObjectKey(pathname: string): { key: string; contentType: string } | null {
  if (!pathname.startsWith(FEED_PREFIX)) return null;
  const rest = pathname.slice(FEED_PREFIX.length);
  if (rest === 'feed.json') {
    return { key: 'desktop-updates/feed.json', contentType: 'application/json; charset=utf-8' };
  }
  if (rest === 'feed.sig') {
    return { key: 'desktop-updates/feed.sig', contentType: 'text/plain; charset=utf-8' };
  }
  if (rest.startsWith('releases/')) {
    const file = rest.slice('releases/'.length);
    if (SAFE_ZIP_RE.test(file) && !file.includes('..')) {
      return { key: `desktop-updates/releases/${file}`, contentType: 'application/zip' };
    }
  }
  return null;
}

function matchesIfNoneMatch(headerValue: string | null, etag: string): boolean {
  if (!headerValue || !etag) return false;
  return headerValue
    .split(',')
    .map((part) => part.trim())
    .some((part) => part === '*' || part === etag || part === `W/${etag}`);
}

export function isDesktopFeedPath(pathname: string): boolean {
  return pathname.startsWith(FEED_PREFIX);
}

export async function handleDesktopFeedRequest(
  request: Request,
  bucket: DesktopFeedBucket | undefined,
  expectedToken: string | undefined,
): Promise<Response> {
  if (request.method !== 'GET' && request.method !== 'HEAD') {
    return new Response('Method Not Allowed', {
      status: 405,
      headers: { Allow: 'GET, HEAD', 'Cache-Control': 'private, no-store' },
    });
  }
  if (!bucket || !expectedToken || expectedToken.trim() === '') {
    return new Response('Desktop update feed is not configured', {
      status: 503,
      headers: { 'Cache-Control': 'private, no-store' },
    });
  }
  const auth = request.headers.get('Authorization') ?? '';
  const prefix = 'Bearer ';
  const token = auth.startsWith(prefix) ? auth.slice(prefix.length) : '';
  if (!token || !constantTimeEqual(token, expectedToken)) {
    return new Response('Unauthorized', {
      status: 401,
      headers: { 'WWW-Authenticate': 'Bearer', 'Cache-Control': 'private, no-store' },
    });
  }

  const url = new URL(request.url);
  const resolved = resolveObjectKey(url.pathname);
  if (!resolved) {
    return new Response('Not Found', {
      status: 404,
      headers: { 'Cache-Control': 'private, no-store' },
    });
  }

  const obj = await bucket.get(resolved.key);
  if (!obj) {
    return new Response('Not Found', {
      status: 404,
      headers: { 'Cache-Control': 'private, no-store' },
    });
  }

  const rawEtag = obj.httpEtag ?? (obj.etag ? `"${obj.etag}"` : '');
  const headers = new Headers({
    'Content-Type': resolved.contentType,
    'Cache-Control': 'private, max-age=60',
    'X-Content-Type-Options': 'nosniff',
  });
  if (rawEtag) {
    headers.set('ETag', rawEtag);
    if (matchesIfNoneMatch(request.headers.get('If-None-Match'), rawEtag)) {
      return new Response(null, { status: 304, headers });
    }
  }
  if (request.method === 'HEAD') {
    return new Response(null, { status: 200, headers });
  }
  const body = obj.body ?? (await obj.arrayBuffer());
  return new Response(body, { status: 200, headers });
}
