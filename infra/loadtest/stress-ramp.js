import http from 'k6/http';
import { check } from 'k6';
import { Counter, Rate } from 'k6/metrics';

const BASE_URL = (__ENV.BASE_URL || 'http://nginx:80').replace(/\/+$/, '');
const MODE = (__ENV.MODE || 'throughput').toLowerCase();
const TARGET_REQUESTS = Math.max(1, parseInt(__ENV.TARGET_REQUESTS || (MODE === 'ratelimit' ? '300' : '5000'), 10));
const MAX_VUS = Math.min(50, Math.max(1, parseInt(__ENV.MAX_VUS || '50', 10)));
const VUS = Math.min(MAX_VUS, TARGET_REQUESTS);

const redirectCacheHit = new Rate('redirect_cache_hit');
const rateLimited429 = new Counter('rate_limited_429');

export const options = {
  scenarios: {
    redirect_load: {
      executor: 'shared-iterations',
      vus: VUS,
      iterations: TARGET_REQUESTS,
      maxDuration: '10m',
    },
  },
  thresholds:
    MODE === 'throughput'
      ? {
          'http_req_duration{name:GET /{code}}': ['p(95)<20'],
          redirect_cache_hit: ['rate>0.90'],
          http_req_failed: ['rate<0.01'],
        }
      : {
          rate_limited_429: ['count>0'],
        },
};

export function setup() {
  // Exercise idempotency replay with a fresh per-run key.
  const idemKey = `k6-idem-${Date.now()}-${Math.floor(Math.random() * 1e9)}`;
  const idemPayload = JSON.stringify({ original_url: 'https://example.com/k6-idempotency' });
  const idemHeaders = {
    'Content-Type': 'application/json',
    'Idempotency-Key': idemKey,
  };

  const r1 = http.post(`${BASE_URL}/api/v1/links`, idemPayload, {
    headers: idemHeaders,
    tags: { name: 'POST /api/v1/links' },
  });
  const r2 = http.post(`${BASE_URL}/api/v1/links`, idemPayload, {
    headers: idemHeaders,
    tags: { name: 'POST /api/v1/links' },
  });

  const ok1 = check(r1, { 'setup idempotency first 201': (r) => r.status === 201 });
  const ok2 = check(r2, {
    'setup idempotency replay 201': (r) => r.status === 201,
    'setup idempotency same id': (r) => r.json('id') === r1.json('id'),
  });
  if (!ok1 || !ok2) {
    throw new Error(`Idempotency check failed: r1=${r1.status} r2=${r2.status}`);
  }

  const seedCount = MODE === 'ratelimit' ? 2 : 100;
  const codes = [];
  for (let i = 0; i < seedCount; i++) {
    const createRes = http.post(
      `${BASE_URL}/api/v1/links`,
      JSON.stringify({ original_url: `https://example.com/k6-target-${i}` }),
      {
        headers: {
          'Content-Type': 'application/json',
          'Idempotency-Key': `k6-seed-${Date.now()}-${i}-${Math.floor(Math.random() * 1e6)}`,
        },
        tags: { name: 'POST /api/v1/links' },
      },
    );
    if (createRes.status !== 201) {
      throw new Error(`Failed to seed link ${i}: status=${createRes.status} body=${createRes.body}`);
    }
    const code = createRes.json('code');
    codes.push(code);

    // Warm Redis cache before timed redirect phase.
    http.get(`${BASE_URL}/${code}`, {
      redirects: 0,
      tags: { name: 'GET /{code} warmup' },
    });
  }

  return { codes };
}

export default function (data) {
  const codes = data.codes;
  const code = codes[(__ITER + __VU) % codes.length];

  const res = http.get(`${BASE_URL}/${code}`, {
    redirects: 0,
    tags: { name: 'GET /{code}' },
  });

  if (res.status === 429) {
    rateLimited429.add(1);
    return;
  }

  if (res.status === 302) {
    const cacheHeader = res.headers['X-Cache'] || res.headers['x-cache'] || '';
    redirectCacheHit.add(cacheHeader === 'HIT');
  }
}
