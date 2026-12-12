// The service that gives nakama-room passwords for Cloudflare's TURN server
// (README.md; nakama/room/turn.go). It runs at Cloudflare, as a Worker, and
// keeps the key that the passwords are made with.
//
// Anyone may ask, since the programs are open source. So that nobody can
// run up a bill: Cloudflare's first 1,000 GB of a month are free, and every
// five minutes this looks at how much was used. From LIMIT_GB on there are
// no new passwords until the next month, and those that are out stop
// working. A password that is used for more than EACH_GB stops working too.
// When it cannot find out how much was used, there are no new passwords.
// The rooms do without: they go by Yggdrasil.

const GB = 1e9;
const MINUTE = 60 * 1000;
const HOUR = 60 * MINUTE;
const LIFE = 24 * HOUR; // of a password
const FRESH = HOUR; // how long what was found out counts
const REVOKE = 20; // passwords at a time

const json = (status, value) =>
	new Response(JSON.stringify(value), {
		status,
		headers: { 'content-type': 'application/json', 'cache-control': 'no-store' },
	});

// Who asks: an IPv4 address, or the network of an IPv6 address.
export function who(ip) {
	if (!ip.includes(':')) return ip;
	const [head, tail = ''] = ip.split('::');
	const a = head ? head.split(':') : [];
	const b = tail ? tail.split(':') : [];
	while (a.length + b.length < 8) a.push('0');
	return [...a, ...b].slice(0, 4).map((x) => parseInt(x, 16).toString(16)).join(':');
}

const gate = (env) => env.GATE.get(env.GATE.idFromName('gate'));

export default {
	async fetch(request, env) {
		if (new URL(request.url).pathname !== '/') return json(404, { error: 'not found' });
		if (request.method !== 'POST' && request.method !== 'GET') return json(405, { error: 'method' });
		if (request.headers.get('origin')) return json(403, { error: 'not for web pages' });
		return gate(env).fetch('https://gate/', {
			method: request.method,
			headers: { who: who(request.headers.get('cf-connecting-ip') || '') },
		});
	},
	async scheduled(event, env) {
		await gate(env).fetch('https://gate/check', { method: 'POST' });
	},
};

// Gate is the one place that everything goes through. Who asked is only
// kept in memory, for an hour at most.
export class Gate {
	constructor(state, env) {
		this.storage = state.storage;
		this.env = env;
		this.asked = new Map();
		this.hour = 0;
		this.tried = 0;
		this.checking = null;
	}

	async fetch(request) {
		if (new URL(request.url).pathname === '/check') {
			await this.check();
			return json(200, {});
		}
		const why = await this.closed();
		if (request.method === 'GET') return json(200, why ? { ready: false, why } : { ready: true });
		if (why) return json(503, { error: why });
		if (!this.mayAsk(request.headers.get('who') || '')) return json(429, { error: 'too often' });

		const day = new Date().toISOString().slice(0, 10);
		const given = (await this.storage.get('given')) || { day, n: 0 };
		const n = given.day === day ? given.n + 1 : 1;
		if (!(n <= Number(this.env.DAILY))) return json(503, { error: 'too many today' });
		await this.storage.put('given', { day, n });

		const answer = await this.turn('generate-ice-servers', { ttl: LIFE / 1000 });
		if (!answer || !answer.ok) return json(502, { error: 'no password' });
		const { iceServers } = await answer.json();
		const user = (iceServers || []).map((s) => s.username).find(Boolean);
		if (!user) return json(502, { error: 'no password' });
		// Kept, so that it can be made to stop working.
		const until = Date.now() + LIFE;
		await this.storage.put(`pass:${String(until).padStart(15, '0')}:${crypto.randomUUID()}`, user);
		return json(201, { iceServers });
	}

	mayAsk(who) {
		const hour = Math.floor(Date.now() / HOUR);
		if (hour !== this.hour) {
			this.hour = hour;
			this.asked.clear();
		}
		const n = (this.asked.get(who) || 0) + 1;
		this.asked.set(who, n);
		return n <= Number(this.env.HOURLY);
	}

	// closed tells why there are no passwords now, "" when there are.
	async closed() {
		let used = await this.storage.get('used');
		if (!this.counts(used)) {
			await this.check();
			used = await this.storage.get('used');
		}
		if (!this.counts(used)) return 'the usage is not known';
		return this.within(used.bytes) ? '' : "this month's limit";
	}

	counts(used) {
		return !!used && used.month === new Date().toISOString().slice(0, 7) && Date.now() - used.at < FRESH;
	}

	within(bytes) {
		return bytes < Number(this.env.LIMIT_GB) * GB;
	}

	// check finds out how much was used, at most once a minute.
	async check() {
		if (!this.checking && Date.now() - this.tried >= MINUTE) {
			this.tried = Date.now();
			this.checking = this.checkNow()
				.catch(() => {})
				.finally(() => (this.checking = null));
		}
		await this.checking;
	}

	async checkNow() {
		const now = new Date();
		const today = now.toISOString().slice(0, 10);
		const yesterday = new Date(now - LIFE).toISOString().slice(0, 10);
		const month = today.slice(0, 7);
		const res = await fetch('https://api.cloudflare.com/client/v4/graphql', {
			method: 'POST',
			headers: { authorization: `Bearer ${this.env.ANALYTICS_TOKEN}`, 'content-type': 'application/json' },
			body: JSON.stringify({
				query: `query ($account: string!, $first: Date!, $yesterday: Date!, $today: Date!) {
					viewer {
						accounts(filter: { accountTag: $account }) {
							all: callsTurnUsageAdaptiveGroups(limit: 1, filter: { date_geq: $first, date_leq: $today }) {
								sum { egressBytes }
							}
							each: callsTurnUsageAdaptiveGroups(limit: 30, orderBy: [sum_egressBytes_DESC], filter: { date_geq: $yesterday, date_leq: $today }) {
								dimensions { username }
								sum { egressBytes }
							}
						}
					}
				}`,
				variables: { account: this.env.ACCOUNT_ID, first: `${month}-01`, yesterday, today },
			}),
		});
		const answer = await res.json();
		const account = answer.data?.viewer?.accounts?.[0];
		if (!res.ok || answer.errors?.length || !Array.isArray(account?.all) || !Array.isArray(account?.each)) return;
		const bytes = account.all.reduce((n, g) => n + g.sum.egressBytes, 0);
		if (!Number.isFinite(bytes)) return;
		await this.storage.put('used', { month, bytes, at: Date.now() });

		// The passwords that are no longer good, or must not be.
		const end = `pass:${String(Date.now()).padStart(15, '0')}`;
		const old = await this.storage.list({ prefix: 'pass:', end, limit: 100 });
		if (old.size) await this.storage.delete([...old.keys()]);
		if (!this.within(bytes)) {
			await this.shut();
		} else {
			for (const g of account.each) {
				if (g.dimensions.username && !(g.sum.egressBytes <= Number(this.env.EACH_GB) * GB)) {
					await this.revoke(g.dimensions.username);
				}
			}
		}
	}

	// shut has the passwords that are out stop working.
	async shut() {
		const out = await this.storage.list({ prefix: 'pass:', limit: REVOKE });
		for (const [key, user] of out) {
			if (await this.revoke(user)) await this.storage.delete(key);
		}
		if (out.size) await this.storage.setAlarm(Date.now() + 5000); // the rest, or again
	}

	async alarm() {
		const used = await this.storage.get('used');
		if (this.counts(used) && !this.within(used.bytes)) await this.shut();
	}

	async revoke(user) {
		const answer = await this.turn(`${encodeURIComponent(user)}/revoke`);
		return !!answer && (answer.ok || answer.status === 404);
	}

	async turn(what, body) {
		const headers = { authorization: `Bearer ${this.env.TURN_KEY_TOKEN}` };
		if (body) headers['content-type'] = 'application/json';
		try {
			return await fetch(`https://rtc.live.cloudflare.com/v1/turn/keys/${this.env.TURN_KEY_ID}/credentials/${what}`, {
				method: 'POST',
				headers,
				body: body && JSON.stringify(body),
			});
		} catch {
			return null;
		}
	}
}
