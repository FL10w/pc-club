import http from 'k6/http';
import { check, sleep } from 'k6';

const baseURL = (__ENV.BASE_URL || 'http://127.0.0.1:8080').replace(/\/+$/, '');
if (!/^http:\/\/(?:127\.0\.0\.1|localhost)(?::[0-9]{1,5})?$/.test(baseURL)) {
  throw new Error('BASE_URL must be a local HTTP API (127.0.0.1 or localhost)');
}

const paths = [
  '/api/products?limit=20',
  '/api/tariffs?limit=20',
  '/api/reports/daily-revenue?limit=7',
];

export const options = {
  vus: 5,
  duration: '30s',
  summaryTrendStats: ['avg', 'p(95)'],
  thresholds: { http_req_failed: ['rate==0'], checks: ['rate==1'] },
};

export default function () {
  for (const path of paths) {
    const response = http.get(baseURL + path, { redirects: 0, timeout: '5s' });
    check(response, { [`${path}: HTTP 200 with a JSON array`]: (r) => {
      if (r.status !== 200) return false;
      try {
        return Array.isArray(r.json());
      } catch (_) {
        return false;
      }
    } });
  }
  sleep(0.1);
}
