import { describe, expect, it } from 'vitest';
import {
  handleDesktopFeedRequest,
  isDesktopFeedPath,
  type DesktopFeedBucket,
  type DesktopFeedR2Object,
} from '../src/desktop-feed.ts';

function fakeBucket(objects: Record<string, { data: string; etag: string }>): DesktopFeedBucket {
  return {
    async get(key: string): Promise<DesktopFeedR2Object | null> {
      const hit = objects[key];
      if (!hit) return null;
      const bytes = new TextEncoder().encode(hit.data);
      return {
        httpEtag: hit.etag,
        async arrayBuffer() {
          return bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength);
        },
      };
    },
  };
}

describe('handleDesktopFeedRequest (ADR 0037 §5)', () => {
  const token = 'install-readonly-token';
  const bucket = fakeBucket({
    'desktop-updates/feed.json': { data: '{"format":1}', etag: '"etag-1"' },
    'desktop-updates/feed.sig': { data: 'c2ln\n', etag: '"etag-sig"' },
    'desktop-updates/releases/sipges-1.2.0-win32-x64.zip': { data: 'PK', etag: '"etag-zip"' },
  });

  it('matches only /desktop-updates/ prefix', () => {
    expect(isDesktopFeedPath('/desktop-updates/feed.json')).toBe(true);
    expect(isDesktopFeedPath('/system/health')).toBe(false);
  });

  it('rejects missing or wrong bearer token with 401', async () => {
    const res = await handleDesktopFeedRequest(
      new Request('https://updates.example.com/desktop-updates/feed.json'),
      bucket,
      token,
    );
    expect(res.status).toBe(401);
  });

  it('returns 503 when bucket or token is not configured', async () => {
    const res = await handleDesktopFeedRequest(
      new Request('https://updates.example.com/desktop-updates/feed.json', {
        headers: { Authorization: `Bearer ${token}` },
      }),
      undefined,
      token,
    );
    expect(res.status).toBe(503);
  });

  it('serves feed.json with ETag and responds 304 on matching If-None-Match', async () => {
    const res = await handleDesktopFeedRequest(
      new Request('https://updates.example.com/desktop-updates/feed.json', {
        headers: { Authorization: `Bearer ${token}` },
      }),
      bucket,
      token,
    );
    expect(res.status).toBe(200);
    expect(res.headers.get('ETag')).toBe('"etag-1"');
    expect(await res.text()).toBe('{"format":1}');

    const cached = await handleDesktopFeedRequest(
      new Request('https://updates.example.com/desktop-updates/feed.json', {
        headers: { Authorization: `Bearer ${token}`, 'If-None-Match': '"etag-1"' },
      }),
      bucket,
      token,
    );
    expect(cached.status).toBe(304);
  });

  it('serves valid release zip and rejects traversal or non-zip paths', async () => {
    const ok = await handleDesktopFeedRequest(
      new Request(
        'https://updates.example.com/desktop-updates/releases/sipges-1.2.0-win32-x64.zip',
        {
          headers: { Authorization: `Bearer ${token}` },
        },
      ),
      bucket,
      token,
    );
    expect(ok.status).toBe(200);

    for (const badPath of [
      '/desktop-updates/releases/..%2Fsecret.zip',
      '/desktop-updates/releases/sub/file.zip',
      '/desktop-updates/releases/evil.exe',
      '/desktop-updates/other.json',
    ]) {
      const bad = await handleDesktopFeedRequest(
        new Request(`https://updates.example.com${badPath}`, {
          headers: { Authorization: `Bearer ${token}` },
        }),
        bucket,
        token,
      );
      expect(bad.status).toBe(404);
    }
  });
});
