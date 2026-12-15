import http from 'k6/http';
import { check } from 'k6';
import exec from 'k6/execution';

const clients = [1, 2, 4, 8, 16, 32, 64, 128];
const seconds = 15;
const scenarios = {};
const thresholds = {};
for (const [i, vus] of clients.entries()) {
  const name = `clients_${vus}`;
  scenarios[name] = {
    executor: 'constant-vus', vus, startTime: `${i * seconds}s`,
    duration: `${seconds}s`, gracefulStop: '4s',
  };
  const tag = `{scenario:${name}}`;
  thresholds['http_req_duration' + tag] = ['p(95)<200', 'p(99)<500'];
  thresholds['checks' + tag] = ['rate==1'];
  thresholds['http_reqs' + tag] = ['count>0'];
}
export const options = {
  scenarios, thresholds, maxRedirects: 0,
  summaryTrendStats: ['avg', 'p(95)', 'p(99)'],
};

const history = [
  ['reservations', 'user_id', 'starts_at', 1000],
  ['sessions', 'place_id', 'started_at', 100],
  ['payments', 'user_id', 'paid_at', 1000],
];

export default function () {
  const i = exec.scenario.iterationInTest;
  const [table, key, sort, size] = history[i % history.length];
  const id = 900001 + Math.floor(i / history.length) % size;
  const path = `/api/${table}?${key}=${id}&sort=${sort}&direction=desc&limit=50`;
  const res = http.get('http://127.0.0.1:28439' + path, { timeout: '3s', tags: { name: table } });
  check(res, {
    '50 matching rows': (r) => {
      if (r.status !== 200) return false;
      try {
        const rows = r.json();
        return Array.isArray(rows) && rows.length === 50 && rows.every(row => row[key] === id);
      } catch (_) {
        return false;
      }
    },
  });
}

export function handleSummary({ metrics }) {
  const lines = ['clients,requests,rps,p95_ms,p99_ms,failed_checks'];
  for (const vus of clients) {
    const tag = `{scenario:clients_${vus}}`;
    const count = metrics['http_reqs' + tag].values.count;
    const latency = metrics['http_req_duration' + tag].values;
    const errors = metrics['checks' + tag].values.fails;
    lines.push([vus, count, (count / seconds).toFixed(1), latency['p(95)'].toFixed(2),
      latency['p(99)'].toFixed(2), errors].join(','));
  }
  const table = lines.join('\n') + '\n';
  return { stdout: table, 'benchmark/results/saturation.csv': table };
}