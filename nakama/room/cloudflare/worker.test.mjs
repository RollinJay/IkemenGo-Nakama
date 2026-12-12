// node --test worker.test.mjs
import assert from 'node:assert/strict';
import test from 'node:test';
import { readFileSync } from 'node:fs';
import worker, { Gate, who } from './worker.js';

const GB = 1e9;
const vars = JSON.parse(readFileSync(new URL('wrangler.jsonc', import.meta.url), 'utf8').replace(/\s\/\/.*$/gm, '')).vars;

// world is Cloudflare, as far as the Worker sees it.
function world() {
	const w = { used: 0, each: [], api: 'ok', turn: 'ok', given: 0, revoked: [], queries: 0, now: Date.UTC(2026, 11, 11, 12), data: new Map(), alarm: null };
	const storage = {
		get: async (k) => structuredClone(w.data.get(k)),
		put: async (k, v) => void w.data.set(k, structuredClone(v)),
		delete: async (k) => [k].flat().forEach((x) => w.data.delete(x)),
		list: async ({ prefix, end, limit }) =>
			new Map([...w.data].filter(([k]) => k.startsWith(prefix) && (!end || k < end)).sort(([a], [b]) => (a < b ? -1 : 1)).slice(0, limit)),
		setAlarm: async (t) => void (w.alarm = t),
	};
	const env = { ...vars, ACCOUNT_ID: 'account', TURN_KEY_ID: 'key', TURN_KEY_TOKEN: 'secret', ANALYTICS_TOKEN: 'analytics' };
	w.restart = () => (w.gate = new Gate({ storage }, env));
	w.restart();
	env.GATE = { idFromName: (n) => n, get: () => ({ fetch: (u, o) => w.gate.fetch(new Request(u, o)) }) };
	globalThis.fetch = async (url, o) => {
		if (url.startsWith('https://api.cloudflare.com/')) {
			w.queries++;
			assert.equal(o.headers.authorization, 'Bearer analytics');
			const v = JSON.parse(o.body).variables;
			assert.equal(v.account, 'account');
			w.first = v.first;
			if (w.api === 'down') throw new Error('down');
			if (w.api === 'error') return Response.json({ data: null, errors: [{ message: 'no' }] });
			if (w.api === 'nobody') return Response.json({ data: { viewer: { accounts: [] } }, errors: null });
			const all = w.used ? [{ sum: { egressBytes: w.used } }] : [];
			return Response.json({ data: { viewer: { accounts: [{ all, each: w.each }] } }, errors: null });
		}
		assert.equal(o.headers.authorization, 'Bearer secret');
		const base = 'https://rtc.live.cloudflare.com/v1/turn/keys/key/credentials/';
		assert.ok(url.startsWith(base));
		if (w.turn !== 'ok') return new Response('', { status: 500 });
		if (url === base + 'generate-ice-servers') {
			assert.deepEqual(JSON.parse(o.body), { ttl: 86400 });
			return Response.json({ iceServers: [{ urls: ['stun:x'] }, { urls: ['turn:x'], username: `user/${++w.given}`, credential: 'c' }] }, { status: 201 });
		}
		w.revoked.push(decodeURIComponent(url.slice(base.length).replace('/revoke', '')));
		return new Response(null, { status: 204 });
	};
	Date.now = () => w.now;
	w.ask = (ip = '1.2.3.4', method = 'POST', headers = {}, path = '/') =>
		worker.fetch(new Request('https://service' + path, { method, headers: { 'cf-connecting-ip': ip, ...headers } }), env);
	w.tick = async (minutes = 5) => {
		w.now += minutes * 60000;
		await worker.scheduled({}, env);
	};
	return w;
}

const RealDate = Date;
globalThis.Date = class extends RealDate {
	constructor(...a) {
		super(...(a.length ? a : [globalThis.Date.now()]));
	}
};

test('gives passwords', async () => {
	const w = world();
	const r = await w.ask();
	assert.equal(r.status, 201);
	assert.equal((await r.json()).iceServers[1].username, 'user/1');
	assert.equal(r.headers.get('cache-control'), 'no-store');
	assert.equal(w.first, '2026-12-01');
	assert.deepEqual(await (await w.ask('1.2.3.4', 'GET')).json(), { ready: true });
	assert.equal(w.given, 1);
});

test('only to programs, and only what it is for', async () => {
	const w = world();
	assert.equal((await w.ask('1.2.3.4', 'POST', { origin: 'https://page.example' })).status, 403);
	assert.equal((await w.ask('1.2.3.4', 'PUT')).status, 405);
	assert.equal((await w.ask('1.2.3.4', 'POST', {}, '/check')).status, 404);
	assert.equal(w.given, 0);
});

test('not too many to one, nor a day', async () => {
	const w = world();
	for (let i = 0; i < Number(vars.HOURLY); i++) assert.equal((await w.ask()).status, 201);
	assert.equal((await w.ask()).status, 429);
	assert.equal((await w.ask('5.6.7.8')).status, 201);
	w.now += 61 * 60000;
	assert.equal((await w.ask()).status, 201);
	w.data.set('given', { day: '2026-12-11', n: 2000 });
	assert.equal((await w.ask('9.9.9.9')).status, 503);
	w.now += 12 * 3600000;
	await w.tick();
	assert.equal((await w.ask('9.9.9.9')).status, 201);
});

test('keeps no address', async () => {
	const w = world();
	await w.ask('203.0.113.77');
	assert.ok(!JSON.stringify([...w.data]).includes('203.0.113'));
});

test('stops at the limit, and begins again the next month', async () => {
	const w = world();
	for (let i = 0; i < 50; i++) await w.ask(`1.1.1.${i}`);
	w.used = 801 * GB;
	await w.tick();
	assert.equal((await w.ask('2.2.2.2')).status, 503);
	for (let i = 0; i < 5 && w.alarm; i++) {
		w.now = w.alarm;
		w.alarm = null;
		await w.gate.alarm();
	}
	assert.equal(new Set(w.revoked).size, 50);
	w.restart();
	assert.equal((await w.ask('2.2.2.2')).status, 503);
	w.now = Date.UTC(2027, 0, 1, 0, 1);
	w.used = 0;
	assert.equal((await w.ask('2.2.2.2')).status, 201);
	assert.equal(w.first, '2027-01-01');
});

test('stops a password that is used too much', async () => {
	const w = world();
	await w.ask();
	w.each = [{ dimensions: { username: 'user/1' }, sum: { egressBytes: 21 * GB } }, { dimensions: { username: 'user/2' }, sum: { egressBytes: 19 * GB } }];
	await w.tick();
	assert.deepEqual(w.revoked, ['user/1']);
	assert.equal((await w.ask()).status, 201);
});

for (const api of ['down', 'error', 'nobody']) {
	test(`without knowing the usage there are none: ${api}`, async () => {
		const w = world();
		w.api = api;
		assert.equal((await w.ask()).status, 503);
		assert.equal((await w.ask()).status, 503);
		assert.equal(w.queries, 1); // not again at once
		assert.equal((await (await w.ask('1.2.3.4', 'GET')).json()).ready, false);
		w.api = 'ok';
		await w.tick();
		assert.equal((await w.ask()).status, 201);
		w.api = api;
		for (let i = 0; i < 11; i++) await w.tick();
		assert.equal((await w.ask()).status, 201);
		await w.tick();
		assert.equal((await w.ask()).status, 503);
	});
}

test('says when Cloudflare gives no password', async () => {
	const w = world();
	w.turn = 'down';
	assert.equal((await w.ask()).status, 502);
});

test('forgets old passwords', async () => {
	const w = world();
	await w.ask();
	await w.tick(25 * 60);
	assert.ok(![...w.data.keys()].some((k) => k.startsWith('pass:')));
});

test('a household is one', () => {
	assert.equal(who('1.2.3.4'), '1.2.3.4');
	assert.equal(who('2001:db8:1:2:3:4:5:6'), who('2001:db8:1:2::9'));
	assert.notEqual(who('2001:db8:1:2::1'), who('2001:db8:1:3::1'));
	assert.equal(who('2001:db8::1'), '2001:db8:0:0');
});
