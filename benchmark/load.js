import http from 'k6/http';
import { check } from 'k6';
import exec from 'k6/execution';

const profiles = {
  load: [[100, 60]],
  stress: [[50, 15], [100, 30], [250, 30], [500, 30], [750, 30], [1000, 30], [1500, 30], [50, 30]],
  spike: [[50, 15], [1500, 15], [50, 30]],
};
const stages = profiles[__ENV.PROFILE];
if (!Array.isArray(stages)) throw new Error('Expected load, stress or spike');

const scenarios = {};
const thresholds = {};
let start = 0;
for (const [i, [rate, seconds]] of stages.entries()) {
  const name = `step${i + 1}_${rate}rps`;
  scenarios[name] = {
    executor: 'constant-arrival-rate', rate, timeUnit: '1s',
    startTime: `${start}s`, duration: `${seconds}s`, gracefulStop: '4s',
    preAllocatedVUs: Math.max(12, Math.ceil(rate / 12)),
  };
  start += seconds;
  const tag = `{scenario:${name}}`;
  thresholds['http_req_duration' + tag] = ['p(95)<200', 'p(99)<500'];
  thresholds['http_req_failed' + tag] = ['rate<0.01'];
  thresholds['checks' + tag] = ['rate==1'];
  thresholds['dropped_iterations' + tag] = ['count==0'];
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